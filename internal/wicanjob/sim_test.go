package wicanjob

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bachajon/YotaFlash/internal/ecu"
	"github.com/bachajon/YotaFlash/wican"
)

// These tests run wican/toyota_gen2.be in wican-flash-sim (the Berry VM and
// the firmware's own flash binding files, wican/sim) against YotaFlash's
// VirtualProgram. Set YOTAFLASH_WICAN_SIM to the built simulator.

func simPath(t *testing.T) string {
	p := os.Getenv("YOTAFLASH_WICAN_SIM")
	if p == "" {
		t.Skip("set YOTAFLASH_WICAN_SIM to a wican-flash-sim built by wican/sim/build.sh")
	}
	return p
}

// sentFrame is a frame the tool put on the bus, with the simulator's clock.
type sentFrame struct {
	at int64 // µs; 0 for ProgramCUW's
	f  ecu.Frame
}

// tap keeps every frame a tool sends and, in bus order beside them, every
// frame it receives.
type tap struct {
	ecu.Link
	sent []sentFrame
	bus  []busFrame
	now  func() int64
}

type busFrame struct {
	fromTool bool
	sentFrame
}

func (t *tap) Receive(d time.Time) (ecu.Frame, error) {
	f, err := t.Link.Receive(d)
	if err == nil {
		t.bus = append(t.bus, busFrame{false, sentFrame{t.clock(), f}})
	}
	return f, err
}

func (t *tap) clock() int64 {
	if t.now == nil {
		return 0
	}
	return t.now()
}

func (t *tap) Send(f ecu.Frame) error {
	t.keep(f)
	return t.Link.Send(f)
}

func (t *tap) keep(f ecu.Frame) {
	s := sentFrame{t.clock(), ecu.Frame{ID: f.ID, Data: bytes.Clone(f.Data)}}
	t.sent = append(t.sent, s)
	t.bus = append(t.bus, busFrame{true, s})
}

func (t *tap) Unwrap() ecu.Link { return t.Link }

// simResult is how a simulated run went.
type simResult struct {
	ok       bool
	text     string
	events   []string // "kind text"
	log      []string
	heapPeak int64 // Berry's heap at its largest, in bytes
}

// simHooks steer a run.
type simHooks struct {
	source   []byte                                             // optional Berry source for isolated protocol-helper tests
	abort    func(kind, text string) bool                       // press Stop at an event
	answer   func(text, choices string) string                  // answer a prompt
	send     func(f ecu.Frame) error                            // replaces the link's Send
	recv     func(f ecu.Frame) (ecu.Frame, bool)                // rewrites (or, false, drops) a reply
	schedule func(now, deadline int64) (int64, ecu.Frame, bool) // frames on the clock
	args     []string                                           // more simulator flags
}

var heapPeak = regexp.MustCompile(`Berry heap peak (\d+) bytes`)

