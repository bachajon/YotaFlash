package ecu

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"sync"
	"time"

	"github.com/bachajon/YotaFlash/internal/firmware"
)

// VerifyTarget is one complete image to compare without changing flash.
type VerifyTarget struct {
	Module Module
	Source ThroughputSource
}

// VerifySession is a single-use proof that VerifyAll completed every comparison
// and closed every loader on this link. Its zero value is not valid. Populate it
// inside ProgramBIN/ProgramCUW's confirm callback, before asking for approval.
// Keep the same open link and powered boot through programming. Like Link, a
// session must not be used concurrently. Copies share the single-use proof.
type VerifySession struct{ state *verifiedSession }

type verifiedSession struct {
	mu      sync.Mutex
	used    bool
	link    Link
	targets map[string]verifiedTarget
}

type verifiedTarget struct {
	hash      [32]byte
	installed metadata
	memory    []byte
}

func (s *VerifySession) invalidate() {
	if s != nil && s.state != nil {
		s.state.mu.Lock()
		s.state.used = true
		s.state.mu.Unlock()
	}
}

func targetHash(source ThroughputSource) [32]byte {
	h := sha256.New()
	write := func(p []byte) {
		var size [8]byte
		binary.BigEndian.PutUint64(size[:], uint64(len(p)))
		h.Write(size[:])
		h.Write(p)
	}
	write(source.Data)
	if source.Records != nil {
		h.Write([]byte{1})
		for _, record := range source.Records {
			write(record)
		}
	}
	var sum [32]byte
	copy(sum[:], h.Sum(nil))
	return sum
}

// consume compares with the writer's pre-arm metadata, since diagnostic reads
// are unavailable after VerifyAll arms the loaders. Fresh login and memory
// checks still follow before any write. A failed validation burns the proof too.
func (s *VerifySession) consume(ctx context.Context, link Link, targets []VerifyTarget, installed []metadata) error {
	if s == nil || s.state == nil {
		return errors.New("verify session is empty or incomplete")
	}
	v := s.state
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.used {
		return errors.New("verify session has already been consumed or invalidated")
	}
	v.used = true
	if err := ctx.Err(); err != nil {
		return err
	}
	if !reflect.ValueOf(link).Comparable() || v.link != link {
		return errors.New("verify session link differs")
	}
	if len(targets) != len(v.targets) || len(installed) != len(targets) {
		return errors.New("verify session targets differ")
	}
	seen := make(map[string]bool)
	for i, target := range targets {
		proof, ok := v.targets[target.Module.Name]
		if !ok || seen[target.Module.Name] || proof.hash != targetHash(target.Source) {
			return fmt.Errorf("verify session %s target differs", target.Module.Name)
		}
		seen[target.Module.Name] = true
		if !sameMetadata(proof.installed, installed[i]) {
			return fmt.Errorf("verify session %s installed identity differs", target.Module.Name)
		}
	}
	return nil
}

func sameMetadata(a, b metadata) bool {
	return bytes.Equal(a.header, b.header) && bytes.Equal(a.footer, b.footer) && bytes.Equal(a.aux, b.aux)
}

func (s *VerifySession) checkMemory(m Module, info []byte) error {
	if s != nil && !bytes.Equal(s.state.targets[m.Name].memory, info) {
		return fmt.Errorf("verify session %s loader memory profile differs", m.Name)
	}
	return nil
}

// verifyTargets snapshots and validates every source before any bus transition.
func verifyTargets(targets []VerifyTarget) ([]VerifyTarget, error) {
	if len(targets) == 0 {
		return nil, errors.New("verify requires at least one target")
	}
	out := make([]VerifyTarget, len(targets))
	seen := make(map[string]bool)
	for i, target := range targets {
		m, err := ModuleNamed(target.Module.Name)
		if err != nil || target.Module.Name != m.Name {
			return nil, fmt.Errorf("invalid verify module %q", target.Module.Name)
		}
		if seen[m.Name] {
			return nil, fmt.Errorf("duplicate verify module %s", m.Name)
		}
		seen[m.Name] = true
		source := target.Source
		if !m.Sized(len(source.Data)) {
			return nil, fmt.Errorf("a %d-byte image is not a %s image", len(source.Data), m.Name)
		}
		if !m.calibration.MatchString(firmware.Calibration(source.Data)) {
			return nil, fmt.Errorf("invalid %s image calibration", m.Name)
		}
		source.Data = bytes.Clone(source.Data)
		if source.Records != nil {
			count := len(source.Data) / firmware.PageSize
			if len(source.Records) != count {
				return nil, fmt.Errorf("%s needs %d records, got %d", m.Name, count, len(source.Records))
			}
			records := make([][]byte, count)
			for j, record := range source.Records {
				records[j] = bytes.Clone(record)
				page, err := firmware.DecodeNativeRecord(records[j], j, count, true)
				if err != nil {
					return nil, fmt.Errorf("%s record %d: %w", m.Name, j, err)
				}
				if !bytes.Equal(page, source.Data[j*firmware.PageSize:(j+1)*firmware.PageSize]) {
					return nil, fmt.Errorf("%s record %d differs from image", m.Name, j)
				}
			}
			source.Records = records
		}
		out[i] = VerifyTarget{m, source}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Module.Name < out[j].Module.Name })
	return out, nil
}

