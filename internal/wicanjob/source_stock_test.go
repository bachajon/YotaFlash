package wicanjob

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/bachajon/YotaFlash/internal/stockcuw"
)

func TestSourceStockResolverDelegatesWithoutTrustingBIN(t *testing.T) {
	u := syntheticPreverifyUpdate(t)
	p, _ := u.Part("engine")
	t.Setenv("YOTAFLASH_CUW_DIR", t.TempDir())
	for name, source := range map[string]Source{"BIN": {BIN: p.Image.Data}, "unregistered CUW": {CUW: &u}, "empty source": {}} {
		t.Run(name, func(t *testing.T) {
			calls := 0
			wantErr := errors.New("resolver sentinel")
			resolve := source.StockResolver(func(cal, module string, size int) (stockcuw.Match, error) {
				calls++
				if cal != p.Plan.Calibration || module != "engine" || size != len(p.Image.Data) {
					t.Errorf("wrong installed lookup: %s %s %#x", cal, module, size)
				}
				return stockcuw.Match{}, wantErr
			})
			if _, err := resolve(p.Plan.Calibration, "engine", len(p.Image.Data)); !errors.Is(err, wantErr) || calls != 1 {
				t.Fatalf("delegate calls=%d error=%v", calls, err)
			}
			if _, err := source.StockResolver(nil)(p.Plan.Calibration, "engine", len(p.Image.Data)); err == nil {
				t.Fatal("target BIN or unregistered synthetic CUW substituted for installed stock")
			}
		})
	}
}

func TestSourceStockResolverPreservesDelegateMatch(t *testing.T) {
	u := syntheticPreverifyUpdate(t)
	p, _ := u.Part("engine")
	want := stockcuw.Match{Data: []byte("delegate result"), File: "trusted-source.cuw", SHA256: "delegate hash"}
	for _, src := range []Source{{BIN: p.Image.Data}, {CUW: &u}} {
		got, err := src.StockResolver(func(string, string, int) (stockcuw.Match, error) { return want, nil })(p.Plan.Calibration, "engine", len(p.Image.Data))
		if err != nil || !bytes.Equal(got.Data, want.Data) || got.File != want.File || got.SHA256 != want.SHA256 {
			t.Fatalf("delegate result changed: %+v %v", got, err)
		}
	}
}

// Optional fixture: run with YOTAFLASH_TEST_STOCK_CUW pointing to an actual
// registry-authenticated package. Its contents are not copied into the repo.
func TestSourceSelectedAuthenticatedStockBeforeFolders(t *testing.T) {
	path := os.Getenv("YOTAFLASH_TEST_STOCK_CUW")
	if path == "" {
		path = filepath.Join("..", "..", "cuw", "T-0022-20 - 04B33.cuw")
	}
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		t.Skip("set YOTAFLASH_TEST_STOCK_CUW to a registry-authenticated CUW")
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("YOTAFLASH_CUW_DIR", t.TempDir())
	for _, module := range []string{"", "engine", "transmission"} {
		t.Run("selection="+module, func(t *testing.T) {
			src, err := SourceOf(raw, module)
			if err != nil {
				t.Fatal(err)
			}
			calls := 0
			resolve := src.StockResolver(func(string, string, int) (stockcuw.Match, error) {
				calls++
				return stockcuw.Match{}, errors.New("folder resolver must not run for selected matching stock")
			})
			for _, p := range src.CUW.Parts {
				got, err := resolve(p.Plan.Calibration, p.Module.Name, len(p.Image.Data))
				if err != nil || calls != 0 || !bytes.Equal(got.Data, p.Image.Data) || got.File == "" || got.SHA256 != fmt.Sprintf("%x", sha256.Sum256(raw)) {
					t.Fatalf("selected package failed: calls=%d provenance=%s/%s error=%v", calls, got.File, got.SHA256, err)
				}
				// nil explicitly follows the same selected-package-first path.
				if _, err := src.StockResolver(nil)(p.Plan.Calibration, p.Module.Name, len(p.Image.Data)); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := resolve("89663-XXXXX-", "engine", 0x200000); err == nil || calls != 1 {
				t.Fatalf("nonmatching installed calibration did not reach next: calls=%d error=%v", calls, err)
			}
		})
	}
}
