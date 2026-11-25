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
// 1.5 or 2 MiB engine BIN with mirrored metadata and matching ROM checksums. The
// installed ECM is compared with it live, before arming. ProgramEngine runs
// exactly these checks before any bus traffic, so callers can pre-validate with it.
func CheckProgrammable(image []byte) (firmware.Plan, error) {
	if !supportedEngineSize(len(image)) || metadataOf(image).layout() == nil {
		return firmware.Plan{}, fmt.Errorf("programming requires a 1.5 or 2 MiB engine BIN with mirrored metadata")
	}
	if cal := firmware.Calibration(image); !engineCalibration.MatchString(cal) {
		return firmware.Plan{}, fmt.Errorf("not an engine calibration: %q", cal)
	}
	return firmware.PlanWrite(image)
}

// ProgramEngine writes a checksum-correct 1.5 or 2 MiB engine target on the bench
// loader profile: the same calibration, another one, or a downgrade, as long
// as the running ECU's loader layout matches. It logs in with the installed
// calibration's password. Recovery restarts the identical journaled target
// from erase. confirm receives the target plan and the installed calibration;
// progress receives each journal phase; programmed, if non-nil, receives the
// image bytes programmed so far after each flash page commits.
func ProgramEngine(ctx context.Context, link Link, adapter, journal string, image []byte, recover bool, confirm func(plan firmware.Plan, installed string) error, progress func(string), programmed func(done, total int)) error {
	b := programmingBus{ctx: ctx, link: link, programmed: programmed, fast: simulated(link)}
	return b.program(adapter, journal, image, recover, confirm, progress)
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
		err = b.requireQuiet(8 * time.Second)
		if err != nil && !errors.Is(err, errApplicationRunning) {
			return fmt.Errorf("recovery boot: %w", err)
		}
		needsArm = errors.Is(err, errApplicationRunning)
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
			return fmt.Errorf("installed ECM preflight: %w", err)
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
	if needsArm {
		if err = b.arm(); err != nil {
			return fmt.Errorf("arm loader: %w", err)
		}
	}
	if err = b.loginWith(passwords, allowed); err != nil {
		return err
	}
	info, err := b.memory(len(image))
	if err != nil {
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
