package ecu

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/bachajon/YotaFlash/internal/firmware"
	"github.com/bachajon/YotaFlash/internal/stockcuw"
)

// CUWPart is one module's attachment of a Toyota calibration update (CUW).
type CUWPart struct {
	Module Module
	Image  firmware.Image // decoded destination; Image.Target lists the calibrations it updates
	Plan   firmware.Plan  // the destination, as a recovery would write it
}

// Sources are the calibrations the part applies to, e.g. 89663-04B81-.
func (p CUWPart) Sources() []string {
	var out []string
	for _, cid := range p.Image.Target.Sources {
		out = append(out, cidCalibration(cid))
	}
	return out
}

// CUWUpdate is a Toyota calibration update: its parts in the order Toyota's
// tool programs them, the transmission before the engine.
type CUWUpdate struct {
	Parts []CUWPart
	// packageData is owned, immutable input from CheckCUW. Mutable decoded
	// parts cannot authenticate themselves as installed stock metadata.
	packageData []byte
}

// StockResolver prefers the checked package's registry-authenticated stock
// attachment for the exact installed identity, then next (nil means folder
// Lookup). ProgramCUW applies this automatically; callers may use this resolver
// for a separate VerifyAll invocation inside their confirmation callback.
func (u CUWUpdate) StockResolver(next stockcuw.Resolver) stockcuw.Resolver {
	return stockcuw.PreferCUW(u.packageData, next)
}

// Part returns the update's part for a module ("engine" or "transmission").
func (u CUWUpdate) Part(module string) (CUWPart, bool) {
	for _, p := range u.Parts {
		if p.Module.Name == module {
			return p, true
		}
	}
	return CUWPart{}, false
}

// Select keeps one module's part; "" keeps every part.
func (u CUWUpdate) Select(module string) (CUWUpdate, error) {
	if module == "" {
		return u, nil
	}
	m, err := ModuleNamed(module)
	if err != nil {
		return CUWUpdate{}, err
	}
	p, ok := u.Part(m.Name)
	if !ok {
		return CUWUpdate{}, fmt.Errorf("the CUW has no %s attachment", m.Name)
	}
	return CUWUpdate{Parts: []CUWPart{p}, packageData: u.packageData}, nil
}

// cidCalibration turns a manifest calibration ID (8966304B8100) into the ROM
// calibration field (89663-04B81-).
func cidCalibration(cid string) string {
	if len(cid) != 12 {
		return cid
	}
	return cid[:5] + "-" + cid[5:10] + "-" + strings.TrimSuffix(cid[10:], "00")
}

// cuwCPU is the loader CPU type a P5-CAN CUW names for each flash size.
var cuwCPU = map[int]string{0x200000: "86", 0x180000: "87", tcmSize: "89"}

// CheckCUW checks that this writer can apply every engine and transmission
// attachment of a CUW: a 1.5/2 MiB engine on the P5-CAN CPU 87/86 loader or a
// 1.25 MiB TCM on CPU 89, whose destination the BIN writer can also program,
// so an interrupted update stays recoverable.
func CheckCUW(data []byte) (CUWUpdate, error) {
	container, err := firmware.ParseCUW(data)
	if err != nil {
		return CUWUpdate{}, err
	}
	images, err := container.Images()
	if err != nil {
		return CUWUpdate{}, err
	}
	var update CUWUpdate
	for _, m := range []Module{Transmission, Engine} {
		var found []firmware.Image
		for _, image := range images {
			if image.Module == m.Image() {
				found = append(found, image)
			}
		}
		if len(found) > 1 {
			return CUWUpdate{}, fmt.Errorf("the CUW has %d %s attachments; at most one is supported", len(found), m.Name)
		}
		if len(found) == 0 {
			continue
		}
		image := found[0]
		cpu := cuwCPU[len(image.Data)]
		if !m.Sized(len(image.Data)) || image.Target == nil || image.Target.Protocol != "P5-CAN" || image.Target.CPUType != cpu {
			var protocol, got string
			if image.Target != nil {
				protocol, got = image.Target.Protocol, image.Target.CPUType
			}
			return CUWUpdate{}, fmt.Errorf("unsupported %s CUW loader %s CPU %s for %#x bytes (requires P5-CAN CPU %s)", m.Name, protocol, got, len(image.Data), cpu)
		}
		if len(image.Records) != len(image.Data)/firmware.PageSize {
			return CUWUpdate{}, fmt.Errorf("the CUW %s attachment has %d records, not %d", m.Name, len(image.Records), len(image.Data)/firmware.PageSize)
		}
		plan, err := CheckProgrammable(image.Data)
		if err != nil {
			return CUWUpdate{}, fmt.Errorf("CUW %s destination: %w", m.Name, err)
		}
		update.Parts = append(update.Parts, CUWPart{Module: m, Image: image, Plan: plan})
	}
	if len(update.Parts) == 0 {
		return CUWUpdate{}, errors.New("the CUW has no engine or transmission attachment")
	}
	update.packageData = bytes.Clone(data)
	return update, nil
}

