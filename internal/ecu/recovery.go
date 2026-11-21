package ecu

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/bachajon/YotaFlash/internal/firmware"
)

type recoveryRecord struct {
	Version int
	Adapter string
	Target  firmware.Plan
	Phase   string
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
	if record.Version != expected.Version || record.Adapter != expected.Adapter || record.Target != expected.Target {
		return recoveryRecord{}, fmt.Errorf("journal, adapter and target image do not match")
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

func (b programmingBus) checkInstalled(image []byte) error {
	if _, err := b.diagnostic(0x700, []byte{0x10, 3}, 2*time.Second); err != nil {
		return err
	}
	result := func() error {
		for _, field := range []struct{ offset, size int }{{0x1000, 36}, {engineSize - 36, 36}, {0x3082, 2}} {
			offset := field.offset
			request := []byte{0x23, 0x15, 1, 0, byte(offset >> 16), byte(offset >> 8), byte(offset), byte(field.size)}
			r, err := b.diagnostic(0x700, request, 2*time.Second)
			if err != nil {
				return err
			}
			if !bytes.Equal(r[1:], image[offset:offset+field.size]) {
				return fmt.Errorf("installed ECM metadata differs at 0x%06X", offset)
			}
		}
		return nil
	}()
	_, err := b.diagnostic(0x700, []byte{0x10, 1}, 2*time.Second)
	return errors.Join(result, err)
}

// CheckProgrammable applies the writer's offline gates to a target image: a
// 2 MiB engine BIN with mirrored metadata, matching ROM checksums, and a
// calibration in the hardware-proven series. ProgramEngine runs exactly these
// checks before any bus traffic, so callers can pre-validate with it.
func CheckProgrammable(image []byte) (firmware.Plan, error) {
	if len(image) != engineSize || !bytes.Equal(image[0x1000:0x1024], image[engineSize-36:]) {
		return firmware.Plan{}, fmt.Errorf("programming requires a 2 MiB engine BIN with mirrored metadata")
	}
	target, err := firmware.PlanWrite(image)
	if err != nil {
		return firmware.Plan{}, err
	}
	// Use the proven engine calibration series until other units are validated.
	if target.Calibration != "89663-04B82-" && target.Calibration != "89663-04B83-" {
		return firmware.Plan{}, fmt.Errorf("unsupported programming calibration %s", target.Calibration)
	}
	return target, nil
}

// ProgramEngine writes a same-calibration 2 MiB target on the validated bench
// loader profile. Recovery restarts the identical journaled target from erase.
// progress receives each journal phase; programmed, if non-nil, receives the
// image bytes programmed so far after each flash page commits.
func ProgramEngine(ctx context.Context, link Link, adapter, journal string, image []byte, recover bool, confirm func(firmware.Plan) error, progress func(string), programmed func(done, total int)) error {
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
	_, ok := link.(*VirtualProgram)
	return ok
}

func (b programmingBus) program(adapter, journal string, image []byte, recover bool, confirm func(firmware.Plan) error, progress func(string)) error {
	if adapter == "" || journal == "" || confirm == nil {
		return fmt.Errorf("adapter, journal and confirmation are required")
	}
	target, err := CheckProgrammable(image)
	if err != nil {
		return err
	}
	record := recoveryRecord{Version: 1, Adapter: adapter, Target: target}
	if recover {
		record, err = loadRecovery(journal, record)
		if err != nil {
			return err
		}
	} else if _, err = os.Stat(journal); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return err
		}
		return fmt.Errorf("pending journal exists at %s", journal)
	}
	header, records := firmware.NativeRecords(image, true)
	needsArm := !recover
	if recover {
		err = b.requireQuiet(8 * time.Second)
		if err != nil && !errors.Is(err, errApplicationRunning) {
			return fmt.Errorf("recovery boot: %w", err)
		}
		needsArm = errors.Is(err, errApplicationRunning)
	}
	if needsArm {
		if err = b.checkInstalled(image); err != nil {
			return fmt.Errorf("installed ECM preflight: %w", err)
		}
	}
	if err = confirm(target); err != nil {
		return err
	}
	if needsArm {
		if err = b.arm(); err != nil {
			return fmt.Errorf("arm loader: %w", err)
		}
	}
	if err = b.login(image[0x1000:0x1024], target.Calibration, !needsArm); err != nil {
		return err
	}
	if err = b.memory(); err != nil {
		return err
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
