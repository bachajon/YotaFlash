package webui

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bachajon/YotaFlash/internal/ecu"
	"github.com/bachajon/YotaFlash/internal/firmware"
	"github.com/bachajon/YotaFlash/internal/wicanjob"
)

func TestWiCANAddress(t *testing.T) {
	for in, want := range map[string]string{
		"192.168.0.10":            "http://192.168.0.10",
		" http://192.168.0.10/":   "http://192.168.0.10",
		"http://wican.local:8080": "http://wican.local:8080",
		"virtual":                 "virtual",
	} {
		if got, err := wicanAddress(in); err != nil || got != want {
			t.Errorf("%q: %q, %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "https://192.168.0.10", "http://u:p@192.168.0.10", "http://192.168.0.10/api", "http://192.168.0.10?x=1", "ftp://h", "http://", "http://192.168.82.1,http://192.168.0.10"} {
		if got, err := wicanAddress(bad); err == nil {
			t.Errorf("%q accepted as %q", bad, got)
		}
	}
}

// fakeWiCAN answers the script engine's read-only routes from a status the
// test sets, and records what else it was asked.
type fakeWiCAN struct {
	mu       sync.Mutex
	scripts  wicanjob.Scripts
	status   map[string]any
	noFlash  bool
	released bool
	runCode  int // the answer to /api/scripts/run (0: 404)
	runs     int
	id       string // /api/info's device_id
}

func (f *fakeWiCAN) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.URL.Path {
	case "/api/info":
		json.NewEncoder(w).Encode(map[string]any{"model": "WiCAN Pro", "device_id": f.id})
	case "/api/scripts":
		json.NewEncoder(w).Encode(map[string]any{"scripts": []string{}, "enabled": f.scripts.Enabled, "busy": f.scripts.Busy, "max_runtime_ms": f.scripts.MaxRuntimeMS})
	case "/api/scripts/status":
		if f.noFlash {
			http.NotFound(w, r)
			return
		}
		json.NewEncoder(w).Encode(f.status)
	case "/api/scripts/release":
		f.released = true
		f.status["lock"] = "idle"
		json.NewEncoder(w).Encode(map[string]any{"ok": true})
	case "/api/scripts/run":
		f.runs++
		code := f.runCode
		if code == 0 {
			code = http.StatusNotFound
		}
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(map[string]any{"error": "no such script"})
	default:
		http.NotFound(w, r)
	}
}

func newFake(t *testing.T) (*fakeWiCAN, string) {
	f := &fakeWiCAN{id: "0123456789ab", scripts: wicanjob.Scripts{Enabled: true, MaxRuntimeMS: 600000},
		status: map[string]any{"lock": "idle", "running": false, "run": 3, "next": 9, "allow_reflash": true, "ecu_state": "untouched"}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, srv.URL
}

func wicanStatus(t *testing.T, h *backend, device string) map[string]any {
	t.Helper()
	rec := call(t, h, "GET", "/api/wican/status?device="+url.QueryEscape(device)+"&token="+h.token, "", "", 200)
	var out map[string]any
	json.Unmarshal(rec.Body.Bytes(), &out)
	return out
}

// The route panel says what keeps a write from starting, in the CLI's words.
func TestWiCANStatusReportsProblems(t *testing.T) {
	h := writeBackend(t)
	f, base := newFake(t)
	if s := wicanStatus(t, h, base); s["problem"] != "" || s["flash"] != true || s["lock"] != "idle" {
		t.Fatalf("ready WiCAN: %v", s)
	}
	f.status["allow_reflash"] = false
	if s := wicanStatus(t, h, base); !strings.Contains(s["problem"].(string), "Allow reflash") {
		t.Fatalf("reflash off: %v", s)
	}
	f.status["allow_reflash"] = true
	f.scripts.MaxRuntimeMS = 120000
	if s := wicanStatus(t, h, base); !strings.Contains(s["problem"].(string), "max runtime") || !strings.Contains(s["dry_problem"].(string), "max runtime") {
		t.Fatalf("short runtime: %v", s)
	}
	f.scripts.MaxRuntimeMS = 600000
	f.status["lock"] = "failed"
	if s := wicanStatus(t, h, base); !strings.Contains(s["problem"].(string), "flash lock") {
		t.Fatalf("held lock: %v", s)
	}
	f.noFlash = true
	if s := wicanStatus(t, h, base); s["reachable"] != true || !strings.Contains(s["problem"].(string), "no flash support") {
		t.Fatalf("old firmware: %v", s)
	}
	if s := wicanStatus(t, h, "http://127.0.0.1:1"); s["reachable"] != false || s["problem"] == "" {
		t.Fatalf("unreachable: %v", s)
	}
	call(t, h, "GET", "/api/wican/status?device=https%3A%2F%2Fx&token="+h.token, "", "", 400)
	call(t, h, "GET", "/api/wican/status?device=x", "", "", 403)
}

// A BIN goes to the WiCAN as ProgramBIN writes it; an image the writer would
// refuse is refused before anything starts.
func TestWiCANRouteTakesBIN(t *testing.T) {
	h := writeBackend(t)
	_, base := newFake(t)
	job := startRun(t, h, "/api/write?verify=0&route=wican&device="+url.QueryEscape(base), programFixture(t))
	if job.wican == nil || !job.wican.bin {
		t.Fatal("not a WiCAN BIN job")
	}
	waitEvent(t, job, "error") // the fake WiCAN runs no identify
	bad := programFixture(t)
	bad[0x40000] ^= 1 // checksums no longer match
	call(t, h, "POST", "/api/write?verify=0&route=wican&device="+url.QueryEscape(base), string(bad), h.token, 400)
	call(t, h, "POST", "/api/write?route=wican&module=transmission&device=&verify=0"+url.QueryEscape(base), string(programFixture(t)), h.token, 400)
}

// A record left by a WiCAN write blocks every other write until it is dealt with.
func TestWiCANRecordBlocksWrites(t *testing.T) {
	h := writeBackend(t)
	f, base := newFake(t)
	if err := h.saveWiCAN(&wicanRecord{Device: base, Script: "/sd/yotaflash/x/toyota_gen2.be", Params: map[string]any{"parts": "transmission"},
		Outcome: "check-tcm", Held: true}); err != nil {
		t.Fatal(err)
	}
	call(t, h, "POST", "/api/write?transport=sim%3A%2F%2F&verify=0", string(programFixture(t)), h.token, 409)
	var s struct{ WiCAN *wicanRecord }
	json.Unmarshal(call(t, h, "GET", "/api/write/status?token="+h.token, "", "", 200).Body.Bytes(), &s)
	if s.WiCAN == nil || s.WiCAN.Outcome != "check-tcm" {
		t.Fatalf("status: %+v", s.WiCAN)
	}
	// forget needs an idle lock; release needs a held one
	f.status["lock"] = "failed"
	call(t, h, "POST", "/api/wican/forget", "", h.token, 409)
	call(t, h, "POST", "/api/wican/release", "", h.token, 200)
	if !f.released {
		t.Fatal("the WiCAN was not asked to release")
	}
	if rec, _ := h.wicanPending(); rec != nil {
		t.Fatal("the record outlived the release")
	}
	call(t, h, "POST", "/api/wican/release", "", h.token, 409)
}

// halfWrittenRecord saves a two-part write's record that the script left with
// the engine half-written, on the fake WiCAN at base.
func halfWrittenRecord(t *testing.T, h *backend, base string, outcome, part string) {
	t.Helper()
	if err := h.saveWiCAN(&wicanRecord{Device: base, Script: "/sd/yotaflash/x/toyota_gen2.be", Run: 3, Since: 5,
		Params: map[string]any{"mode": "write", "parts": "transmission,engine"}, Outcome: outcome, Part: part, Held: true,
		Changes: []wicanChange{{Module: "transmission", Installed: "89665-04072-", Target: "89665-04072-"}, {Module: "engine", Installed: "89663-04B33-", Target: "89663-04B33-"}}}); err != nil {
		t.Fatal(err)
	}
}

// Recovery rewrites the part the script named, never a pick: recovering the
// verified TCM would drop the record of the half-written engine.
func TestWiCANRecoverIsThePartTheScriptNamed(t *testing.T) {
	h := writeBackend(t)
	f, base := newFake(t)
	f.status["lock"], f.status["ecu_state"] = "failed", "loader"
	halfWrittenRecord(t, h, base, "recover", "engine")
	call(t, h, "POST", "/api/recover?route=wican&powered=still-powered&part=transmission", "", h.token, 409)
	halfWrittenRecord(t, h, base, "lost", "")
	call(t, h, "POST", "/api/recover?route=wican&powered=still-powered", "", h.token, 409)
	if f.runs != 0 {
		t.Fatal("a run was posted")
	}
}

// A recovery the WiCAN refuses keeps the record of the half-written part.
func TestWiCANRefusedRecoveryKeepsTheRecord(t *testing.T) {
	h := writeBackend(t)
	f, base := newFake(t)
	f.status["lock"], f.status["ecu_state"] = "failed", "loader"
	halfWrittenRecord(t, h, base, "recover", "engine")
	job := startRun(t, h, "/api/recover?route=wican&powered=still-powered", nil)
	if c := waitEvent(t, job, "confirm"); c["module"] != "engine" {
		t.Fatalf("confirm: %v", c)
	}
	confirmRun(t, h, job, recoverPhrase)
	e := waitEvent(t, job, "error")
	if e["recoverable"] != true || !strings.Contains(e["msg"].(string), "still half-written") {
		t.Fatalf("refused recovery: %v", e)
	}
	rec, _ := h.wicanPending()
	if rec == nil || rec.Outcome != "recover" || rec.Part != "engine" {
		t.Fatalf("record after a refused recovery: %+v", rec)
	}
}

// A run that ended while nobody followed it is read back before anything is
// offered: a verified TCM whose 65 went unanswered is then never recovered.
func TestWiCANFollowReadsAnEndedRun(t *testing.T) {
	h := writeBackend(t)
	f, base := newFake(t)
	f.status["lock"], f.status["ecu_state"], f.status["run"] = "failed", "unknown", 3
	f.status["result"] = map[string]any{"run": 3, "ok": false, "error": "toyota_error: the TCM is written"}
	f.status["log"] = []map[string]any{{"n": 6, "msg": "TCM: written and verified"}, {"n": 7, "msg": "next: check-tcm"}, {"n": 8, "msg": "error: the TCM is written and verified, but 65 went unanswered"}}
	halfWrittenRecord(t, h, base, "lost", "")
	// release waits until the record knows how the run ended
	call(t, h, "POST", "/api/wican/release", "", h.token, 409)
	var out struct {
		Ended   bool
		Outcome string
	}
	json.Unmarshal(call(t, h, "POST", "/api/wican/follow", "", h.token, 200).Body.Bytes(), &out)
	if !out.Ended || out.Outcome != "check-tcm" {
		t.Fatalf("follow: %+v", out)
	}
	rec, _ := h.wicanPending()
	if rec == nil || rec.Outcome != "check-tcm" {
		t.Fatalf("record: %+v", rec)
	}
	call(t, h, "POST", "/api/recover?route=wican&powered=still-powered", "", h.token, 409)
	call(t, h, "POST", "/api/wican/release", "", h.token, 200)
}

// Release and forget keep a half-written part's record.
func TestWiCANReleaseKeepsAHalfWrittenRecord(t *testing.T) {
	h := writeBackend(t)
	f, base := newFake(t)
	f.status["lock"], f.status["ecu_state"] = "failed", "loader"
	halfWrittenRecord(t, h, base, "recover", "engine")
	call(t, h, "POST", "/api/wican/release", "", h.token, 409)
	f.status["lock"] = "idle" // released with the CLI
	call(t, h, "POST", "/api/wican/forget", "", h.token, 409)
	call(t, h, "POST", "/api/wican/forget?force=1", "", h.token, 200)
}

// The banner recovers only a part the script left half-written, or a run this
// computer lost track of: never a verified TCM whose 65 went unanswered.
func TestWiCANRecoverNeedsAHalfWrittenPart(t *testing.T) {
	h := writeBackend(t)
	f, base := newFake(t)
	f.status["lock"] = "failed"
	for _, outcome := range []string{"check-tcm", "inspect", "power-cycle", "late-stop"} {
		if err := h.saveWiCAN(&wicanRecord{Device: base, Script: "/sd/yotaflash/x/toyota_gen2.be",
			Params: map[string]any{"parts": "transmission"}, Outcome: outcome, Held: true}); err != nil {
			t.Fatal(err)
		}
		call(t, h, "POST", "/api/recover?route=wican&powered=still-powered", "", h.token, 409)
	}
	call(t, h, "POST", "/api/recover?route=wican&powered=maybe", "", h.token, 400)
}

func TestWiCANMessages(t *testing.T) {
	cases := []struct {
		res       wicanjob.Result
		dry       bool
		want, not string
	}{
		{wicanjob.Result{OK: true, Lock: "idle"}, false, "Power-cycle the ECM to start it", "release"},
		{wicanjob.Result{OK: true, Lock: "idle"}, true, "nothing was erased", "start it"},
		{wicanjob.Result{Lock: "failed", ECU: "loader", Log: []string{"next: recover engine", "error: cut"}}, false, "The engine is half-written (cut)", "release"},
		{wicanjob.Result{Lock: "failed", Log: []string{"next: check-tcm"}}, false, "Do not recover", "Recover in the banner"},
		{wicanjob.Result{Lock: "failed", ECU: "untouched", Log: []string{"next: power-cycle"}}, false, "release the WiCAN's lock", "half-written ("},
		{wicanjob.Result{Lock: "idle", ECU: "untouched", Error: "toyota_error: refused the arm"}, false, "Nothing was erased", "release"},
	}
	for _, c := range cases {
		got := wicanMessage(wicanjob.Advise(c.res), c.res, c.dry, false, false)
		if !strings.Contains(got, c.want) || strings.Contains(got, c.not) {
			t.Errorf("%+v: %q", c.res, got)
		}
	}
	for phase, key := range map[string]string{"arm": "arming", "TCM: write": "flash_started", "engine: verify": "verifying", "engine: verify blocks": "verifying", "end": "finalizing",
		"TCM: waiting for the loader (keep the ECM powered)": "waiting", "identify": "onwican", "engine: load records": "onwican"} {
		if got, _ := wicanPhase(phase, false); got != key {
			t.Errorf("%q: %q, want %q", phase, got, key)
		}
	}
}

func TestWiCANBlockReports(t *testing.T) {
	reports := wicanBlockReports([]string{
		"blocktotal engine 4",
		"blockdiff engine 0 MDME",
		"blocktotal transmission 2",
		"blockdiff transmission 0 MM",
	})
	if len(reports) != 2 || reports[0].Module != "engine" || reports[1].Module != "transmission" {
		t.Fatalf("reports: %+v", reports)
	}
	if reports[0].Records != 4 || len(reports[0].Blocks) != 4 {
		t.Fatalf("engine report: %+v", reports[0])
	}
	want := []string{"match", "different", "match", "error"}
	for i, block := range reports[0].Blocks {
		if block.Page != i || block.Offset != i*firmware.PageSize || block.Bytes != firmware.PageSize || block.Status != want[i] {
			t.Fatalf("engine block %d: %+v", i, block)
		}
	}
	if reports[0].Blocks[3].Error == "" || reports[1].Records != 2 || len(reports[1].Blocks) != 2 {
		t.Fatalf("report details: %+v", reports)
	}
}

// ---- end to end, through the virtual WiCAN (wican-flash-sim) ----------------

// wicanBench is a backend whose sim:// vehicle already runs T-0022-20's
// destinations, served by the virtual WiCAN.
func wicanBench(t *testing.T) (*backend, []byte) {
	t.Helper()
	sim := os.Getenv("YOTAFLASH_WICAN_SIM")
	if sim == "" {
		t.Skip("set YOTAFLASH_WICAN_SIM to a wican-flash-sim built by wican/sim/build.sh")
	}
	data, err := os.ReadFile("../cuw/T-0022-20 - 04B33.cuw")
	if err != nil {
		t.Skip("cuw/T-0022-20 - 04B33.cuw is not here")
	}
	u, err := ecu.CheckCUW(data)
	if err != nil {
		t.Fatal(err)
	}
	h := writeBackend(t)
	h.wicanSim = sim
	t.Cleanup(h.closeVirtualWiCAN)
	engine, _ := u.Part("engine")
	tcm, _ := u.Part("transmission")
	h.mu.Lock()
	h.vehicleLocked()
	h.simFlash, h.simGearbox = bytes.Clone(engine.Image.Data), bytes.Clone(tcm.Image.Data)
	h.mu.Unlock()
	return h, data
}

// waitFor waits up to a minute for an event of kind: a run on the virtual
// WiCAN takes some seconds.
func waitFor(t *testing.T, job *writeJob, kind string) event {
	t.Helper()
	deadline := time.After(time.Minute)
	for {
		job.mu.Lock()
		events := append([]event(nil), job.events...)
		changes := job.changes
		job.mu.Unlock()
		for _, e := range events {
			if e["type"] == kind {
				return e
			}
		}
		for _, e := range events {
			if e["type"] == "error" || e["type"] == "done" {
				t.Fatalf("ended without a %q event: %v", kind, e)
			}
		}
		select {
		case <-changes:
		case <-deadline:
			t.Fatalf("no %q event; got %v", kind, events)
		}
	}
}

func eventLog(job *writeJob) string {
	job.mu.Lock()
	defer job.mu.Unlock()
	var lines []string
	for _, e := range job.events {
		if m, ok := e["msg"].(string); ok {
			lines = append(lines, m)
		}
	}
	return strings.Join(lines, "\n")
}

func TestIntegrationWiCANWrite(t *testing.T) {
	h, data := wicanBench(t)
	job := startRun(t, h, "/api/write?route=wican&device=virtual&module=transmission&verify=0", data)
	confirm := waitFor(t, job, "confirm")
	if confirm["wican"] != true || confirm["from"] != "89665-04072-" || confirm["calibration"] != "89665-04072-" || confirm["module"] != "transmission" {
		t.Fatalf("confirm: %v", confirm)
	}
	if rec, _ := h.wicanPending(); rec != nil {
		t.Fatal("a record before the hold")
	}
	confirmRun(t, h, job, writePhrase)
	done := waitFor(t, job, "done")
	if !strings.Contains(done["msg"].(string), "Power-cycle the ECM to start it") {
		t.Fatalf("done: %v", done)
	}
	log := eventLog(job)
	for _, want := range []string{"installed 89665-04072-", "Uploading /sd/yotaflash/", "transmission.yfr", "TCM: written and verified", "done: TCM written"} {
		if !strings.Contains(log, want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}
	waitFor(t, job, "progress")
	if rec, _ := h.wicanPending(); rec != nil {
		t.Fatalf("the record outlived a finished write: %+v", rec)
	}
	if op := h.operation(); op != "" {
		t.Fatalf("still busy: %s", op)
	}
}

func TestIntegrationWiCANDryRun(t *testing.T) {
	h, data := wicanBench(t)
	job := startRun(t, h, "/api/write?route=wican&device=virtual&module=transmission&dry=1", data)
	done := waitFor(t, job, "done")
	if !strings.Contains(done["msg"].(string), "nothing was erased") {
		t.Fatalf("done: %v", done)
	}
	reports, ok := done["reports"].([]ecu.ThroughputReport)
	if !ok || len(reports) != 1 || reports[0].Module != ecu.Transmission.Name || reports[0].Records != 0x140000/firmware.PageSize || len(reports[0].Blocks) != reports[0].Records {
		t.Fatalf("detailed WiCAN report: %#v", done["reports"])
	}
	for _, block := range reports[0].Blocks {
		if block.Status != "match" || block.Bytes != firmware.PageSize {
			t.Fatalf("unexpected detailed block: %+v", block)
		}
	}
	job.mu.Lock()
	for _, e := range job.events {
		if e["type"] == "confirm" {
			t.Error("a dry run asked for the hold")
		}
	}
	job.mu.Unlock()
	if strings.Contains(eventLog(job), "TCM: erasing") {
		t.Fatalf("the dry run erased:\n%s", eventLog(job))
	}
}

// Aborting at the hold stops before anything is staged or committed.
func TestIntegrationWiCANAbortAtHold(t *testing.T) {
	h, data := wicanBench(t)
	job := startRun(t, h, "/api/write?route=wican&device=virtual&module=transmission&verify=0", data)
	waitFor(t, job, "confirm")
	call(t, h, "POST", "/api/write/abort?job="+job.id, "", h.token, 200)
	e := waitFor(t, job, "error")
	if e["outcome"] != "nothing" || e["recoverable"] != false {
		t.Fatalf("abort: %v", e)
	}
	if rec, _ := h.wicanPending(); rec != nil {
		t.Fatal("an aborted write left a record")
	}
}

// tcmCut drops the TCM loader's frames after its 50th status poll, while on.
type tcmCut struct {
	ecu.Link
	mu    sync.Mutex
	on    bool
	polls int
}

func (c *tcmCut) Send(f ecu.Frame) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if f.ID == 3 && len(f.Data) > 1 && f.Data[0]>>4 == 0 && f.Data[1] == 0x50 {
		c.polls++
	}
	if c.on && c.polls > 50 && f.ID == 3 {
		return nil
	}
	return c.Link.Send(f)
}

func (c *tcmCut) Unwrap() ecu.Link { return c.Link }

// A write cut after the erase leaves the TCM half-written: the WiCAN tries
// again in the same power cycle, then the banner's record recovers it.
func TestIntegrationWiCANInterruptedRecovers(t *testing.T) {
	h, data := wicanBench(t)
	cut := &tcmCut{on: true}
	h.wicanWrap = func(l ecu.Link) ecu.Link { cut.Link = l; return cut }
	job := startRun(t, h, "/api/write?route=wican&device=virtual&module=transmission&verify=0", data)
	waitFor(t, job, "confirm")
	confirmRun(t, h, job, writePhrase)
	e := waitFor(t, job, "error")
	if e["outcome"] != "recover" || e["part"] != "transmission" || e["recoverable"] != true || !strings.Contains(e["msg"].(string), "half-written") {
		t.Fatalf("cut write: %v\n%s", e, eventLog(job))
	}
	rec, _ := h.wicanPending()
	if rec == nil || rec.Outcome != "recover" || rec.Part != "transmission" || rec.Run == 0 {
		t.Fatalf("record: %+v", rec)
	}
	if s := wicanStatus(t, h, "virtual"); s["lock"] != "failed" {
		t.Fatalf("WiCAN: %v", s)
	}
	// another write waits for the recovery
	call(t, h, "POST", "/api/write?route=wican&device=virtual&module=transmission&verify=0", string(data), h.token, 409)
	cut.mu.Lock()
	cut.on = false
	cut.mu.Unlock()
	job = startRun(t, h, "/api/recover?route=wican&powered=still-powered", nil)
	c := waitFor(t, job, "confirm")
	if c["phrase"] != recoverPhrase || c["recover"] != true || c["module"] != "transmission" {
		t.Fatalf("recovery confirm: %v", c)
	}
	confirmRun(t, h, job, recoverPhrase)
	done := waitFor(t, job, "done")
	if !strings.Contains(done["msg"].(string), "recovered") {
		t.Fatalf("recovery: %v\n%s", done, eventLog(job))
	}
	if !strings.Contains(eventLog(job), "→ still-powered") {
		t.Fatalf("the script's question was not answered:\n%s", eventLog(job))
	}
	if rec, _ := h.wicanPending(); rec != nil {
		t.Fatalf("the record outlived the recovery: %+v", rec)
	}
	if s := wicanStatus(t, h, "virtual"); s["lock"] != "idle" {
		t.Fatalf("WiCAN after the recovery: %v", s)
	}
}

// Stop on the WiCAN before the commit ends the run with nothing erased.
func TestIntegrationWiCANStop(t *testing.T) {
	h, data := wicanBench(t)
	h.simPacing = true // slow the virtual WiCAN so Stop lands mid-run
	job := startRun(t, h, "/api/write?route=wican&device=virtual&module=transmission&dry=1", data)
	deadline := time.Now().Add(30 * time.Second)
	for {
		job.mu.Lock()
		run := job.wican.run
		job.mu.Unlock()
		if run != 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the run never started:\n%s", eventLog(job))
		}
		time.Sleep(50 * time.Millisecond)
	}
	var out struct {
		OK             bool
		AbortRequested bool `json:"abort_requested"`
	}
	json.Unmarshal(call(t, h, "POST", "/api/write/stop?job="+job.id, "", h.token, 200).Body.Bytes(), &out)
	if !out.OK || out.AbortRequested {
		t.Fatalf("stop: %+v", out)
	}
	e := waitFor(t, job, "error")
	if e["outcome"] != "nothing" {
		t.Fatalf("stopped run: %v\n%s", e, eventLog(job))
	}
}

// Stop pressed before the run started (here at the hold) keeps it from
// starting: nothing is staged as a run, nothing erased.
func TestIntegrationWiCANStopBeforeTheRun(t *testing.T) {
	h, data := wicanBench(t)
	job := startRun(t, h, "/api/write?route=wican&device=virtual&module=transmission&verify=0", data)
	waitFor(t, job, "confirm")
	before := wicanStatus(t, h, "virtual")["run"]
	var out struct{ OK bool }
	json.Unmarshal(call(t, h, "POST", "/api/write/stop?job="+job.id, "", h.token, 200).Body.Bytes(), &out)
	e := waitFor(t, job, "error")
	if !out.OK || e["outcome"] != "nothing" {
		t.Fatalf("stop: %+v %v", out, e)
	}
	if after := wicanStatus(t, h, "virtual")["run"]; after != before {
		t.Fatalf("a run started after Stop: %v -> %v", before, after)
	}
	if rec, _ := h.wicanPending(); rec != nil {
		t.Fatalf("record: %+v", rec)
	}
}

// tunedImage changes a byte of a map area and corrects the checksums: a tune
// of the same calibration.
func tunedImage(t *testing.T, image []byte) []byte {
	t.Helper()
	out := bytes.Clone(image)
	out[0x40000] ^= 1
	profile, err := firmware.Lookup(out)
	if err != nil {
		t.Fatal(err)
	}
	fixed, err := firmware.Fix(out, profile)
	if err != nil {
		t.Fatal(err)
	}
	return fixed
}

// A tuned engine BIN written on the virtual WiCAN: ProgramBIN's sequence, the
// finalizer, and sim:// holds the tune afterwards.
func TestIntegrationWiCANBINWrite(t *testing.T) {
	h, _ := wicanBench(t)
	h.mu.Lock()
	tune := tunedImage(t, h.simFlash)
	h.mu.Unlock()
	job := startRun(t, h, "/api/write?route=wican&device=virtual&verify=0", tune)
	c := waitFor(t, job, "confirm")
	if c["module"] != "engine" || c["from"] != "89663-04B33-" || c["calibration"] != "89663-04B33-" {
		t.Fatalf("confirm: %v", c)
	}
	confirmRun(t, h, job, writePhrase)
	done := waitFor(t, job, "done")
	if !strings.Contains(done["msg"].(string), "finalizer (55)") {
		t.Fatalf("done: %v\n%s", done, eventLog(job))
	}
	for _, want := range []string{"BIN 89663-04B33-", "engine: written and finalized"} {
		if !strings.Contains(eventLog(job), want) {
			t.Errorf("log lacks %q", want)
		}
	}
	if !bytes.Equal(h.virtualImage(), tune) {
		t.Fatal("sim:// does not hold the tune")
	}
	if rec, _ := h.wicanPending(); rec != nil {
		t.Fatalf("record: %+v", rec)
	}
}

// A BIN dry run on the WiCAN: the loader compares, nothing is erased.
func TestIntegrationWiCANBINDryRun(t *testing.T) {
	h, _ := wicanBench(t)
	h.mu.Lock()
	installed := bytes.Clone(h.simFlash)
	h.mu.Unlock()
	job := startRun(t, h, "/api/write?route=wican&device=virtual&dry=1", installed)
	done := waitFor(t, job, "done")
	if !strings.Contains(done["msg"].(string), "nothing was erased") {
		t.Fatalf("dry run: %v\n%s", done, eventLog(job))
	}
	if !bytes.Equal(h.virtualImage(), installed) {
		t.Fatal("the dry run changed sim://")
	}
}

// A dry run of a tune finds the flash different (02), as it should, and says
// the path works; nothing is erased.
func TestIntegrationWiCANBINDryRunOfATune(t *testing.T) {
	h, _ := wicanBench(t)
	h.mu.Lock()
	installed := bytes.Clone(h.simFlash)
	h.mu.Unlock()
	job := startRun(t, h, "/api/write?route=wican&device=virtual&dry=1", tunedImage(t, installed))
	done := waitFor(t, job, "done")
	if !strings.Contains(done["msg"].(string), "differs from this image (02)") {
		t.Fatalf("dry run of a tune: %v\n%s", done, eventLog(job))
	}
	if !bytes.Equal(h.virtualImage(), installed) {
		t.Fatal("the dry run changed sim://")
	}
}

// A read with the WiCAN Pro picked runs on the (virtual) WiCAN: the image is
// read into its card, downloaded and served as the read's result.
func TestIntegrationWiCANRead(t *testing.T) {
	h, _ := wicanBench(t)
	for _, c := range []struct {
		module, label, part string
		image               func() []byte
	}{
		{"engine", "engine ECM", "89663-04B33-", h.virtualImage},
		{"transmission", "transmission (TCM)", "89665-04072-", h.gearboxImage},
	} {
		want := c.image()
		rec := call(t, h, "POST", "/api/read", `{"transport":"sim://","size":"Auto","module":"`+c.module+`","device":"virtual"}`, h.token, 202)
		var job struct{ Job string }
		if err := json.Unmarshal(rec.Body.Bytes(), &job); err != nil {
			t.Fatal(err)
		}
		// the stream request gives up after 5 s: let the read end first
		for deadline := time.Now().Add(time.Minute); !h.job(job.Job).finished(); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("the %s read did not end", c.module)
			}
		}
		query := "?job=" + url.QueryEscape(job.Job) + "&token=" + url.QueryEscape(h.token)
		sse := call(t, h, "GET", "/api/read/stream"+query, "", "", 200).Body.String()
		if !strings.Contains(sse, "Reading the "+c.label+" on the WiCAN Pro at 127.0.0.1:") || !strings.Contains(sse, `"type":"progress"`) ||
			!strings.Contains(sse, fmt.Sprintf("%x", sha256.Sum256(want))) {
			t.Fatalf("%s read events: ...%s", c.module, sse[max(0, len(sse)-1500):])
		}
		result := call(t, h, "GET", "/api/read/download"+query, "", "", 200)
		named := regexp.MustCompile(`_` + c.part + `\d{8}-\d{6}\.bin$`)
		if !bytes.Equal(result.Body.Bytes(), want) || !named.MatchString(result.Header().Get("Content-Disposition")) {
			t.Fatalf("%s dump bytes or name differ: %q", c.module, result.Header().Get("Content-Disposition"))
		}
	}
	if op := h.operation(); op != "" {
		t.Fatalf("still busy: %s", op)
	}
}