// Change is one module a CUW update reprograms: its destination plan and the
// calibration it replaces.
type Change struct {
	Module    string
	Plan      firmware.Plan
	Installed string
}

// ProgramCUW applies a calibration update the way Toyota's CUW tool did on the
// bench ECMs (04B81 to 04B82, November 19, 2026; 04B03 to 04B04 and TCM 04013
// to 04014, November 25): it arms both cores once, then for each part, the
// transmission first, logs in with the installed calibration's password,
// erases code flash, streams the CUW's own records unchanged and has the
// loader verify the whole stream a second time (17). The TCM ends with 65,
// and reprogramming ends with 80 on 0x720. Every part is written, including
// one whose module already runs its destination (a reflash, which needs the
// installed metadata to match the destination's exactly). Each part is
// journaled like ProgramBIN, so
// ProgramBIN recovers an interrupted one from its destination; stage, if
// set, receives each part before its erase so a caller can keep that
// destination for recovery. confirm receives the changes, after the installed
// preflight and before arming.
func ProgramCUW(ctx context.Context, link Link, adapter, journal string, update CUWUpdate, confirm func([]Change) error, stage func(CUWPart) error, progress func(string), programmed func(done, total int), options ...ProgramOptions) error {
	b := programmingBus{stockLookup: update.StockResolver(stockLookup(options)), session: verifySession(options), preverify: preverifyEnabled(options), ctx: ctx, link: link, programmed: programmed, fast: simulated(link), notify: progress}
	defer b.session.invalidate()
	return b.programCUW(adapter, journal, update, confirm, stage, progress)
}

type cuwStep struct {
	part      CUWPart
	installed metadata
}

func (b programmingBus) programCUW(adapter, journal string, update CUWUpdate, confirm func([]Change) error, stage func(CUWPart) error, progress func(string)) error {
	if adapter == "" || journal == "" || confirm == nil || len(update.Parts) == 0 {
		return fmt.Errorf("adapter, journal, confirmation and a checked CUW are required")
	}
	if _, err := os.Stat(journal); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return err
		}
		return fmt.Errorf("pending journal exists at %s", journal)
	}
	report := func(phase string) {
		if progress != nil {
			progress(phase)
		}
	}
	var steps []cuwStep
	var changes []Change
	for _, part := range update.Parts {
		b.module = part.Module
		installed, err := b.installedSource(part)
		if err != nil {
			return fmt.Errorf("installed %s preflight: %w", part.Module.Label(), err)
		}
		steps = append(steps, cuwStep{part, installed})
		changes = append(changes, Change{part.Module.Name, part.Plan, installed.calibration()})
	}
	if err := confirm(changes); err != nil {
		return err
	}
	// The arm needs the TCM to answer when the TCM is reprogrammed.
	b.module = steps[0].part.Module
	if b.session != nil {
		targets := make([]VerifyTarget, len(steps))
		installed := make([]metadata, len(steps))
		for i, step := range steps {
			targets[i] = VerifyTarget{Module: step.part.Module, Source: ThroughputSource{Data: step.part.Image.Data, Records: step.part.Image.Records}}
			installed[i] = step.installed
		}
		if err := b.session.consume(b.ctx, b.link, targets, installed); err != nil {
			return err
		}
		b.preverify = false
	} else if err := b.arm(); err != nil {
		return fmt.Errorf("arm loader: %w", err)
	}
	for i, step := range steps {
		b.module = step.part.Module
		if i > 0 {
			// Toyota's tool logged in to the engine about 0.5 s after the TCM's 65.
			if err := b.pause(500 * time.Millisecond); err != nil {
				return err
			}
		}
		report("module_" + b.module.Name)
		if stage != nil {
			if err := stage(step.part); err != nil {
				return err
			}
		}
		if err := b.updatePart(adapter, journal, step, i == len(steps)-1, report); err != nil {
			return err
		}
	}
	return nil
}

