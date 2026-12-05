package wicanjob

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/bachajon/YotaFlash/internal/ecu"
)

// Virtual is a WiCAN Pro's script-engine flash API served on this computer.
// Each run executes the uploaded script in wican-flash-sim (the Berry VM and
// the firmware's own flash binding files) against Link, while the run state,
// the numbered log and the flash lock are kept here as script_engine_flash.c
// keeps them, so the web UI can rehearse on-device flashing against its
// virtual ECU and tests can drive a whole job through the real Client.
//
// Where the device and this differ: runs are SD-card scripts only ("path"),
// print() output is not captured ("output" stays empty), with Allow
// reflash off a run fails at once with the error the first flash binding
// raises on the device, and a prompt's open time, which counts against
// max_runtime_ms at its real length, is checked when the answer comes (the
// device checks at the script's next budget-checked binding).
type Virtual struct {
	Sim string // the wican-flash-sim binary
	// Link is the bus a run talks to; it is called as each run starts and
	// never closed here. It must answer as a VirtualProgram does: a reply is
	// queued by the Send that asked for it, since the simulator's clock is
	// virtual and a receive looks once.
	Link  func() ecu.Link
	Speed float64 // virtual seconds per real second (8: an 80 s write takes 10 s); 0: as fast as it goes
	// Enabled, AllowReflash and MaxRuntimeMS are the WiCAN's Settings,
	// Scripts switches; set them before serving.
	Enabled      bool
	AllowReflash bool
	MaxRuntimeMS int

	root, sd string
	born     time.Time
	quit     chan struct{} // closed by Close

	mu       sync.Mutex
	closed   bool
	lock     string // idle, committed, failed or recovery
	running  bool
	run      int
	phase    string
	ecuState string
	commit   string
	abort    bool // Stop after the commit: a request the script reads
	kill     bool // Stop before the commit
	pending  bool // a Stop the simulator has not been told yet
	done     int
	total    int
	prompt   *virtualPrompt
	answer   chan promptReply // the open prompt's one answer
	result   *virtualResult
	lines    []virtualLine
	next     int
	clockMS  int64 // the log clock where the last run left it
	cmd      *exec.Cmd
	ended    chan struct{} // closed when the last run is over
}

type virtualPrompt struct {
	Text    string `json:"text"`
	Choices string `json:"choices"`
}

// promptReply ends a prompt's wait: the operator's answer, or a Stop that
// abandoned it (se_flash_ask's alive() went false).
type promptReply struct {
	value     string
	abandoned bool
}

type virtualResult struct {
	Run   int    `json:"run"`
	OK    bool   `json:"ok"`
	Error string `json:"error"`
}

type virtualLine struct {
	N   int    `json:"n"`
	MS  int64  `json:"ms"`
	Msg string `json:"msg"`
}

// The device's buffer sizes (script_engine_flash.c, do_run's err_line):
// what the status shows of each field. The log ring is SE_LOG_LINES.
const (
	virtualLogLines  = 96
	virtualPhaseMax  = 47
	virtualStateMax  = 15
	virtualLabelMax  = 63
	virtualPromptMax = 199
	virtualChoiceMax = 119
	virtualAnswerMax = 95
	virtualErrorMax  = 159
	virtualScriptMax = 64 * 1024
)

const lockedMsg = "locked: an ECU is being flashed"

// What the simulator's runs end with where the Virtual stands in for the
// device: a prompt it abandons is answered with a line that is not "A ..."
// (se_flash_ask then fails, as when alive() goes false), and a kill reaches
// the simulator as "K abort", which it takes for Stop.
const (
	abandonReply  = "X"
	simAbandoned  = "flash_error: prompt abandoned: the run was asked to stop"
	simKilled     = "killed: script stopped by request"
	simRefused    = "killed: Stop was pressed: not committed"
	simTimeout    = "timeout: script exceeded max_runtime_ms"
	simStartUS    = 1_000_000 // sim.c's s_now at the start: the run's s_run_start
	simLineMax    = 1 << 20
	simLineBuffer = 64 << 10
)

