package webui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bachajon/YotaFlash/internal/ecu"
	"github.com/bachajon/YotaFlash/internal/firmware"
	"github.com/bachajon/YotaFlash/internal/wicanjob"
)

// The WiCAN route: a CUW update the WiCAN Pro's script engine runs itself
// (wican/toyota_gen2.be), so a dropped connection or this computer sleeping no longer
// cuts a write once it started. This side checks the CUW and the WiCAN,
// identifies the cores with an identify run, applies the gates, asks for the
// hold, stages the records on the WiCAN's SD card and follows the run. The
// flash lock and the half-written state live on the WiCAN; pending/wican.json
// keeps what a recovery needs (the staged script and params) and how the last
// run ended.

// wicanVirtual is the address of the in-process virtual WiCAN, the
// simulator run against sim://'s rehearsal ECM (YOTAFLASH_WICAN_SIM).
const wicanVirtual = "virtual"

// wicanSpeed paces the virtual WiCAN: the simulator's 38 s TCM write and
// verify show in about 10 s.
const wicanSpeed = 4

// wicanAsk bounds how long a run's prompt waits for the page.
const wicanAsk = 10 * time.Minute

// wicanRun is the WiCAN side of a write job.
type wicanRun struct {
	ctx     context.Context // ends with the job: the confirmation and the following, never the run
	client  *wicanjob.Client
	device  string // as recorded: http://host[:port], or wicanVirtual
	dry     bool   // a verify-only run: the loaders compare, nothing is erased
	bin     bool   // a BIN write rather than a CUW update
	follow  bool   // following a run this server did not start
	powered string // a recovery's answer to the script's power question
	prompts chan string
	asking  bool          // guarded by readJob.mu
	run     int           // guarded by readJob.mu
	stopped bool          // guarded by readJob.mu: Stop came before the run started
	stop    chan struct{} // closed by Stop: an open question gets no answer
}

// stopRequested reports a Stop pressed before the run started on the WiCAN.
func (j *writeJob) stopRequested() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.wican.stopped
}

// wicanRecord is a WiCAN write that may still need attention. It is saved
// just before the write's run starts and dropped once the WiCAN's lock is
// left with nothing to recover.
type wicanRecord struct {
	Device  string         `json:"device"`
	Script  string         `json:"script"`
	Params  map[string]any `json:"params"`
	Changes []wicanChange  `json:"changes"`
	Started string         `json:"started"`
	Run     int            `json:"run,omitempty"`
	// Outcome is how the last run ended (wicanjob.Outcome's Step), "lost"
	// when this server lost track of it, or "running" while it goes on.
	Outcome string `json:"outcome,omitempty"`
	Part    string `json:"part,omitempty"`
	Held    bool   `json:"held,omitempty"`
	Error   string `json:"error,omitempty"`
	Phase   string `json:"phase,omitempty"` // the run's last phase seen, e.g. "engine: write"
	// Since is the WiCAN's log cursor when the run started: following it
	// reads only its own lines, never an earlier run's "next:" line.
	Since int `json:"since,omitempty"`
	// Recovering says the run is a recovery of Part.
	Recovering bool `json:"recovering,omitempty"`
	// BIN says the job writes a BIN (ProgramBIN's sequence): once its header
	// record is written, a blank loader takes the destination's password.
	BIN bool `json:"bin,omitempty"`
	// HeaderWritten says a BIN's last header event was its header record
	// written (not just its page erased): a blank loader then takes the
	// destination's password, which a recovery after a power cycle sends.
	HeaderWritten bool `json:"header_written,omitempty"`
	// Memory is each part's memory map as the write read it, hex.
	Memory map[string]string `json:"memory,omitempty"`
}

// halfWritten reports an outcome after which a part may be half-written.
func (r *wicanRecord) halfWritten() bool {
	return r.Outcome == "recover" || r.Outcome == "lost" || r.Outcome == "running"
}

// parts are the record's job's parts, in order.
func (r *wicanRecord) parts() []string {
	return wicanjob.Saved{Params: r.Params}.Parts()
}

// partOfPhase names the part a script phase ("TCM: write") belongs to, or
// the job's only part, or "".
func (r *wicanRecord) partOfPhase(phase string) string {
	switch label, _, _ := strings.Cut(phase, ": "); label {
	case "TCM":
		return ecu.Transmission.Name
	case "engine":
		return ecu.Engine.Name
	}
	if p := r.parts(); len(p) == 1 {
		return p[0]
	}
	return ""
}

type wicanChange struct {
	Module    string `json:"module"`
	Installed string `json:"installed"`
	Target    string `json:"target"`
	SHA256    string `json:"sha256"`
	Bytes     int    `json:"bytes"`
	Records   int    `json:"records"`
}

func (b *backend) wicanFile() string { return filepath.Join(b.pendingDir(), "wican.json") }

// wicanPending is the saved WiCAN write, or nil.
func (b *backend) wicanPending() (*wicanRecord, error) {
	data, err := os.ReadFile(b.wicanFile())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	var r wicanRecord
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("pending WiCAN write: %w", err)
	}
	return &r, nil
}

func (b *backend) saveWiCAN(r *wicanRecord) error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err == nil {
		err = os.MkdirAll(filepath.Dir(b.wicanFile()), 0o700)
	}
	if err == nil {
		err = writeDurable(b.wicanFile(), data)
	}
	if err != nil {
		return fmt.Errorf("keep the WiCAN job for a recovery: %w", err)
	}
	return nil
}

func (b *backend) dropWiCAN() { os.Remove(b.wicanFile()) }

// wicanAddress checks a WiCAN's address: http://host[:port] with nothing
// after it, or a bare host. The page sends what the operator typed.
func wicanAddress(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == wicanVirtual {
		return s, nil
	}
	a := s
	if a == "" {
		return "", errors.New("no WiCAN address")
	}
	if !strings.Contains(a, "://") {
		a = "http://" + a
	}
	u, err := url.Parse(a)
	if err != nil || u.Scheme != "http" || u.Host == "" || u.User != nil || strings.Trim(u.Path, "/") != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("the WiCAN's address is http://host or http://host:port, not %q", s)
	}
	return "http://" + u.Host, nil
}