// runSim runs the script with params on link, the SD card in sd.
func runSim(t *testing.T, link *tap, sd string, params map[string]any, hooks simHooks) simResult {
	t.Helper()
	dir := t.TempDir()
	script := filepath.Join(dir, "toyota_gen2.be")
	source := hooks.source
	if source == nil {
		source = wican.ToyotaGen2
	}
	if err := os.WriteFile(script, source, 0o644); err != nil {
		t.Fatal(err)
	}
	pj, _ := json.Marshal(params)
	pfile := filepath.Join(dir, "params.json")
	if err := os.WriteFile(pfile, pj, 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(simPath(t), append([]string{"-script", script, "-params", pfile, "-sd", sd}, hooks.args...)...)
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var clock int64
	link.now = func() int64 { return clock }
	sc := bufio.NewScanner(out)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	reply := func(s string) {
		if _, err := fmt.Fprintln(in, s); err != nil {
			t.Fatal(err)
		}
	}
	var res simResult
	finish := func() simResult {
		in.Close()
		cmd.Wait()
		if m := heapPeak.FindStringSubmatch(stderr.String()); m != nil {
			res.heapPeak, _ = strconv.ParseInt(m[1], 10, 64)
		}
		return res
	}
	for sc.Scan() {
		line := sc.Text()
		f := strings.SplitN(line, " ", 3)
		if len(f) >= 2 && f[0] != "Z" {
			clock, _ = strconv.ParseInt(f[1], 10, 64)
		}
		switch f[0] {
		case "T":
			g := strings.Fields(line)
			id, _ := strconv.ParseUint(g[2], 16, 16)
			data := []byte{}
			if len(g) > 4 {
				data, _ = hex.DecodeString(g[4])
			}
			frame := ecu.Frame{ID: uint16(id), Data: data}
			var err error
			if hooks.send != nil {
				link.keep(frame)
				err = hooks.send(frame)
			} else {
				err = link.Send(frame)
			}
			if err != nil {
				reply("E")
			} else {
				reply("K")
			}
		case "R":
			g := strings.Fields(line)
			deadline, _ := strconv.ParseInt(g[2], 10, 64)
			sent := false
			for !sent {
				fr, err := link.Receive(time.Now())
				if err != nil {
					break
				}
				if hooks.recv != nil {
					var keep bool
					if fr, keep = hooks.recv(fr); !keep {
						continue
					}
				}
				reply(fmt.Sprintf("F %d %X 0 %X", clock, fr.ID, fr.Data))
				sent = true
			}
			if !sent && hooks.schedule != nil {
				if at, fr, ok := hooks.schedule(clock, deadline); ok {
					link.bus = append(link.bus, busFrame{false, sentFrame{at, fr}})
					reply(fmt.Sprintf("F %d %X 0 %X", at, fr.ID, fr.Data))
					sent = true
				}
			}
			if !sent {
				reply("N")
			}
		case "E":
			kind, text, _ := strings.Cut(f[2], " ")
			res.events = append(res.events, kind+" "+text)
			if kind == "log" {
				res.log = append(res.log, text)
			}
			if hooks.abort != nil && hooks.abort(kind, text) {
				reply("K abort")
			} else {
				reply("K")
			}
		case "A":
			text, choices, _ := strings.Cut(f[2], "\t")
			answer := ""
			if hooks.answer != nil {
				answer = hooks.answer(text, choices)
			}
			reply("A " + answer)
		case "Z":
			res.ok = f[1] == "ok"
			if len(f) > 2 {
				res.text = f[2]
			}
			return finish()
		default:
			t.Fatalf("simulator: %q", line)
		}
	}
	t.Fatalf("the simulator stopped without a result: %s", stderr.String())
	return res
}

// stage writes a job's files under sd and returns its params.
func stage(t *testing.T, sd string, job Job) map[string]any {
	t.Helper()
	files, params, err := job.Stage()
	if err != nil {
		t.Fatal(err)
	}
	for p, data := range files {
		host := filepath.Join(sd, strings.TrimPrefix(p, "/sd/"))
		if err := os.MkdirAll(filepath.Dir(host), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(host, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return params
}

// update is T-0022-20 (TCM 04072 and engine 04B33) from the repository's cuw folder.
func update(t *testing.T) ecu.CUWUpdate {
	t.Helper()
	data, err := os.ReadFile("../../cuw/T-0022-20 - 04B33.cuw")
	if err != nil {
		t.Skip("cuw/T-0022-20 - 04B33.cuw is not here")
	}
	u, err := ecu.CheckCUW(data)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// bench is a VirtualProgram already holding every part's destination: a reflash.
func bench(t *testing.T, u ecu.CUWUpdate) *ecu.VirtualProgram {
	t.Helper()
	engine, ok := u.Part("engine")
	if !ok {
		t.Fatal("no engine part")
	}
	v, err := ecu.NewVirtualProgram(engine.Image.Data, engine.Image.Data)
	if err != nil {
		t.Fatal(err)
	}
	if tcm, ok := u.Part("transmission"); ok {
		if err := v.SetTransmission(tcm.Image.Data, tcm.Image.Data); err != nil {
			t.Fatal(err)
		}
	}
	return v
}

// jobFor is the job YotaFlash's wican command builds for u on v, after an
// identify run on the simulator and the gates.
func jobFor(t *testing.T, v *ecu.VirtualProgram, u ecu.CUWUpdate, mode, sd string) (Job, map[string]any) {
	t.Helper()
	var idParts []Part
	for _, p := range u.Parts {
		idParts = append(idParts, Part{Module: p.Module, Size: len(p.Image.Data)})
	}
	idJob := Job{Mode: ModeIdentify, Parts: idParts, Dir: "/sd/yotaflash/test"}
	res := runSim(t, &tap{Link: v}, sd, stage(t, sd, idJob), simHooks{})
	if !res.ok {
		t.Fatalf("identify: %s", res.text)
	}
	found := map[string]Identity{}
	for _, l := range res.log {
		if id, ok := ParseIdentity(l); ok {
			found[id.Module] = id
		}
	}
	var parts []Part
	for _, p := range u.Parts {
		id, ok := found[p.Module.Name]
		if !ok || !id.Mirrored {
			t.Fatalf("identify found no mirrored %s identity: %v", p.Module.Name, res.log)
		}
		if _, err := p.CheckInstalled(id.Header, id.Header, id.Aux); err != nil {
			t.Fatal(err)
		}
		parts = append(parts, Part{Module: p.Module, Size: len(p.Image.Data), Records: p.Image.Records,
			Transformed: true, Installed: id.Header, Aux: id.Aux, Target: p.Image.Data[0x1000:0x1024]})
	}
	job := Job{Mode: mode, Parts: parts, Dir: "/sd/yotaflash/test"}
	return job, stage(t, sd, job)
}

func frameText(f ecu.Frame) string { return fmt.Sprintf("%03X#%X", f.ID, f.Data) }

// compareFrames requires the two streams to be the same frames in the same order.
func compareFrames(t *testing.T, ours, theirs []sentFrame) {
	t.Helper()
	n := min(len(ours), len(theirs))
	for i := 0; i < n; i++ {
		if frameText(ours[i].f) != frameText(theirs[i].f) {
			lo := max(0, i-4)
			var a, b []string
			for j := lo; j < min(n, i+4); j++ {
				a = append(a, frameText(ours[j].f))
				b = append(b, frameText(theirs[j].f))
			}
			t.Fatalf("frame %d differs:\nscript     %v\nProgramCUW %v", i, a, b)
		}
	}
	if len(ours) != len(theirs) {
		t.Fatalf("the script sent %d frames, ProgramCUW %d", len(ours), len(theirs))
	}
}

// The script's write is ProgramCUW's, frame for frame, and leaves the same flash.
func TestScriptWriteMatchesProgramCUW(t *testing.T) {
	u := update(t)
	for _, module := range []string{"transmission", "engine", ""} {
		t.Run("parts="+module, func(t *testing.T) {
			sel, err := u.Select(module)
			if err != nil {
				t.Fatal(err)
			}
			sd := t.TempDir()
			v := bench(t, u)
			_, params := jobFor(t, v, sel, ModeWrite, sd)
			ours := &tap{Link: v}
			res := runSim(t, ours, sd, params, simHooks{})
			if !res.ok {
				t.Fatalf("write: %s\n%s", res.text, strings.Join(res.log, "\n"))
			}

			ref := bench(t, u)
			theirs := &tap{Link: ref}
			err = ecu.ProgramCUW(context.Background(), theirs, "virtual", filepath.Join(t.TempDir(), "j.json"), sel,
				func([]ecu.Change) error { return nil }, nil, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			compareFrames(t, ours.sent, theirs.sent)
			if !bytes.Equal(v.Engine(), ref.Engine()) || !bytes.Equal(v.Gearbox(), ref.Gearbox()) {
				t.Fatal("the flash differs from ProgramCUW's")
			}
			checkSpacing(t, ours.bus, 300)
			if !hasEvent(res, "commit") {
				t.Fatal("no commit")
			}
		})
	}
}

// checkSpacing requires a loader's consecutive frames at least gap µs apart,
// except the first after a flow control, which goes at once (as ProgramCUW's).
func checkSpacing(t *testing.T, bus []busFrame, gap int64) {
	t.Helper()
	cfs := 0
	var last *busFrame // the tool's last loader frame since the loader's last
	for i := range bus {
		b := &bus[i]
		loader := b.f.ID == 1 || b.f.ID == 3
		if !b.fromTool {
			if b.f.ID == 2 || b.f.ID == 4 {
				last = nil // a flow control or reply: the next frame may go at once
			}
			continue
		}
		if !loader {
			continue
		}
		if b.f.Data[0]>>4 == 2 && last != nil && last.f.ID == b.f.ID {
			cfs++
			if d := b.at - last.at; d < gap {
				t.Fatalf("loader frames %s and %s are %d µs apart", frameText(last.f), frameText(b.f), d)
			}
		}
		last = b
	}
	if cfs == 0 {
		t.Fatal("no consecutive frames to a loader")
	}
}

func hasEvent(res simResult, prefix string) bool {
	for _, e := range res.events {
		if strings.HasPrefix(e, prefix) {
			return true
		}
	}
	return false
}

// toolSent is the payload of each single frame or first frame the tool sent
// on id, for counting requests.
func toolSent(sent []sentFrame, id uint16, prefix ...byte) int {
	n := 0
	for _, s := range sent {
		d := s.f.Data
		if s.f.ID != id || len(d) < 1+len(prefix) {
			continue
		}
		// a loader command is a single frame; with no prefix, count first frames too
		switch {
		case d[0]>>4 == 0 && bytes.HasPrefix(d[1:1+min(int(d[0]), len(d)-1)], prefix):
			n++
		case d[0]>>4 == 1 && len(prefix) == 0:
			n++
		}
	}
	return n
}

func logHas(res simResult, sub string) bool {
	for _, l := range res.log {
		if strings.Contains(l, sub) {
			return true
		}
	}
	return strings.Contains(res.text, sub)
}

// Verify mode compares every record and erases nothing.
// Each completed comparison closes its native login with 65.
func TestScriptVerify(t *testing.T) {
	u := update(t)
	sd := t.TempDir()
	v := bench(t, u)
	before, gearbox := bytes.Clone(v.Engine()), bytes.Clone(v.Gearbox())
	for _, part := range []string{"transmission", "engine"} {
		sel, err := u.Select(part)
		if err != nil {
			t.Fatal(err)
		}
		v.PowerCycle()
		_, params := jobFor(t, v, sel, ModeVerify, sd)
		link := &tap{Link: v}
		res := runSim(t, link, sd, params, simHooks{})
		if !res.ok {
			t.Fatalf("%s verify: %s", part, res.text)
		}
		if hasEvent(res, "commit") || toolSent(link.sent, 1, 0x42) != 0 || toolSent(link.sent, 3, 0x42) != 0 {
			t.Fatalf("%s verify erased or committed", part)
		}
		loader := map[string]uint16{"transmission": 3, "engine": 1}[part]
		if toolSent(link.sent, loader, 0x17) != 1 || toolSent(link.sent, 4-loader, 0x17) != 0 {
			t.Fatalf("%s verify did not run one 17 pass on its own loader", part)
		}
		if toolSent(link.sent, 0x720, 0x80) != 0 || toolSent(link.sent, loader, 0x65) != 1 {
			t.Fatalf("%s verify must close only its native login", part)
		}
		want := map[string]string{"transmission": "TCM matches", "engine": "engine matches"}[part]
		if res.text != want {
			t.Fatalf("result %q", res.text)
		}
	}
	if !bytes.Equal(v.Engine(), before) || !bytes.Equal(v.Gearbox(), gearbox) {
		t.Fatal("verify changed flash")
	}
}

// A detailed standalone verify asks the loader for one native record range at
// a time. The compact block log is consumed by the web UI; no erase occurs.
func TestScriptDetailedVerify(t *testing.T) {
	u := syntheticPreverifyUpdate(t)
	sel, err := u.Select("transmission")
	if err != nil {
		t.Fatal(err)
	}
	part, _ := sel.Part("transmission")
	v := bench(t, u)
	sd := t.TempDir()
	job, _ := jobFor(t, v, sel, ModeVerify, sd)
	job.DetailBlocks = true
	params := stage(t, sd, job)
	link := &tap{Link: v}
	res := runSim(t, link, sd, params, simHooks{})
	if !res.ok {
		t.Fatalf("detailed verify: %s\n%s\nlast frames: %+v", res.text, strings.Join(res.log, "\n"), link.sent[max(0, len(link.sent)-20):])
	}
	if toolSent(link.sent, 3, 0x42) != 0 || toolSent(link.sent, 3, 0x17) != len(part.Image.Records) {
		t.Fatalf("detailed verify traffic: erase %d, 17 %d, want 0 and %d", toolSent(link.sent, 3, 0x42), toolSent(link.sent, 3, 0x17), len(part.Image.Records))
	}
}

func TestScriptDetailedVerifyMismatch(t *testing.T) {
	u := syntheticPreverifyUpdate(t)
	sel, err := u.Select("transmission")
	if err != nil {
		t.Fatal(err)
	}
	part, _ := sel.Part("transmission")
	v := bench(t, u)
	sd := t.TempDir()
	job, _ := jobFor(t, v, sel, ModeVerify, sd)
	job.DetailBlocks, job.Verify = true, "any"
	v.Gearbox()[0x40000] ^= 1 // leave identity intact; make one calibration block differ
	params := stage(t, sd, job)
	link := &tap{Link: v}
	res := runSim(t, link, sd, params, simHooks{})
	if !res.ok || !logHas(res, "differs (02)") {
		t.Fatalf("detailed mismatch: %v %s\n%s", res.ok, res.text, strings.Join(res.log, "\n"))
	}
	foundDifferent := false
	for _, line := range res.log {
		if strings.HasPrefix(line, "blockdiff transmission ") && strings.Contains(line, "D") {
			foundDifferent = true
		}
	}
	if toolSent(link.sent, 3, 0x42) != 0 || toolSent(link.sent, 3, 0x17) != len(part.Image.Records) || !foundDifferent {
		t.Fatalf("detailed mismatch traffic/log: erase %d, 17 %d\n%s", toolSent(link.sent, 3, 0x42), toolSent(link.sent, 3, 0x17), strings.Join(res.log, "\n"))
	}
}

// A differing record ends the pass with 02: verify "match" fails, "any" passes.
func TestScriptVerifyMismatch(t *testing.T) {
	u := update(t)
	for _, accept := range []string{"match", "any"} {
		t.Run(accept, func(t *testing.T) {
			sel, _ := u.Select("engine")
			sd := t.TempDir()
			v := bench(t, u)
			job, _ := jobFor(t, v, sel, ModeVerify, sd)
			v.Engine()[0x100800] ^= 1 // as the bench probe changed record 0x100
			job.Verify = accept
			params := stage(t, sd, job)
			res := runSim(t, &tap{Link: v}, sd, params, simHooks{})
			if accept == "match" && (res.ok || !logHas(res, "differs from these records")) {
				t.Fatalf("a mismatch passed: %v %s", res.ok, res.text)
			}
			if accept == "any" && (!res.ok || res.text != "engine differs (02)") {
				t.Fatalf("verify any: %v %s", res.ok, res.text)
			}
		})
	}
}

// An ECU holding another identity block is refused before anything is armed.
func TestScriptRefusesOtherECU(t *testing.T) {
	u := update(t)
	sel, _ := u.Select("transmission")
	sd := t.TempDir()
	v := bench(t, u)
	job, _ := jobFor(t, v, sel, ModeWrite, sd)
	job.Parts[0].Installed = bytes.Clone(job.Parts[0].Installed)
	job.Parts[0].Installed[4] ^= 0xff // another password
	params := stage(t, sd, job)
	link := &tap{Link: v}
	res := runSim(t, link, sd, params, simHooks{})
	if res.ok || !logHas(res, "not the block this job was approved for") {
		t.Fatalf("another ECU was not refused: %v %s", res.ok, res.text)
	}
	if toolSent(link.sent, 0x701, 0x10, 0x02) != 0 || toolSent(link.sent, 0x750) != 0 {
		t.Fatal("it armed anyway")
	}
}

// A staged file that changed after the job was made is refused.

// An arm the ECM refuses stops before the commit.
func TestScriptArmRefused(t *testing.T) {
	u := update(t)
	sel, _ := u.Select("transmission")
	sd := t.TempDir()
	v := bench(t, u)
	_, params := jobFor(t, v, sel, ModeWrite, sd)
	v.NoWrite = true
	link := &tap{Link: v}
	res := runSim(t, link, sd, params, simHooks{})
	if res.ok || !logHas(res, "refused the arm") || hasEvent(res, "commit") {
		t.Fatalf("a refused arm went on: %v %s", res.ok, res.text)
	}
	if toolSent(link.sent, 3) != 0 {
		t.Fatal("it talked to the loader")
	}
}

// A second job on the same boot finds the cores in their loaders and stops at
// the identity read, before anything is armed.
func TestScriptSecondRunOnSameBoot(t *testing.T) {
	u := update(t)
	sel, _ := u.Select("transmission")
	sd := t.TempDir()
	v := bench(t, u)
	_, params := jobFor(t, v, sel, ModeVerify, sd)
	if res := runSim(t, &tap{Link: v}, sd, params, simHooks{}); !res.ok {
		t.Fatal(res.text)
	}
	res := runSim(t, &tap{Link: v}, sd, params, simHooks{})
	if res.ok || !logHas(res, "identity: no reply to 1003") {
		t.Fatalf("a second run on the same boot: %v %s", res.ok, res.text)
	}
}

// The power-up security delay (7F 27 37) is waited out as ProgramCUW waits it.
func TestScriptSecurityDelay(t *testing.T) {
	u := update(t)
	sel, _ := u.Select("transmission")
	sd := t.TempDir()
	v := bench(t, u)
	_, params := jobFor(t, v, sel, ModeWrite, sd)
	v.SecurityDelay = 2
	ours := &tap{Link: v}
	if res := runSim(t, ours, sd, params, simHooks{}); !res.ok || !logHas(res, "security delay") {
		t.Fatalf("security delay: %v %s", res.ok, res.text)
	}
	ref := bench(t, u)
	ref.SecurityDelay = 2
	theirs := &tap{Link: ref}
	if err := ecu.ProgramCUW(context.Background(), theirs, "virtual", filepath.Join(t.TempDir(), "j.json"), sel,
		func([]ecu.Change) error { return nil }, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	compareFrames(t, ours.sent, theirs.sent)
}

// Stop before the commit kills the run with nothing erased.
func TestScriptStopBeforeCommit(t *testing.T) {
	u := update(t)
	sel, _ := u.Select("transmission")
	sd := t.TempDir()
	v := bench(t, u)
	_, params := jobFor(t, v, sel, ModeWrite, sd)
	link := &tap{Link: v}
	res := runSim(t, link, sd, params, simHooks{abort: func(kind, text string) bool { return kind == "phase" && text == "arm" }})
	if res.ok || !strings.HasPrefix(res.text, "killed") || hasEvent(res, "commit") || toolSent(link.sent, 3, 0x42) != 0 {
		t.Fatalf("stop before the commit: %v %s", res.ok, res.text)
	}
}

// Stop during the TCM part of a two-part write finishes the TCM and leaves
// the engine untouched.
func TestScriptStopBetweenParts(t *testing.T) {
	u := update(t)
	sd := t.TempDir()
	v := bench(t, u)
	_, params := jobFor(t, v, u, ModeWrite, sd)
	link := &tap{Link: v}
	res := runSim(t, link, sd, params, simHooks{abort: func(kind, text string) bool { return kind == "phase" && text == "TCM: write" }})
	if res.ok || !logHas(res, "stopped after the TCM part") || !logHas(res, "next: power-cycle") {
		t.Fatalf("stop between parts: %v %s", res.ok, res.text)
	}
	if n, e := toolSent(link.sent, 3, 0x65), toolSent(link.sent, 1); n != 1 || e != 0 {
		t.Fatalf("the TCM did not finish (65 sent %d times), or the engine was touched (%d requests)", n, e)
	}
}

// cutter loses every frame the tool sends from frame from to frame to.
type cutter struct {
	link     ecu.Link
	n        int
	from, to int
}

func (c *cutter) send(f ecu.Frame) error {
	c.n++
	if c.n >= c.from && c.n < c.to {
		return nil
	}
	return c.link.Send(f)
}

// startFrame is the index of the tool's first frame of a loader request with
// this payload prefix in a reference run.
func frameIndex(sent []sentFrame, id uint16, prefix []byte, nth int) int {
	seen := 0
	for i, s := range sent {
		d := s.f.Data
		if s.f.ID == id && d[0]>>4 == 0 && bytes.HasPrefix(d[1:], prefix) {
			if seen++; seen == nth {
				return i + 1
			}
		}
	}
	return -1
}

// A link that drops during the write: the script waits for the loader and
// writes the part again from the erase, in the same power cycle. This rests
// on VirtualProgram.Restartable, an assumption no loader has confirmed.
func TestScriptRetriesInSession(t *testing.T) {
	u := update(t)
	sel, _ := u.Select("transmission")
	sd := t.TempDir()
	v := bench(t, u)
	_, params := jobFor(t, v, sel, ModeWrite, sd)
	v.Restartable = true
	// a reference run tells where the 200th status poll of the write is
	ref := bench(t, u)
	refTap := &tap{Link: ref}
	params2 := map[string]any{}
	for k, x := range params {
		params2[k] = x
	}
	if res := runSim(t, refTap, sd, params2, simHooks{}); !res.ok {
		t.Fatal(res.text)
	}
	at := frameIndex(refTap.sent, 3, []byte{0x50}, 200)
	c := &cutter{link: v, from: at + 3, to: at + 3 + 200} // the piece in flight and about 50 polls
	link := &tap{Link: v}
	res := runSim(t, link, sd, params, simHooks{send: c.send})
	if !res.ok {
		t.Fatalf("retry: %s\n%s", res.text, strings.Join(res.log, "\n"))
	}
	if !logHas(res, "attempt 1 failed") || !logHas(res, "the loader answers again") || toolSent(link.sent, 3, 0x42) != 2 {
		t.Fatalf("no second attempt:\n%s", strings.Join(res.log, "\n"))
	}
	tcm, _ := sel.Part("transmission")
	if !bytes.Equal(v.Gearbox(), tcm.Image.Data) {
		t.Fatal("the TCM does not hold the destination")
	}
}

// A write whose link stays down fails with the lock's ECU state "loader";
// a recovery run then finishes it, with the ECM still powered or after a
// power cycle left the application blank.
func TestScriptRecover(t *testing.T) {
	u := update(t)
	for _, answer := range []string{"still-powered", "power-cycled"} {
		t.Run(answer, func(t *testing.T) {
			sel, _ := u.Select("engine")
			sd := t.TempDir()
			v := bench(t, u)
			job, _ := jobFor(t, v, sel, ModeWrite, sd)
			v.Restartable = true
			params := stage(t, sd, job)
			params["retries"] = 0
			params["outage_s"] = 10
			c := &cutter{link: v, from: 1, to: 1 << 30}
			ref := bench(t, u)
			refTap := &tap{Link: ref}
			if res := runSim(t, refTap, sd, params, simHooks{}); !res.ok {
				t.Fatal(res.text)
			}
			c.from = frameIndex(refTap.sent, 1, []byte{0x50}, 50) + 3
			res := runSim(t, &tap{Link: v}, sd, params, simHooks{send: c.send})
			if res.ok || !logHas(res, `run mode "recover"`) || !logHas(res, "next: recover engine") {
				t.Fatalf("the cut write: %v %s", res.ok, res.text)
			}
			if answer == "power-cycled" {
				v.PowerCycle()
			}
			params["mode"] = ModeRecover
			asked := ""
			link := &tap{Link: v}
			res = runSim(t, link, sd, params, simHooks{answer: func(text, choices string) string {
				asked = choices
				return answer
			}})
			if !res.ok || asked != "still-powered,power-cycled" {
				t.Fatalf("recover: %v %s (asked %q)\n%s", res.ok, res.text, asked, strings.Join(res.log, "\n"))
			}
			if (answer == "still-powered" && toolSent(link.sent, 0x750) != 0) || toolSent(link.sent, 0x700, 0x31) != 0 {
				t.Fatal("recovery disturbed the active session or armed the dead engine")
			}
			engine, _ := sel.Part("engine")
			if !bytes.Equal(v.Engine(), engine.Image.Data) {
				t.Fatal("the engine does not hold the destination")
			}
		})
	}
}

// A slower spacing is kept on every loader frame.
func TestScriptGap(t *testing.T) {
	u := update(t)
	sel, _ := u.Select("transmission")
	sd := t.TempDir()
	v := bench(t, u)
	job, _ := jobFor(t, v, sel, ModeVerify, sd)
	job.GapUS = 1000
	params := stage(t, sd, job)
	link := &tap{Link: v}
	if res := runSim(t, link, sd, params, simHooks{}); !res.ok {
		t.Fatal(res.text)
	}
	checkSpacing(t, link.bus, 1000)
}

// appBroadcast puts the engine application's 0x1C4 on the simulator's clock,
// every 24 ms, until the engine accepts the arm; with resume > 0 it starts
// again that long after the arm, as a warm boot's application does.
type appBroadcast struct {
	link   *tap
	next   int64
	resume int64
}

func (a *appBroadcast) armedAt() (int64, bool) {
	for _, s := range a.link.sent {
		if s.f.ID == 0x700 && bytes.HasPrefix(s.f.Data, []byte{4, 0x31, 1, 0x10, 3}) {
			return s.at, true
		}
	}
	return 0, false
}

func (a *appBroadcast) frame(now, deadline int64) (int64, ecu.Frame, bool) {
	if a.next == 0 {
		a.next = 24000
	}
	if armed, ok := a.armedAt(); ok && a.next > armed {
		if a.resume == 0 {
			return 0, ecu.Frame{}, false
		}
		if a.next < armed+a.resume {
			a.next = armed + a.resume
		}
	}
	// a frame due while the script slept is queued on the device: it comes now
	if a.next > deadline {
		return 0, ecu.Frame{}, false
	}
	at := a.next
	a.next += 24000
	return at, ecu.Frame{ID: 0x1c4, Data: make([]byte, 8)}, true
}

// With the application broadcasting until the arm, a cold boot still writes:
// the frames from before the arm are not counted against it.
func TestScriptColdBootBroadcast(t *testing.T) {
	u := update(t)
	sel, _ := u.Select("transmission")
	sd := t.TempDir()
	v := bench(t, u)
	_, params := jobFor(t, v, sel, ModeWrite, sd)
	link := &tap{Link: v}
	app := &appBroadcast{link: link}
	res := runSim(t, link, sd, params, simHooks{schedule: app.frame})
	if !res.ok {
		t.Fatalf("cold boot: %s\n%s", res.text, strings.Join(res.log, "\n"))
	}
	n := 0
	for _, b := range link.bus {
		if !b.fromTool && b.f.ID == 0x1c4 {
			n++
		}
	}
	if n < 20 {
		t.Fatalf("only %d broadcasts reached the script", n)
	}
}

// A warm boot's application comes back about 460 ms after the arm: the
// script stops before the commit and never talks to a loader.
func TestScriptWarmBootArm(t *testing.T) {
	u := update(t)
	sel, _ := u.Select("transmission")
	sd := t.TempDir()
	v := bench(t, u)
	_, params := jobFor(t, v, sel, ModeWrite, sd)
	link := &tap{Link: v}
	app := &appBroadcast{link: link, resume: 460000}
	res := runSim(t, link, sd, params, simHooks{schedule: app.frame})
	if res.ok || !logHas(res, "application still runs after the arm") || hasEvent(res, "commit") {
		t.Fatalf("a warm boot went on: %v %s", res.ok, res.text)
	}
	if toolSent(link.sent, 3) != 0 || toolSent(link.sent, 1) != 0 {
		t.Fatal("it talked to a loader")
	}
}

// gapAfter is how long after the tool's frame matching first the next frame
// matching then went, on the simulator's clock; -1 if none.
func gapAfter(bus []busFrame, first, then func(busFrame) bool) []int64 {
	var out []int64
	for i, b := range bus {
		if !first(b) {
			continue
		}
		for _, c := range bus[i+1:] {
			if then(c) {
				out = append(out, c.at-b.at)
				break
			}
		}
	}
	return out
}

func sfFrom(tool bool, id uint16, payload ...byte) func(busFrame) bool {
	return func(b busFrame) bool {
		d := b.f.Data
		return b.fromTool == tool && b.f.ID == id && len(d) > len(payload) && d[0]>>4 == 0 &&
			bytes.HasPrefix(d[1:], payload)
	}
}

// The script keeps the hardware's delays: 480 ms from the seed to the key,
// 12 ms between login words, 210/210/240 ms around the A0 27 pulses, 40 ms
// after each arm, 500 ms from the TCM's 65 to the engine's login, 20 ms
// between status polls with nothing between them.
func TestScriptDelays(t *testing.T) {
	u := update(t)
	sd := t.TempDir()
	v := bench(t, u)
	_, params := jobFor(t, v, u, ModeWrite, sd)
	link := &tap{Link: v}
	if res := runSim(t, link, sd, params, simHooks{}); !res.ok {
		t.Fatal(res.text)
	}
	atLeast := func(what string, gaps []int64, want int64, n int) {
		t.Helper()
		if len(gaps) < n {
			t.Fatalf("%s: %d gaps", what, len(gaps))
		}
		for _, g := range gaps {
			if g < want {
				t.Fatalf("%s: %d µs, want at least %d", what, g, want)
			}
		}
	}
	for _, id := range []uint16{0x700, 0x701} {
		atLeast("seed to key", gapAfter(link.bus, sfFrom(false, id+8, 0x67, 1), sfFrom(true, id, 0x27, 2)), 480000, 1)
		atLeast("after the arm", gapAfter(link.bus, sfFrom(true, id, 0x31, 1, 0x10, 3), func(b busFrame) bool { return b.fromTool }), 40000, 1)
	}
	pulse := sfFrom(true, 0x720, 0xa0, 0x27)
	gaps := gapAfter(link.bus, pulse, func(b busFrame) bool { return b.fromTool })
	if len(gaps) != 3 || gaps[0] < 210000 || gaps[1] < 210000 || gaps[2] < 240000 {
		t.Fatalf("A0 27 spacing %v", gaps)
	}
	for _, id := range []uint16{1, 3} {
		login := func(b busFrame) bool { return b.fromTool && b.f.ID == id && b.f.Data[0]>>4 == 0 }
		var words []busFrame
		for _, b := range link.bus {
			if login(b) {
				words = append(words, b)
			}
			if len(words) == 5 {
				break
			}
		}
		for i := 1; i < len(words); i++ {
			if d := words[i].at - words[i-1].at; d < 12000 {
				t.Fatalf("login words on %03X %d µs apart", id, d)
			}
		}
	}
	atLeast("65 to the engine login", gapAfter(link.bus, sfFrom(true, 3, 0x65), func(b busFrame) bool { return b.fromTool && b.f.ID == 1 }), 500000, 1)
	for _, id := range []uint16{1, 3} {
		poll := sfFrom(true, id, 0x50)
		var prev *busFrame
		for i := range link.bus {
			b := &link.bus[i]
			if !b.fromTool || b.f.ID != id {
				continue
			}
			if poll(*b) {
				if prev != nil && b.at-prev.at < 20000 {
					t.Fatalf("status polls on %03X %d µs apart", id, b.at-prev.at)
				}
				prev = b
			} else {
				prev = nil
			}
		}
	}
}

// Stop while the commit is being recorded kills the run: nothing is erased.
func TestScriptStopAtCommit(t *testing.T) {
	u := update(t)
	sel, _ := u.Select("transmission")
	sd := t.TempDir()
	v := bench(t, u)
	_, params := jobFor(t, v, sel, ModeWrite, sd)
	link := &tap{Link: v}
	res := runSim(t, link, sd, params, simHooks{abort: func(kind, _ string) bool { return kind == "commit" }})
	if res.ok || !strings.HasPrefix(res.text, "killed") || toolSent(link.sent, 3, 0x42) != 0 {
		t.Fatalf("stop at the commit: %v %s", res.ok, res.text)
	}
}

// Stop after the last part has started changes nothing on the ECU: the run
// ends "aborted after flash_commit()" with every part written and verified.
func TestScriptStopDuringLastPart(t *testing.T) {
	u := update(t)
	sel, _ := u.Select("transmission")
	sd := t.TempDir()
	v := bench(t, u)
	_, params := jobFor(t, v, sel, ModeWrite, sd)
	res := runSim(t, &tap{Link: v}, sd, params, simHooks{abort: func(kind, text string) bool { return kind == "phase" && text == "TCM: write" }})
	if res.ok || res.text != "aborted after flash_commit()" || !logHas(res, "every part was written and verified") || !logHas(res, "done: TCM written") {
		t.Fatalf("stop during the last part: %v %s", res.ok, res.text)
	}
}

// A lost 65 is asked again on its own: the verified TCM is not erased again.
func TestScriptLost65(t *testing.T) {
	u := update(t)
	sel, _ := u.Select("transmission")
	sd := t.TempDir()
	v := bench(t, u)
	_, params := jobFor(t, v, sel, ModeWrite, sd)
	link := &tap{Link: v}
	dropped := false
	res := runSim(t, link, sd, params, simHooks{send: func(f ecu.Frame) error {
		if f.ID == 3 && bytes.HasPrefix(f.Data, []byte{1, 0x65}) && !dropped {
			dropped = true
			return nil
		}
		return v.Send(f)
	}})
	if !res.ok || toolSent(link.sent, 3, 0x42) != 1 || toolSent(link.sent, 3, 0x65) != 2 {
		t.Fatalf("lost 65: %v %s (42 x%d, 65 x%d)", res.ok, res.text, toolSent(link.sent, 3, 0x42), toolSent(link.sent, 3, 0x65))
	}
}

// A 65 that is never acknowledged fails with the TCM reported verified, and
// no erase follows.
func TestScriptNo65(t *testing.T) {
	u := update(t)
	sel, _ := u.Select("transmission")
	sd := t.TempDir()
	v := bench(t, u)
	_, params := jobFor(t, v, sel, ModeWrite, sd)
	link := &tap{Link: v}
	res := runSim(t, link, sd, params, simHooks{send: func(f ecu.Frame) error {
		if f.ID == 3 && bytes.HasPrefix(f.Data, []byte{1, 0x65}) {
			return nil
		}
		return v.Send(f)
	}})
	if res.ok || !logHas(res, "written and verified, but its end of programming (65)") || !logHas(res, "next: check-tcm") || toolSent(link.sent, 3, 0x42) != 1 {
		t.Fatalf("no 65: %v %s", res.ok, res.text)
	}
	if last := lastState(res); last != "unknown" {
		t.Fatalf("ECU state %q", last)
	}
}

func lastState(res simResult) string {
	last := ""
	for _, e := range res.events {
		if s, ok := strings.CutPrefix(e, "state "); ok {
			last = s
		}
	}
	return last
}

// A verify after the write that finds a difference (02) writes the part again.
func TestScriptVerifyFailsAfterWrite(t *testing.T) {
	u := update(t)
	sel, _ := u.Select("transmission")
	sd := t.TempDir()
	v := bench(t, u)
	_, params := jobFor(t, v, sel, ModeWrite, sd)
	v.Restartable, v.VerifyMismatches = true, 1
	link := &tap{Link: v}
	res := runSim(t, link, sd, params, simHooks{})
	if !res.ok || toolSent(link.sent, 3, 0x42) != 2 || !logHas(res, "status 02") {
		t.Fatalf("02 after the write: %v %s (42 x%d)", res.ok, res.text, toolSent(link.sent, 3, 0x42))
	}
	// and with no attempts left it stops, telling the operator to keep power
	sd2 := t.TempDir()
	v2 := bench(t, u)
	job, _ := jobFor(t, v2, sel, ModeWrite, sd2)
	v2.Restartable, v2.VerifyMismatches = true, 5
	params2 := stage(t, sd2, job)
	params2["retries"] = 1
	res = runSim(t, &tap{Link: v2}, sd2, params2, simHooks{})
	if res.ok || !logHas(res, `run mode "recover"`) || logHas(res, "written and verified") {
		t.Fatalf("02 every time: %v %s", res.ok, res.text)
	}
}

// An unexpected status byte fails the piece; the part is written again.
func TestScriptUnexpectedStatus(t *testing.T) {
	u := update(t)
	sel, _ := u.Select("transmission")
	sd := t.TempDir()
	v := bench(t, u)
	_, params := jobFor(t, v, sel, ModeWrite, sd)
	v.Restartable = true
	link := &tap{Link: v}
	polls, changed := 0, false
	res := runSim(t, link, sd, params, simHooks{recv: func(f ecu.Frame) (ecu.Frame, bool) {
		if f.ID == 4 && f.Data[0] == 1 && f.Data[1] == 0 && !changed {
			if polls++; polls == 100 {
				changed = true
				f = ecu.Frame{ID: 4, Data: append([]byte{1, 0x77}, f.Data[2:]...)}
			}
		}
		return f, true
	}})
	if !res.ok || !logHas(res, "loader status 77") || toolSent(link.sent, 3, 0x42) != 2 {
		t.Fatalf("status 77: %v %s", res.ok, res.text)
	}
}

// writeMatches runs a write of sel on a fresh v (and ProgramCUW on a fresh
// ref) and requires the same frames and the same flash.
func writeMatches(t *testing.T, sel ecu.CUWUpdate, mk func() *ecu.VirtualProgram) {
	t.Helper()
	sd := t.TempDir()
	v := mk()
	_, params := jobFor(t, v, sel, ModeWrite, sd)
	ours := &tap{Link: v}
	if res := runSim(t, ours, sd, params, simHooks{}); !res.ok {
		t.Fatalf("write: %s\n%s", res.text, strings.Join(res.log, "\n"))
	}
	ref := mk()
	theirs := &tap{Link: ref}
	if err := ecu.ProgramCUW(context.Background(), theirs, "virtual", filepath.Join(t.TempDir(), "j.json"), sel,
		func([]ecu.Change) error { return nil }, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	compareFrames(t, ours.sent, theirs.sent)
	if !bytes.Equal(v.Engine(), ref.Engine()) || !bytes.Equal(v.Gearbox(), ref.Gearbox()) {
		t.Fatal("the flash differs from ProgramCUW's")
	}
}

// A central gateway on 0x750 (the truck) answers the unlock.
func TestScriptGateway(t *testing.T) {
	u := update(t)
	writeMatches(t, u, func() *ecu.VirtualProgram {
		v := bench(t, u)
		v.Gateway = true
		return v
	})
}

// An ECM whose 0x701 has no TCM: an engine-only job still arms.
func TestScriptNoTCM(t *testing.T) {
	u := update(t)
	sel, _ := u.Select("engine")
	writeMatches(t, sel, func() *ecu.VirtualProgram {
		engine, _ := u.Part("engine")
		v, err := ecu.NewVirtualProgram(engine.Image.Data, engine.Image.Data)
		if err != nil {
			t.Fatal(err)
		}
		return v
	})
}

// T-0034-18: a 1.5 MiB engine and its TCM.
func TestScriptT003418(t *testing.T) {
	data, err := os.ReadFile("../../cuw/T-0034-18 - 04B04.cuw")
	if err != nil {
		t.Skip("cuw/T-0034-18 - 04B04.cuw is not here")
	}
	u, err := ecu.CheckCUW(data)
	if err != nil {
		t.Fatal(err)
	}
	writeMatches(t, u, func() *ecu.VirtualProgram { return bench(t, u) })
}

// An update from another calibration the CUW lists, not a reflash.
func TestScriptCrossCalibration(t *testing.T) {
	u := update(t)
	sel, _ := u.Select("engine")
	engine, _ := sel.Part("engine")
	src := engine.Image.Target.Sources[0] // e.g. 8966304B3100
	cal := src[:5] + "-" + src[5:10] + "-"
	if cal == engine.Plan.Calibration {
		t.Skip("the first source is the destination")
	}
	installed := bytes.Clone(engine.Image.Data)
	for _, off := range []int{0x1000, len(installed) - 36} {
		copy(installed[off+4:], []byte{0x11, 0x22, 0x33, 0x44})
		copy(installed[off+12:], fmt.Sprintf("%-16s", cal))
	}
	writeMatches(t, sel, func() *ecu.VirtualProgram {
		v, err := ecu.NewVirtualProgram(installed, engine.Image.Data)
		if err != nil {
			t.Fatal(err)
		}
		return v
	})
}

// The runtime budget stops a run that has not committed, with nothing erased.
func TestScriptMaxRuntime(t *testing.T) {
	u := update(t)
	sel, _ := u.Select("transmission")
	sd := t.TempDir()
	v := bench(t, u)
	_, params := jobFor(t, v, sel, ModeVerify, sd)
	link := &tap{Link: v}
	res := runSim(t, link, sd, params, simHooks{args: []string{"-max_runtime_ms", "2000"}})
	if res.ok || !strings.HasPrefix(res.text, "timeout") || toolSent(link.sent, 3, 0x42) != 0 {
		t.Fatalf("budget: %v %s", res.ok, res.text)
	}
}

// Recovery runs under the failed write's lock, where can_start() refuses.
func TestScriptRecoverUnderLock(t *testing.T) {
	u := update(t)
	sel, _ := u.Select("engine")
	sd := t.TempDir()
	v := bench(t, u)
	job, _ := jobFor(t, v, sel, ModeWrite, sd)
	v.Restartable = true
	params := stage(t, sd, job)
	params["retries"], params["outage_s"] = 0, 10
	c := &cutter{link: v, from: 2000, to: 1 << 30}
	if res := runSim(t, &tap{Link: v}, sd, params, simHooks{send: c.send}); res.ok {
		t.Fatal("the cut write passed")
	}
	params["mode"] = ModeRecover
	link := &tap{Link: v}
	res := runSim(t, link, sd, params, simHooks{args: []string{"-locked", "1"},
		answer: func(string, string) string { return "still-powered" }})
	if !res.ok {
		t.Fatalf("recover under the lock: %s\n%s", res.text, strings.Join(res.log, "\n"))
	}
	for _, e := range res.events {
		if e == "state loader" {
			break // erasing: from here the script reports what it does
		}
		if e == "state untouched" {
			t.Fatal("recover reported the half-written engine untouched before writing it")
		}
	}
	if lastState(res) != "untouched" || !logHas(res, "done: engine recovered") {
		t.Fatalf("a finished recovery: state %q", lastState(res))
	}
}

// Berry's heap stays well inside the WiCAN's PSRAM (about 2.5 MB free) for
// the largest job, both parts of a CUW.
func TestScriptHeap(t *testing.T) {
	u := update(t)
	sd := t.TempDir()
	v := bench(t, u)
	_, params := jobFor(t, v, u, ModeWrite, sd)
	res := runSim(t, &tap{Link: v}, sd, params, simHooks{})
	if !res.ok {
		t.Fatal(res.text)
	}
	if res.heapPeak == 0 || res.heapPeak > 1900000 {
		t.Fatalf("Berry heap peak %d bytes", res.heapPeak)
	}
	t.Logf("Berry heap peak %d bytes", res.heapPeak)
}

// A link that drops during the verify pass, after every record was written:
// the part is verified again, not erased again.
func TestScriptVerifyPassCut(t *testing.T) {
	u := update(t)
	sel, _ := u.Select("transmission")
	sd := t.TempDir()
	v := bench(t, u)
	_, params := jobFor(t, v, sel, ModeWrite, sd)
	v.Restartable = true
	ref := bench(t, u)
	refTap := &tap{Link: ref}
	if res := runSim(t, refTap, sd, params, simHooks{}); !res.ok {
		t.Fatal(res.text)
	}
	at := frameIndex(refTap.sent, 3, []byte{0x17}, 1)
	c := &cutter{link: v, from: at + 400, to: at + 600}
	link := &tap{Link: v}
	res := runSim(t, link, sd, params, simHooks{send: c.send})
	if !res.ok || toolSent(link.sent, 3, 0x42) != 1 || toolSent(link.sent, 3, 0x17) != 2 || !logHas(res, "verifying again") {
		t.Fatalf("verify cut: %v %s (42 x%d, 17 x%d)\n%s", res.ok, res.text, toolSent(link.sent, 3, 0x42), toolSent(link.sent, 3, 0x17), strings.Join(res.log, "\n"))
	}
}

// cutWrite writes part of sel on v, cut after its 50th status poll, with no
// retries: the run fails with the part half-written.
func cutWrite(t *testing.T, u, sel ecu.CUWUpdate, v *ecu.VirtualProgram, sd string, mk func() *ecu.VirtualProgram) map[string]any {
	t.Helper()
	job, _ := jobFor(t, v, sel, ModeWrite, sd)
	v.Restartable = true
	params := stage(t, sd, job)
	params["retries"], params["outage_s"] = 0, 10
	refTap := &tap{Link: mk()}
	if res := runSim(t, refTap, sd, params, simHooks{}); !res.ok {
		t.Fatal(res.text)
	}
	tx := uint16(1)
	if sel.Parts[0].Module.Name == "transmission" {
		tx = 3
	}
	c := &cutter{link: v, from: frameIndex(refTap.sent, tx, []byte{0x50}, 50) + 3, to: 1 << 30}
	if res := runSim(t, &tap{Link: v}, sd, params, simHooks{send: c.send}); res.ok {
		t.Fatal("the cut write passed")
	}
	return params
}

// The TCM recovers too, with the ECM still powered or after a power cycle.
func TestScriptRecoverTCM(t *testing.T) {
	u := update(t)
	for _, answer := range []string{"still-powered", "power-cycled"} {
		t.Run(answer, func(t *testing.T) {
			sel, _ := u.Select("transmission")
			sd := t.TempDir()
			v := bench(t, u)
			params := cutWrite(t, u, sel, v, sd, func() *ecu.VirtualProgram { return bench(t, u) })
			if answer == "power-cycled" {
				v.PowerCycle()
			}
			params["mode"] = ModeRecover
			link := &tap{Link: v}
			res := runSim(t, link, sd, params, simHooks{args: []string{"-locked", "1"}, answer: func(string, string) string { return answer }})
			tcm, _ := sel.Part("transmission")
			if !res.ok || !bytes.Equal(v.Gearbox(), tcm.Image.Data) || toolSent(link.sent, 3, 0x65) != 1 {
				t.Fatalf("TCM recover: %v %s\n%s", res.ok, res.text, strings.Join(res.log, "\n"))
			}
		})
	}
}

// A blank loader that names the destination and takes its password (an
// assumption: VirtualProgram.BlankTakesTarget): the installed password gets no
// acknowledgement and nothing is erased; on the next boot, -password target
// recovers it. One login per boot either way.
func TestScriptRecoverTargetPassword(t *testing.T) {
	u := update(t)
	sel, _ := u.Select("engine")
	engine, _ := sel.Part("engine")
	src := engine.Image.Target.Sources[0]
	cal := src[:5] + "-" + src[5:10] + "-"
	if cal == engine.Plan.Calibration {
		t.Skip("the first source is the destination")
	}
	installed := bytes.Clone(engine.Image.Data)
	for _, off := range []int{0x1000, len(installed) - 36} {
		copy(installed[off+4:], []byte{0x11, 0x22, 0x33, 0x44})
		copy(installed[off+12:], fmt.Sprintf("%-16s", cal))
	}
	mk := func() *ecu.VirtualProgram {
		v, err := ecu.NewVirtualProgram(installed, engine.Image.Data)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	sd := t.TempDir()
	v := mk()
	v.BlankTakesTarget = true
	params := cutWrite(t, u, sel, v, sd, mk)
	v.PowerCycle()
	params["mode"] = ModeRecover
	answer := simHooks{args: []string{"-locked", "1"}, answer: func(string, string) string { return "power-cycled" }}
	link := &tap{Link: v}
	res := runSim(t, link, sd, params, answer)
	if res.ok || hasEvent(res, "commit") || toolSent(link.sent, 1, 0x42) != 0 {
		t.Fatalf("the installed password: %v %s", res.ok, res.text)
	}
	v.PowerCycle()
	params["recover_password"] = "target"
	res = runSim(t, &tap{Link: v}, sd, params, answer)
	if !res.ok || !bytes.Equal(v.Engine(), engine.Image.Data) {
		t.Fatalf("the target password: %v %s\n%s", res.ok, res.text, strings.Join(res.log, "\n"))
	}
}

// Stop while the engine logs in, in a two-part write: the engine is not erased.
func TestScriptStopAtEngineLogin(t *testing.T) {
	u := update(t)
	sd := t.TempDir()
	v := bench(t, u)
	_, params := jobFor(t, v, u, ModeWrite, sd)
	link := &tap{Link: v}
	res := runSim(t, link, sd, params, simHooks{abort: func(kind, text string) bool { return kind == "phase" && text == "engine: login" }})
	if res.ok || toolSent(link.sent, 1, 0x42) != 0 || !logHas(res, "next: power-cycle") {
		t.Fatalf("stop at the engine login: %v %s (engine 42 x%d)", res.ok, res.text, toolSent(link.sent, 1, 0x42))
	}
}

// Stop during a recovery's write: the part is written and verified, and the
// run says so ("done: ").
func TestScriptStopDuringRecovery(t *testing.T) {
	u := update(t)
	sel, _ := u.Select("engine")
	sd := t.TempDir()
	v := bench(t, u)
	params := cutWrite(t, u, sel, v, sd, func() *ecu.VirtualProgram { return bench(t, u) })
	params["mode"] = ModeRecover
	res := runSim(t, &tap{Link: v}, sd, params, simHooks{args: []string{"-locked", "1"},
		answer: func(string, string) string { return "still-powered" },
		abort:  func(kind, text string) bool { return kind == "phase" && text == "engine: write" }})
	if res.ok || res.text != "aborted after flash_commit()" || !logHas(res, "done: engine recovered") || lastState(res) != "untouched" {
		t.Fatalf("stop during recovery: %v %s state %q", res.ok, res.text, lastState(res))
	}
}