// NewVirtual returns a WiCAN with the script engine and Allow reflash on,
// the max runtime a read needs (more than a write's), and an empty SD card in
// a temp folder.
func NewVirtual(sim string, link func() ecu.Link) (*Virtual, error) {
	if _, err := os.Stat(sim); err != nil {
		return nil, fmt.Errorf("wican-flash-sim: %w", err)
	}
	root, err := os.MkdirTemp("", "yotaflash-wican-")
	if err != nil {
		return nil, err
	}
	sd := filepath.Join(root, "sd")
	if err := os.Mkdir(sd, 0o755); err != nil {
		os.RemoveAll(root)
		return nil, err
	}
	return &Virtual{Sim: sim, Link: link, Enabled: true, AllowReflash: true, MaxRuntimeMS: ReadRuntimeMS,
		root: root, sd: sd, born: time.Now(), quit: make(chan struct{}), lock: "idle", next: 1}, nil
}

// SD is the SD card's folder on this computer: /sd/x is <SD()>/x.
func (v *Virtual) SD() string { return v.sd }

// Close kills a running simulator and removes the SD card. A run that is
// blocked in its link's Send keeps Close waiting until the link lets go.
func (v *Virtual) Close() error {
	v.mu.Lock()
	if v.closed {
		v.mu.Unlock()
		return nil
	}
	v.closed = true
	close(v.quit)
	cmd, ended := v.cmd, v.ended
	v.mu.Unlock()
	if cmd != nil {
		cmd.Process.Kill()
	}
	if ended != nil {
		<-ended
	}
	return os.RemoveAll(v.root)
}

// ServeHTTP answers the routes YotaFlash's Client uses, behind the device's
// lock gate (se_lock_http_allowed): while a flash holds the lock only the
// run's own controls, and a recovery run, get through.
func (v *Virtual) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var h func(http.ResponseWriter, *http.Request)
	switch r.Method + " " + r.URL.Path {
	case "GET /api/scripts":
		h = v.scripts
	case "GET /api/scripts/status":
		h = v.status
	case "POST /api/scripts/run":
		h = v.start
	case "POST /api/scripts/answer":
		h = v.answerPrompt
	case "POST /api/scripts/stop":
		h = v.stop
	case "POST /api/scripts/release":
		h = v.release
	case "POST /api/fs/mkdir":
		h = v.mkdir
	case "POST /api/fs/upload":
		h = v.upload
	case "GET /api/fs/list":
		h = v.list
	case "GET /api/fs/download":
		h = v.download
	default:
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
		return
	}
	if !v.httpAllowed(r.Method, r.URL.Path) {
		writeJSON(w, http.StatusLocked, map[string]any{"error": lockedMsg})
		return
	}
	h(w, r)
}

func (v *Virtual) httpAllowed(method, path string) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.lock == "idle" || method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions {
		return true
	}
	switch path {
	case "/api/scripts/stop", "/api/scripts/answer", "/api/scripts/release":
		return true
	case "/api/scripts/run":
		return v.lock != "committed" && !v.running
	}
	return false
}

func writeJSON(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(body)
}

// refuse is the script routes' error reply.
func refuse(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{"ok": false, "error": msg})
}

// cut keeps at most n bytes of s, as the device's fixed buffers do, without
// splitting a character.
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func (v *Virtual) scripts(w http.ResponseWriter, _ *http.Request) {
	v.mu.Lock()
	busy := v.running
	v.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"scripts": []any{}, "dir": "/data/scripts", "busy": busy,
		"enabled": v.Enabled, "max_runtime_ms": v.MaxRuntimeMS})
}

type virtualProgress struct {
	Done  int `json:"done"`
	Total int `json:"total"`
}

type virtualStatus struct {
	Lock           string          `json:"lock"`
	Running        bool            `json:"running"`
	Async          bool            `json:"async"`
	Run            int             `json:"run"`
	Phase          string          `json:"phase"`
	ECUState       string          `json:"ecu_state"`
	Commit         string          `json:"commit"`
	AbortRequested bool            `json:"abort_requested"`
	Progress       virtualProgress `json:"progress"`
	Prompt         *virtualPrompt  `json:"prompt,omitempty"`
	Result         *virtualResult  `json:"result,omitempty"`
	Log            []virtualLine   `json:"log"`
	Next           int             `json:"next"`
	AllowReflash   bool            `json:"allow_reflash"`
	Output         string          `json:"output"`
}

