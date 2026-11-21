package ecu

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bachajon/YotaFlash/internal/firmware"
)

func TestIsDowngrade(t *testing.T) {
	for _, tc := range []struct {
		from, to string
		want     bool
	}{
		{"89663-04B82-", "89663-04B81-", true},
		{"89663-04B83-", "89663-04B82-", true},
		{"89663-04B81-", "89663-04B82-", false},
		{"89663-04B82-", "89663-04B82-", false},
		{"89663-04B82-", "89663-04B33-", false}, // another series
		{"89663-04B82-", "", false},
	} {
		if got := IsDowngrade(tc.from, tc.to); got != tc.want {
			t.Errorf("IsDowngrade(%q, %q) = %v", tc.from, tc.to, got)
		}
	}
}

// A calibration change or downgrade logs in with the installed password (the
// simulated loader accepts no other) and leaves the target installed.
func TestIntegrationProgramChangesCalibration(t *testing.T) {
	for _, tc := range []struct{ from, to string }{{"89663-04B81-", "89663-04B82-"}, {"89663-04B82-", "89663-04B81-"}} {
		t.Run(tc.from+" to "+tc.to, func(t *testing.T) {
			installed, target := engineFixture(t, tc.from, false), engineFixture(t, tc.to, true)
			v, err := NewVirtualProgram(installed, target)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "recovery.json")
			var from string
			err = ProgramEngine(context.Background(), v, "virtual", path, target, false, func(_ firmware.Plan, installed string) error {
				from = installed
				return nil
			}, nil, nil)
			if err != nil || from != tc.from {
				t.Fatalf("got %v, installed %q", err, from)
			}
			assertProgrammed(t, v, path, target)
		})
	}
}

func TestIntegrationProgramRejectsOtherLoaderLayout(t *testing.T) {
	installed, target := engineFixture(t, "89663-04B81-", false), engineFixture(t, "89663-04B82-", true)
	for _, off := range []int{0x1000, engineSize - 36} {
		installed[off+30] ^= 1 // the running ECU reports another loader layout
	}
	v, err := NewVirtualProgram(installed, target)
	if err != nil {
		t.Fatal(err)
	}
	err = ProgramEngine(context.Background(), v, "virtual", filepath.Join(t.TempDir(), "recovery.json"), target, false, func(firmware.Plan, string) error {
		t.Fatal("the loader layout must match before confirmation")
		return nil
	}, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "loader metadata differs from the installed 89663-04B81- layout") || v.loader {
		t.Fatalf("got %v (loader %v)", err, v.loader)
	}
}

// After the header record commits, a blank loader expects the destination's
// password; the journal keeps the installed one as the fallback.
func TestIntegrationCalibrationChangeRecoversAfterErase(t *testing.T) {
	installed, target := engineFixture(t, "89663-04B81-", false), engineFixture(t, "89663-04B82-", true)
	v, err := NewVirtualProgram(installed, target)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "recovery.json")
	ctx := context.Background()
	b := programmingBus{ctx: ctx, link: &failingWriteLink{VirtualProgram: v}, fast: true}
	if err = b.program("virtual", path, target, false, approve, nil); !errors.Is(err, errCable) || !v.blank {
		t.Fatalf("expected an interrupted, erased ECM: %v", err)
	}
	plan, _ := firmware.PlanWrite(target)
	record, err := loadRecovery(path, recoveryRecord{Version: 2, Adapter: "virtual", Target: plan})
	if err != nil || !bytes.Equal(record.Source, installed[0x1000:0x1024]) {
		t.Fatalf("journal = %+v, %v", record, err)
	}
	v.PowerCycle()
	if err := ProgramEngine(ctx, v, "virtual", path, target, true, approve, nil, nil); err != nil {
		t.Fatal(err)
	}
	assertProgrammed(t, v, path, target)
}

// A journal from the same-calibration writer (version 1) has no source block.
func TestIntegrationRecoversVersionOneJournal(t *testing.T) {
	target := writeFixture(t, true)
	v, err := NewVirtualProgram(writeFixture(t, false), target)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "recovery.json")
	ctx := context.Background()
	b := programmingBus{ctx: ctx, link: &failingWriteLink{VirtualProgram: v}, fast: true}
	if err = b.program("virtual", path, target, false, approve, nil); !errors.Is(err, errCable) {
		t.Fatal(err)
	}
	var record map[string]any
	data, _ := os.ReadFile(path)
	json.Unmarshal(data, &record)
	record["Version"] = 1
	delete(record, "Source")
	data, _ = json.Marshal(record)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	v.PowerCycle()
	if err := ProgramEngine(ctx, v, "virtual", path, target, true, approve, nil, nil); err != nil {
		t.Fatal(err)
	}
	assertProgrammed(t, v, path, target)
}
