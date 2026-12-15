package ecu

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/bachajon/YotaFlash/internal/firmware"
)

// recoveryRecord is the interrupted-write journal. Version 3 records the native
// memory map and encoding. Version 2 adds Source, the installed metadata block
// whose password logged in; version 1 journals came from same-calibration
// writes, so their source is the target.
type recoveryRecord struct {
	Version    int
	Adapter    string
	Target     firmware.Plan
	Source     []byte `json:",omitempty"`
	MemoryInfo []byte `json:",omitempty"`
	Phase      string
}

func loadRecovery(path string, expected recoveryRecord) (recoveryRecord, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return recoveryRecord{}, err
	}
	var record recoveryRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return recoveryRecord{}, err
	}
	if record.Version < 1 || record.Version > 3 || record.Adapter != expected.Adapter || record.Target != expected.Target {
		return recoveryRecord{}, fmt.Errorf("journal, adapter and target image do not match")
	}
	if record.Version >= 2 && len(record.Source) != 36 {
		return recoveryRecord{}, fmt.Errorf("journal lacks the installed metadata")
	}
	if record.Version == 3 {
		if err := validateMemory(record.MemoryInfo, record.Target.Bytes); err != nil {
			return recoveryRecord{}, err
		}
	} else if record.Target.Bytes != engineSize {
		return recoveryRecord{}, fmt.Errorf("legacy recovery journals only support the 2 MiB bench profile")
	}
	switch record.Phase {
	case "header_started", "header_committed", "flash_started", "flash_committed", "verifying", "finalizing":
	default:
		return recoveryRecord{}, fmt.Errorf("unknown recovery phase %q", record.Phase)
	}
	return record, nil
}

// JournalTarget is the destination an interrupted write's journal records,
// so a caller can pick the matching image (a CUW's TCM or engine part).
func JournalTarget(path string) (firmware.Plan, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return firmware.Plan{}, err
	}
	var record recoveryRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return firmware.Plan{}, err
	}
	return record.Target, nil
}

func saveRecovery(path string, record recoveryRecord, create bool) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".yotaflash-recovery-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	err = json.NewEncoder(file).Encode(record)
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err = errors.Join(err, closeErr); err != nil {
		return err
	}
	if create {
		err = os.Link(file.Name(), path)
	} else {
		err = os.Rename(file.Name(), path)
	}
	if err != nil {
		return err
	}
	// Sync the containing directory before sending an erase on platforms that support it.
	return syncJournalDirectory(filepath.Dir(path))
}

// CheckProgrammable applies the writer's offline gates to a target image: a
// 1.5 or 2 MiB engine BIN or a 1.25 MiB transmission (TCM) BIN with mirrored
// metadata and matching ROM checksums. The installed core is compared with it
// live, before arming. ProgramBIN runs exactly these checks before any bus
// traffic, so callers can pre-validate with it.
func CheckProgrammable(image []byte) (firmware.Plan, error) {
	if !supportedFlashSize(len(image)) || len(image) < 0x3088 || metadataOf(image).layout() == nil {
		return firmware.Plan{}, fmt.Errorf("programming requires a 1.5 or 2 MiB engine BIN or a 1.25 MiB transmission BIN with mirrored metadata")
	}
	if _, err := ModuleOf(image); err != nil {
		return firmware.Plan{}, err
	}
	return firmware.PlanWrite(image)
}

// ProgramBIN writes a checksum-correct BIN to the core it belongs to: a 1.5 or
// 2 MiB engine image through the engine loader (0x001/0x002), or a 1.25 MiB
// TCM image through the transmission loader (0x003/0x004). The target may be
// the same calibration, another one, or a downgrade, as long as the running
// core's loader layout matches. It logs in with the installed calibration's
// password. Recovery restarts the identical journaled target from erase.
// confirm receives the target plan and the installed calibration; progress
// receives each journal phase; programmed, if non-nil, receives the image
// bytes programmed so far after each flash page commits.
func ProgramBIN(ctx context.Context, link Link, adapter, journal string, image []byte, recover bool, confirm func(plan firmware.Plan, installed string) error, progress func(string), programmed func(done, total int), options ...ProgramOptions) error {
	if recover {
		// A dry-run proof must never influence recovery or survive a recovery attempt.
		verifySession(options).invalidate()
	}
	b := programmingBus{stockLookup: stockLookup(options), session: verifySession(options), preverify: preverifyEnabled(options), ctx: ctx, link: link, programmed: programmed, fast: simulated(link), notify: progress}
	if recover {
		b.session = nil
	}
	defer b.session.invalidate()
	return b.program(adapter, journal, image, recover, confirm, progress)
}

