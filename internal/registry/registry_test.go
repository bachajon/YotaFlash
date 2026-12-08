package registry

import (
	"encoding/hex"
	"os"
	"strings"
	"testing"
)

func TestRegistryIsWellFormed(t *testing.T) {
	if err := Err(); err != nil {
		t.Fatal(err)
	}
	cals := Calibrations()
	if len(cals) < 16 {
		t.Fatalf("%d calibrations", len(cals))
	}
	seen := map[string]bool{}
	for _, e := range cals {
		if seen[e.ID] {
			t.Errorf("%s twice", e.ID)
		}
		seen[e.ID] = true
		if e.Module != "engine" && e.Module != "transmission" {
			t.Errorf("%s: module %q", e.ID, e.Module)
		}
		if e.Size != 0x140000 && e.Size != 0x180000 && e.Size != 0x200000 {
			t.Errorf("%s: size %#x", e.ID, e.Size)
		}
		for _, sha := range e.Images {
			if raw, err := hex.DecodeString(sha); err != nil || len(raw) != 32 {
				t.Errorf("%s: image hash %q", e.ID, sha)
			}
		}
		for _, checksum := range e.ROMChecksums {
			if len(checksum) != 8 {
				t.Errorf("%s: ROM checksum %q", e.ID, checksum)
			}
		}
		for _, ref := range e.CUWs {
			if raw, err := hex.DecodeString(ref.SHA256); err != nil || len(raw) != 32 {
				t.Errorf("%s: CUW hash %q", e.ID, ref.SHA256)
			}
			if ref.Attachment != "engine" && ref.Attachment != "transmission" {
				t.Errorf("%s: attachment %q", e.ID, ref.Attachment)
			}
		}
	}
	if len(Vehicles()) == 0 {
		t.Fatal("no vehicles")
	}
	assigned := map[string]string{}
	for _, family := range ECUFamilies() {
		for _, id := range family.Calibrations {
			if !seen[id] || family.Name == "" || assigned[id] != "" {
				t.Errorf("invalid ECU family assignment for %s: %q (previously %q)", id, family.Name, assigned[id])
			}
			assigned[id] = family.Name
		}
	}
	for _, v := range Vehicles() {
		switch v.Status {
		case "verified", "candidate", "lower-confidence":
		default:
			t.Errorf("%s %s: status %q", v.Make, v.Model, v.Status)
		}
	}
}

func TestLookups(t *testing.T) {
	e := Calibration("89663-04B33-")
	if e == nil || e.Module != "engine" || e.Size != 0x200000 || e.XDF != "89663-04B31-04B33.xdf" {
		t.Fatalf("%+v", e)
	}
	if byImage := ByImage(e.Images[0]); byImage != e {
		t.Fatalf("ByImage: %+v", byImage)
	}
	if matches := ByROMChecksum("ac7f0099", "engine"); len(matches) == 0 || matches[0].ID != e.ID {
		t.Fatalf("ByROMChecksum: %+v", matches)
	}
	if refs := ByCUW(e.CUWs[0].SHA256); len(refs) == 0 {
		t.Fatal("ByCUW found nothing")
	}
	// the first user-submitted image: the 04B00-B read
	if e := Calibration("89663-04B00-B"); e == nil || e.Size != 0x180000 || len(e.Images) != 1 {
		t.Fatalf("04B00-B: %+v", e)
	}
}

// cuw/SHA256SUMS is generated from the registry and lets users check a
// downloaded package with sha256sum -c; it must never drift from it.
func TestSHA256SUMSMatchesTheRegistry(t *testing.T) {
	data, err := os.ReadFile("../../cuw/SHA256SUMS")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{}
	for _, e := range Calibrations() {
		for _, ref := range e.CUWs {
			want[ref.File] = ref.SHA256
		}
	}
	seen := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		sha, file, ok := strings.Cut(strings.TrimSuffix(line, "\r"), "  ")
		if !ok || want[file] != sha {
			t.Errorf("SHA256SUMS line %q does not match the registry", line)
		}
		seen[file] = true
	}
	for file := range want {
		if !seen[file] {
			t.Errorf("%s is in the registry but not in SHA256SUMS", file)
		}
	}
}
