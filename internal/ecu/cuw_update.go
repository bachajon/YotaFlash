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
)

// CUWUpdate is the engine attachment of a Toyota calibration update (CUW).
type CUWUpdate struct {
	Image firmware.Image // decoded destination; Image.Target lists the calibrations it updates
	Plan  firmware.Plan  // the destination, as a recovery would write it
}

// Sources are the calibrations the update applies to, e.g. 89663-04B81-.
func (u CUWUpdate) Sources() []string {
	var out []string
	for _, cid := range u.Image.Target.Sources {
		out = append(out, cidCalibration(cid))
	}
	return out
}

// cidCalibration turns a manifest calibration ID (8966304B8100) into the ROM
// calibration field (89663-04B81-).
func cidCalibration(cid string) string {
	if len(cid) != 12 {
		return cid
	}
	return cid[:5] + "-" + cid[5:10] + "-" + strings.TrimSuffix(cid[10:], "00")
}

// CheckCUW selects a CUW's engine attachment and checks that this writer can
// apply it: a 2 MiB engine on the P5-CAN CPU 86 loader, whose destination the
// proven writer can also program, so an interrupted update stays recoverable.
func CheckCUW(data []byte) (CUWUpdate, error) {
	container, err := firmware.ParseCUW(data)
	if err != nil {
		return CUWUpdate{}, err
	}
	images, err := container.Images()
	if err != nil {
		return CUWUpdate{}, err
	}
	var engines []firmware.Image
	for _, image := range images {
		if image.Module == "engine" {
			engines = append(engines, image)
		}
	}
	if len(engines) != 1 {
		return CUWUpdate{}, fmt.Errorf("the CUW has %d engine attachments; one is required", len(engines))
	}
	image := engines[0]
	if image.Target.Protocol != "P5-CAN" || image.Target.CPUType != "86" {
		return CUWUpdate{}, fmt.Errorf("unsupported CUW loader %s CPU %s (requires P5-CAN CPU 86)", image.Target.Protocol, image.Target.CPUType)
	}
	if len(image.Records) != engineSize/firmware.PageSize {
		return CUWUpdate{}, fmt.Errorf("the CUW engine attachment has %d records, not %d", len(image.Records), engineSize/firmware.PageSize)
	}
	plan, err := CheckProgrammable(image.Data)
	if err != nil {
		return CUWUpdate{}, fmt.Errorf("CUW destination: %w", err)
	}
	return CUWUpdate{Image: image, Plan: plan}, nil
}

// ProgramCUW applies a calibration update the way Toyota's CUW tool did on the
// bench ECM (04B81 to 04B82, November 19, 2026): it logs in with the installed
// calibration's password, erases code flash, streams the CUW's own records
// unchanged, has the loader verify the whole stream a second time (17), and
// ends reprogramming with 80 on 0x720. It journals the destination like
// ProgramEngine, so ProgramEngine recovers an interrupted update. confirm
// receives the destination plan and the installed calibration.
func ProgramCUW(ctx context.Context, link Link, adapter, journal string, update CUWUpdate, confirm func(plan firmware.Plan, installed string) error, progress func(string), programmed func(done, total int)) error {
	b := programmingBus{ctx: ctx, link: link, programmed: programmed, fast: simulated(link)}
	return b.programCUW(adapter, journal, update, confirm, progress)
}

func (b programmingBus) programCUW(adapter, journal string, update CUWUpdate, confirm func(firmware.Plan, string) error, progress func(string)) error {
	if adapter == "" || journal == "" || confirm == nil || update.Image.Target == nil {
		return fmt.Errorf("adapter, journal, confirmation and a checked CUW are required")
	}
	if _, err := os.Stat(journal); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return err
		}
		return fmt.Errorf("pending journal exists at %s", journal)
	}
	meta, installed, err := b.installedSource(update)
	if err != nil {
		return fmt.Errorf("installed ECM preflight: %w", err)
	}
	if err = confirm(update.Plan, installed); err != nil {
		return err
	}
	if err = b.arm(); err != nil {
		return fmt.Errorf("arm loader: %w", err)
	}
	if err = b.login(meta, installed, false); err != nil {
		return err
	}
	// Toyota acknowledges the loader identity (3C) and asks for the memory map.
	if err = b.sendPDU(1, 2, []byte{0x3c}, time.Second); err != nil {
		return err
	}
	if _, err = b.native(400 * time.Millisecond); err != nil && !errors.Is(err, os.ErrDeadlineExceeded) {
		return err
	}
	if err = b.memoryInfo(); err != nil {
		return err
	}
	record := recoveryRecord{Version: 1, Adapter: adapter, Target: update.Plan}
	create := true
	err = b.updateFlash(update.Image.Records, func(phase string) error {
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
		return fmt.Errorf("reprogramming finished; remove stale journal %s: %w", journal, err)
	}
	return nil
}