// applicationBoots watches a recovery boot through window and reports whether
// the core's application runs (it must be armed again) or it stays in its
// loader, as a blank core does. Engine broadcasts are an early positive sign;
// both cores are also asked on their diagnostic pair because adapters can
// filter broadcasts. A native loader ignores the application request.
func (b programmingBus) applicationBoots(window time.Duration) (bool, error) {
	if b.core().Name == Engine.Name {
		err := b.requireQuiet(window)
		if errors.Is(err, errApplicationRunning) {
			return true, nil
		}
		if err != nil {
			return false, err
		}
		// The passive boot window already elapsed. One diagnostic query prevents
		// a quiet/filtered but healthy engine from bypassing installed preflight.
		window = 0
	}
	deadline := time.Now().Add(window)
	for {
		_, err := b.diagnostic(b.core().diag.tx, []byte{0x10, 1}, 500*time.Millisecond)
		var refused *refusedError
		switch {
		case err == nil, errors.As(err, &refused):
			return true, nil
		case !errors.Is(err, os.ErrDeadlineExceeded):
			return false, err
		case b.fast || !time.Now().Before(deadline):
			return false, b.ctx.Err()
		}
	}
}

// simulated reports the in-process programming simulator, looking through
// wrappers (such as a traffic tap) that expose the link they wrap.
func simulated(link Link) bool {
	for {
		wrapper, ok := link.(interface{ Unwrap() Link })
		if !ok {
			break
		}
		link = wrapper.Unwrap()
	}
	_, ok := link.(interface{ simulatedBus() })
	return ok
}

func (b programmingBus) program(adapter, journal string, image []byte, recover bool, confirm func(firmware.Plan, string) error, progress func(string)) error {
	if adapter == "" || journal == "" || confirm == nil {
		return fmt.Errorf("adapter, journal and confirmation are required")
	}
	target, err := CheckProgrammable(image)
	if err != nil {
		return err
	}
	if b.module, err = ModuleOf(image); err != nil {
		return err
	}
	record := recoveryRecord{Version: 3, Adapter: adapter, Target: target}
	if recover {
		record, err = loadRecovery(journal, record)
		if err != nil {
			return err
		}
		if len(record.Source) == 0 {
			record.Source = image[0x1000:0x1024]
		}
	} else if _, err = os.Stat(journal); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return err
		}
		return fmt.Errorf("pending journal exists at %s", journal)
	}
	needsArm := !recover
	if recover {
		if needsArm, err = b.applicationBoots(8 * time.Second); err != nil {
			return fmt.Errorf("recovery boot: %w", err)
		}
	}
	source := metadata{header: record.Source, footer: record.Source}
	var passwords [][]byte
	var allowed []string
	if needsArm {
		// The loader layout comes from the running ECU and must match the target.
		if source, err = b.readInstalled(len(image)); err == nil {
			err = writeBlocker(source, image)
		}
		if err != nil {
			return fmt.Errorf("installed %s preflight: %w", b.core().Label(), err)
		}
		record.Source = source.header
		passwords, allowed = [][]byte{source.password()}, []string{source.calibration()}
	} else {
		// A blank loader may hold either calibration's password: the header
		// record carries the destination's, so it goes first once committed.
		passwords = [][]byte{source.password()}
		if destination := image[0x1004:0x1008]; !bytes.Equal(destination, passwords[0]) {
			passwords = append(passwords, destination)
			if record.Phase != "header_started" {
				slices.Reverse(passwords)
			}
		}
		allowed = []string{source.calibration(), target.Calibration, ""}
	}
	if err = confirm(target, source.calibration()); err != nil {
		return err
	}
	if b.session != nil {
		if err := b.session.consume(b.ctx, b.link, []VerifyTarget{{Module: b.core(), Source: ThroughputSource{Data: image}}}, []metadata{source}); err != nil {
			return err
		}
		needsArm = false
		b.preverify = false
	}
	if recover || needsArm {
		if err = b.prepareLoaders(recover); err != nil {
			return fmt.Errorf("arm loader: %w", err)
		}
	}
	info := b.session.retainedMemory(b.core())
	if info == nil {
		if err = b.loginWith(passwords, allowed); err != nil {
			return err
		}
		info, err = b.memory(len(image))
		if err != nil {
			return err
		}
	}
	if err := validateMemory(info, len(image)); err != nil {
		return err
	}
	if err := b.session.checkMemory(b.core(), info); err != nil {
		return err
	}
	if recover {
		expected := record.MemoryInfo
		if record.Version < 3 {
			expected = benchMemory
		}
		if !bytes.Equal(info, expected) {
			return fmt.Errorf("loader memory profile differs from the interrupted write: % X", info)
		}
	}
	record.Version, record.MemoryInfo = 3, info
	header, records := firmware.NativeRecords(image, info[7]&0x80 != 0)
	if b.preverify && !recover {
		if err := b.verifyBeforeWrite(records); err != nil {
			return err
		}
	}

	create := !recover
	err = b.write(target, header, records, func(phase string) error {
		record.Phase = phase
		if err := saveRecovery(journal, record, create); err != nil {
			return fmt.Errorf("save recovery journal: %w", err)
		}
		create = false
		if progress != nil {
			progress(phase)
		}
		return nil
	})
	if err != nil {
		if !create {
			return fmt.Errorf("programming interrupted; recovery journal %s: %w", journal, err)
		}
		return err
	}
	if err = os.Remove(journal); err != nil {
		return fmt.Errorf("loader finalized; remove stale journal %s: %w", journal, err)
	}
	return nil
}
