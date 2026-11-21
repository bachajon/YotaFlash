package ecu

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/bachajon/YotaFlash/internal/firmware"
)

func sampleRecoveryRecord() recoveryRecord {
	return recoveryRecord{
		Version: 1, Adapter: "serial://bench",
		Target: firmware.Plan{Calibration: "89663-04B82-", Bytes: engineSize, SHA256: "image-digest", Finalizer: [5]byte{0x55, 0x79, 0xaa, 0xbb, 0x22}},
		Phase:  "header_started",
	}
}

func TestRecoveryJournalExclusiveCreationAndPhaseReplacement(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "recovery.json")
	record := sampleRecoveryRecord()
	if err := saveRecovery(path, record, true); err != nil {
		t.Fatal(err)
	}

	next := record
	next.Phase = "flash_started"
	if err := saveRecovery(path, next, true); !errors.Is(err, os.ErrExist) {
		t.Fatalf("exclusive create with an existing journal returned %v", err)
	}
	if got, err := loadRecovery(path, record); err != nil || !reflect.DeepEqual(got, record) {
		t.Fatalf("failed create changed the journal: %+v, %v", got, err)
	}
	if err := saveRecovery(path, next, false); err != nil {
		t.Fatal(err)
	}
	if got, err := loadRecovery(path, record); err != nil || !reflect.DeepEqual(got, next) {
		t.Fatalf("journal update gave %+v, %v", got, err)
	}
	entries, err := os.ReadDir(directory)
	if err != nil || len(entries) != 1 || entries[0].Name() != "recovery.json" {
		t.Fatalf("unexpected journal directory contents %v, %v", entries, err)
	}
}

func TestRecoveryJournalRejectsInvalidRecords(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*recoveryRecord)
	}{
		{"unknown version", func(r *recoveryRecord) { r.Version++ }},
		{"different adapter", func(r *recoveryRecord) { r.Adapter = "serial://other" }},
		{"different calibration", func(r *recoveryRecord) { r.Target.Calibration = "89663-04B83-" }},
		{"different geometry", func(r *recoveryRecord) { r.Target.Bytes = 0x180000 }},
		{"different digest", func(r *recoveryRecord) { r.Target.SHA256 = "other-digest" }},
		{"different finalizer", func(r *recoveryRecord) { r.Target.Finalizer[4] ^= 1 }},
		{"unknown phase", func(r *recoveryRecord) { r.Phase = "unknown" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			expected := sampleRecoveryRecord()
			actual := expected
			tc.edit(&actual)
			path := filepath.Join(t.TempDir(), "recovery.json")
			if err := saveRecovery(path, actual, true); err != nil {
				t.Fatal(err)
			}
			if _, err := loadRecovery(path, expected); err == nil {
				t.Fatal("invalid record accepted")
			}
		})
	}
	path := filepath.Join(t.TempDir(), "recovery.json")
	if _, err := loadRecovery(path, sampleRecoveryRecord()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{\"Version\":1"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadRecovery(path, sampleRecoveryRecord()); err == nil {
		t.Fatal("truncated journal accepted")
	}
}

func TestProgramPreflightStopsBeforeTransmitting(t *testing.T) {
	target := writeFixture(t, true)
	for _, tc := range []struct {
		name    string
		edit    func([]byte) []byte
		pending bool
	}{
		{"wrong flash size", func(p []byte) []byte { return p[:0x180000] }, false},
		{"edited metadata mirror", func(p []byte) []byte { p[len(p)-1] ^= 1; return p }, false},
		{"stale ROM checksums", func(p []byte) []byte { p[0x40000] ^= 1; return p }, false},
		{"existing journal", func(p []byte) []byte { return p }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			image := tc.edit(bytes.Clone(target))
			path := filepath.Join(t.TempDir(), "recovery.json")
			var pending []byte
			if tc.pending {
				if err := saveRecovery(path, sampleRecoveryRecord(), true); err != nil {
					t.Fatal(err)
				}
				var err error
				pending, err = os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
			}
			link := &scripted{t: t}
			err := ProgramEngine(context.Background(), link, "virtual", path, image, false, func(firmware.Plan, string) error {
				t.Fatal("invalid preflight reached operator confirmation")
				return nil
			}, nil, nil)
			if err == nil || link.sent != 0 {
				t.Fatalf("invalid preflight returned %v after %d frames", err, link.sent)
			}
			if tc.pending {
				actual, err := os.ReadFile(path)
				if err != nil || !bytes.Equal(actual, pending) {
					t.Fatalf("existing journal changed: %v", err)
				}
			} else if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("unexpected journal after preflight refusal: %v", err)
			}
		})
	}
}
