package wicanjob

import (
	"strings"
	"testing"
)

func TestProblem(t *testing.T) {
	on, off := true, false
	ready := Scripts{Enabled: true, MaxRuntimeMS: MinRuntimeMS}
	idle := Status{Lock: "idle", AllowReflash: &on}
	if p := Problem(ready, idle, ModeWrite); p != "" {
		t.Fatalf("ready WiCAN: %q", p)
	}
	cases := []struct {
		sc   Scripts
		st   Status
		mode string
		want string
	}{
		{Scripts{MaxRuntimeMS: MinRuntimeMS}, idle, ModeWrite, "script engine"},
		{ready, Status{Lock: "idle", AllowReflash: &off}, ModeWrite, "Allow reflash"},
		{ready, Status{Lock: "idle", Running: true}, ModeWrite, "running"},
		{ready, Status{Lock: "failed", ECUState: "loader"}, ModeWrite, "flash lock (failed, ECU loader)"},
		{Scripts{Enabled: true, MaxRuntimeMS: 120000}, idle, ModeVerify, "max runtime"},
		{ready, idle, ModeRead, "at least 1200000 ms"},
		{Scripts{Enabled: true, MaxRuntimeMS: ReadRuntimeMS}, Status{Lock: "idle", AllowReflash: &off}, ModeRead, "Allow reflash"},
	}
	for _, c := range cases {
		if p := Problem(c.sc, c.st, c.mode); !strings.Contains(p, c.want) {
			t.Errorf("%+v %+v %s: %q, want %q", c.sc, c.st, c.mode, p, c.want)
		}
	}
	if p := Problem(Scripts{Enabled: true, MaxRuntimeMS: ReadRuntimeMS}, idle, ModeRead); p != "" {
		t.Fatalf("read: %q", p)
	}
	// identify only reads: a short runtime does not stop it
	if p := Problem(Scripts{Enabled: true, MaxRuntimeMS: 120000}, idle, ModeIdentify); p != "" {
		t.Fatalf("identify: %q", p)
	}
}

func TestRecoverParams(t *testing.T) {
	s := Saved{Device: "http://w", Script: "/sd/yotaflash/x/toyota_gen2.be", Params: map[string]any{"mode": ModeWrite, "parts": "transmission,engine", "gap_us": 300}}
	if _, _, err := s.RecoverParams("", "installed"); err == nil {
		t.Fatal("two parts need a name")
	}
	if _, _, err := s.RecoverParams("gearbox", "installed"); err == nil {
		t.Fatal("an unknown part was taken")
	}
	if _, _, err := s.RecoverParams("engine", "other"); err == nil {
		t.Fatal("an unknown password was taken")
	}
	p, part, err := s.RecoverParams("engine", "target")
	if err != nil || part != "engine" || p["mode"] != ModeRecover || p["parts"] != "engine" || p["recover_password"] != "target" || p["gap_us"] != 300 {
		t.Fatalf("%v %s %v", p, part, err)
	}
	if s.Params["mode"] != ModeWrite {
		t.Fatal("the saved params changed")
	}
	one := Saved{Params: map[string]any{"parts": "transmission"}}
	if _, part, err := one.RecoverParams("", "installed"); err != nil || part != "transmission" {
		t.Fatalf("%s %v", part, err)
	}
}

func TestRecoverProblemAndRelease(t *testing.T) {
	sc := Scripts{Enabled: true, MaxRuntimeMS: MinRuntimeMS}
	if p := RecoverProblem(sc, Status{Lock: "failed", ECUState: "loader"}, false); p != "" {
		t.Fatalf("half-written: %q", p)
	}
	if p := RecoverProblem(sc, Status{Lock: "idle"}, false); !strings.Contains(p, "nothing to recover") {
		t.Fatalf("idle: %q", p)
	}
	if p := RecoverProblem(sc, Status{Lock: "failed", ECUState: "untouched"}, false); !strings.Contains(p, "untouched") {
		t.Fatalf("untouched: %q", p)
	}
	if p := RecoverProblem(sc, Status{Lock: "idle", ECUState: "untouched"}, true); p != "" {
		t.Fatalf("forced: %q", p)
	}
	// "unknown" under a failed lock is a verified TCM whose 65 went unanswered;
	// under "recovery" it is a WiCAN restarted mid-write
	if p := RecoverProblem(sc, Status{Lock: "failed", ECUState: "unknown"}, false); !strings.Contains(p, "end of programming") {
		t.Fatalf("check-tcm: %q", p)
	}
	if p := RecoverProblem(sc, Status{Lock: "recovery", ECUState: "unknown"}, false); p != "" {
		t.Fatalf("restarted mid-write: %q", p)
	}
	for lock, want := range map[string]bool{"failed": true, "recovery": true, "idle": false, "committed": false, "": false} {
		if got := Releasable(Status{Lock: lock}); got != want {
			t.Errorf("%q: %v", lock, got)
		}
	}
	if Releasable(Status{Lock: "failed", Running: true}) {
		t.Error("released under a running script")
	}
}

// Advise follows the script's "next:" line, so an operator is never sent to
// recover a verified TCM or an untouched engine.
func TestAdvise(t *testing.T) {
	cases := []struct {
		res  Result
		step string
		part string
		held bool
	}{
		{Result{OK: true, Lock: "idle"}, "done", "", false},
		{Result{Lock: "failed", Error: "aborted after flash_commit()", Log: []string{"done: TCM written"}}, "late-stop", "", true},
		{Result{Lock: "idle", Error: "toyota_error: refused"}, "nothing", "", false},
		{Result{Lock: "failed", ECU: "loader", Log: []string{"next: recover engine"}}, "recover", "engine", true},
		{Result{Lock: "failed", ECU: "loader"}, "recover", "", true},
		{Result{Lock: "failed", ECU: "untouched", Log: []string{"next: power-cycle"}}, "power-cycle", "", true},
		{Result{Lock: "failed", ECU: "unknown", Log: []string{"next: check-tcm"}}, "check-tcm", "", true},
		{Result{Lock: "failed", ECU: "unknown"}, "inspect", "", true},
		{Result{Lock: "failed", ECU: "unknown", Log: []string{"next: check-bin engine"}}, "check-bin", "engine", true},
	}
	for _, c := range cases {
		o := Advise(c.res)
		if o.Step != c.step || o.Part != c.part || o.Held != c.held {
			t.Errorf("%+v: %+v, want %s %s %v", c.res, o, c.step, c.part, c.held)
		}
	}
}

func TestHeaderWrittenAndMemoryMap(t *testing.T) {
	if _, seen := HeaderWritten([]string{"engine: 512 records"}); seen {
		t.Fatal("seen without a header line")
	}
	log := []string{"engine: header page erased", "engine: header record written", "engine attempt 1 failed: x", "engine: header page erased"}
	if written, seen := HeaderWritten(log[:2]); !written || !seen {
		t.Fatal("written")
	}
	// a retry erased the header page again: the installed password again
	if written, _ := HeaderWritten(log); written {
		t.Fatal("erased again")
	}
	if m := MemoryMap([]string{"engine memory map 0000001FFFFF049701", "TCM memory map 00000013FFFF049E01"}, "TCM"); m != "00000013FFFF049E01" {
		t.Fatalf("map %q", m)
	}
}
