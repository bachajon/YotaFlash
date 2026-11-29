package main

import (
	"errors"
	"io"
	"os"
	"strings"
	"testing"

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