// status is se_flash_status: the last run, with the log lines after since.
// The reply is copied under the lock and written after it, so a client that
// stops reading holds up only itself.
func (v *Virtual) status(w http.ResponseWriter, r *http.Request) {
	since, _ := strconv.Atoi(r.URL.Query().Get("since"))
	v.mu.Lock()
	// a cursor past the end means the device restarted since: start over
	if since >= v.next || since < 0 {
		since = 0
	}
	st := virtualStatus{Lock: v.lock, Running: v.running, Async: v.running, Run: v.run, Phase: v.phase,
		ECUState: v.ecuState, Commit: v.commit, AbortRequested: v.abort,
		Progress: virtualProgress{v.done, v.total}, Log: []virtualLine{}, Next: v.next, AllowReflash: v.AllowReflash}
	if v.prompt != nil {
		p := *v.prompt
		st.Prompt = &p
	}
	if v.result != nil {
		res := *v.result
		st.Result = &res
	}
	for _, l := range v.lines {
		if l.N > since {
			st.Log = append(st.Log, l)
		}
	}
	v.mu.Unlock()
	writeJSON(w, http.StatusOK, st)
}

// smallBody reads the small JSON body of answer and release, as the device
// does (1 to 255 bytes); false when it has refused the request.
func smallBody(w http.ResponseWriter, r *http.Request, into any) bool {
	data, err := io.ReadAll(io.LimitReader(r.Body, 256))
	switch {
	case err != nil || len(data) == 0 || len(data) >= 256:
		refuse(w, http.StatusBadRequest, "missing or big body")
	case json.Unmarshal(data, into) != nil:
		refuse(w, http.StatusBadRequest, "invalid json")
	default:
		return true
	}
	return false
}

