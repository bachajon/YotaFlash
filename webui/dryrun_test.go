package webui

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bachajon/YotaFlash/internal/firmware"
)

func TestDryRunPersistsChecksumBlockMapAndDifferentialWriteUsesIt(t *testing.T) {
	h := writeBackend(t)
	installed := programFixture(t)
	target := bytes.Clone(installed)
	target[0x3000] ^= 1  // native record 0x003
	target[0x52000] ^= 2 // native record 0x052
	profile, err := firmware.Lookup(target)
	if err != nil {
		t.Fatal(err)
	}
	target, err = firmware.Fix(target, profile)
	if err != nil {
		t.Fatal(err)
	}
	h.setVirtualImage(installed)

	dry := startRun(t, h, "/api/write?transport=sim%3A%2F%2F&dry=1", target)
	done := waitEvent(t, dry, "done")
	waitForAdapterRelease(t, h)
	if done["dry_run_saved"] != true {
		t.Fatalf("dry run was not saved: %v", done)
	}
	files, err := os.ReadDir(filepath.Join(h.state, "dry-runs"))
	if err != nil || len(files) != 1 {
		t.Fatalf("dry-run files: %v, %d", err, len(files))
	}
	data, err := os.ReadFile(filepath.Join(h.state, "dry-runs", files[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	var record dryRunRecord
	if err := json.Unmarshal(data, &record); err != nil {
		t.Fatal(err)
	}
	if !record.Complete || len(record.differentPages()) != 2 || record.TargetSHA256 == "" || record.TargetAdler32 == "" {
		t.Fatalf("saved record: %+v", record)
	}
	// A record saved by the previous version named the file checksum "target_cvn".
	legacy := bytes.Replace(data, []byte(`"target_adler32"`), []byte(`"target_cvn"`), 1)
	if err := os.WriteFile(filepath.Join(h.state, "dry-runs", files[0].Name()), legacy, 0600); err != nil {
		t.Fatal(err)
	}
	var checked struct {
		DryRun struct {
			Adler32 string `json:"target_adler32"`
			Records int
			Blocks  []struct {
				Status string
			}
		} `json:"dry_run"`
	}
	json.Unmarshal(call(t, h, "POST", "/api/write/check", string(target), h.token, 200).Body.Bytes(), &checked)
	if checked.DryRun.Adler32 != record.TargetAdler32 || checked.DryRun.Records == 0 || len(checked.DryRun.Blocks) != checked.DryRun.Records {
		t.Fatalf("cached dry run not returned: %+v", checked.DryRun)
	}

	diff := startRun(t, h, "/api/write?transport=sim%3A%2F%2F&diff=1", target)
	confirm := waitEvent(t, diff, "confirm")
	if confirm["differential"] != true {
		t.Fatalf("missing differential confirmation: %v", confirm)
	}
	if !strings.Contains(confirm["phrase"].(string), "WRITE") {
		t.Fatalf("unexpected phrase: %v", confirm["phrase"])
	}
	confirmRun(t, h, diff, writePhrase)
	waitEvent(t, diff, "done")
	waitForAdapterRelease(t, h)
	if got := h.virtualImage(); !bytes.Equal(got, target) {
		t.Fatalf("differential result differs at %#x", byteDifference(got, target))
	}
	stream := call(t, h, "GET", "/api/write/stream?job="+diff.id+"&token="+h.token, "", "", 200).Body.String()
	if !strings.Contains(stream, "only the changed native records") {
		t.Fatalf("missing differential progress in stream:\n%s", stream)
	}
}

func byteDifference(a, b []byte) int {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			return i
		}
	}
	return min(len(a), len(b))
}

func TestDifferentialWriteRequiresMatchingCompletedDryRun(t *testing.T) {
	h := writeBackend(t)
	image := programFixture(t)
	rec := call(t, h, "POST", "/api/write?transport=sim%3A%2F%2F&diff=1", string(image), h.token, 409)
	if !strings.Contains(rec.Body.String(), "completed dry run") {
		t.Fatalf("unexpected refusal: %s", rec.Body.String())
	}
}