// wicanClient reaches the WiCAN at device.
func (b *backend) wicanClient(device string) (*wicanjob.Client, string, error) {
	if b.virtualOnly {
		return nil, "", fmt.Errorf("use the desktop app to connect a WiCAN adapter")
	}
	device, err := wicanAddress(device)
	if err != nil {
		return nil, "", err
	}
	if device != wicanVirtual {
		c := wicanjob.NewClient(device)
		c.HTTP.Timeout = 30 * time.Second // an upload of the engine's records is about 1.4 MB
		return c, device, nil
	}
	base, err := b.virtualWiCAN()
	if err != nil {
		return nil, "", err
	}
	return wicanjob.NewClient(base), device, nil
}

// virtualWiCAN serves the virtual WiCAN on loopback, once, and returns its
// address. Its bus is sim://'s rehearsal ECM, which a WiCAN job builds first.
func (b *backend) virtualWiCAN() (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.wicanURL != "" {
		return b.wicanURL, nil
	}
	if b.wicanSim == "" {
		return "", errors.New("the virtual WiCAN needs YOTAFLASH_WICAN_SIM, a wican-flash-sim built by wican/sim/build.sh")
	}
	v, err := wicanjob.NewVirtual(b.wicanSim, func() ecu.Link {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.sim == nil {
			return nil
		}
		if b.wicanWrap != nil {
			return b.wicanWrap(b.sim)
		}
		return b.sim
	})
	if err != nil {
		return "", err
	}
	if b.simPacing {
		v.Speed = wicanSpeed
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		v.Close()
		return "", err
	}
	go http.Serve(ln, v)
	b.wicanV, b.wicanLn, b.wicanURL = v, ln, "http://"+ln.Addr().String()
	return b.wicanURL, nil
}

// closeVirtualWiCAN stops the virtual WiCAN (tests).
func (b *backend) closeVirtualWiCAN() {
	b.mu.Lock()
	v, ln := b.wicanV, b.wicanLn
	b.wicanV, b.wicanLn, b.wicanURL = nil, nil, ""
	b.mu.Unlock()
	if ln != nil {
		ln.Close()
	}
	if v != nil {
		v.Close()
	}
}

