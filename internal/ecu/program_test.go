package ecu

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/bachajon/YotaFlash/internal/firmware"
)

func writeFixture(t *testing.T, change bool) []byte {
	t.Helper()
	return engineFixture(t, "89663-04B82-", change)
}

// engineFixture is a checksum-correct 2 MiB engine image of a calibration.
func engineFixture(t *testing.T, calibration string, change bool) []byte {
	t.Helper()
	image := make([]byte, engineSize)
	copy(image[0x1000:], VirtualMetadata(calibration))
	copy(image[engineSize-36:], image[0x1000:0x1024])
	if change {
		copy(image[0x40000:], VirtualImage(4096))
	}
	p, err := firmware.Lookup(image)
	if err != nil {
		t.Fatal(err)
	}
	fixed, err := firmware.Fix(image, p)
	if err != nil {
		t.Fatal(err)
	}
	return fixed
}

var errCable = errors.New("simulated adapter disconnected")

type failingWriteLink struct {
	*VirtualProgram
	erased bool
}

func (f *failingWriteLink) Send(frame Frame) error {
	if f.erased && frame.ID == 1 {
		return errCable
	}
	if err := f.VirtualProgram.Send(frame); err != nil {
		return err
	}
	if f.blank {
		f.erased = true
	}
	return nil
}

func approve(firmware.Plan, string) error { return nil }

func approveChanges([]Change) error { return nil }

// enginePart is a CUW update's engine part.
func enginePart(update CUWUpdate) CUWPart {
	p, _ := update.Part("engine")
	return p
}

func TestIntegrationProgramAndRecoverAfterErase(t *testing.T) {
	original, target := writeFixture(t, false), writeFixture(t, true)
	for _, interrupt := range []bool{false, true} {
		name := "write"
		if interrupt {
			name = "interrupted"
		}
		t.Run(name, func(t *testing.T) {
			v, err := NewVirtualProgram(original, target)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "recovery.json")
			ctx := context.Background()
			const adapter = "virtual"
			plan, err := firmware.PlanWrite(target)
			if err != nil {
				t.Fatal(err)
			}
			expected := recoveryRecord{Version: 1, Adapter: adapter, Target: plan}
			progress := func(phase string) {
				t.Helper()
				record, err := loadRecovery(path, expected)
				if err != nil || record.Phase != phase {
					t.Fatalf("phase %q emitted without matching durable record: %+v, %v", phase, record, err)
				}
			}
			if interrupt {
				b := programmingBus{ctx: ctx, link: &failingWriteLink{VirtualProgram: v}, fast: true}
				err = b.program(adapter, path, target, false, approve, progress)
				if !errors.Is(err, errCable) || !v.blank {
					t.Fatalf("expected interrupted erased ECM, got %v", err)
				}
				record, err := loadRecovery(path, expected)
				if err != nil || record.Phase != "flash_started" {
					t.Fatalf("journal = %+v, %v", record, err)
				}
				v.PowerCycle()
				if err = ProgramBIN(ctx, v, adapter, path, original, true, approve, nil, nil); err == nil {
					t.Fatal("accepted a different checksum-valid target")
				}
				if err = ProgramBIN(ctx, v, "other", path, target, true, approve, nil, nil); err == nil {
					t.Fatal("accepted a different adapter")
				}
				if err := ProgramBIN(ctx, v, adapter, path, target, true, approve, progress, nil); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := ProgramBIN(ctx, v, adapter, path, target, false, approve, progress, nil); err != nil {
					t.Fatal(err)
				}
			}
			assertProgrammed(t, v, path, target)
		})
	}
}

func TestIntegrationProgramRejectsInstalledIdentityMismatch(t *testing.T) {
	original, target := writeFixture(t, false), writeFixture(t, true)
	original[0x3082] ^= 1
	v, err := NewVirtualProgram(original, target)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "recovery.json")
	err = ProgramBIN(context.Background(), v, "virtual", path, target, false, func(firmware.Plan, string) error {
		t.Fatal("must validate installed metadata before asking for confirmation")
		return nil
	}, nil, nil)
	if err == nil || v.loader || v.blank {
		t.Fatalf("metadata mismatch must leave the app running: %v", err)
	}
	if _, err = os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected journal: %v", err)
	}
}

func TestAdapterLeaseExclusive(t *testing.T) {
	key := t.TempDir()
	first, err := acquireAdapter(key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { first.Close() })
	duplicate, err := acquireAdapter(key)
	if err == nil {
		duplicate.Close()
		t.Fatal("second acquisition unexpectedly succeeded")
	}
	if err = first.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := acquireAdapter(key)
	if err != nil {
		t.Fatal(err)
	}
	again.Close()
}

func assertProgrammed(t *testing.T, v *VirtualProgram, path string, target []byte) {
	t.Helper()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("journal should be removed after finalization: %v", err)
	}
	v.PowerCycle()
	readback, err := Dump(context.Background(), v, 0, engineSize, nil)
	if err != nil || !bytes.Equal(readback, target) {
		t.Fatalf("target readback mismatch: %v", err)
	}
}

type lostFinalizeACK struct{ *VirtualProgram }

func (f *lostFinalizeACK) Send(frame Frame) error {
	if err := f.VirtualProgram.Send(frame); err != nil {
		return err
	}
	if f.stage == 7 && frame.ID == 1 {
		return errCable
	}
	return nil
}

func TestIntegrationRecoverWhenApplicationStillBoots(t *testing.T) {
	original, target := writeFixture(t, false), writeFixture(t, true)
	for _, tc := range []struct {
		name, phase string
		fail        func(*VirtualProgram, string) error
		want        error
	}{
		{"cancelled before first erase", "header_started", func(v *VirtualProgram, path string) error {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			return ProgramBIN(ctx, v, "virtual", path, target, false, approve, func(phase string) {
				if phase == "header_started" {
					cancel()
				}
			}, nil)
		}, context.Canceled},
		{"disconnected after finalizer accepted", "finalizing", func(v *VirtualProgram, path string) error {
			b := programmingBus{ctx: context.Background(), link: &lostFinalizeACK{v}, fast: true}
			return b.program("virtual", path, target, false, approve, nil)
		}, errCable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v, err := NewVirtualProgram(original, target)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "recovery.json")
			if err := tc.fail(v, path); !errors.Is(err, tc.want) || v.blank {
				t.Fatalf("expected interruption with a bootable app: %v, blank=%v", err, v.blank)
			}
			plan, err := firmware.PlanWrite(target)
			if err != nil {
				t.Fatal(err)
			}
			record, err := loadRecovery(path, recoveryRecord{Version: 1, Adapter: "virtual", Target: plan})
			if err != nil || record.Phase != tc.phase {
				t.Fatalf("recovery record %+v, %v", record, err)
			}
			v.PowerCycle()
			if err := ProgramBIN(context.Background(), v, "virtual", path, target, true, approve, nil, nil); err != nil {
				t.Fatal(err)
			}
			assertProgrammed(t, v, path, target)
		})
	}
}
