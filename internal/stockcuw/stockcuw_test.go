package stockcuw

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bachajon/YotaFlash/internal/firmware"
	"github.com/bachajon/YotaFlash/internal/registry"
)

func stockImage(t *testing.T, calibration string, size int) []byte {
	t.Helper()
	data := make([]byte, size)
	meta := make([]byte, 36)
	copy(meta[4:8], []byte{1, 2, 3, 4})
	copy(meta[12:29], fmt.Sprintf("%-17s", calibration))
	copy(data[0x1000:], meta)
	copy(data[size-36:], meta)
	profile, err := firmware.Rule(data)
	if err != nil {
		t.Fatal(err)
	}
	data, err = firmware.Fix(data, profile)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func stockPackage(t *testing.T, data []byte, module string) ([]byte, registry.Entry) {
	t.Helper()
	cal := firmware.Calibration(data)
	cid := strings.ReplaceAll(cal[:11], "-", "") + "00"
	cpu := "86"
	if len(data) == 0x180000 {
		cpu = "87"
	}
	if module == "transmission" {
		cpu = "89"
	}
	payload, err := firmware.EncodeCUWPayload(data)
	if err != nil {
		t.Fatal(err)
	}
	manifest := fmt.Sprintf("[Vehicle]\nContactType=P5-CAN\n[CPU01]\nNewCID=%s\nCPUType=%s\nNumberOfTargets=1\n1_TargetCalibration=8966304B8100\n", cid, cpu)
	pkg, err := firmware.BuildCUW(firmware.CUW{Metadata: []byte(manifest), Attachments: []firmware.Attachment{{Name: "image.txt", Payload: payload}}})
	if err != nil {
		t.Fatal(err)
	}
	entry := registry.Entry{ID: cal, Module: module, Size: len(data), CUWs: []registry.CUWRef{{File: "expected.cuw", SHA256: fmt.Sprintf("%x", sha256.Sum256(pkg)), Attachment: module}}}
	return pkg, entry
}

func TestLookupAuthenticatesAndFindsRenamedStock(t *testing.T) {
	for _, tc := range []struct {
		cal, module string
		size        int
	}{
		{"89663-04B04-", "engine", 0x180000}, {"89663-04B33-", "engine", 0x200000}, {"89665-04014-", "transmission", 0x140000},
	} {
		for _, name := range []string{"expected.cuw", "renamed.CUW"} {
			t.Run(tc.cal+"/"+name, func(t *testing.T) {
				data := stockImage(t, tc.cal, tc.size)
				pkg, entry := stockPackage(t, data, tc.module)
				dir := t.TempDir()
				path := filepath.Join(dir, name)
				if err := os.WriteFile(path, pkg, 0600); err != nil {
					t.Fatal(err)
				}
				if name != "expected.cuw" {
					if err := os.WriteFile(filepath.Join(dir, "expected.cuw"), []byte("untrusted namesake"), 0600); err != nil {
						t.Fatal(err)
					}
				}
				match, err := lookup(tc.cal, tc.module, tc.size, []registry.Entry{entry}, []string{dir})
				if err != nil || match.File != path || match.SHA256 != entry.CUWs[0].SHA256 || !bytes.Equal(match.Data, data) {
					t.Fatalf("stock lookup: file %s err %v", match.File, err)
				}
			})
		}
	}
}

func TestLookupRefusesUntrustedOrWrongStock(t *testing.T) {
	for _, test := range []string{"missing", "unknownhash", "module", "size", "cid", "sourceonly", "mirror", "checksum", "malformed", "attachment", "oversized"} {
		t.Run(test, func(t *testing.T) {
			data := stockImage(t, "89663-04B33-", 0x200000)
			if test == "mirror" {
				data[len(data)-1] ^= 1
			}
			if test == "checksum" {
				data[0x40000] ^= 1
			}
			pkg, entry := stockPackage(t, data, "engine")
			cal, module, size := entry.ID, entry.Module, entry.Size
			switch test {
			case "unknownhash":
				entry.CUWs[0].SHA256 = strings.Repeat("0", 64)
			case "module":
				module = "transmission"
			case "size":
				size = 0x180000
			case "cid":
				entry.ID, cal = "89663-04B32-", "89663-04B32-"
			case "sourceonly":
				entry.ID, cal = "89663-04B81-", "89663-04B81-"
			case "malformed":
				pkg = []byte("bad CUW")
				entry.CUWs[0].SHA256 = fmt.Sprintf("%x", sha256.Sum256(pkg))
			case "attachment":
				entry.CUWs[0].Attachment = "transmission"
			}
			dir := t.TempDir()
			path := filepath.Join(dir, "expected.cuw")
			if test != "missing" {
				if err := os.WriteFile(path, pkg, 0600); err != nil {
					t.Fatal(err)
				}
				if test == "oversized" {
					if err := os.Truncate(path, maxPackageBytes+1); err != nil {
						t.Fatal(err)
					}
				}
			}
			if _, err := lookup(cal, module, size, []registry.Entry{entry}, []string{dir}); err == nil {
				t.Fatal("accepted invalid stock package")
			}
		})
	}
}

func TestLookupMissingProductionStockDoesNotTrustFilename(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("YOTAFLASH_CUW_DIR", dir)
	entry := registry.Calibration("89663-04B33-")
	if entry == nil || len(entry.CUWs) == 0 {
		t.Fatal("missing known calibration")
	}
	data := stockImage(t, entry.ID, entry.Size)
	pkg, _ := stockPackage(t, data, entry.Module)
	if err := os.WriteFile(filepath.Join(dir, entry.CUWs[0].File), pkg, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Lookup(entry.ID, entry.Module, entry.Size); err == nil || !strings.Contains(err.Error(), "SHA256") {
		t.Fatalf("synthetic package trusted by filename: %v", err)
	}
	if _, err := Lookup("89663-XXXXX-", "engine", 0x200000); err == nil {
		t.Fatal("unknown installed calibration guessed")
	}
}
