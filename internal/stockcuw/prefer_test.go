package stockcuw

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bachajon/YotaFlash/internal/firmware"
	"github.com/bachajon/YotaFlash/internal/registry"
)

func TestPreferCUWExactStockBeforeNext(t *testing.T) {
	for _, tc := range []struct {
		cal, module string
		size        int
	}{
		{"89663-04B04-", "engine", 0x180000}, {"89663-04B33-", "engine", 0x200000}, {"89665-04014-", "transmission", 0x140000},
	} {
		t.Run(tc.cal, func(t *testing.T) {
			image := stockImage(t, tc.cal, tc.size)
			pkg, entry := stockPackage(t, image, tc.module)
			calls := 0
			resolve := preferCUW(pkg, func(string, string, int) (Match, error) {
				calls++
				return Match{}, errors.New("folders should not be consulted")
			}, []registry.Entry{entry})
			// The selected buffer is caller-owned and can be reused immediately.
			clear(pkg)
			for attempt := 0; attempt < 2; attempt++ {
				match, err := resolve(tc.cal, tc.module, tc.size)
				if err != nil || calls != 0 || !bytes.Equal(match.Data, image) || match.File != "selected CUW: expected.cuw" || match.SHA256 != entry.CUWs[0].SHA256 {
					t.Fatalf("selected stock: %s, %v (calls %d)", match.File, err, calls)
				}
				match.Data[0x40000] ^= 1 // returned images cannot poison later resolutions
			}
		})
	}
}

func TestPreferCUWFallsThroughWithoutGuessing(t *testing.T) {
	for _, test := range []string{"unknown", "modified", "wrongcid", "wrongmodule", "wrongsize", "sourceonly", "attachment", "badmirror", "badchecksum", "malformed", "BIN", "empty"} {
		t.Run(test, func(t *testing.T) {
			image := stockImage(t, "89663-04B33-", 0x200000)
			if test == "badmirror" {
				image[len(image)-1] ^= 1
			}
			if test == "badchecksum" {
				image[0x40000] ^= 1
			}
			pkg, entry := stockPackage(t, image, "engine")
			cal, module, size := entry.ID, entry.Module, entry.Size
			switch test {
			case "unknown":
				entry.CUWs = nil
			case "modified":
				pkg[len(pkg)-1] ^= 1
			case "wrongcid":
				cal = "89663-04B32-"
			case "wrongmodule":
				module = "transmission"
			case "wrongsize":
				size = 0x180000
			case "sourceonly":
				cal, entry.ID = "89663-04B81-", "89663-04B81-" // manifest source, not destination
			case "attachment":
				entry.CUWs[0].Attachment = "transmission"
			case "malformed":
				pkg = []byte("broken CUW")
				entry.CUWs[0].SHA256 = fmt.Sprintf("%x", sha256.Sum256(pkg))
			case "BIN":
				pkg = image
				entry.CUWs[0].SHA256 = fmt.Sprintf("%x", sha256.Sum256(pkg))
			case "empty":
				pkg = nil
			}
			calls := 0
			wantErr := errors.New("no exact installed stock in folders")
			resolve := preferCUW(pkg, func(gotCal, gotModule string, gotSize int) (Match, error) {
				calls++
				if gotCal != cal || gotModule != module || gotSize != size {
					t.Fatal("fallback identity changed")
				}
				return Match{}, wantErr
			}, []registry.Entry{entry})
			if _, err := resolve(cal, module, size); !errors.Is(err, wantErr) || calls != 1 {
				t.Fatalf("fallback %d times: %v", calls, err)
			}
		})
	}
}

func TestPreferCUWUsesFolderStockForInstalledSource(t *testing.T) {
	installed := stockImage(t, "89663-04B81-", 0x200000)
	destination := stockImage(t, "89663-04B33-", 0x200000)
	stock, installedEntry := stockPackage(t, installed, "engine")
	selected, destinationEntry := stockPackage(t, destination, "engine")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, installedEntry.CUWs[0].File), stock, 0600); err != nil {
		t.Fatal(err)
	}
	entries := []registry.Entry{installedEntry, destinationEntry}
	calls := 0
	resolve := preferCUW(selected, func(cal, module string, size int) (Match, error) {
		calls++
		return lookup(cal, module, size, entries, []string{dir})
	}, entries)
	match, err := resolve(installedEntry.ID, "engine", len(installed))
	if err != nil || calls != 1 || !bytes.Equal(match.Data, installed) || match.SHA256 != installedEntry.CUWs[0].SHA256 || strings.HasPrefix(match.File, "selected CUW:") {
		t.Fatalf("installed source fallback: %s %v", match.File, err)
	}
}

func TestPreferCUWBothDestinationAttachments(t *testing.T) {
	var attachments []firmware.Attachment
	var entries []registry.Entry
	images := [][]byte{stockImage(t, "89663-04B04-", 0x180000), stockImage(t, "89665-04014-", 0x140000)}
	manifest := "[Vehicle]\nContactType=P5-CAN\n"
	for i, image := range images {
		cal := firmware.Calibration(image)
		module, cpu := "engine", "87"
		if i == 1 {
			module, cpu = "transmission", "89"
		}
		payload, err := firmware.EncodeCUWPayload(image)
		if err != nil {
			t.Fatal(err)
		}
		attachments = append(attachments, firmware.Attachment{Name: module + ".txt", Payload: payload})
		manifest += fmt.Sprintf("[CPU%02d]\nNewCID=%s00\nCPUType=%s\nNumberOfTargets=0\n", i+1, strings.ReplaceAll(cal[:11], "-", ""), cpu)
		entries = append(entries, registry.Entry{ID: cal, Module: module, Size: len(image)})
	}
	pkg, err := firmware.BuildCUW(firmware.CUW{Metadata: []byte(manifest), Attachments: attachments})
	if err != nil {
		t.Fatal(err)
	}
	for i := range entries {
		entries[i].CUWs = []registry.CUWRef{{File: "both.cuw", SHA256: fmt.Sprintf("%x", sha256.Sum256(pkg)), Attachment: entries[i].Module}}
	}
	resolve := preferCUW(pkg, func(string, string, int) (Match, error) { t.Fatal("unnecessary folder lookup"); return Match{}, nil }, entries)
	for i, entry := range entries {
		match, err := resolve(entry.ID, entry.Module, entry.Size)
		if err != nil || !bytes.Equal(match.Data, images[i]) {
			t.Fatalf("%s attachment: %v", entry.Module, err)
		}
	}
}

func TestPreferCUWNilNextUsesLookup(t *testing.T) {
	t.Setenv("YOTAFLASH_CUW_DIR", t.TempDir())
	image := stockImage(t, "89663-04B33-", 0x200000)
	pkg, _ := stockPackage(t, image, "engine") // not in the production catalog
	resolve := PreferCUW(pkg, nil)
	if _, err := resolve("89663-04B33-", "engine", len(image)); err == nil || !strings.Contains(err.Error(), "no authenticated stock CUW found") {
		t.Fatalf("default folder lookup: %v", err)
	}
}