// updatePart logs in to one armed core and applies its part. The last part
// ends reprogramming with 80 on 0x720.
func (b programmingBus) updatePart(adapter, journal string, step cuwStep, last bool, report func(string)) error {
	part := step.part
	info := b.session.retainedMemory(b.core())
	if info == nil {
		if err := b.login(step.installed.password(), []string{step.installed.calibration()}); err != nil {
			return err
		}
		// Toyota acknowledges the loader identity (3C) and asks for the memory map.
		if err := b.nativeSend([]byte{0x3c}, time.Second); err != nil {
			return err
		}
		if _, err := b.native(400 * time.Millisecond); err != nil && !errors.Is(err, os.ErrDeadlineExceeded) {
			return err
		}
		var err error
		info, err = b.memoryInfo(len(part.Image.Data))
		if err != nil {
			return err
		}
	}
	if err := validateMemory(info, len(part.Image.Data)); err != nil {
		return err
	}
	if err := b.session.checkMemory(b.core(), info); err != nil {
		return err
	}
	// OEM CUW records are already transformed; never stream them to a loader
	// requesting plaintext. The BIN path can encode either format.
	if info[7]&0x80 == 0 {
		return fmt.Errorf("CUW records require a transformed loader; use the decoded BIN for plaintext mode")
	}
	if b.preverify {
		if err := b.verifyBeforeWrite(part.Image.Records); err != nil {
			return err
		}
	}
	record := recoveryRecord{Version: 3, Adapter: adapter, Target: part.Plan, Source: step.installed.header, MemoryInfo: info}
	create := true
	err := b.updateFlash(part.Image.Records, last, func(phase string) error {
		record.Phase = phase
		if err := saveRecovery(journal, record, create); err != nil {
			return fmt.Errorf("save recovery journal: %w", err)
		}
		create = false
		report(phase)
		return nil
	})
	if err != nil {
		if !create {
			return fmt.Errorf("%s programming interrupted; recovery journal %s: %w", part.Module.Name, journal, err)
		}
		return err
	}
	if err = os.Remove(journal); err != nil {
		return fmt.Errorf("%s reprogrammed; remove stale journal %s: %w", part.Module.Name, journal, err)
	}
	return nil
}

// installedSource reads the core's metadata and checks it against the
// destination (writeBlocker: identical metadata for the same calibration, the
// same loader layout otherwise). Another calibration must be one the CUW lists
// as a source unless the update is a downgrade (open_flasher.py's rule); the
// destination's own calibration is reflashed.
func (b programmingBus) installedSource(part CUWPart) (metadata, error) {
	installed, err := b.readInstalled(len(part.Image.Data))
	if err != nil {
		return metadata{}, err
	}
	return installed, part.checkInstalled(installed)
}