// readHold stands a virtual WiCAN read still at its first 23 request until
// released.
type readHold struct {
	ecu.Link
	once    sync.Once
	held    chan struct{}
	release chan struct{}
}

func newReadHold() *readHold {
	return &readHold{held: make(chan struct{}), release: make(chan struct{})}
}

func (r *readHold) Send(f ecu.Frame) error {
	if f.ID == 0x700 && len(f.Data) >= 3 && f.Data[0] == 0x10 && f.Data[2] == 0x23 {
		r.once.Do(func() {
			close(r.held)
			<-r.release
		})
	}
	return r.Link.Send(f)
}

func (r *readHold) Unwrap() ecu.Link { return r.Link }

// readJobOf decodes a 202's job id.
func readJobOf(t *testing.T, body []byte) string {
	t.Helper()
	var job struct{ Job string }
	if err := json.Unmarshal(body, &job); err != nil || job.Job == "" {
		t.Fatalf("no job: %s", body)
	}
	return job.Job
}

func waitReadEnd(t *testing.T, h *backend, id string) {
	t.Helper()
	for deadline := time.Now().Add(time.Minute); !h.job(id).finished(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the read did not end")
		}
	}
}

// A reloaded page finds the read the server runs, with its device and module,
// and still finds it once it ended until a page saw its end.
func TestIntegrationWiCANReadReattach(t *testing.T) {
	h, _ := wicanBench(t)
	hold := newReadHold()
	h.wicanWrap = func(l ecu.Link) ecu.Link { hold.Link = l; return hold }
	id := readJobOf(t, call(t, h, "POST", "/api/read", `{"transport":"sim://","size":"Auto","module":"engine","device":"virtual"}`, h.token, 202).Body.Bytes())
	<-hold.held
	var s struct {
		Active *struct {
			Job, Device, Module, Transport string
			Done                           bool
		}
	}
	status := func() {
		s.Active = nil
		if err := json.Unmarshal(call(t, h, "GET", "/api/read/status?token="+url.QueryEscape(h.token), "", "", 200).Body.Bytes(), &s); err != nil {
			t.Fatal(err)
		}
	}
	status()
	if s.Active == nil || s.Active.Job != id || s.Active.Device != "virtual" || s.Active.Module != "engine" || s.Active.Transport != "sim://" || s.Active.Done {
		t.Fatalf("while reading: %+v", s.Active)
	}
	if w := wicanStatus(t, h, "virtual"); w["reading"] != "engine" {
		t.Fatalf("the WiCAN's status: %v", w)
	}
	close(hold.release)
	waitReadEnd(t, h, id)
	status()
	if s.Active == nil || !s.Active.Done {
		t.Fatalf("an unseen end: %+v", s.Active)
	}
	call(t, h, "GET", "/api/read/stream?job="+id+"&token="+url.QueryEscape(h.token), "", "", 200)
	status()
	if s.Active != nil {
		t.Fatalf("after a page saw the end: %+v", s.Active)
	}
}