// start is POST /api/scripts/run with "async": true and an SD "path".
func (v *Virtual) start(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Path   string          `json:"path"`
		Async  bool            `json:"async"`
		Params json.RawMessage `json:"params"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in); err != nil {
		refuse(w, http.StatusBadRequest, "invalid json")
		return
	}
	if !in.Async || in.Path == "" {
		refuse(w, http.StatusBadRequest, `the virtual WiCAN runs SD-card scripts asynchronously: "path" and "async": true`)
		return
	}
	host, ok := v.hostPath(in.Path)
	if !ok || len(in.Path) >= 128 {
		refuse(w, http.StatusBadRequest, `bad name, or a path outside /sd/ (no "..")`)
		return
	}
	src, err := os.ReadFile(host)
	switch {
	case err != nil:
		refuse(w, http.StatusNotFound, "no such script")
		return
	case len(src) == 0 || len(src) > virtualScriptMax:
		refuse(w, http.StatusRequestEntityTooLarge, "the script is empty or over 64 KB")
		return
	}
	params := []byte(in.Params)
	if len(params) == 0 || params[0] != '{' {
		params = []byte("{}")
	}

	v.mu.Lock()
	switch {
	case v.closed:
		v.mu.Unlock()
		refuse(w, http.StatusServiceUnavailable, "the virtual WiCAN is closed")
		return
	case !v.Enabled || v.running:
		v.mu.Unlock()
		refuse(w, http.StatusConflict, "busy or script_engine disabled")
		return
	}
	// se_flash_run_begin
	v.run++
	v.running = true
	v.phase, v.done, v.total = "", 0, 0
	v.result, v.prompt = nil, nil
	v.abort, v.kill, v.pending = false, false, false
	if v.lock == "idle" {
		v.ecuState = "untouched"
	}
	job := virtualRun{n: v.run, src: src, params: params, locked: v.lock != "idle",
		allowReflash: v.AllowReflash, maxRuntimeMS: v.MaxRuntimeMS, speed: v.Speed,
		baseMS: max(time.Since(v.born).Milliseconds(), v.clockMS)}
	v.answer = make(chan promptReply, 1)
	v.ended = make(chan struct{})
	ended := v.ended
	v.mu.Unlock()

	go func() {
		defer close(ended)
		job.ok, job.text = v.execute(&job)
		v.finish(&job)
	}()
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true, "async": true, "run": job.n})
}

// virtualRun is one run's inputs and where its clock got to.
type virtualRun struct {
	n            int
	src, params  []byte
	locked       bool
	allowReflash bool
	maxRuntimeMS int
	speed        float64
	baseMS       int64 // the log clock at the simulator's t=0
	clockUS      int64 // the simulator's clock
	// waitedUS is the real time its prompts were open. The simulator's clock
	// stands still at a prompt, but the device's budget and log clock are
	// real time since the run was requested, so the wait counts there.
	waitedUS int64
	// overrun: the run went past max_runtime_ms with its prompts' time,
	// which the simulator cannot see; the Virtual ends it as the device's
	// next se_check_budget would. overrunDue: not yet told ("K abort").
	overrun, overrunDue bool
	ok                  bool
	text                string
}

// overBudget is se_check_budget's timeout on the device's clock: the run's
// virtual time plus its prompts' real time. Without a prompt the simulator
// applies max_runtime_ms itself, on the same numbers.
func (job *virtualRun) overBudget() bool {
	return job.waitedUS > 0 && job.maxRuntimeMS > 0 &&
		(job.clockUS-simStartUS+job.waitedUS)/1000 > int64(job.maxRuntimeMS)
}

// logMS is the log clock now: it moves with the simulator and with the time
// a prompt was open, as the device's tick count does.
func (job *virtualRun) logMS() int64 { return job.baseMS + (job.clockUS+job.waitedUS)/1000 }

// execute runs the simulator to its end and returns how the script ended.
func (v *Virtual) execute(job *virtualRun) (bool, string) {
	if !job.allowReflash {
		return false, "flash_error: needs Allow reflash (script_engine.allow_reflash)"
	}
	if v.Link == nil {
		return false, "the virtual WiCAN has no bus"
	}
	link := v.Link()
	if link == nil {
		return false, "the virtual WiCAN has no bus"
	}
	script := filepath.Join(v.root, fmt.Sprintf("run-%d.be", job.n))
	pfile := filepath.Join(v.root, fmt.Sprintf("run-%d.json", job.n))
	defer os.Remove(script)
	defer os.Remove(pfile)
	// the device runs the script it read at the request, whatever the card holds later
	if err := os.WriteFile(script, job.src, 0o644); err != nil {
		return false, err.Error()
	}
	if err := os.WriteFile(pfile, job.params, 0o644); err != nil {
		return false, err.Error()
	}
	args := []string{"-script", script, "-params", pfile, "-sd", v.sd, "-max_runtime_ms", strconv.Itoa(job.maxRuntimeMS)}
	if job.locked {
		args = append(args, "-locked", "1") // can_start() then refuses, as under the device's lock
	}
	cmd := exec.Command(v.Sim, args...)
	in, err := cmd.StdinPipe()
	if err != nil {
		return false, err.Error()
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return false, err.Error()
	}
	var stderr tailBuffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return false, "wican-flash-sim: " + err.Error()
	}
	v.mu.Lock()
	v.cmd = cmd
	if v.closed {
		cmd.Process.Kill()
	}
	v.mu.Unlock()

	// stdout is read on its own goroutine, so a prompt's wait sees the
	// simulator die (gone closes at its EOF)
	lines, gone, drop := make(chan string), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(gone)
		defer close(lines)
		sc := bufio.NewScanner(out)
		sc.Buffer(make([]byte, simLineBuffer), simLineMax)
		for sc.Scan() {
			select {
			case lines <- sc.Text():
			case <-drop: // drive is over: what comes after is discarded
			}
		}
		io.Copy(io.Discard, out) // past an over-long line: never leave the simulator blocked
	}()
	ok, text, ended := v.drive(job, link, in, lines, gone)
	close(drop)
	in.Close()
	<-gone // Wait closes stdout: every read must be over first
	werr := cmd.Wait()
	v.mu.Lock()
	v.cmd = nil
	v.mu.Unlock()
	if ended {
		return ok, text
	}
	// no Z line: the simulator died, or the bus protocol broke
	if text == "" {
		text = stderr.lastLine()
	}
	if text == "" && werr != nil {
		text = "wican-flash-sim: " + werr.Error()
	}
	if text == "" {
		text = "wican-flash-sim stopped without a result"
	}
	return false, text
}

// drive answers the simulator's bus, event and prompt lines until its Z
// line (ended) or until it stops answering (lines closes at its EOF).
func (v *Virtual) drive(job *virtualRun, link ecu.Link, in io.Writer, lines <-chan string, gone <-chan struct{}) (ok bool, text string, ended bool) {
	pace := pacer{speed: job.speed}
	for line := range lines {
		kind, rest, _ := strings.Cut(line, " ")
		if kind == "Z" {
			status, text, _ := strings.Cut(rest, " ")
			return status == "ok", text, true
		}
		at, rest, _ := strings.Cut(rest, " ")
		t, err := strconv.ParseInt(at, 10, 64)
		if err != nil {
			return false, fmt.Sprintf("wican-flash-sim: unexpected line %q", cut(line, 80)), false
		}
		if t > job.clockUS {
			job.clockUS = t
			pace.at(t)
		}
		// past a prompt the budget counts time the simulator never saw: once
		// it is spent the device's next budget check raises (a kill the
		// simulator gets at its next event, never past the commit)
		if !job.overrun && job.overBudget() && !v.committed() {
			job.overrun, job.overrunDue = true, true
		}
		var reply string
		switch kind {
		case "T":
			reply = sendLine(link, rest)
		case "R":
			reply = "N"
			if f, err := link.Receive(time.Now()); err == nil {
				reply = fmt.Sprintf("F %d %X 0 %X", job.clockUS, f.ID, f.Data)
			}
		case "E":
			reply = v.event(rest, job.logMS(), job.overrunDue)
			job.overrunDue = false
		case "A":
			reply = abandonReply
			if job.overrun {
				break // the device's budget check ends the run before a prompt opens
			}
			answer, answered, waited := v.ask(rest, gone)
			job.waitedUS += waited.Microseconds()
			switch {
			case !answered:
			case job.overBudget() && !v.committed():
				// the answer came past max_runtime_ms: the device hands it to
				// the script and its next budget check raises (toyota_gen2.be
				// calls flash_phase next); here the prompt fails instead
				job.overrun = true
			default:
				reply = "A " + answer
			}
		default:
			return false, fmt.Sprintf("wican-flash-sim: unexpected line %q", cut(line, 80)), false
		}
		if _, err := io.WriteString(in, reply+"\n"); err != nil {
			break
		}
	}
	return false, "", false
}

// sendLine puts a T line's frame on the link: "<id> <ext> [<hex>]".
func sendLine(link ecu.Link, rest string) string {
	f := strings.Fields(rest)
	if len(f) < 2 || f[1] != "0" {
		return "E" // a 29-bit frame: not on this bus
	}
	id, err := strconv.ParseUint(f[0], 16, 11)
	if err != nil {
		return "E"
	}
	data := []byte{}
	if len(f) > 2 {
		if data, err = hex.DecodeString(f[2]); err != nil {
			return "E"
		}
	}
	if link.Send(ecu.Frame{ID: uint16(id), Data: data}) != nil {
		return "E"
	}
	return "K"
}

// committed reports a run past its commit: Stop is then a request, and the
// budget no longer counts (se_flash_budget_exempt).
func (v *Virtual) committed() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.lock == "committed"
}

// event applies an E line ("<kind> <text>") and answers it, delivering a
// pending Stop, or kill (the Virtual's own budget kill), as "K abort".
func (v *Virtual) event(rest string, ms int64, kill bool) string {
	kind, text, _ := strings.Cut(rest, " ")
	v.mu.Lock()
	defer v.mu.Unlock()
	switch kind {
	case "phase":
		v.phase = cut(text, virtualPhaseMax)
	case "progress":
		fmt.Sscanf(text, "%d %d", &v.done, &v.total)
	case "state":
		v.ecuState = cut(text, virtualStateMax)
	case "log":
		v.lines = append(v.lines, virtualLine{N: v.next, MS: ms, Msg: text})
		v.next++
		if len(v.lines) > virtualLogLines {
			v.lines = v.lines[len(v.lines)-virtualLogLines:]
		}
	case "commit":
		if v.kill || kill {
			// a Stop seen first: the simulator refuses the commit on "K abort"
			v.pending = false
			return "K abort"
		}
		v.lock = "committed"
		v.commit = cut(text, virtualLabelMax)
		// a commit goes through on the device whatever else is pending
		return "K"
	}
	if v.pending || kill {
		v.pending = false
		return "K abort"
	}
	return "K"
}

// ask opens an A line's prompt ("<text>\t<choices>") and waits for its
// answer, as se_flash_ask: a Stop abandons it (before the commit a kill,
// after it a request; also one that came before the prompt), and so do the
// simulator's end and Close. The script never sees an answer then; the Stop
// still reaches the simulator at its next event. waited is how long the
// prompt was open.
func (v *Virtual) ask(rest string, gone <-chan struct{}) (answer string, answered bool, waited time.Duration) {
	text, choices, _ := strings.Cut(rest, "\t")
	v.mu.Lock()
	if v.kill || v.abort {
		v.mu.Unlock()
		return "", false, 0
	}
	v.prompt = &virtualPrompt{Text: cut(text, virtualPromptMax), Choices: cut(choices, virtualChoiceMax)}
	replies := v.answer
	v.mu.Unlock()
	began := time.Now()
	select {
	case r := <-replies:
		return r.value, !r.abandoned, time.Since(began)
	case <-gone:
	case <-v.quit:
	}
	v.mu.Lock()
	v.prompt = nil
	v.mu.Unlock()
	return "", false, time.Since(began)
}

// finish is se_flash_run_end: a committed lock goes idle when the script
// ended well and no Stop was asked for, and fails otherwise.
func (v *Virtual) finish(job *virtualRun) {
	v.mu.Lock()
	defer v.mu.Unlock()
	aborted := v.lock == "committed" && v.abort
	if v.lock == "committed" {
		if job.ok && !v.abort {
			v.lock = "idle"
		} else {
			v.lock = "failed"
		}
	}
	msg := ""
	switch {
	case !job.ok:
		msg = cut(v.deviceText(job), virtualErrorMax)
	case aborted:
		msg = "aborted after flash_commit()"
	}
	v.result = &virtualResult{Run: job.n, OK: job.ok && !aborted, Error: msg}
	v.running, v.prompt = false, nil
	v.clockMS = max(v.clockMS, job.logMS())
}

// deviceText is a failed run's error as the device words it where the
// simulator could not be told why its prompt failed or its run was killed:
// se_fr_ask's se_check_budget raises "killed" when a Stop before the commit
// abandoned the prompt, and the timeout when the run's prompts spent its
// budget (a kill outranks the budget, as there).
func (v *Virtual) deviceText(job *virtualRun) string {
	switch {
	case v.kill && job.text == simAbandoned:
		return simKilled
	case !v.kill && job.overrun && (job.text == simAbandoned || job.text == simKilled || job.text == simRefused):
		return simTimeout
	}
	return job.text
}

func (v *Virtual) answerPrompt(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Value string `json:"value"`
	}
	if !smallBody(w, r, &in) {
		return
	}
	v.mu.Lock()
	if v.prompt == nil {
		v.mu.Unlock()
		refuse(w, http.StatusConflict, "no open prompt")
		return
	}
	v.prompt = nil // one answer per prompt
	v.answer <- promptReply{value: cut(in.Value, virtualAnswerMax)}
	v.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// stop is se_flash_stop: a kill before the commit, a request after it. An
// open prompt is abandoned, never answered. Like the device it answers ok
// when nothing runs.
func (v *Virtual) stop(w http.ResponseWriter, _ *http.Request) {
	v.mu.Lock()
	request := v.running && v.lock == "committed"
	if v.running {
		if request {
			v.abort = true
		} else {
			v.kill = true
		}
		v.pending = true
		if v.prompt != nil {
			v.prompt = nil
			v.answer <- promptReply{abandoned: true}
		}
	}
	v.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "abort_requested": request})
}

// release is se_flash_release: it leaves a failed or interrupted flash's lock.
func (v *Virtual) release(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Ack bool `json:"ack"`
	}
	if !smallBody(w, r, &in) {
		return
	}
	if !in.Ack {
		refuse(w, http.StatusBadRequest, `{"ack": true} confirms the ECU may not start`)
		return
	}
	v.mu.Lock()
	if v.running || v.lock != "failed" && v.lock != "recovery" {
		v.mu.Unlock()
		refuse(w, http.StatusConflict, "nothing to release (a running flash is never released)")
		return
	}
	v.lock = "idle"
	v.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// hostPath maps an SD path (/sd/x) to the card's folder, as se_file_path_ok
// allows it: under /sd/ and without "..".
func (v *Virtual) hostPath(p string) (string, bool) {
	if !strings.HasPrefix(p, "/sd/") || strings.Contains(p, "..") {
		return "", false
	}
	return filepath.Join(v.sd, filepath.FromSlash(strings.TrimPrefix(p, "/sd/"))), true
}

// fsPath is ?path= of the filesystem routes, taken from the raw query: the
// device does not decode it, so a '%' is a client that encoded what it
// should not have.
func (v *Virtual) fsPath(w http.ResponseWriter, r *http.Request) (string, string, bool) {
	p := ""
	for _, kv := range strings.Split(r.URL.RawQuery, "&") {
		if val, ok := strings.CutPrefix(kv, "path="); ok {
			p = val
			break
		}
	}
	host, ok := v.hostPath(p)
	if !ok || strings.Contains(p, "%") || len(p) >= 128 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid path"})
		return "", "", false
	}
	return p, host, true
}

func (v *Virtual) mkdir(w http.ResponseWriter, r *http.Request) {
	_, host, ok := v.fsPath(w, r)
	if !ok {
		return
	}
	if err := os.MkdirAll(host, 0o755); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid path"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// upload writes the raw body to the card, making its folders and replacing
// the file atomically (temp file and rename, as filesystem_write_open).
func (v *Virtual) upload(w http.ResponseWriter, r *http.Request) {
	p, host, ok := v.fsPath(w, r)
	if !ok {
		return
	}
	var tmp *os.File
	err := os.MkdirAll(filepath.Dir(host), 0o755)
	if err == nil {
		tmp, err = os.CreateTemp(filepath.Dir(host), ".upload-*")
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "stream open failed"})
		return
	}
	n, err := io.Copy(tmp, r.Body)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil && n == 0 {
		err = errors.New("empty")
	}
	if err == nil {
		err = os.Rename(tmp.Name(), host)
	}
	if err != nil {
		os.Remove(tmp.Name())
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "empty/interrupted body or write failure"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "size": n, "path": p})
}

// download streams a file from the card, as the device's /api/fs/download.
func (v *Virtual) download(w http.ResponseWriter, r *http.Request) {
	p, host, ok := v.fsPath(w, r)
	if !ok {
		return
	}
	f, err := os.Open(host)
	var info os.FileInfo
	if err == nil {
		info, err = f.Stat()
	}
	if err != nil || info.IsDir() {
		if f != nil {
			f.Close()
		}
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filepath.Base(p)))
	io.Copy(w, f)
}

func (v *Virtual) list(w http.ResponseWriter, r *http.Request) {
	p, host, ok := v.fsPath(w, r)
	if !ok {
		return
	}
	entries, err := os.ReadDir(host)
	if err != nil {
		code, msg := http.StatusBadRequest, "invalid path"
		if errors.Is(err, fs.ErrNotExist) {
			code, msg = http.StatusNotFound, "not found"
		}
		writeJSON(w, code, map[string]any{"error": msg})
		return
	}
	type entry struct {
		Name string `json:"name"`
		Dir  bool   `json:"dir"`
		Size int64  `json:"size"`
	}
	list := []entry{}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".upload-") {
			continue // an upload in flight
		}
		var size int64
		if info, err := e.Info(); err == nil && !e.IsDir() {
			size = info.Size()
		}
		list = append(list, entry{e.Name(), e.IsDir(), size})
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": p, "entries": list})
}

// pacer holds the simulator back to Speed: the clock's time t is due at
// real time start + (t - from) / speed, and a line that comes early waits
// for it (2 ms at least), so the run takes its virtual time over Speed
// however long the simulator and the link take, as long as they keep up.
type pacer struct {
	speed float64
	start time.Time
	from  int64 // µs
}

func (p *pacer) at(t int64) {
	if p.speed <= 0 {
		return
	}
	now := time.Now()
	if p.start.IsZero() {
		p.start, p.from = now, t
		return
	}
	due := p.start.Add(time.Duration(float64(t-p.from) * float64(time.Microsecond) / p.speed))
	switch d := due.Sub(now); {
	case d >= 2*time.Millisecond:
		time.Sleep(d)
	case d < -100*time.Millisecond:
		// far behind (an open prompt, a slow stretch): pace from here, never a burst
		p.start, p.from = now, t
	}
}

// tailBuffer keeps the last 4 KiB the simulator wrote to stderr.
type tailBuffer struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > 4096 {
		t.buf = t.buf[len(t.buf)-4096:]
	}
	return len(p), nil
}

func (t *tailBuffer) lastLine() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	lines := bytes.Split(bytes.TrimSpace(t.buf), []byte("\n"))
	return string(bytes.TrimSpace(lines[len(lines)-1]))
}
