package wicanjob

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bachajon/YotaFlash/internal/ecu"
)

// These tests serve a Virtual through httptest and drive it with the real
// Client: the script runs in wican-flash-sim against a VirtualProgram, as in
// sim_test.go, and the lock, Stop and prompt rules are the device's.

// benchLink is the bus a Virtual's runs share with the test. Every call holds
// mu, so the test reads the VirtualProgram safely between runs.
type benchLink struct {
	mu   sync.Mutex
	v    *ecu.VirtualProgram
	sent []ecu.Frame
	// hold keeps the first frame it matches waiting until release is closed,
	// signalling held: the run stands still at a known point.
	hold    func(ecu.Frame) bool
	held    chan struct{}
	release chan struct{}
	// cut loses the tool's frames from the cut-th after its erase (42) to
	// the loader on tx; 0: none.
	cut, tx int
	erased  bool
	n       int
}

func newBenchLink(v *ecu.VirtualProgram) *benchLink { return &benchLink{v: v} }

// singleFrame reports a single frame to id whose payload starts with prefix.
func singleFrame(f ecu.Frame, id uint16, prefix ...byte) bool {
	d := f.Data
	return f.ID == id && len(d) > len(prefix) && d[0]>>4 == 0 && bytes.HasPrefix(d[1:], prefix)
}

func (b *benchLink) Send(f ecu.Frame) error {
	b.mu.Lock()
	if b.hold != nil && b.hold(f) {
		b.hold = nil
		held, release := b.held, b.release
		b.mu.Unlock()
		close(held)
		<-release
		b.mu.Lock()
	}
	defer b.mu.Unlock()
	b.sent = append(b.sent, ecu.Frame{ID: f.ID, Data: bytes.Clone(f.Data)})
	if b.cut > 0 {
		if !b.erased && singleFrame(f, uint16(b.tx), 0x42) {
			b.erased = true
		} else if b.erased {
			if b.n++; b.n >= b.cut {
				return nil
			}
		}
	}
	return b.v.Send(f)
}

func (b *benchLink) Receive(d time.Time) (ecu.Frame, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.v.Receive(d)
}

func (*benchLink) Close() error { return nil }

// holdAt makes the run wait at the first frame match takes; the returned
// channel closes when it waits there, and free lets it go on.
func (b *benchLink) holdAt(match func(ecu.Frame) bool) (held <-chan struct{}, free func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.hold, b.held, b.release = match, make(chan struct{}), make(chan struct{})
	var once sync.Once
	release := b.release
	return b.held, func() { once.Do(func() { close(release) }) }
}

// cutAfterErase loses the tool's frames from the n-th after the erase to the
// loader on tx (3 for the TCM); 0 lifts the cut.
func (b *benchLink) cutAfterErase(tx, n int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.cut, b.tx, b.erased, b.n = n, tx, false, 0
}

// count is the number of single frames the tool sent to id with this payload prefix.
func (b *benchLink) count(id uint16, prefix ...byte) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := 0
	for _, f := range b.sent {
		if singleFrame(f, id, prefix...) {
			n++
		}
	}
	return n
}

func (b *benchLink) gearbox() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return bytes.Clone(b.v.Gearbox())
}

// virtualWiCAN serves a Virtual on b and returns it with a Client for it.
func virtualWiCAN(t *testing.T, b *benchLink) (*Virtual, *Client) {
	t.Helper()
	v, err := NewVirtual(simPath(t), func() ecu.Link { return b })
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(v)
	t.Cleanup(func() {
		srv.Close()
		if err := v.Close(); err != nil {
			t.Error(err)
		}
	})
	return v, NewClient(srv.URL)
}

// tcmUpdate is T-0022-20's transmission part, and a bench holding it.
func tcmUpdate(t *testing.T) (ecu.CUWUpdate, *benchLink) {
	t.Helper()
	u := update(t)
	sel, err := u.Select("transmission")
	if err != nil {
		t.Fatal(err)
	}
	return sel, newBenchLink(bench(t, u))
}