// A read the server did not start (the CLI's, or one from before a restart)
// is taken over from the WiCAN, and its image served as the read's.
func TestIntegrationWiCANReadTakeOver(t *testing.T) {
	h, _ := wicanBench(t)
	call(t, h, "POST", "/api/read/follow?device=virtual", "", h.token, 409) // nothing runs
	hold := newReadHold()
	h.wicanWrap = func(l ecu.Link) ecu.Link { hold.Link = l; return hold }
	if _, err := h.wicanReadClient("virtual"); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	c := wicanjob.NewClient(h.wicanURL)
	h.mu.Unlock()
	done := make(chan error, 1)
	go func() {
		_, err := wicanjob.Read(context.Background(), c, "/sd/yotaflash/cli", ecu.Engine, 0, nil, nil)
		done <- err
	}()
	<-hold.held
	id := readJobOf(t, call(t, h, "POST", "/api/read/follow?device=virtual", "", h.token, 202).Body.Bytes())
	close(hold.release)
	waitReadEnd(t, h, id)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	sse := call(t, h, "GET", "/api/read/stream?job="+id+"&token="+url.QueryEscape(h.token), "", "", 200).Body.String()
	want := h.virtualImage()
	if !strings.Contains(sse, "Following run") || !strings.Contains(sse, fmt.Sprintf("%x", sha256.Sum256(want))) {
		t.Fatalf("take-over events: ...%s", sse[max(0, len(sse)-1500):])
	}
	got := call(t, h, "GET", "/api/read/download?job="+id+"&token="+url.QueryEscape(h.token), "", "", 200).Body.Bytes()
	if !bytes.Equal(got, want) {
		t.Fatal("the image differs")
	}
}

