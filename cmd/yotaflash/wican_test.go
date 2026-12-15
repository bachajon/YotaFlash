package main

import (
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bachajon/YotaFlash/internal/ecu"
	"github.com/bachajon/YotaFlash/internal/wicanjob"
)

// stdout runs f and returns what it printed.
func stdout(t *testing.T, f func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	f()
	w.Close()
	os.Stdout = old
	out, _ := io.ReadAll(r)
	return string(out)
}

// The advice after a run follows the script's "next:" line, so an operator is
// never sent to recover a verified TCM or an untouched engine.
func TestWiCANReport(t *testing.T) {
	ses := &session{device: "http://w", journal: "job.json"}
	cases := []struct {
		name      string
		res       wicanjob.Result
		want, not string
		ok        bool
	}{
		{"done", wicanjob.Result{OK: true, Lock: "idle"}, "Done. Power-cycle", "Recover", true},
		{"stop too late", wicanjob.Result{Lock: "failed", Error: "aborted after flash_commit()", Log: []string{"done: TCM written. Power-cycle the ECM to start it"}},
			"written and verified; Stop came too late", "Recover with", true},
		{"half-written", wicanjob.Result{Lock: "failed", ECU: "loader", Log: []string{"next: recover engine", "error: engine write failed"}},
			"Recover with: yotaflash wican recover -device http://w -journal job.json -part engine", "", false},
		{"65 lost", wicanjob.Result{Lock: "failed", ECU: "unknown", Log: []string{"next: check-tcm", "error: the TCM is written"}},
			"Do not run recover", "Recover with", false},
		{"stopped between parts", wicanjob.Result{Lock: "failed", ECU: "untouched", Log: []string{"next: power-cycle"}},
			"release -device http://w", "Recover with", false},
		{"before the commit", wicanjob.Result{Lock: "idle", ECU: "untouched", Error: "toyota_error: refused the arm"},
			"Nothing was committed", "Recover with", false},
	}
	for _, c := range cases {
		var err error
		out := stdout(t, func() { err = ses.report(c.res, nil) })
		if (err == nil) != c.ok || !strings.Contains(out, c.want) || c.not != "" && strings.Contains(out, c.not) {
			t.Errorf("%s: err %v, printed:\n%s", c.name, err, out)
		}
	}
	out := stdout(t, func() { _ = ses.report(wicanjob.Result{Lock: "committed", ECU: "loader"}, errors.New("no answer")) })
	if !strings.Contains(out, "Do NOT power-cycle") || !strings.Contains(out, "wican follow") {
		t.Errorf("lost track:\n%s", out)
	}
}

// The script's long error comes back whole from its log lines.
func TestWiCANFullError(t *testing.T) {
	res := wicanjob.Result{Error: "toyota_error: cut", Log: []string{"x", "error: " + strings.Repeat("a", 100), "  " + "bcd", "TCM 65"}}
	if got := res.FullError(); got != strings.Repeat("a", 100)+"bcd" {
		t.Fatalf("%q", got)
	}
}

// The CLI must pass the resolver from its actual selected Source. With an
// empty CUW directory, this identify run can succeed only through the selected
// package's registry-authenticated bytes; the adapter is the local Berry VM.
func TestWiCANIdentifySelectedStockWithEmptyFolders(t *testing.T) {
	sim := os.Getenv("YOTAFLASH_WICAN_SIM")
	path := os.Getenv("YOTAFLASH_TEST_STOCK_CUW")
	if sim == "" || path == "" {
		t.Skip("requires Berry VM and YOTAFLASH_TEST_STOCK_CUW")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	src, err := wicanjob.SourceOf(raw, "")
	if err != nil {
		t.Fatal(err)
	}
	e, ok := src.CUW.Part("engine")
	if !ok {
		t.Fatal("fixture needs engine")
	}
	g, ok := src.CUW.Part("transmission")
	if !ok {
		t.Fatal("fixture needs TCM")
	}
	t.Setenv("YOTAFLASH_CUW_DIR", t.TempDir())
	selected := filepath.Join(t.TempDir(), "selected.cuw")
	if err := os.WriteFile(selected, raw, 0600); err != nil {
		t.Fatal(err)
	}
	for _, module := range []string{"", "engine", "transmission"} {
		t.Run("selection="+module, func(t *testing.T) {
			v, err := ecu.NewVirtualProgram(e.Image.Data, e.Image.Data)
			if err != nil {
				t.Fatal(err)
			}
			v.SetIdentity(ecu.VirtualIdentity{MemoryReadNRC: 0x33, TCM: true})
			if err := v.SetTransmission(g.Image.Data, g.Image.Data); err != nil {
				t.Fatal(err)
			}
			device, err := wicanjob.NewVirtual(sim, func() ecu.Link { return v })
			if err != nil {
				t.Fatal(err)
			}
			server := httptest.NewServer(device)
			t.Cleanup(func() { server.Close(); device.Close() })
			var runErr error
			out := stdout(t, func() {
				runErr = runWiCAN([]string{"identify", "-device", server.URL, "-image", selected, "-module", module})
			})
			if runErr != nil || !strings.Contains(out, "installed ") {
				t.Fatalf("CLI identify: %v\n%s", runErr, out)
			}
			st, err := wicanjob.NewClient(server.URL).Status(context.Background(), 0)
			if err != nil || st.Commit != "" || st.Running || st.ECUState != "untouched" {
				t.Fatalf("identify committed or stayed active: %+v %v", st, err)
			}
		})
	}
}
