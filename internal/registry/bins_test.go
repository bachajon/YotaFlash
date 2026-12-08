package registry

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestLocalBINSavesSurviveConcurrentReadsAndTune(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("YOTAFLASH_REGISTRY_DIR", dir)
	image := []byte("same bytes from different sources")
	hash := fmt.Sprintf("%x", sha256.Sum256(image))
	var workers sync.WaitGroup
	for _, source := range []string{"read", "read", "tune"} {
		workers.Add(1)
		go func(source string) {
			defer workers.Done()
			if _, err := SaveBIN(image, source+".bin", source, "engine"); err != nil {
				t.Error(err)
			}
		}(source)
	}
	workers.Wait()
	entries, err := SavedBINs()
	if err != nil || len(entries) != 2 {
		t.Fatalf("saved %v, err %v", entries, err)
	}
	blobs, err := filepath.Glob(filepath.Join(dir, "bins", "*.bin"))
	if err != nil || len(blobs) != 1 {
		t.Fatalf("blobs %v, err %v", blobs, err)
	}
	for _, s := range entries {
		entry, output, err := ExportBIN(hash, s.Source)
		if err != nil || entry.Name != s.Source+".bin" || !bytes.Equal(output, image) {
			t.Fatalf("export: %+v, %v", entry, err)
		}
	}
	if _, _, err := ExportBIN("../references.json", "read"); !errors.Is(err, os.ErrInvalid) {
		t.Fatal(err)
	}
	if err := os.WriteFile(blobs[0], bytes.Repeat([]byte{1}, len(image)), 0600); err != nil {
		t.Fatal(err)
	}
	if _, data, err := ExportBIN(hash, "read"); err == nil || data != nil {
		t.Fatal("exported damaged data")
	}
	if _, err := SaveBIN(image, "read.bin", "read", "engine"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bins", "bad.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if entries, err := SavedBINs(); err == nil || len(entries) != 2 {
		t.Fatalf("valid entries unavailable alongside bad receipt: %v %v", entries, err)
	}
}

func TestSavedBINFilterUsesCalibrationInFile(t *testing.T) {
	t.Setenv("YOTAFLASH_REGISTRY_DIR", t.TempDir())
	const id = "89663-04B33-"
	size := Calibration(id).Size
	for _, tc := range []struct {
		name, header, module, want string
		size                       int
	}{
		{"renamed.bin", id, "engine", id, size},
		{"unknown-04B33.bin", "unknown", "engine", "", size},
		{"wrong-size.bin", id, "engine", "", size / 2},
		{"other-module.bin", id, "transmission", "", size},
	} {
		image := make([]byte, tc.size)
		copy(image[0x100c:], fmt.Sprintf("%-17s", tc.header))
		if _, err := SaveBIN(image, tc.name, "tune", tc.module); err != nil {
			t.Fatal(err)
		}
		saved, err := SavedBINs()
		if err != nil || len(saved) == 0 || saved[0].Name != tc.name || saved[0].Calibration != tc.want {
			t.Fatalf("%s: got %+v, err %v", tc.name, saved, err)
		}
	}
}

func TestBINCVNRequiresAnExactDigestAndAnObservation(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("YOTAFLASH_REGISTRY_DIR", dir)
	const stock = "ff829349f622d7ae45a627cee7aa9a4b1f294d82341369eb023e524d62aae659"
	ref, err := BINCVN(stock)
	if err != nil || ref == nil || ref.Value != "1B258768" || ref.Note == "" {
		t.Fatalf("stock reference: %+v, %v", ref, err)
	}
	digest := strings.Repeat("b", 64)
	if ref, err := BINCVN(digest); err != nil || ref != nil {
		t.Fatalf("unknown digest: %+v, %v", ref, err)
	}
	file := Fingerprint{SHA256: digest, Format: "BIN", Name: "renamed.bin", OBDCVN: &OBDReference{Value: "deadbeef", Note: "Test observation"}}
	writeRefs := func(entries ...Fingerprint) {
		t.Helper()
		data, err := json.Marshal(entries)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "references.json"), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeRefs(file)
	if ref, err := BINCVN(digest); err != nil || ref == nil || ref.Value != "DEADBEEF" {
		t.Fatalf("local observation: %+v, %v", ref, err)
	}
	file.SHA256 = stock
	writeRefs(file)
	if ref, err := BINCVN(stock); err == nil || ref != nil {
		t.Fatalf("conflicting observations: %+v, %v", ref, err)
	}
}

func TestFingerprintsIncludeEveryManifestPackageAndLocalReferences(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("YOTAFLASH_REGISTRY_DIR", dir)
	t.Setenv("YOTAFLASH_CUW_DIR", dir)
	localPackage := []byte("local CUW content")
	if err := os.WriteFile(filepath.Join(dir, "local.CUW"), localPackage, 0600); err != nil {
		t.Fatal(err)
	}
	localHash := fmt.Sprintf("%x", sha256.Sum256(localPackage))
	tuneHash := fmt.Sprintf("%x", sha256.Sum256([]byte("privately labeled tune")))
	local := []Fingerprint{{Name: "Test tune", Format: "BIN", Label: "Local tune reference", SHA256: tuneHash}}
	content, _ := json.Marshal(local)
	if err := os.WriteFile(filepath.Join(dir, "references.json"), content, 0600); err != nil {
		t.Fatal(err)
	}
	refs, err := Fingerprints()
	if err != nil {
		t.Fatal(err)
	}
	known := map[string]Fingerprint{}
	for _, r := range refs {
		if _, exists := known[r.SHA256]; exists {
			t.Fatalf("duplicate %s", r.SHA256)
		}
		known[r.SHA256] = r
	}
	manifest, err := os.ReadFile("../../cuw/SHA256SUMS")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(manifest)), "\n") {
		hash, name, found := strings.Cut(line, "  ")
		name = strings.TrimSpace(name)
		if !found || known[hash].Name != name || known[hash].Format != "CUW" {
			t.Fatalf("missing package %s", name)
		}
		if len(known[hash].Children) == 0 {
			t.Fatalf("no decoded BIN fingerprints for %s", name)
		}
		for _, part := range known[hash].Children {
			image := known[part.SHA256]
			if image.Format != "BIN" || !slices.Contains(image.Calibrations, part.Calibration) || Calibration(part.Calibration).Module != part.Module {
				t.Fatalf("unrecognized %s attachment in %s: %+v", part.Module, name, part)
			}
		}
	}
	if known[localHash].Label != "Local package" || known[tuneHash].Name != "Test tune" || ByImage(tuneHash) != nil {
		t.Fatal("local fingerprint identification")
	}
}