// A full CUW dry run closes both loaders without a power-cycle prompt or erase.
func TestWiCANDryRunBothParts(t *testing.T) {
	h, data := wicanBench(t)
	job := startRun(t, h, "/api/write?route=wican&device=virtual&dry=1", data)
	waitFor(t, job, "done")
	job.mu.Lock()
	for _, e := range job.events {
		if e["type"] == "prompt" || e["type"] == "confirm" {
			t.Errorf("dry run asked for input: %v", e)
		}
	}
	job.mu.Unlock()
	if strings.Contains(eventLog(job), "erasing") {
		t.Fatal("dry run erased")
	}
}

// Reattaching an older combined job cannot turn a dry run into a write.
func TestWiCANLegacyDryRunEndsWithoutWriteHold(t *testing.T) {
	h := writeBackend(t)
	job := h.newWiCANJob(nil, "virtual", false, false, true)
	defer job.cancel()
	answer, err := h.wicanRunPrompt(job.wican.ctx, job, &wicanRecord{}, wicanjob.DryRunReady, "write,cancel")
	if err != nil || answer != "cancel" {
		t.Fatalf("answer %q, %v", answer, err)
	}
	for _, e := range job.events {
		if e["type"] == "confirm" || e["type"] == "prompt" {
			t.Fatalf("legacy dry run offered writing: %v", e)
		}
	}
}