// VerifyAll reads all targets' installed metadata before arming once, then
// compares each entire image, engine first. Each comparison ends with native
// 65, a required 3C ACK and a 500 ms pause, including the last core. No flash
// erase, write, application restart or power cycle is performed. AllowMismatch
// accepts only status 02 at the end of the complete stream with its closing ACK.
// Reports are returned in comparison order, including a failed pass when present.
// session may be nil for a standalone dry run; otherwise it is filled only after
// every target and close succeeds. Errors invalidate any previous proof.
func VerifyAll(ctx context.Context, link Link, targets []VerifyTarget, session *VerifySession, notify func(module Module, note string), options ...ProgramOptions) ([]ThroughputReport, error) {
	session.invalidate()
	if session != nil {
		session.state = nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if link == nil || !reflect.ValueOf(link).Comparable() {
		return nil, errors.New("verify requires an identifiable link")
	}
	targets, err := verifyTargets(targets)
	if err != nil {
		return nil, err
	}
	counter := &countingLink{Link: link}
	b := programmingBus{stockLookup: stockLookup(options), ctx: ctx, link: counter, fast: simulated(link)}
	proof := &verifiedSession{link: link, targets: make(map[string]verifiedTarget)}
	reports := make([]ThroughputReport, len(targets))
	for i, target := range targets {
		b.module = target.Module
		if notify != nil {
			b.notify = func(note string) { notify(target.Module, note) }
		}
		installed, err := b.readInstalled(len(target.Source.Data))
		if err != nil {
			return nil, fmt.Errorf("installed %s: %w", b.module.Label(), err)
		}
		if !target.Source.AllowMismatch && installed.calibration() != firmware.Calibration(target.Source.Data) {
			return nil, fmt.Errorf("the %s runs %s: verify the installed calibration's own image", b.module.Label(), installed.calibration())
		}
		proof.targets[b.module.Name] = verifiedTarget{hash: targetHash(target.Source), installed: installed}
		reports[i] = ThroughputReport{Module: b.module.Name, Installed: installed.calibration()}
	}
	// arm requires the TCM to answer whenever it is among the targets.
	b.module = targets[len(targets)-1].Module
	if notify != nil {
		b.notify = func(note string) { notify(b.module, note) }
		b.notify("arming")
	}
	if err := b.arm(); err != nil {
		return nil, fmt.Errorf("arm loader: %w", err)
	}
	for i, target := range targets {
		b.module = target.Module
		if notify != nil {
			b.notify = func(note string) { notify(target.Module, note) }
			b.notify("login")
		}
		entry := proof.targets[b.module.Name]
		if err := b.login(entry.installed.password(), []string{entry.installed.calibration()}); err != nil {
			return reports[:i+1], err
		}
		info, err := b.comparisonMemory(len(target.Source.Data))
		if err != nil {
			return reports[:i+1], err
		}
		r := &reports[i]
		r.MemoryInfo, r.Transformed = info, info[7]&0x80 != 0
		records := target.Source.Records
		if records == nil {
			_, records = firmware.NativeRecords(target.Source.Data, r.Transformed)
		} else if !r.Transformed {
			return reports[:i+1], errors.New("CUW records need a loader that takes transformed ZV; use the BIN")
		}
		r.Records = len(records)
		for _, record := range records {
			r.RecordBytes += len(record)
		}
		p, err := b.measureVerify(counter, target.Source, records, 0, 0, len(records)-1)
		r.Passes = append(r.Passes, p)
		if err != nil {
			return reports[:i+1], err
		}
		if b.notify != nil {
			b.notify("closing")
		}
		if err := b.closeComparison(); err != nil {
			return reports[:i+1], err
		}
		entry.memory = bytes.Clone(info)
		proof.targets[b.module.Name] = entry
	}
	if err := ctx.Err(); err != nil {
		return reports, err
	}
	if session != nil {
		session.state = proof
	}
	return reports, nil
}

// closeComparison is required even for the final core: a later authorized
// write starts with a fresh login, after the same settling time as a core switch.
func (b programmingBus) closeComparison() error {
	if err := b.command([]byte{0x65}, 5*time.Second); err != nil {
		return fmt.Errorf("close %s verify: %w", b.core().Name, err)
	}
	return b.pause(500 * time.Millisecond)
}
