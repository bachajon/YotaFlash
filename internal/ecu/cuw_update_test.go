package ecu

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bachajon/YotaFlash/internal/firmware"
)

const cuwManifest = `[Vehicle]
ContactType=P5-CAN
[CPU01]
NewCID=%s
CPUType=%s
NumberOfTargets=2
1_TargetCalibration=8966304B8000
2_TargetCalibration=8966304B8100
`

// cuwFixture packs a destination image into a CUW the way Toyota's packages are built.
func cuwFixture(t *testing.T, destination []byte, cpu string) []byte {
	t.Helper()
	payload, err := firmware.EncodeCUWPayload(destination)
	if err != nil {
		t.Fatal(err)
	}
	cid := strings.ReplaceAll(firmware.Calibration(destination)[:11], "-", "") + "00"
	manifest := fmt.Sprintf(cuwManifest, cid, cpu)
	data, err := firmware.BuildCUW(firmware.CUW{Metadata: []byte(manifest), Attachments: []firmware.Attachment{{Name: "engine.txt", Payload: payload}}})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// sourceFixture is an installed ECM with another calibration (and password).
func sourceFixture(destination []byte, calibration string) []byte {
	installed := bytes.Clone(destination)
	for _, off := range []int{0x1000, engineSize - 36} {
		copy(installed[off:], VirtualMetadata(calibration))
	}
	return installed
}

// onlyPart is a single-attachment CUW's part.
func onlyPart(t *testing.T, update CUWUpdate) CUWPart {
	t.Helper()
	if len(update.Parts) != 1 {
		t.Fatalf("expected one CUW part, got %d", len(update.Parts))
	}
	return update.Parts[0]
}

func TestCheckCUW(t *testing.T) {
	destination := writeFixture(t, true)
	update, err := CheckCUW(cuwFixture(t, destination, "86"))
	if err != nil {
		t.Fatal(err)
	}
	part := onlyPart(t, update)
	if part.Plan.Calibration != "89663-04B82-" || !slices.Equal(part.Sources(), []string{"89663-04B80-", "89663-04B81-"}) || len(part.Image.Records) != 512 {
		t.Fatalf("update = %s from %v, %d records", part.Plan.Calibration, part.Sources(), len(part.Image.Records))
	}
	if _, err := CheckCUW(cuwFixture(t, destination, "87")); err == nil || !strings.Contains(err.Error(), "CPU 87") {
		t.Fatalf("accepted another loader: %v", err)
	}
	if _, err := CheckCUW(cuwFixture(t, engineFixture(t, "89663-04B81-", true), "86")); err != nil {
		t.Fatalf("any checksum-correct 2 MiB engine destination is writable: %v", err)
	}
}

func TestIntegrationCUWUpdate(t *testing.T) {
	destination := writeFixture(t, true)
	update, err := CheckCUW(cuwFixture(t, destination, "86"))
	if err != nil {
		t.Fatal(err)
	}
	part := onlyPart(t, update)
	v, err := NewVirtualProgram(sourceFixture(destination, "89663-04B81-"), destination)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "recovery.json")
	expected := recoveryRecord{Version: 2, Adapter: "virtual", Target: part.Plan}
	var phases []string
	var installed string
	err = ProgramCUW(context.Background(), v, "virtual", path, update, func(changes []Change) error {
		installed = changes[0].Installed
		return nil
	}, nil, func(phase string) {
		if strings.HasPrefix(phase, "module_") {
			return // a module note, not a journal phase
		}
		if record, err := loadRecovery(path, expected); err != nil || record.Phase != phase {
			t.Fatalf("phase %q without a matching durable journal: %+v, %v", phase, record, err)
		}
		phases = append(phases, phase)
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if installed != "89663-04B81-" || strings.Join(phases, ",") != "flash_started,flash_committed,verifying,finalizing" || v.stage != 14 {
		t.Fatalf("installed %q, phases %v, loader stage %d", installed, phases, v.stage)
	}
	assertProgrammed(t, v, path, destination)
}

func TestIntegrationCUWUpdateRefusesOtherInstalledCalibration(t *testing.T) {
	destination := writeFixture(t, true)
	update, err := CheckCUW(cuwFixture(t, destination, "86"))
	if err != nil {
		t.Fatal(err)
	}
	v, err := NewVirtualProgram(sourceFixture(destination, "89663-04B79-"), destination) // another series, not listed
	if err != nil {
		t.Fatal(err)
	}
	err = ProgramCUW(context.Background(), v, "virtual", filepath.Join(t.TempDir(), "recovery.json"), update, func([]Change) error {
		t.Fatal("must check the installed calibration before asking for confirmation")
		return nil
	}, nil, nil, nil)
	if err == nil || !strings.Contains(err.Error(), `"89663-04B79-" is not one this CUW updates (89663-04B80-, 89663-04B81-)`) || v.loader || v.blank {
		t.Fatalf("got %v (loader %v, blank %v)", err, v.loader, v.blank)
	}
}

type failDuringVerify struct{ *VirtualProgram }

func (f *failDuringVerify) Send(frame Frame) error {
	if f.stage == 12 && frame.ID == 1 {
		return errCable
	}
	return f.VirtualProgram.Send(frame)
}

func (f *failDuringVerify) Unwrap() Link { return f.VirtualProgram } // keeps simulator timing

// An update interrupted after erase is recovered by the proven writer from the journal.
func TestIntegrationCUWUpdateInterruptedRecovers(t *testing.T) {
	destination := writeFixture(t, true)
	update, err := CheckCUW(cuwFixture(t, destination, "86"))
	if err != nil {
		t.Fatal(err)
	}
	part := onlyPart(t, update)
	v, err := NewVirtualProgram(sourceFixture(destination, "89663-04B81-"), destination)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "recovery.json")
	ctx := context.Background()
	err = ProgramCUW(ctx, &failDuringVerify{v}, "virtual", path, update, func([]Change) error { return nil }, nil, nil, nil)
	if !errors.Is(err, errCable) || !v.blank {
		t.Fatalf("expected an interrupted, erased ECM: %v", err)
	}
	record, err := loadRecovery(path, recoveryRecord{Version: 2, Adapter: "virtual", Target: part.Plan})
	if err != nil || record.Phase != "verifying" {
		t.Fatalf("journal = %+v, %v", record, err)
	}
	v.PowerCycle()
	if err := ProgramBIN(ctx, v, "virtual", path, part.Image.Data, true, approve, nil, nil); err != nil {
		t.Fatal(err)
	}
	assertProgrammed(t, v, path, destination)
}
