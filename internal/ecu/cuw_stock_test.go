package ecu

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bachajon/YotaFlash/internal/stockcuw"
)

func TestCUWUpdatePreservesOwnedPackageThroughSelect(t *testing.T) {
	engine := writeFixture(t, true)
	tcm := tcmTarget(t, "89665-04014-")
	data := twoPartCUW(t, tcm, engine)
	want := sha256.Sum256(data)
	update, err := CheckCUW(data)
	if err != nil {
		t.Fatal(err)
	}
	clear(data)
	for _, module := range []string{"", "engine", "transmission"} {
		selected, err := update.Select(module)
		if err != nil {
			t.Fatal(err)
		}
		if sha256.Sum256(selected.packageData) != want {
			t.Fatal("selected update lost or aliased caller package bytes")
		}
		selected.Parts[0].Image.Data[0x40000] ^= 1
		if sha256.Sum256(selected.packageData) != want {
			t.Fatal("decoded part changes modified trusted package")
		}
	}
	if _, err := update.Select("invalid"); err == nil {
		t.Fatal("accepted invalid selection")
	}
}

func TestCUWStockResolverDoesNotAuthenticateDecodedParts(t *testing.T) {
	data := cuwFixture(t, writeFixture(t, true), "86")
	checked, err := CheckCUW(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, update := range []CUWUpdate{checked, {Parts: checked.Parts}} {
		calls := 0
		missing := errors.New("missing authenticated installed stock")
		resolve := update.StockResolver(func(cal, module string, size int) (stockcuw.Match, error) {
			calls++
			if cal != "89663-04B82-" || module != "engine" || size != engineSize {
				t.Fatal("changed installed lookup identity")
			}
			return stockcuw.Match{}, missing
		})
		if _, err := resolve("89663-04B82-", "engine", engineSize); !errors.Is(err, missing) || calls != 1 {
			t.Fatalf("unregistered or assembled update trusted: %v (%d calls)", err, calls)
		}
	}
}

func TestProgramCUWSelectedNonmatchUsesInstalledStockBeforeLogin(t *testing.T) {
	for _, missing := range []bool{false, true} {
		t.Run(map[bool]string{false: "stock available", true: "stock missing"}[missing], func(t *testing.T) {
			target := writeFixture(t, true)
			installed := engineFixture(t, "89663-04B81-", true)
			update, err := CheckCUW(cuwFixture(t, target, "86"))
			if err != nil {
				t.Fatal(err)
			}
			v, err := NewVirtualProgram(installed, target)
			if err != nil {
				t.Fatal(err)
			}
			v.id.MemoryReadNRC = 0x33
			tap := &sessionTap{VirtualProgram: v}
			link := &metadataFaultAdapter{virtualISOAdapter: virtualISOAdapter{Link: tap}}
			resolve := syntheticStock(t, installed, Engine)
			calls := 0
			next := func(cal, module string, size int) (stockcuw.Match, error) {
				calls++
				if link.passwords != 0 || tap.erases != 0 {
					t.Fatal("loader attempt preceded stock resolution")
				}
				if cal != "89663-04B81-" {
					t.Fatal("selected destination guessed as installed")
				}
				if missing {
					return stockcuw.Match{}, os.ErrNotExist
				}
				return resolve(cal, module, size)
			}
			err = ProgramCUW(context.Background(), link, "sim", filepath.Join(t.TempDir(), "write.json"), update, func([]Change) error { return nil }, nil, nil, nil, ProgramOptions{StockLookup: next})
			if calls != 1 {
				t.Fatalf("unnecessary repeated fallback: %d", calls)
			}
			if missing {
				if err == nil || link.passwords != 0 || tap.erases != 0 || !bytes.Equal(v.Engine(), installed) {
					t.Fatalf("missing stock tried a password or changed flash: %v", err)
				}
			} else if err != nil || link.passwords != 1 || !bytes.Equal(v.Engine(), target) {
				t.Fatalf("installed-stock update: %v", err)
			}
		})
	}
}

// Optional local package regression supplements the private-catalog synthetic
// tests in stockcuw. It uses the production catalog without modifying it and
// runs only against a virtual ECU, with empty fallback directories.
func TestSelectedRegisteredCUWProgramsWithoutFolderStock(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "cuw", "T-0034-18 - 04B04.cuw"))
	if errors.Is(err, os.ErrNotExist) {
		t.Skip("local registered CUW fixture unavailable")
	}
	if err != nil {
		t.Fatal(err)
	}
	update, err := CheckCUW(data)
	if err != nil {
		t.Fatal(err)
	}
	clear(data)
	engine, ok := update.Part("engine")
	if !ok {
		t.Fatal("missing engine attachment")
	}
	tcm, ok := update.Part("transmission")
	if !ok {
		t.Fatal("missing TCM attachment")
	}
	t.Setenv("YOTAFLASH_CUW_DIR", t.TempDir())
	for _, module := range []string{"", "engine", "transmission"} {
		t.Run(module, func(t *testing.T) {
			selected, err := update.Select(module)
			if err != nil {
				t.Fatal(err)
			}
			resolve := selected.StockResolver(nil)
			// Select preserves the whole package, including the other core's
			// destination, without deriving trust from mutable Parts.
			for _, part := range update.Parts {
				match, err := resolve(part.Plan.Calibration, part.Module.Name, len(part.Image.Data))
				if err != nil || !bytes.Equal(match.Data, part.Image.Data) || !strings.HasPrefix(match.File, "selected CUW:") {
					t.Fatalf("selected stock %s: %v", part.Module.Name, err)
				}
			}
			v, err := NewVirtualProgram(engine.Image.Data, engine.Image.Data)
			if err != nil {
				t.Fatal(err)
			}
			if err := v.SetTransmission(tcm.Image.Data, tcm.Image.Data); err != nil {
				t.Fatal(err)
			}
			v.id.MemoryReadNRC = 0x33
			var session VerifySession
			var targets []VerifyTarget
			for _, part := range selected.Parts {
				targets = append(targets, VerifyTarget{part.Module, ThroughputSource{Data: part.Image.Data, Records: part.Image.Records}})
			}
			// ProgramCUW supplies its selected-package resolver automatically.
			// Only the separate VerifyAll callback needs an explicit resolver.
			err = ProgramCUW(context.Background(), v, "sim", filepath.Join(t.TempDir(), "write.json"), selected, func([]Change) error {
				_, err := VerifyAll(context.Background(), v, targets, &session, nil, ProgramOptions{StockLookup: resolve})
				if !bytes.Equal(v.Engine(), engine.Image.Data) || !bytes.Equal(v.Gearbox(), tcm.Image.Data) {
					t.Fatal("dry verification changed flash")
				}
				return err
			}, nil, nil, nil, ProgramOptions{Session: &session})
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(v.Engine(), engine.Image.Data) || !bytes.Equal(v.Gearbox(), tcm.Image.Data) {
				t.Fatal("selected stock write differs")
			}
		})
	}
	// Mutable decoded destinations cannot become the stock fallback image.
	stock := bytes.Clone(engine.Image.Data)
	engine.Image.Data[0x40000] ^= 1
	match, err := update.StockResolver(nil)(engine.Plan.Calibration, "engine", len(stock))
	if err != nil || !bytes.Equal(match.Data, stock) {
		t.Fatalf("stock resolver trusted patched destination: %v", err)
	}
}
