package webui

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/bachajon/YotaFlash/internal/ecu"
	"github.com/bachajon/YotaFlash/internal/stockcuw"
)

// Exercise the same HTTP write and standalone dry-run paths used by real
// adapters, but route all CAN traffic to a read-protected virtual ECU.
func TestHTTPStockPasswordFallback(t *testing.T) {
	for _, mode := range []string{"dry", "write", "missing stock"} {
		t.Run(mode, func(t *testing.T) {
			h := writeBackend(t)
			installed := engineFixture(t, "89663-04B81-")
			target := programFixture(t)
			v, err := ecu.NewVirtualProgram(bytes.Clone(installed), target)
			if err != nil {
				t.Fatal(err)
			}
			v.SetIdentity(ecu.VirtualIdentity{MemoryReadNRC: 0x33})
			h.open = func(string) (ecu.Link, error) { return v, nil }
			h.stockLookup = func(cid, module string, size int) (stockcuw.Match, error) {
				if cid != "89663-04B81-" || module != "engine" || size != len(installed) {
					return stockcuw.Match{}, fmt.Errorf("lookup used target instead of installed identity: %s %s %#x", cid, module, size)
				}
				if mode == "missing stock" {
					return stockcuw.Match{}, errors.New("matching installed CUW is absent")
				}
				return stockcuw.Match{Data: bytes.Clone(installed), File: "synthetic-installed.cuw", SHA256: strings.Repeat("a", 64)}, nil
			}
			path := "/api/write?transport=test-virtual"
			if mode == "dry" {
				path += "&dry=1"
			}
			job := startRun(t, h, path, target)
			if mode == "missing stock" {
				e := waitEvent(t, job, "error")
				waitForAdapterRelease(t, h)
				if !strings.Contains(fmt.Sprint(e), "matching installed CUW is absent") {
					t.Fatalf("wrong failure: %v", e)
				}
				if !bytes.Equal(v.Engine(), installed) {
					t.Fatal("failed lookup modified flash")
				}
				return
			}
			if mode == "write" {
				e := waitEvent(t, job, "confirm")
				if e["dry_checked"] == true {
					t.Fatalf("write unexpectedly ran a dry run: %v", e)
				}
				if !bytes.Equal(v.Engine(), installed) {
					t.Fatal("flash changed before confirmation")
				}
				confirmRun(t, h, job, writePhrase)
			}
			waitEvent(t, job, "done")
			waitForAdapterRelease(t, h)
			want := installed
			if mode == "write" {
				want = target
			}
			if !bytes.Equal(v.Engine(), want) {
				t.Fatal("unexpected final virtual flash")
			}
			if mode == "dry" {
				assertNoVerifyJournal(t, h)
			}
		})
	}
}

// Real package validation is opt-in; stock CUW contents are never bundled with tests.
func TestHTTPSelectedCUWBeforeFolderLookup(t *testing.T) {
	path := os.Getenv("YOTAFLASH_TEST_STOCK_CUW")
	if path == "" {
		t.Skip("set YOTAFLASH_TEST_STOCK_CUW to a registry-authenticated two-core CUW")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	update, err := ecu.CheckCUW(raw)
	if err != nil {
		t.Fatal(err)
	}
	engine, ok := update.Part("engine")
	if !ok {
		t.Fatal("fixture needs an engine")
	}
	tcm, ok := update.Part("transmission")
	if !ok {
		t.Fatal("fixture needs a TCM")
	}
	t.Setenv("YOTAFLASH_CUW_DIR", t.TempDir())
	for _, dry := range []bool{true, false} {
		t.Run(fmt.Sprintf("dry=%v", dry), func(t *testing.T) {
			h := writeBackend(t)
			v, err := ecu.NewVirtualProgram(bytes.Clone(engine.Image.Data), engine.Image.Data)
			if err != nil {
				t.Fatal(err)
			}
			v.SetIdentity(ecu.VirtualIdentity{MemoryReadNRC: 0x33})
			if err = v.SetTransmission(tcm.Image.Data, tcm.Image.Data); err != nil {
				t.Fatal(err)
			}
			h.open = func(string) (ecu.Link, error) { return v, nil }
			h.stockLookup = func(string, string, int) (stockcuw.Match, error) {
				return stockcuw.Match{}, errors.New("folder lookup should not be reached")
			}
			route := "/api/write?transport=test-virtual"
			if dry {
				route += "&dry=1"
			}
			job := startRun(t, h, route, raw)
			if !dry {
				e := waitEvent(t, job, "confirm")
				if e["dry_checked"] == true {
					t.Fatalf("write unexpectedly ran a dry run: %v", e)
				}
				confirmRun(t, h, job, writePhrase)
			}
			waitEvent(t, job, "done")
			waitForAdapterRelease(t, h)
			if !bytes.Equal(v.Engine(), engine.Image.Data) || !bytes.Equal(v.Gearbox(), tcm.Image.Data) {
				t.Fatal("unexpected flash")
			}
		})
	}
}