// serveWiCANStatus is GET /api/wican/status?device=: what the WiCAN's script
// engine and flash lock say, and why a write (or a dry run) could not start.
func (b *backend) serveWiCANStatus(w http.ResponseWriter, r *http.Request) {
	c, device, err := b.wicanClient(r.URL.Query().Get("device"))
	if err != nil {
		failure(w, 400, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	out := event{"device": device, "reachable": false}
	sc, st, err := wicanjob.Check(ctx, c)
	var he *wicanjob.HTTPError
	switch {
	case errors.As(err, &he) && he.Code == http.StatusUnauthorized:
		out["reachable"], out["problem"] = true, "the WiCAN asks for its admin password; YotaFlash reaches only a WiCAN without one"
	case err != nil && strings.Contains(err.Error(), "no flash support"):
		out["reachable"], out["problem"] = true, "this WiCAN's firmware has no flash support (meatpiHQ/meatpi-components#18)"
	case err != nil:
		out["problem"] = "no answer from the WiCAN: " + err.Error()
	default:
		out["reachable"], out["flash"] = true, true
		out["enabled"], out["allow_reflash"], out["max_runtime_ms"] = sc.Enabled, st.AllowReflash == nil || *st.AllowReflash, sc.MaxRuntimeMS
		out["lock"], out["ecu_state"], out["running"], out["run"], out["phase"] = st.Lock, st.ECUState, st.Running || sc.Busy, st.Run, st.Phase
		if m, ok := wicanjob.ReadingModule(st); ok {
			out["reading"] = m.Name
		}
		out["problem"] = wicanjob.Problem(sc, st, wicanjob.ModeWrite)
		out["dry_problem"] = wicanjob.Problem(sc, st, wicanjob.ModeVerify)
		if st.Result != nil {
			out["result"] = event{"run": st.Result.Run, "ok": st.Result.OK, "error": st.Result.Error}
		}
	}
	reply(w, 200, out)
}

// serveWiCANPost handles the WiCAN record's banner: follow a run, release the
// WiCAN's lock, or forget a record whose lock is gone.
func (b *backend) serveWiCANPost(w http.ResponseWriter, r *http.Request) {
	rec, err := b.wicanPending()
	if err != nil {
		failure(w, 500, err)
		return
	}
	if rec == nil {
		failure(w, 409, errors.New("no WiCAN write is pending"))
		return
	}
	if op := b.operation(); op != "" {
		failure(w, 409, fmt.Errorf("a %s is running", op))
		return
	}
	c, _, err := b.wicanClient(rec.Device)
	if err != nil {
		failure(w, 400, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	st, err := c.Status(ctx, 0)
	if err != nil {
		failure(w, 502, fmt.Errorf("the WiCAN at %s: %w", rec.Device, err))
		return
	}
	switch r.URL.Path {
	case "/api/wican/follow":
		if rec.Run == 0 || st.Run != rec.Run {
			failure(w, 409, fmt.Errorf("the WiCAN's last run is %d, not this record's run %d (it restarted, or another tool ran since): follow it with yotaflash wican follow", st.Run, rec.Run))
			return
		}
		if !st.Running {
			// it ended while nobody followed: read how, from its own lines
			lines, err := c.Status(ctx, max(rec.Since-1, 0))
			if err != nil || st.Result == nil || st.Result.Run != rec.Run {
				failure(w, 502, fmt.Errorf("could not read how run %d ended: %v", rec.Run, err))
				return
			}
			res := wicanjob.Result{OK: st.Result.OK, Error: st.Result.Error, Lock: lines.Lock, ECU: lines.ECUState, Phase: lines.Phase}
			for _, l := range lines.Log {
				res.Log = append(res.Log, l.Msg)
			}
			o := wicanjob.Advise(res)
			b.settle(rec, o, res)
			b.traffic.note(fmt.Sprintf("WiCAN run %d ended while YotaFlash was not following it: %s", rec.Run, o.Step))
			reply(w, 200, event{"ok": true, "ended": true, "outcome": o.Step})
			return
		}
		if !b.adapter.TryLock() {
			failure(w, 409, b.busyError())
			return
		}
		job := b.newWiCANJob(c, rec.Device, false, rec.Recovering, true)
		go func() {
			defer b.adapter.Unlock()
			defer job.cancel()
			job.phase("connect", fmt.Sprintf("Following run %d on the WiCAN at %s", st.Run, rec.Device))
			b.followWiCAN(job.wican.ctx, job, st.Run, rec.Since, rec)
		}()
		reply(w, 202, event{"job": job.id})
	case "/api/wican/release":
		switch {
		case !wicanjob.Releasable(st):
			failure(w, 409, fmt.Errorf("the WiCAN holds no lock to release (lock %s, running %v)", st.Lock, st.Running))
			return
		case rec.halfWritten() || st.ECUState == "loader" || st.Lock == "recovery":
			// the lock and this record are what keep a half-written part recoverable
			failure(w, 409, fmt.Errorf("a part may be half-written (%s, lock %s, ECU %s): recover it first, or release with yotaflash wican release once the ECM holds a complete image", rec.Outcome, st.Lock, st.ECUState))
			return
		}
		if err := c.Release(ctx); err != nil {
			failure(w, 502, err)
			return
		}
		b.dropWiCAN()
		b.traffic.note("WiCAN: the flash lock was released")
		reply(w, 200, event{"ok": true})
	case "/api/wican/forget":
		if st.Running || st.Lock != "idle" {
			failure(w, 409, fmt.Errorf("the WiCAN still holds the job (lock %s, running %v): recover, follow or release it", st.Lock, st.Running))
			return
		}
		if rec.halfWritten() && r.URL.Query().Get("force") != "1" {
			failure(w, 409, fmt.Errorf("the record says a part may be half-written (%s): forget it only once the ECM holds a complete image", rec.Outcome))
			return
		}
		b.dropWiCAN()
		reply(w, 200, event{"ok": true})
	default:
		http.NotFound(w, r)
	}
}

// newWiCANJob registers a write job that runs (or follows) a WiCAN run.
func (b *backend) newWiCANJob(c *wicanjob.Client, device string, dry, recover, follow bool) *writeJob {
	ctx, cancel := context.WithCancel(context.Background())
	phrase := writePhrase
	if recover {
		phrase = recoverPhrase
	}
	job := &writeJob{readJob: readJob{id: randomID(), cancel: cancel, changes: make(chan struct{})},
		recover: recover, cuw: true, transport: device, phrase: phrase, answers: make(chan answer, 1),
		wican: &wicanRun{ctx: ctx, client: c, device: device, dry: dry, follow: follow, prompts: make(chan string, 1), stop: make(chan struct{})}}
	b.mu.Lock()
	b.writer = job
	b.mu.Unlock()
	return job
}

// refusePending reports a write or recovery that must be dealt with before
// another write starts, local or on the WiCAN.
func (b *backend) refusePending() error {
	if p, err := b.pending(); err != nil {
		return err
	} else if p != nil {
		return errors.New("an interrupted write is pending; recover it before starting another")
	}
	if rec, err := b.wicanPending(); err != nil {
		return err
	} else if rec != nil {
		return fmt.Errorf("a WiCAN write on %s needs attention (%s); deal with it from the banner first", rec.Device, rec.Outcome)
	}
	return nil
}

// startWiCAN starts a CUW update, or its dry run, on the WiCAN at device.
func (b *backend) startWiCAN(w http.ResponseWriter, device string, src wicanjob.Source, dry bool) {
	c, device, err := b.wicanClient(device)
	if err != nil {
		failure(w, 400, err)
		return
	}
	if !b.adapter.TryLock() {
		failure(w, 409, b.busyError())
		return
	}
	if err := b.refusePending(); err != nil {
		b.adapter.Unlock()
		failure(w, 409, err)
		return
	}
	if device == wicanVirtual {
		// the rehearsal ECM's loaders expect the update's parts
		image := src.BIN
		if src.CUW != nil {
			image = src.CUW.Parts[0].Image.Data
		}
		if _, err := b.programLink("sim://", image, false, src.CUW); err != nil {
			b.adapter.Unlock()
			failure(w, 500, err)
			return
		}
		b.mu.Lock()
		b.sim.Restartable = true // the in-session retry the script relies on, as its tests assume
		b.mu.Unlock()
	}
	job := b.newWiCANJob(c, device, dry, false, false)
	job.wican.bin = src.CUW == nil
	go b.runWiCAN(job, src)
	reply(w, 202, event{"job": job.id, "dry": dry})
}

// runWiCAN checks, identifies, confirms, stages and runs a CUW job on the WiCAN.
func (b *backend) runWiCAN(job *writeJob, src wicanjob.Source) {
	defer b.adapter.Unlock()
	defer job.cancel()
	wr := job.wican
	ctx, c := wr.ctx, wr.client
	mode := wicanjob.ModeWrite
	if wr.dry {
		mode = wicanjob.ModeVerify
	}
	stop := func(err error) {
		job.publish(event{"type": "error", "msg": "Stopped before anything was committed: " + err.Error() + ". Nothing was erased.",
			"recoverable": false, "wican": true, "outcome": "nothing"}, true, nil)
	}
	job.phase("connect", "Checking the WiCAN at "+wr.device)
	if err := wicanjob.Preflight(ctx, c, mode); err != nil {
		stop(err)
		return
	}
	dir := wicanjob.JobDir(time.Now())
	job.phase("preflight", "Reading each core's identity on the WiCAN (10 03, 23, 10 01)")
	ids, err := wicanjob.Identify(ctx, c, dir, src.Cores(), job.uploadNote, src.StockResolver(b.stockLookup))
	if err == nil && job.stopRequested() {
		err = errStoppedEarly
	}
	if err != nil {
		stop(err)
		return
	}
	for _, core := range src.Cores() {
		id := ids[core.Module.Name]
		if id.StockFallback {
			job.log(fmt.Sprintf("%s: installed metadata inferred from stock CUW %s (SHA256 %s); live CID %s, live mirror not verified", core.Module.Label(), id.StockFile, id.StockSHA256, id.InstalledID))
		}
	}
	parts, changes, err := src.Gate(ids)
	if err != nil {
		stop(err)
		return
	}
	var confirm []ecu.Change
	var record []wicanChange
	for _, ch := range changes {
		kind, what := "update", "CUW destination"
		if ch.Reflash() {
			kind = "reflash"
		}
		if ch.BIN {
			what = "BIN"
		}
		job.log(fmt.Sprintf("%s: installed %s, %s %s (%s), %d records", ch.Module.Label(), ch.Installed, what, ch.Target, kind, ch.Records))
		confirm = append(confirm, ecu.Change{Module: ch.Module.Name, Plan: ch.Plan, Installed: ch.Installed})
		record = append(record, wicanChange{Module: ch.Module.Name, Installed: ch.Installed, Target: ch.Target,
			SHA256: ch.Plan.SHA256, Bytes: ch.Plan.Bytes, Records: ch.Records})
	}
	if !wr.dry {
		if err := job.confirmChanges(ctx, confirm); err != nil {
			if job.stopRequested() {
				err = errStoppedEarly
			}
			stop(err)
			return
		}
	}
	job2 := wicanjob.Job{Mode: mode, Parts: parts, Dir: dir, DetailBlocks: wr.dry}
	if wr.dry {
		// a dry run of another image (a tune, an update) finds a difference
		// (02) by design: it still proves the whole path, and erases nothing
		job2.Verify = "any"
	}
	files, params, err := job2.Stage()
	if err != nil {
		stop(err)
		return
	}
	job.phase("staging", "Uploading the records to the WiCAN's SD card")
	err = wicanjob.Upload(ctx, c, dir, files, job.uploadNote)
	if err == nil && job.stopRequested() {
		err = errStoppedEarly
	}
	if err != nil {
		stop(err)
		return
	}
	var rec *wicanRecord
	script := (wicanjob.Job{Dir: dir}).ScriptPath()
	if !wr.dry {
		rec = &wicanRecord{Device: wr.device, Script: script, Params: params, Changes: record, BIN: wr.bin,
			Started: time.Now().UTC().Format(time.RFC3339), Outcome: "running"}
		if err := b.saveWiCAN(rec); err != nil {
			stop(err)
			return
		}
	}
	b.startRun(ctx, job, script, params, rec, true)
}

var errStoppedEarly = errors.New("Stop came before the run started on the WiCAN")

// startRun posts a staged run and follows it. fresh says rec was made for
// this run (a write); a recovery's record is its failed write's, and must
// outlive a refusal.
func (b *backend) startRun(ctx context.Context, job *writeJob, script string, params map[string]any, rec *wicanRecord, fresh bool) {
	c := job.wican.client
	refused := func(err error) {
		if rec != nil && fresh {
			b.dropWiCAN() // nothing started
		}
		msg, outcome := "The WiCAN refused the run: "+err.Error()+". Nothing was erased.", "nothing"
		if rec != nil && !fresh {
			msg, outcome = "The WiCAN did not start the recovery: "+err.Error()+". Nothing changed: the "+wicanjob.PartLabel(rec.Part)+" is still half-written, so keep the ECM powered.", rec.Outcome
		}
		job.publish(event{"type": "error", "msg": msg, "recoverable": !fresh, "wican": true, "outcome": outcome, "part": partOf(rec)}, true, nil)
	}
	if job.stopRequested() {
		refused(errStoppedEarly)
		return
	}
	before, err := c.Status(ctx, 0)
	if err == nil {
		var run int
		run, err = c.Run(ctx, script, params)
		var he *wicanjob.HTTPError
		if err != nil && !errors.As(err, &he) {
			// the request may have reached the WiCAN, which starts the run before it answers
			if run = c.FindRun(before.Run); run != 0 {
				err = nil
			}
		}
		if err == nil {
			b.followWiCAN(ctx, job, run, before.Next, rec)
			return
		}
		if errors.As(err, &he) {
			refused(err)
			return
		}
	}
	if rec != nil {
		rec.Outcome, rec.Error = "lost", err.Error()
		job.keep(b, rec)
	}
	job.publish(event{"type": "error", "wican": true, "outcome": "lost", "recoverable": false, "msg": lostText(job, "Lost track of the run before it was seen starting ("+err.Error()+")")}, true, nil)
}

func partOf(rec *wicanRecord) string {
	if rec == nil {
		return ""
	}
	return rec.Part
}

// lostText says what to do when this computer lost track of a run.
func lostText(job *writeJob, what string) string {
	if job.wican.dry {
		return what + ". The dry run may still be going on the WiCAN; it erases nothing. Power-cycle the ECM once the WiCAN shows no run."
	}
	return what + ". It may still be going on the WiCAN: do not power-cycle the ECM; follow it from the banner."
}

// followWiCAN follows run to its end, publishing its log, phases, progress and
// prompts, then says what to do and updates the record. since is the WiCAN's
// log cursor when the run started.
func (b *backend) followWiCAN(ctx context.Context, job *writeJob, run, since int, rec *wicanRecord) {
	wr := job.wican
	job.mu.Lock()
	wr.run = run
	stopped := wr.stopped
	job.mu.Unlock()
	job.log(fmt.Sprintf("Run %d started on the WiCAN; it goes on if this computer stops.", run))
	if stopped {
		// Stop came while the run's request was on its way
		b.stopWiCAN(ctx, job)
	}
	if rec != nil {
		rec.Run, rec.Since, rec.Outcome = run, since, "running"
		job.keep(b, rec)
	}
	b.traffic.note(fmt.Sprintf("WiCAN run %d on %s: the WiCAN sends the CAN frames itself; its log is in the activity log", run, wr.device))
	phase := ""
	var start time.Time
	first, last, rate := 0, 0, 0.0
	blockDone := map[string]int{}
	blockTotal := map[string]int{}
	blockProgress := b.blockProgress(job)
	logf := func(line string) {
		job.log(line)
		if !wr.dry {
			return
		}
		if module, total, ok := wicanjob.ParseBlockTotal(line); ok {
			blockTotal[module] = total
			blockDone[module] = 0
			blockProgress(0, total)
			return
		}
		module, _, statuses, ok := wicanjob.ParseBlockDiff(line)
		if ok {
			blockDone[module] += len(statuses)
			blockProgress(blockDone[module], blockTotal[module])
		}
	}
	res, err := wr.client.Follow(ctx, run, since, 500*time.Millisecond, logf, func(s wicanjob.Status) {
		if s.Phase != phase {
			phase = s.Phase
			key, msg := wicanPhase(s.Phase, wr.dry)
			job.phase(key, msg)
			start, first, last = time.Time{}, 0, 0
		}
		done, total := s.Progress.Done, s.Progress.Total
		if total <= 0 || done == last && !start.IsZero() {
			return
		}
		if start.IsZero() || done < last {
			start, first = time.Now(), done
		}
		last = done
		if elapsed := time.Since(start).Seconds(); elapsed > 0 {
			rate = float64(done-first) / 1024 / elapsed
		}
		job.publish(progressEvent(done, total, rate), false, nil)
	}, func(text, choices string) (string, error) { return b.wicanRunPrompt(ctx, job, rec, text, choices) })
	if done, total := res.Progress[0], res.Progress[1]; total > 0 && done != last {
		// the poll that saw the run end still carries its last pass's progress
		job.publish(progressEvent(done, total, rate), false, nil)
	}
	b.finishWiCAN(job, res, err, rec)
}

// A job staged by an older app may pause after a combined dry run. End it
// without writing; current app actions always start a fresh standalone job.
func (b *backend) wicanRunPrompt(ctx context.Context, job *writeJob, rec *wicanRecord, text, choices string) (string, error) {
	if text == wicanjob.DryRunReady {
		job.log("This older combined dry run has ended. Power-cycle the ECM and choose Write ECU separately.")
		return "cancel", nil
	}
	return job.prompt(ctx, text, choices)
}

// settle records how rec's run ended, and drops the record once nothing is
// left to do on the WiCAN.
func (b *backend) settle(rec *wicanRecord, o wicanjob.Outcome, res wicanjob.Result) error {
	rec.Outcome, rec.Held, rec.Error, rec.Phase, rec.Recovering = o.Step, o.Held, res.FullError(), res.Phase, false
	if written, seen := wicanjob.HeaderWritten(res.Log); seen {
		rec.HeaderWritten = written
	}
	for _, ch := range rec.Changes {
		if m := wicanjob.MemoryMap(res.Log, wicanjob.PartLabel(ch.Module)); m != "" {
			if rec.Memory == nil {
				rec.Memory = map[string]string{}
			}
			rec.Memory[ch.Module] = m
		}
	}
	rec.Part = o.Part
	if rec.Part == "" && (o.Step == "recover" || o.Step == "inspect") {
		rec.Part = rec.partOfPhase(res.Phase)
	}
	if (o.Step == "done" || o.Step == "nothing") && !o.Held {
		b.dropWiCAN()
		return nil
	}
	return b.saveWiCAN(rec)
}

// finishWiCAN publishes how a WiCAN run ended and keeps or drops its record.
func (b *backend) finishWiCAN(job *writeJob, res wicanjob.Result, err error, rec *wicanRecord) {
	wr := job.wican
	reports := wicanBlockReports(res.Log)
	if err != nil {
		if rec != nil {
			rec.Outcome, rec.Error, rec.Phase = "lost", err.Error(), res.Phase
			rec.Part = rec.partOfPhase(res.Phase)
			job.keep(b, rec)
		}
		job.publish(event{"type": "error", "wican": true, "dry": wr.dry, "reports": reports, "outcome": "lost", "recoverable": false,
			"msg": lostText(job, fmt.Sprintf("Lost track of the run (%v). Last seen: lock %s, ECU %s, %s %d/%d",
				err, res.Lock, res.ECU, res.Phase, res.Progress[0], res.Progress[1]))}, true, nil)
		return
	}
	o := wicanjob.Advise(res)
	if rec != nil {
		if err := b.settle(rec, o, res); err != nil {
			job.log(err.Error())
		}
		if o.Part == "" {
			o.Part = rec.Part // as the last phase named it
		}
	}
	if res.OK && res.Phase == "dry-run-cancelled" {
		job.publish(event{"type": "done", "dry": true, "cancelled": true, "reports": reports, "wican": true, "recoverable": false,
			"outcome": "nothing", "msg": dryRunDeclinedMessage}, true, nil)
		return
	}
	msg := wicanMessage(o, res, wr.dry, job.recover, wr.bin)
	if o.Step == "done" && wr.dry && strings.Contains(strings.Join(res.Log, "\n"), "differs (02)") {
		msg = "The loaders compared every record (17) and nothing was erased: the flash differs from this image (02), as it should for a change. The path to the loaders works. Power-cycle the ECM to leave its loaders."
	}
	if o.Step == "done" || o.Step == "late-stop" {
		if wr.device == wicanVirtual && !wr.dry {
			b.syncVirtual() // the virtual vehicle now holds what was written
		}
		job.publish(event{"type": "done", "msg": msg, "dry": wr.dry, "reports": reports, "wican": true, "outcome": o.Step, "held": o.Held}, true, nil)
		return
	}
	part := o.Part
	if rec != nil {
		part = rec.Part
	}
	job.publish(event{"type": "error", "msg": msg, "dry": wr.dry, "reports": reports, "wican": true, "outcome": o.Step, "part": part, "held": o.Held,
		"recoverable": o.Step == "recover"}, true, nil)
}

// wicanBlockReports reconstructs the compact per-record map emitted by the
// WiCAN's standalone detailed verify. The adapter logs ranges rather than one
// line per 4 KiB record so its small ring buffer is not overwhelmed. Missing
// records are deliberately left out; the browser renders them as unchecked.
func wicanBlockReports(lines []string) []ecu.ThroughputReport {
	type detail struct {
		total  int
		blocks []ecu.BlockComparison
	}
	var order []string
	m := map[string]*detail{}
	for _, line := range lines {
		if module, total, ok := wicanjob.ParseBlockTotal(line); ok {
			if m[module] == nil {
				m[module] = &detail{}
				order = append(order, module)
			}
			m[module].total = total
			continue
		}
		module, first, statuses, ok := wicanjob.ParseBlockDiff(line)
		if !ok {
			continue
		}
		if m[module] == nil {
			m[module] = &detail{}
			order = append(order, module)
		}
		for page, status := range statuses {
			block := ecu.BlockComparison{Page: first + page, Offset: (first + page) * firmware.PageSize, Bytes: firmware.PageSize}
			switch status {
			case 'M':
				block.Status = "match"
			case 'D':
				block.Status = "different"
			case 'E':
				block.Status, block.Error = "error", "WiCAN dry-run block error"
			}
			m[module].blocks = append(m[module].blocks, block)
		}
	}
	var reports []ecu.ThroughputReport
	for _, module := range order {
		d := m[module]
		if d.total == 0 {
			for _, block := range d.blocks {
				if block.Page+1 > d.total {
					d.total = block.Page + 1
				}
			}
		}
		reports = append(reports, ecu.ThroughputReport{Module: module, Records: d.total, Blocks: d.blocks})
	}
	return reports
}

// wicanMessage says what a run's outcome leaves the operator to do.
func wicanMessage(o wicanjob.Outcome, res wicanjob.Result, dry, recover, bin bool) string {
	release := ""
	if o.Held {
		release = ", then release the WiCAN's lock from the banner"
	}
	why := ""
	if e := res.FullError(); e != "" {
		why = " (" + e + ")"
	}
	part := wicanjob.PartLabel(o.Part)
	switch o.Step {
	case "done":
		switch {
		case dry:
			return "Every record matches the flash: each loader compared its part's records (17), and nothing was erased. Power-cycle the ECM to leave its loaders."
		case recover:
			return "The WiCAN recovered the part. Power-cycle the ECM to start it, then read IDs."
		case bin:
			return "The WiCAN wrote the BIN and the loader took its finalizer (55). Power-cycle the ECM to start it, then read IDs."
		}
		return "The WiCAN wrote the update and the loader verified every record (17); reprogramming ended (80). Power-cycle the ECM to start it, then read IDs."
	case "late-stop":
		return "Every part was written and verified; Stop came too late to keep any from starting. Power-cycle the ECM" + release + "."
	case "nothing":
		return "Stopped before anything was committed" + why + ". Nothing was erased. Power-cycle the ECM if it was armed."
	case "recover":
		return "The " + part + " is half-written" + why + ". Keep the ECM powered and use Recover in the banner; the WiCAN holds its flash lock."
	case "power-cycle":
		return "Nothing on the ECM is half-written" + why + ". Power-cycle it" + release + "."
	case "check-tcm":
		return "The TCM is written and verified, but its end of programming (65) went unanswered" + why + ". Do not recover it: power-cycle the ECM and check that the TCM answers" + release + "."
	case "check-bin":
		return "Every record of the " + part + " was written, but its finalizer (55) went unanswered" + why + ". Do not recover now: power-cycle the ECM and read IDs. If it runs" + release + "; if it does not boot, recover it with yotaflash wican recover -force -password target."
	}
	return fmt.Sprintf("The ECU state is %q%s. Keep the ECM powered and read the log before doing anything else.", o.ECU, why)
}

// wicanPhase names a script phase for the page: the step key the CUW step
// list follows and the line it shows.
func wicanPhase(phase string, dry bool) (string, string) {
	label, pass, ok := strings.Cut(phase, ": ")
	if !ok {
		switch phase {
		case wicanjob.DryRunReady:
			return "dry_complete", "Dry run complete; waiting for write authorization"
		case "dry-run-cancelled":
			return "dry_complete", "Dry run complete; writing declined; nothing erased"
		case "arm":
			return "arming", "Arming the ECM: gateway unlock, programming sessions, both cores into their loaders"
		case "end":
			return "finalizing", "Ending reprogramming (80 on 0x720)"
		case "identify", "check":
			return "onwican", "The WiCAN checks the cores' identity before the arm"
		}
		return "wican", phase
	}
	switch {
	case pass == "preverify":
		return "preverifying", label + ": verifying transfer before erase (17)"
	case pass == "close dry loader":
		return "verifying", label + ": closing the dry-run loader (65); nothing erased"
	case pass == "login":
		return "login", label + ": logging in to its loader"
	case pass == "erase":
		return "flash_started", label + ": erasing (42)"
	case pass == "header":
		return "flash_started", label + ": erasing the last page and writing the header record"
	case pass == "finalize":
		return "finalizing", label + ": the finalizer (55)"
	case pass == "write":
		return "flash_started", label + ": writing the records"
	case pass == "verify" && dry:
		return "verifying", label + ": the loader compares every record with its flash (17); nothing is erased"
	case pass == "verify blocks":
		return "verifying", label + ": comparing each 4 KiB block (17); nothing is erased"
	case pass == "verify":
		return "verifying", label + ": the loader verifies every record (17)"
	case pass == "load records":
		return "onwican", label + ": the WiCAN loads the records from its SD card"
	case strings.HasPrefix(pass, "waiting for the loader"):
		return "waiting", label + ": the write failed; waiting for the loader to try again (keep the ECM powered)"
	case pass == "find the loader":
		return "arming", label + ": finding the loader"
	}
	return "wican", phase
}

// wicanReadClient reaches the WiCAN a read runs on. The virtual WiCAN reads
// the rehearsal ECM a virtual write left, or one holding the virtual ECU's
// flash.
func (b *backend) wicanReadClient(device string) (*wicanjob.Client, error) {
	c, device, err := b.wicanClient(device)
	if err != nil || device != wicanVirtual {
		return c, err
	}
	b.mu.Lock()
	have := b.sim != nil
	b.mu.Unlock()
	if !have {
		if _, err := b.programLink("sim://", b.virtualImage(), false, nil); err != nil {
			return nil, err
		}
	}
	return c, nil
}

// followWiCANRead is POST /api/read/follow?device=: take over the read the
// WiCAN runs (one this server does not follow: started before it restarted,
// or by the CLI), as a read job a reloaded page attaches to.
func (b *backend) followWiCANRead(w http.ResponseWriter, device string) {
	c, err := b.wicanReadClient(device)
	if err != nil {
		failure(w, 400, err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	st, err := c.Status(ctx, 0)
	cancel()
	if err != nil {
		failure(w, 502, fmt.Errorf("the WiCAN at %s: %w", device, err))
		return
	}
	module, ok := wicanjob.ReadingModule(st)
	if !ok {
		failure(w, 409, fmt.Errorf("the WiCAN runs no read (run %d, phase %q)", st.Run, st.Phase))
		return
	}
	if !b.adapter.TryLock() {
		failure(w, 409, b.busyError())
		return
	}
	rctx, rcancel := context.WithCancel(context.Background())
	job := &readJob{id: randomID(), cancel: rcancel, changes: make(chan struct{}),
		about: event{"device": device, "module": module.Name}}
	b.mu.Lock()
	b.latest = job
	b.mu.Unlock()
	go b.runWiCANRead(rctx, job, c, module, fmt.Sprintf("Following run %d, the read of the %s on the WiCAN Pro at %s", st.Run, module.Label(), strings.TrimPrefix(c.Base, "http://")),
		func(logf func(string), show func(wicanjob.Status)) (wicanjob.ReadResult, error) {
			return wicanjob.FollowRead(rctx, c, st.Run, 0, module, 0, logf, show)
		})
	reply(w, 202, event{"job": job.id, "device": device, "module": module.Name})
}

// startWiCANRead reads one module's flash on the WiCAN.
func (b *backend) startWiCANRead(ctx context.Context, job *readJob, c *wicanjob.Client, size int, module ecu.Module) {
	b.runWiCANRead(ctx, job, c, module, fmt.Sprintf("Reading the %s on the WiCAN Pro at %s", module.Label(), strings.TrimPrefix(c.Base, "http://")),
		func(logf func(string), show func(wicanjob.Status)) (wicanjob.ReadResult, error) {
			if err := wicanjob.Preflight(ctx, c, wicanjob.ModeRead); err != nil {
				return wicanjob.ReadResult{}, err
			}
			return wicanjob.Read(ctx, c, wicanjob.JobDir(time.Now()), module, size, logf, show)
		})
}

// runWiCANRead runs a read on the WiCAN with the read's events: the WiCAN
// reads into its SD card on its own, then the image is downloaded and
// checked. A read commits nothing, so Cancel stops the run.
func (b *backend) runWiCANRead(ctx context.Context, job *readJob, c *wicanjob.Client, module ecu.Module, intro string,
	read func(logf func(string), show func(wicanjob.Status)) (wicanjob.ReadResult, error)) {
	defer b.adapter.Unlock()
	defer job.cancel()
	logf := func(msg string) { job.publish(event{"type": "log", "msg": msg}, false, nil) }
	logf(intro)
	var res wicanjob.ReadResult
	var err error
	{
		var shown throttle
		var began time.Time
		base := 0
		res, err = read(logf, func(s wicanjob.Status) {
			done, total := s.Progress.Done, s.Progress.Total
			if total == 0 {
				return
			}
			if began.IsZero() {
				began, base = time.Now(), done
			}
			rate := 0.0
			if t := time.Since(began).Seconds(); t > 0 {
				rate = float64(done-base) / 1024 / t
			}
			if shown.due(done, total) {
				job.publish(progressEvent(done, total, rate), false, nil)
			}
		})
	}
	switch {
	case errors.Is(err, context.Canceled):
		job.publish(event{"type": "cancelled"}, true, nil)
	case err != nil:
		job.publish(event{"type": "error", "msg": err.Error()}, true, nil)
	default:
		logf(fmt.Sprintf("Downloaded %s from the WiCAN (a copy stays on its card)", res.Path))
		name := dumpName(parseCalibrationIDs(res.IDs), partNumber(res.Image), time.Now())
		job.completeRead(name, res.Image, module.Name)
	}
}

// progressEvent is a progress event in the read's shape (rate in KiB/s).
func progressEvent(done, total int, rate float64) event {
	return event{"type": "progress", "done": done, "total": total,
		"pct": math.Round(float64(done)*1000/float64(total)) / 10, "rate": math.Round(rate*10) / 10}
}

// uploadNote logs a file going to the WiCAN's SD card.
func (j *writeJob) uploadNote(path string, size int) {
	j.log(fmt.Sprintf("Uploading %s (%s)", path, byteSize(size)))
}

func byteSize(n int) string {
	if n >= 1024 {
		return fmt.Sprintf("%d KiB", (n+512)/1024)
	}
	return fmt.Sprintf("%d B", n)
}

func (j *writeJob) log(msg string) { j.publish(event{"type": "log", "msg": msg}, false, nil) }

// keep saves the record, and says so on the log when it cannot.
func (j *writeJob) keep(b *backend, rec *wicanRecord) {
	if err := b.saveWiCAN(rec); err != nil {
		j.log(err.Error())
	}
}

// prompt asks the page a run's question, unless a recovery already gave the
// answer to the script's power question.
func (j *writeJob) prompt(ctx context.Context, text, choices string) (string, error) {
	wr := j.wican
	options := strings.Split(choices, ",")
	if wr.powered != "" {
		for _, o := range options {
			if o == wr.powered {
				j.log(fmt.Sprintf("%s → %s", text, o))
				return o, nil
			}
		}
	}
	j.mu.Lock()
	wr.asking = true
	j.mu.Unlock()
	defer func() {
		j.mu.Lock()
		wr.asking = false
		j.mu.Unlock()
	}()
	j.publish(event{"type": "prompt", "text": text, "choices": options}, false, nil)
	timer := time.NewTimer(wicanAsk)
	defer timer.Stop()
	select {
	case a := <-wr.prompts:
		j.log(fmt.Sprintf("%s → %s", text, a))
		return a, nil
	case <-wr.stop:
		// the WiCAN abandons a stopped run's question; it gets no answer
		return "", wicanjob.ErrNoAnswer
	case <-timer.C:
		return "", errors.New("the run's question went unanswered")
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// answerPrompt delivers the page's answer to the open prompt.
func (j *writeJob) answerPrompt(value string) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.wican == nil {
		return errors.New("this run asks nothing now")
	}
	if !j.wican.asking {
		return errors.New("this run asks nothing now")
	}
	select {
	case j.wican.prompts <- value:
		j.wican.asking = false
		return nil
	default:
		return errors.New("an answer is already on its way")
	}
}

// stopWiCAN presses Stop on the WiCAN for a running job: before the commit
// the run ends with nothing erased; after it, a part that has not started
// does not start.
func (b *backend) stopWiCAN(ctx context.Context, job *writeJob) (bool, error) {
	if job.wican == nil {
		return false, errors.New("only a WiCAN run can be stopped")
	}
	wr := job.wican
	job.mu.Lock()
	run, awaiting := wr.run, job.awaiting
	if run == 0 {
		wr.stopped = true
	}
	job.mu.Unlock()
	select {
	case <-wr.stop:
	default:
		close(wr.stop)
	}
	if run == 0 {
		// before the run: it is not posted (an open hold is aborted)
		if awaiting {
			job.answer(answer{abort: true}, 0)
		}
		job.log("Stop noted: the run will not start on the WiCAN, and nothing is erased.")
		return false, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	abort, err := job.wican.client.Stop(ctx)
	if err != nil {
		return false, err
	}
	if abort {
		job.log("Stop delivered: the run was asked to stop; the part being written finishes, and a part that has not started does not start.")
	} else {
		job.log("Stop delivered: the run stops before anything is erased.")
	}
	return abort, nil
}

// startWiCANRecover reruns the recorded write's job in recover mode for one
// part, with the files it staged (the WiCAN refuses uploads under its lock).
func (b *backend) startWiCANRecover(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	powered := q.Get("powered")
	if powered != "still-powered" && powered != "power-cycled" {
		failure(w, 400, errors.New("say whether the ECM stayed powered: powered=still-powered or power-cycled"))
		return
	}
	password := q.Get("password")
	if password == "" {
		password = "installed"
	}
	rec, err := b.wicanPending()
	if err != nil {
		failure(w, 500, err)
		return
	}
	if rec == nil {
		failure(w, 409, errors.New("no WiCAN write is pending"))
		return
	}
	switch rec.Outcome {
	case "recover", "lost", "running":
		// a part may be half-written; the WiCAN's lock and ECU state decide next
	default:
		// a verified TCM whose 65 went unanswered, or a state the script did not name,
		// must not be erased again from here: the CLI's recover -force is the way
		failure(w, 409, fmt.Errorf("the last run left nothing to recover from here (%s): %s", rec.Outcome, rec.Error))
		return
	}
	saved := wicanjob.Saved{Device: rec.Device, Script: rec.Script, Params: rec.Params}
	// the part is the one the script (or the run's last phase) named, never a pick:
	// recovering the other part would erase a verified one and drop this record
	part := rec.Part
	if part == "" {
		if p := rec.parts(); len(p) == 1 {
			part = p[0]
		}
	}
	if part == "" {
		failure(w, 409, errors.New("the record does not say which part is half-written: recover it with yotaflash wican recover -part"))
		return
	}
	if asked := q.Get("part"); asked != "" && asked != part {
		failure(w, 409, fmt.Errorf("the record says the %s is half-written, not the %s", wicanjob.PartLabel(part), wicanjob.PartLabel(asked)))
		return
	}
	params, part, err := saved.RecoverParams(part, password)
	if err != nil {
		failure(w, 400, err)
		return
	}
	if m := rec.Memory[part]; m != "" {
		params[part+"_memory"] = m // the loader must report the interrupted write's map again
	}
	c, device, err := b.wicanClient(rec.Device)
	if err != nil {
		failure(w, 400, err)
		return
	}
	if !b.adapter.TryLock() {
		failure(w, 409, b.busyError())
		return
	}
	if p, err := b.pending(); err != nil || p != nil {
		b.adapter.Unlock()
		failure(w, 409, errors.New("an interrupted local write is pending; recover it first"))
		return
	}
	job := b.newWiCANJob(c, device, false, true, false)
	job.wican.powered = powered
	go b.runWiCANRecover(job, rec, params, part)
	reply(w, 202, event{"job": job.id})
}

func (b *backend) runWiCANRecover(job *writeJob, rec *wicanRecord, params map[string]any, part string) {
	defer b.adapter.Unlock()
	defer job.cancel()
	ctx, c := job.wican.ctx, job.wican.client
	stop := func(err error) {
		job.publish(event{"type": "error", "msg": "Recovery not started: " + err.Error() + ".", "recoverable": true,
			"wican": true, "outcome": rec.Outcome, "part": rec.Part}, true, nil)
	}
	job.phase("connect", "Checking the WiCAN at "+rec.Device)
	sc, st, err := wicanjob.Check(ctx, c)
	if err != nil {
		stop(err)
		return
	}
	if p := wicanjob.RecoverProblem(sc, st, false); p != "" {
		stop(errors.New(p))
		return
	}
	job.log(fmt.Sprintf("WiCAN lock: %s, ECU: %s, commit %q. Recovering the %s with the files staged on its SD card.", st.Lock, st.ECUState, st.Commit, wicanjob.PartLabel(part)))
	var change ecu.Change
	for _, ch := range rec.Changes {
		if ch.Module == part {
			change = ecu.Change{Module: ch.Module, Installed: ch.Installed}
			change.Plan.Calibration, change.Plan.SHA256, change.Plan.Bytes = ch.Target, ch.SHA256, ch.Bytes
		}
	}
	if change.Module == "" {
		stop(fmt.Errorf("the record has no %s part", part))
		return
	}
	if err := job.confirmChanges(ctx, []ecu.Change{change}); err != nil {
		stop(err)
		return
	}
	if job.stopRequested() {
		stop(errStoppedEarly)
		return
	}
	if rec.Device == wicanVirtual && job.wican.powered == "power-cycled" {
		b.mu.Lock()
		if b.sim != nil {
			b.sim.PowerCycle() // as the operator did to the bench ECM
		}
		b.mu.Unlock()
	}
	rec.Part, rec.Recovering = part, true
	b.startRun(ctx, job, rec.Script, params, rec, false)
}