func (p CUWPart) checkInstalled(installed metadata) error {
	if err := writeBlocker(installed, p.Image.Data); err != nil {
		return err
	}
	from, to := installed.calibration(), p.Plan.Calibration
	cid := strings.ReplaceAll(from[:11], "-", "") + "00"
	if from != to && !IsDowngrade(from, to) && !slices.Contains(p.Image.Target.Sources, cid) {
		return fmt.Errorf("installed calibration %q is not one this CUW updates (%s)", from, strings.Join(p.Sources(), ", "))
	}
	return nil
}

// CheckInstalled applies ProgramCUW's installed preflight to identity blocks
// another tool read from the core (a WiCAN script's identify run): header and
// footer are the 36-byte blocks at 0x1000 and at the end of flash, aux the
// field at 0x3082. It returns the installed calibration.
func (p CUWPart) CheckInstalled(header, footer, aux []byte) (string, error) {
	if len(header) != 36 || len(footer) != 36 || len(aux) != 2 {
		return "", fmt.Errorf("the %s identity needs 36-byte blocks and a 2-byte 0x3082 field", p.Module.Label())
	}
	installed := metadata{header: bytes.Clone(header), footer: bytes.Clone(footer), aux: bytes.Clone(aux)}
	if installed.layout() == nil || !p.Module.calibration.MatchString(installed.calibration()) {
		return "", fmt.Errorf("the installed %s lacks recognizable mirrored %s metadata", p.Module.Label(), p.Module.Name)
	}
	return installed.calibration(), p.checkInstalled(installed)
}

// updateFlash erases code flash, writes the records, verifies them and ends
// the core's reprogramming, reporting journal phases before each step.
func (b programmingBus) updateFlash(records [][]byte, last bool, phase func(string) error) error {
	final := len(records) - 1
	if err := phase("flash_started"); err != nil {
		return err
	}
	if err := b.command([]byte{0x42, 0, 0, byte(final >> 8), byte(final), 0xff}, 15*time.Second); err != nil {
		return fmt.Errorf("flash erase: %w", err)
	}
	if err := b.stream(records, 0x40, "write"); err != nil {
		return err
	}
	if err := phase("flash_committed"); err != nil {
		return err
	}
	if err := phase("verifying"); err != nil {
		return err
	}
	if err := b.command([]byte{0x17, 0, 0, byte(final >> 8), byte(final), 0xff}, 15*time.Second); err != nil {
		return fmt.Errorf("start verify: %w", err)
	}
	if err := b.stream(records, 0x20, "verify"); err != nil {
		return err
	}
	if err := phase("finalizing"); err != nil {
		return err
	}
	// Toyota closes the TCM's loader with 65, which it acknowledges.
	if b.core().Name == Transmission.Name {
		if err := b.command([]byte{0x65}, 5*time.Second); err != nil {
			return fmt.Errorf("end TCM programming: %w", err)
		}
	}
	if !last {
		return nil
	}
	// Toyota ends reprogramming with 80 on 0x720; no reply was observed.
	if err := b.send(0x720, []byte{1}, []byte{0x80}); err != nil {
		return err
	}
	return b.pause(200 * time.Millisecond)
}

// stream sends each record in pieces of at most 1024 bytes, polling status after each.
func (b programmingBus) stream(records [][]byte, busy byte, pass string) error {
	for i, record := range records {
		for start := 0; start < len(record); start += 1024 {
			end := min(start+1024, len(record))
			if err := b.command(record[start:end], 5*time.Second); err != nil {
				return fmt.Errorf("%s record %d: %w", pass, i, err)
			}
			if err := b.status(busy); err != nil {
				if errors.Is(err, errVerifyMismatch) && (i != len(records)-1 || end != len(record)) {
					return fmt.Errorf("%s record %d: early mismatch, comparison incomplete", pass, i)
				}
				return fmt.Errorf("%s record %d status: %w", pass, i, err)
			}
			b.report(i, end, len(record), len(records))
		}
	}
	return nil
}