// installedSource reads the installed metadata and requires a calibration the
// CUW updates. It returns the metadata (its password logs in) and calibration.
func (b programmingBus) installedSource(update CUWUpdate) ([]byte, string, error) {
	if _, err := b.diagnostic(0x700, []byte{0x10, 3}, 2*time.Second); err != nil {
		return nil, "", err
	}
	var blocks [][]byte
	var err error
	for _, offset := range []int{0x1000, engineSize - 36} {
		var r []byte
		request := []byte{0x23, 0x15, 1, 0, byte(offset >> 16), byte(offset >> 8), byte(offset), 36}
		if r, err = b.diagnostic(0x700, request, 2*time.Second); err != nil {
			break
		}
		if len(r) != 37 {
			err = fmt.Errorf("short metadata read at 0x%06X", offset)
			break
		}
		blocks = append(blocks, r[1:])
	}
	_, exitErr := b.diagnostic(0x700, []byte{0x10, 1}, 2*time.Second)
	if err = errors.Join(err, exitErr); err != nil {
		return nil, "", err
	}
	if !bytes.Equal(blocks[0], blocks[1]) {
		return nil, "", fmt.Errorf("installed ECM metadata is not mirrored")
	}
	meta := blocks[0]
	installed := string(bytes.TrimRight(meta[12:29], " "))
	cid := strings.ReplaceAll(installed[:min(11, len(installed))], "-", "") + "00"
	if !slices.Contains(update.Image.Target.Sources, cid) {
		return nil, "", fmt.Errorf("installed calibration %q is not one this CUW updates (%s)", installed, strings.Join(update.Sources(), ", "))
	}
	return meta, installed, nil
}

// updateFlash erases code flash, writes the records, verifies them and ends
// reprogramming, reporting journal phases before each step.
func (b programmingBus) updateFlash(records [][]byte, phase func(string) error) error {
	last := len(records) - 1
	if err := phase("flash_started"); err != nil {
		return err
	}
	if err := b.command([]byte{0x42, 0, 0, byte(last >> 8), byte(last), 0xff}, 15*time.Second); err != nil {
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
	if err := b.command([]byte{0x17, 0, 0, byte(last >> 8), byte(last), 0xff}, 15*time.Second); err != nil {
		return fmt.Errorf("start verify: %w", err)
	}
	if err := b.stream(records, 0x20, "verify"); err != nil {
		return err
	}
	if err := phase("finalizing"); err != nil {
		return err
	}
	// Toyota sends 80 to the engine loader on 0x720; no reply was observed.
	if err := b.send(0x720, []byte{1}, []byte{0x80}); err != nil {
		return err
	}
	return b.pause(200 * time.Millisecond)
}

// stream sends each record in pieces of at most 1024 bytes, polling status after each.
func (b programmingBus) stream(records [][]byte, busy byte, pass string) error {
	for i, record := range records {
		for start := 0; start < len(record); start += 1024 {
			if err := b.command(record[start:min(start+1024, len(record))], 5*time.Second); err != nil {
				return fmt.Errorf("%s record %d: %w", pass, i, err)
			}
			if err := b.status(busy); err != nil {
				return fmt.Errorf("%s record %d status: %w", pass, i, err)
			}
		}
		if b.programmed != nil {
			b.programmed((i+1)*firmware.PageSize, len(records)*firmware.PageSize)
		}
	}
	return nil
}