// prepare identifies sel's cores through the WiCAN, applies the gates and
// stages a job in mode, as YotaFlash's wican command does.
func prepare(t *testing.T, c *Client, sel ecu.CUWUpdate, mode, dir string) (Job, map[string]any) {
	t.Helper()
	ctx := context.Background()
	ids, err := Identify(ctx, c, dir, Source{CUW: &sel}.Cores(), nil)
	if err != nil {
		t.Fatal(err)
	}
	parts, _, err := Gate(sel, ids)
	if err != nil {
		t.Fatal(err)
	}
	job := Job{Mode: mode, Parts: parts, Dir: dir}
	files, params, err := job.Stage()
	if err != nil {
		t.Fatal(err)
	}
	if err := Upload(ctx, c, dir, files, nil); err != nil {
		t.Fatal(err)
	}
	return job, params
}

// start runs the job's script with params and returns the run and the log cursor before it.
func start(t *testing.T, c *Client, job Job, params map[string]any) (run, since int) {
	t.Helper()
	ctx := context.Background()
	before, err := c.Status(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	run, err = c.Run(ctx, job.ScriptPath(), params)
	if err != nil {
		t.Fatal(err)
	}
	return run, before.Next
}

func follow(t *testing.T, c *Client, run, since int, ask func(text, choices string) (string, error)) Result {
	t.Helper()
	res, err := c.Follow(context.Background(), run, since, 20*time.Millisecond, func(string) {}, nil, ask)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// waitStatus polls until ok accepts a status.
func waitStatus(t *testing.T, c *Client, ok func(Status) bool) Status {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		s, err := c.Status(context.Background(), 0)
		if err != nil {
			t.Fatal(err)
		}
		if ok(s) {
			return s
		}
	}
	t.Fatal("the status never got there")
	return Status{}
}

func resultLog(res Result) string { return strings.Join(res.Log, "\n") }

// An identify run staged with Client.Upload names the TCM; a verify run then
// passes and leaves the lock idle.
func TestVirtualIdentifyVerify(t *testing.T) {
	sel, b := tcmUpdate(t)
	_, c := virtualWiCAN(t, b)
	ctx := context.Background()
	tcm, _ := sel.Part("transmission")
	dir := "/sd/yotaflash/identify"
	job := Job{Mode: ModeIdentify, Parts: []Part{{Module: tcm.Module, Size: len(tcm.Image.Data)}}, Dir: dir}
	files, params, err := job.Stage()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Mkdir(ctx, dir); err != nil {
		t.Fatal(err)
	}
	for p, data := range files {
		if err := c.Upload(ctx, p, data); err != nil {
			t.Fatal(err)
		}
	}
	run, since := start(t, c, job, params)
	res := follow(t, c, run, since, nil)
	ids := map[string]Identity{}
	for _, l := range res.Log {
		if id, ok := ParseIdentity(l); ok {
			ids[id.Module] = id
		}
	}
	if !res.OK || ids["transmission"].Header == nil || !ids["transmission"].Mirrored {
		t.Fatalf("identify: %v %s\n%s", res.OK, res.Error, resultLog(res))
	}

	parts, _, err := Gate(sel, ids)
	if err != nil {
		t.Fatal(err)
	}
	verify := Job{Mode: ModeVerify, Parts: parts, Dir: dir}
	files, params, err = verify.Stage()
	if err != nil {
		t.Fatal(err)
	}
	if err := Upload(ctx, c, dir, files, nil); err != nil {
		t.Fatal(err)
	}
	run, since = start(t, c, verify, params)
	res = follow(t, c, run, since, nil)
	if !res.OK || res.Lock != "idle" || b.count(3, 0x42) != 0 {
		t.Fatalf("verify: %v %s lock %s\n%s", res.OK, res.Error, res.Lock, resultLog(res))
	}
	if s, _ := c.Status(ctx, 0); s.Commit != "" || s.ECUState != "untouched" {
		t.Fatalf("a verify committed (%q) or left the ECU %s", s.Commit, s.ECUState)
	}
	// progress counts flash covered, a 4 KiB page per record, not record bytes
	if s, _ := c.Status(ctx, 0); s.Progress.Total != 0x140000 || s.Progress.Done != s.Progress.Total {
		t.Fatalf("verify progress %d/%d, want the TCM's 0x140000", s.Progress.Done, s.Progress.Total)
	}
}

// A TCM write ends well: lock idle, "done:" logged, and the result stays for
// a later status.
func TestVirtualWrite(t *testing.T) {
	sel, b := tcmUpdate(t)
	_, c := virtualWiCAN(t, b)
	job, params := prepare(t, c, sel, ModeWrite, "/sd/yotaflash/write")
	run, since := start(t, c, job, params)
	res := follow(t, c, run, since, nil)
	if !res.OK || res.Lock != "idle" || !res.Written() || Advise(res).Step != "done" {
		t.Fatalf("write: %v %s lock %s\n%s", res.OK, res.Error, res.Lock, resultLog(res))
	}
	s, err := c.Status(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	if s.Result == nil || !s.Result.OK || s.Result.Run != run || s.Running || s.Lock != "idle" || s.Commit != "TCM erase" {
		t.Fatalf("status after the write: %+v", s)
	}
	tcm, _ := sel.Part("transmission")
	if b.count(3, 0x42) != 1 || !bytes.Equal(b.gearbox(), tcm.Image.Data) {
		t.Fatal("the TCM was not erased once and written")
	}
}

// Stop before the commit kills the run: nothing is erased or committed and
// the lock stays idle.
func TestVirtualStopBeforeCommit(t *testing.T) {
	sel, b := tcmUpdate(t)
	_, c := virtualWiCAN(t, b)
	job, params := prepare(t, c, sel, ModeWrite, "/sd/yotaflash/stop")
	before := b.gearbox()
	held, free := b.holdAt(func(f ecu.Frame) bool { return f.ID == 0x750 }) // the arm's first frame
	defer free()
	run, since := start(t, c, job, params)
	<-held
	s := waitStatus(t, c, func(s Status) bool { return s.Running })
	if !strings.Contains(s.Phase, "arm") || s.Lock != "idle" {
		t.Fatalf("held at phase %q, lock %s", s.Phase, s.Lock)
	}
	abort, err := c.Stop(context.Background())
	if err != nil || abort {
		t.Fatalf("Stop before the commit: abort %v, %v", abort, err)
	}
	free()
	res := follow(t, c, run, since, nil)
	if res.OK || !strings.HasPrefix(res.Error, "killed") || res.Lock != "idle" || Advise(res).Step != "nothing" {
		t.Fatalf("stopped run: %v %q lock %s\n%s", res.OK, res.Error, res.Lock, resultLog(res))
	}
	if s, _ := c.Status(context.Background(), 0); s.Commit != "" || s.AbortRequested {
		t.Fatalf("a killed run committed (%q) or became a request", s.Commit)
	}
	if b.count(3, 0x42) != 0 || !bytes.Equal(b.gearbox(), before) {
		t.Fatal("the TCM was erased")
	}
}

// Stop after the commit is a request: the part being written finishes and
// the run ends "aborted after flash_commit()" under a failed lock.
func TestVirtualStopAfterCommit(t *testing.T) {
	sel, b := tcmUpdate(t)
	_, c := virtualWiCAN(t, b)
	job, params := prepare(t, c, sel, ModeWrite, "/sd/yotaflash/late")
	held, free := b.holdAt(func(f ecu.Frame) bool { return singleFrame(f, 3, 0x42) })
	defer free()
	run, since := start(t, c, job, params)
	<-held
	if s := waitStatus(t, c, func(s Status) bool { return s.Lock == "committed" }); !s.Running {
		t.Fatal("committed but not running")
	}
	abort, err := c.Stop(context.Background())
	if err != nil || !abort {
		t.Fatalf("Stop after the commit: abort %v, %v", abort, err)
	}
	free()
	res := follow(t, c, run, since, nil)
	if res.OK || res.Error != "aborted after flash_commit()" || res.Lock != "failed" || Advise(res).Step != "late-stop" {
		t.Fatalf("late stop: %v %q lock %s\n%s", res.OK, res.Error, res.Lock, resultLog(res))
	}
	if err := c.Release(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// cutTCMWrite writes the TCM with the link lost mid-write and no retries: the
// run fails after its commit and the WiCAN keeps the lock failed.
func cutTCMWrite(t *testing.T, c *Client, b *benchLink, sel ecu.CUWUpdate, dir string) (Job, map[string]any) {
	t.Helper()
	job, params := prepare(t, c, sel, ModeWrite, dir)
	params["retries"], params["outage_s"] = 0, 10
	b.mu.Lock()
	b.v.Restartable = true
	b.mu.Unlock()
	b.cutAfterErase(3, 2000)
	run, since := start(t, c, job, params)
	res := follow(t, c, run, since, nil)
	b.cutAfterErase(0, 0)
	if o := Advise(res); res.OK || res.Lock != "failed" || o.Step != "recover" || o.Part != "transmission" {
		t.Fatalf("cut write: %v %q lock %s next %+v\n%s", res.OK, res.Error, res.Lock, o, resultLog(res))
	}
	return job, params
}

// A write cut after the erase leaves the lock failed: the card refuses
// uploads (423) until the lock is released. A recovery stopped at its
// prompt ends without touching the TCM and keeps the lock.
func TestVirtualCutWriteLocks(t *testing.T) {
	sel, b := tcmUpdate(t)
	_, c := virtualWiCAN(t, b)
	job, params := cutTCMWrite(t, c, b, sel, "/sd/yotaflash/cut")
	ctx := context.Background()
	var he *HTTPError

	params, _, err := Saved{Script: job.ScriptPath(), Params: params}.RecoverParams("", "installed")
	if err != nil {
		t.Fatal(err)
	}
	run, since := start(t, c, job, params)
	waitStatus(t, c, func(s Status) bool { return s.Prompt != nil })
	if abort, err := c.Stop(ctx); err != nil || abort {
		t.Fatalf("Stop at the prompt: abort %v, %v", abort, err)
	}
	res := follow(t, c, run, since, nil)
	// the device abandons the prompt and se_fr_ask's budget check raises the kill:
	// the script never sees an answer, so it logs no error of its own
	if res.OK || res.Error != simKilled || res.Lock != "failed" || b.count(3, 0x42) != 1 ||
		strings.Contains(resultLog(res), "error: ") {
		t.Fatalf("a recovery stopped at its prompt: %v %q lock %s (42 x%d)\n%s",
			res.OK, res.Error, res.Lock, b.count(3, 0x42), resultLog(res))
	}

	if err := c.Upload(ctx, "/sd/yotaflash/cut/x.txt", []byte("x")); !errors.As(err, &he) || he.Code != http.StatusLocked {
		t.Fatalf("upload under a failed lock: %v", err)
	}
	if err := c.Mkdir(ctx, "/sd/other"); !errors.As(err, &he) || he.Code != http.StatusLocked {
		t.Fatalf("mkdir under a failed lock: %v", err)
	}
	if s, err := c.Status(ctx, 0); err != nil || s.Lock != "failed" || s.ECUState != "loader" || !Releasable(s) {
		t.Fatalf("status under the lock: %+v %v", s, err)
	}
	if err := c.Release(ctx); err != nil {
		t.Fatal(err)
	}
	if s, _ := c.Status(ctx, 0); s.Lock != "idle" {
		t.Fatalf("lock %s after the release", s.Lock)
	}
	if err := c.Release(ctx); !errors.As(err, &he) || he.Code != http.StatusConflict {
		t.Fatalf("a second release: %v", err)
	}
	if err := c.Upload(ctx, "/sd/yotaflash/cut/x.txt", []byte("x")); err != nil {
		t.Fatal(err)
	}
}

// A recovery under the failed lock asks whether the ECM was powered off; the
// answer posted through the Client reaches the script, which finishes the TCM.
func TestVirtualRecoverPrompt(t *testing.T) {
	sel, b := tcmUpdate(t)
	_, c := virtualWiCAN(t, b)
	job, params := cutTCMWrite(t, c, b, sel, "/sd/yotaflash/recover")
	params, part, err := Saved{Script: job.ScriptPath(), Params: params}.RecoverParams("", "installed")
	if err != nil || part != "transmission" {
		t.Fatal(part, err)
	}
	ctx := context.Background()
	if sc, st, err := Check(ctx, c); err != nil || RecoverProblem(sc, st, false) != "" {
		t.Fatalf("recover refused: %v %q", err, RecoverProblem(sc, st, false))
	}
	run, since := start(t, c, job, params)
	asked := ""
	res := follow(t, c, run, since, func(text, choices string) (string, error) {
		asked = choices
		return "still-powered", nil
	})
	tcm, _ := sel.Part("transmission")
	if !res.OK || asked != "still-powered,power-cycled" || res.Lock != "idle" || res.ECU != "untouched" {
		t.Fatalf("recover: %v %q asked %q lock %s\n%s", res.OK, res.Error, asked, res.Lock, resultLog(res))
	}
	if !strings.Contains(resultLog(res), "done: TCM recovered") || !bytes.Equal(b.gearbox(), tcm.Image.Data) {
		t.Fatal("the TCM was not recovered")
	}
	var he *HTTPError
	if err := c.Answer(ctx, "power-cycled"); !errors.As(err, &he) || he.Code != http.StatusConflict {
		t.Fatalf("an answer with no prompt: %v", err)
	}
}

// Paths are taken from the raw query as the device takes them, and the log
// cursor follows se_flash_status.
func TestVirtualPathsAndCursor(t *testing.T) {
	sel, b := tcmUpdate(t)
	v, c := virtualWiCAN(t, b)
	ctx := context.Background()
	var he *HTTPError
	for _, p := range []string{"/sd/a%2Fb", "/data/x", "/sd/../x"} {
		if err := c.Upload(ctx, p, []byte("x")); !errors.As(err, &he) || he.Code != http.StatusBadRequest {
			t.Fatalf("upload %q: %v", p, err)
		}
	}
	// a client that encodes '/' is caught
	resp, err := http.Post(c.Base+"/api/fs/mkdir?path=%2Fsd%2Fx", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("an encoded path: %s", resp.Status)
	}
	// the device's upload makes the folders it needs (filesystem_write_open)
	if err := c.Upload(ctx, "/sd/missing/folder/x", []byte("x")); err != nil {
		t.Fatalf("an upload into a missing folder: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(v.SD(), "missing", "folder", "x")); err != nil || string(data) != "x" {
		t.Fatalf("the upload into a new folder: %q %v", data, err)
	}
	if err := c.Mkdir(ctx, "/sd/a b/c"); err != nil {
		t.Fatal(err)
	}
	if err := c.Upload(ctx, "/sd/a b/c/f.txt", []byte("one")); err != nil {
		t.Fatal(err)
	}
	if err := c.Upload(ctx, "/sd/a b/c/f.txt", []byte("two")); err != nil {
		t.Fatal(err)
	}
	// url.QueryEscape's '+' for a space reaches the card as sent
	if data, err := os.ReadFile(filepath.Join(v.SD(), "a+b", "c", "f.txt")); err != nil || string(data) != "two" {
		t.Fatalf("the uploaded file: %q %v", data, err)
	}

	if _, err := Identify(ctx, c, "/sd/yotaflash/cursor", Source{CUW: &sel}.Cores(), nil); err != nil {
		t.Fatal(err)
	}
	s, err := c.Status(ctx, 0)
	if err != nil || len(s.Log) == 0 || s.Log[len(s.Log)-1].N != s.Next-1 || s.Log[0].N != 1 {
		t.Fatalf("status: %+v %v", s, err)
	}
	for i := 1; i < len(s.Log); i++ {
		if s.Log[i].MS < s.Log[i-1].MS {
			t.Fatal("the log clock went back")
		}
	}
	last, err := c.Status(ctx, s.Next-1)
	if err != nil || len(last.Log) != 0 || last.Next != s.Next {
		t.Fatalf("since next-1: %d lines, next %d (was %d)", len(last.Log), last.Next, s.Next)
	}
	// a cursor past the end is a restarted device's: everything held comes again
	past, err := c.Status(ctx, s.Next+1000)
	if err != nil || len(past.Log) != len(s.Log) || past.Next != s.Next {
		t.Fatalf("since past the end: %d lines, next %d (was %d)", len(past.Log), past.Next, s.Next)
	}
	if resp, err := http.Get(c.Base + "/api/nothing"); err != nil || resp.StatusCode != http.StatusNotFound {
		t.Fatalf("an unknown route: %v %v", resp, err)
	}
}

// With Speed set a run takes its virtual time over Speed, and the status
// answers at once while it goes on. A TCM verify spans about 23 s of virtual
// time between its first and last log lines (the 17 pass).
func TestVirtualSpeed(t *testing.T) {
	sel, b := tcmUpdate(t)
	v, c := virtualWiCAN(t, b)
	ctx := context.Background()
	job, params := prepare(t, c, sel, ModeVerify, "/sd/yotaflash/speed")
	runOnce := func() (span, wall, worst time.Duration) {
		b.mu.Lock()
		b.v.PowerCycle() // a verify leaves the cores in their loaders
		b.mu.Unlock()
		began := time.Now()
		run, since := start(t, c, job, params)
		for {
			t0 := time.Now()
			s, err := c.Status(ctx, 0)
			worst = max(worst, time.Since(t0))
			if err != nil {
				t.Fatal(err)
			}
			if !s.Running {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		wall = time.Since(began)
		if res := follow(t, c, run, since, nil); !res.OK {
			t.Fatalf("verify: %s\n%s", res.Error, resultLog(res))
		}
		s, err := c.Status(ctx, since-1)
		if err != nil {
			t.Fatal(err)
		}
		return virtualSpan(s), wall, worst
	}
	span, fast, _ := runOnce()
	if span < 5*time.Second {
		t.Fatalf("a TCM verify spans %s of virtual time", span)
	}
	v.Speed = float64(span) / float64(1500*time.Millisecond) // about 1.5 s
	_, paced, worst := runOnce()
	want := time.Duration(float64(span) / v.Speed)
	t.Logf("virtual %s; at speed 0 %s, at speed %.1f %s (want about %s); slowest status %s",
		span, fast.Round(time.Millisecond), v.Speed, paced.Round(time.Millisecond), want, worst)
	if paced < want*9/10 || paced > max(want, fast)+want/2+time.Second {
		t.Fatalf("a run of %s virtual took %s at speed %.1f", span, paced, v.Speed)
	}
	if worst > 200*time.Millisecond {
		t.Fatalf("a status poll took %s during the run", worst)
	}
}

// script puts a small Berry script on the card and returns its path.
func script(t *testing.T, c *Client, name, src string) string {
	t.Helper()
	p := "/sd/test/" + name + ".be"
	if err := c.Upload(context.Background(), p, []byte(src)); err != nil {
		t.Fatal(err)
	}
	return p
}

// runScript starts a card script and returns the run and the log cursor before it.
func runScript(t *testing.T, c *Client, path string) (run, since int) {
	t.Helper()
	ctx := context.Background()
	before, err := c.Status(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if run, err = c.Run(ctx, path, map[string]any{}); err != nil {
		t.Fatal(err)
	}
	return run, before.Next
}

// The log keeps the device's 96 lines (SE_LOG_LINES): a reader from 0 gets
// the last 96, numbered on from earlier runs.
func TestVirtualLogRing(t *testing.T) {
	_, b := tcmUpdate(t)
	_, c := virtualWiCAN(t, b)
	p := script(t, c, "lines", "for i: 1 .. 120 flash_log('line ' + str(i)) end\nreturn 'ok'\n")
	run, since := runScript(t, c, p)
	if res := follow(t, c, run, since, nil); !res.OK {
		t.Fatalf("lines: %s", res.Error)
	}
	s, err := c.Status(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Log) != virtualLogLines || s.Log[0].N != s.Next-virtualLogLines || s.Log[len(s.Log)-1].Msg != "line 120" {
		t.Fatalf("since 0: %d lines from %d, next %d", len(s.Log), s.Log[0].N, s.Next)
	}
}

// A Stop at a prompt after the commit abandons it, and a prompt the script
// opens after that request is abandoned at once: the script never gets an
// answer, and the run ends as the device's flash_ask raises.
func TestVirtualStopAbandonsPrompts(t *testing.T) {
	_, b := tcmUpdate(t)
	_, c := virtualWiCAN(t, b)
	p := script(t, c, "prompts", `flash_commit('test')
try
  flash_log('first: ' + flash_ask('first?', 'a,b'))
except .. as e, m
  flash_log('caught ' + e)
end
flash_log('second: ' + flash_ask('second?', 'a,b'))
return 'answered'
`)
	run, since := runScript(t, c, p)
	if s := waitStatus(t, c, func(s Status) bool { return s.Prompt != nil }); s.Lock != "committed" {
		t.Fatalf("prompt under lock %s", s.Lock)
	}
	if abort, err := c.Stop(context.Background()); err != nil || !abort {
		t.Fatalf("Stop after the commit: abort %v, %v", abort, err)
	}
	asked := ""
	res := follow(t, c, run, since, func(text, _ string) (string, error) {
		asked += text
		return "a", nil
	})
	log := resultLog(res)
	if res.OK || res.Error != simAbandoned || res.Lock != "failed" || asked != "" ||
		!strings.Contains(log, "caught flash_error") || strings.Contains(log, "first: ") || strings.Contains(log, "second: ") {
		t.Fatalf("stopped prompts: %v %q lock %s asked %q\n%s", res.OK, res.Error, res.Lock, asked, log)
	}
}

// The time a prompt is open counts against max_runtime_ms, as the device's
// budget is real time since the run was requested: an answer past it ends
// the run with the timeout before the script goes on, and a budget the wait
// left short ends it at the script's next budget-checked binding.
func TestVirtualPromptBudget(t *testing.T) {
	_, b := tcmUpdate(t)
	v, c := virtualWiCAN(t, b)
	setBudget := func(ms int) {
		v.mu.Lock()
		v.MaxRuntimeMS = ms
		v.mu.Unlock()
	}
	after := func(d time.Duration) func(string, string) (string, error) {
		return func(string, string) (string, error) {
			time.Sleep(d)
			return "a", nil
		}
	}
	p := script(t, c, "budget", `flash_log('asking')
var a = flash_ask('go?', 'a,b')
flash_phase('after the prompt')
flash_log('answer ' + a)
sleep_ms(1000)
flash_log('one second on')
sleep_ms(1000)
flash_log('two seconds on')
return a
`)

	setBudget(5000) // within it
	run, since := runScript(t, c, p)
	if res := follow(t, c, run, since, after(0)); !res.OK || !strings.Contains(resultLog(res), "two seconds on") {
		t.Fatalf("within the budget: %v %q\n%s", res.OK, res.Error, resultLog(res))
	}

	setBudget(500) // spent at the prompt
	run, since = runScript(t, c, p)
	res := follow(t, c, run, since, after(800*time.Millisecond))
	if res.OK || res.Error != simTimeout || res.Phase == "after the prompt" || strings.Contains(resultLog(res), "answer") {
		t.Fatalf("an answer past the budget: %v %q phase %q\n%s", res.OK, res.Error, res.Phase, resultLog(res))
	}

	setBudget(2000) // 1.5 s at the prompt, then 1 s of script: the second sleep_ms raises
	run, since = runScript(t, c, p)
	res = follow(t, c, run, since, after(1500*time.Millisecond))
	log := resultLog(res)
	if res.OK || res.Error != simTimeout || !strings.Contains(log, "one second on") || strings.Contains(log, "two seconds on") {
		t.Fatalf("a budget the prompt left short: %v %q\n%s", res.OK, res.Error, log)
	}
	s, err := c.Status(context.Background(), since-1)
	if err != nil || len(s.Log) < 2 || s.Log[len(s.Log)-1].MS-s.Log[0].MS < 2400 {
		t.Fatalf("the log clock leaves out the prompt's 1.5 s: %+v %v", s.Log, err)
	}
}

// A simulator that dies at a prompt ends the run at once, failed, with the
// prompt closed: nobody has to answer it.
func TestVirtualSimDiesAtPrompt(t *testing.T) {
	_, b := tcmUpdate(t)
	v, c := virtualWiCAN(t, b)
	p := script(t, c, "dies", "return flash_ask('anyone?', 'a,b')\n")
	run, since := runScript(t, c, p)
	waitStatus(t, c, func(s Status) bool { return s.Prompt != nil })
	v.mu.Lock()
	if v.cmd == nil {
		v.mu.Unlock()
		t.Fatal("no simulator runs")
	}
	v.cmd.Process.Kill()
	v.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := c.Follow(ctx, run, since, 20*time.Millisecond, func(string) {}, nil, nil)
	if err != nil || res.OK || !strings.Contains(res.Error, "wican-flash-sim") {
		t.Fatalf("a dead simulator's run: %v %q %v", res.OK, res.Error, err)
	}
	if s, _ := c.Status(ctx, 0); s.Prompt != nil || s.Running || s.Lock != "idle" {
		t.Fatalf("after the simulator died: %+v", s)
	}
}

// A client that pipelines status requests and never reads the replies holds
// up only itself: other clients' requests and the run go on.
func TestVirtualStalledReader(t *testing.T) {
	sel, b := tcmUpdate(t)
	v, c := virtualWiCAN(t, b)
	job, params := prepare(t, c, sel, ModeVerify, "/sd/yotaflash/stalled")
	v.mu.Lock() // a full log: about 14 KB a status
	for len(v.lines) < virtualLogLines {
		v.lines = append(v.lines, virtualLine{N: v.next, MS: 1, Msg: strings.Repeat("x", 119)})
		v.next++
	}
	v.mu.Unlock()

	conn, err := net.Dial("tcp", strings.TrimPrefix(c.Base, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() }) // before the server's cleanup: it lets a stuck reply go
	conn.(*net.TCPConn).SetReadBuffer(4096)
	go func() {
		req := "GET /api/scripts/status?since=0 HTTP/1.1\r\nHost: x\r\n\r\n"
		for i := 0; i < 5000; i++ {
			if _, err := io.WriteString(conn, req); err != nil {
				return
			}
		}
	}()
	time.Sleep(time.Second) // the server's writes to it fill the socket and block

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := c.Status(ctx, 0); err != nil {
		t.Fatalf("a status beside the stalled client: %v", err)
	}
	if _, err := c.Scripts(ctx); err != nil {
		t.Fatalf("scripts beside the stalled client: %v", err)
	}
	run, err := c.Run(ctx, job.ScriptPath(), params)
	if err != nil {
		t.Fatal(err)
	}
	fctx, fcancel := context.WithTimeout(context.Background(), time.Minute)
	defer fcancel()
	res, err := c.Follow(fctx, run, 0, 20*time.Millisecond, func(string) {}, nil, nil)
	if err != nil || !res.OK {
		t.Fatalf("a verify beside the stalled client: %v %q %v", res.OK, res.Error, err)
	}
}

// virtualSpan is the virtual time between the first and last log lines a
// status holds (the log clock moves with the simulator's).
func virtualSpan(s Status) time.Duration {
	if len(s.Log) == 0 {
		return 0
	}
	return time.Duration(s.Log[len(s.Log)-1].MS-s.Log[0].MS) * time.Millisecond
}
