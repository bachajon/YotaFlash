package wicanjob

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/bachajon/YotaFlash/internal/ecu"
	"github.com/bachajon/YotaFlash/internal/firmware"
	"github.com/bachajon/YotaFlash/internal/stockcuw"
)

// Source is what a job writes: a Toyota CUW update (one or both parts), or
// one BIN (a 1.5 or 2 MiB engine image, or a 1.25 MiB TCM image).
type Source struct {
	CUW *ecu.CUWUpdate
	BIN []byte
}

// StockResolver tries the selected CUW only through its authenticated stock
// resolver, then next (or the usual folder lookup). A target BIN is never a
// source of trusted installed metadata.
func (s Source) StockResolver(next stockcuw.Resolver) stockcuw.Resolver {
	if s.CUW != nil {
		return s.CUW.StockResolver(next)
	}
	if next == nil {
		return stockcuw.Lookup
	}
	return next
}

// SourceOf reads a CUW (module picks one part; "" takes every part) or a BIN,
// with the writer's offline checks.
func SourceOf(data []byte, module string) (Source, error) {
	if firmware.IsCUW(data) {
		update, err := ecu.CheckCUW(data)
		if err == nil {
			update, err = update.Select(module)
		}
		if err != nil {
			return Source{}, err
		}
		return Source{CUW: &update}, nil
	}
	if _, err := ecu.CheckProgrammable(data); err != nil {
		return Source{}, err
	}
	m, err := ecu.ModuleOf(data)
	if err != nil {
		return Source{}, err
	}
	if module != "" && module != m.Name {
		return Source{}, fmt.Errorf("this BIN is a %s image, not %s", m.Label(), module)
	}
	return Source{BIN: data}, nil
}

// Cores are the cores the source programs, in its order, for an identify run.
func (s Source) Cores() []Part {
	if s.CUW == nil {
		m, _ := ecu.ModuleOf(s.BIN)
		return []Part{{Module: m, Size: len(s.BIN)}}
	}
	var parts []Part
	for _, p := range s.CUW.Parts {
		parts = append(parts, Part{Module: p.Module, Size: len(p.Image.Data)})
	}
	return parts
}

// Gate applies the source's gates to the identities: a CUW's (Gate) or the
// BIN writer's (GateBIN).
func (s Source) Gate(ids map[string]Identity) ([]Part, []Change, error) {
	if s.CUW != nil {
		return Gate(*s.CUW, ids)
	}
	core := s.Cores()[0]
	part, change, err := GateBIN(s.BIN, ids[core.Module.Name])
	if err != nil {
		return nil, nil, err
	}
	return []Part{part}, []Change{change}, nil
}

// GateBIN applies ProgramBIN's gates to a BIN and the identity of its core:
// a mirrored identity block, and an installed calibration whose loader layout
// matches the image's (or, for the same calibration, identical metadata and
// 0x3082 field). The records are encoded for a loader that takes transformed
// records, as both bench loaders report; the script refuses any other before
// erasing.
func GateBIN(image []byte, id Identity) (Part, Change, error) {
	plan, err := ecu.CheckProgrammable(image)
	if err != nil {
		return Part{}, Change{}, err
	}
	m, err := ecu.ModuleOf(image)
	if err != nil {
		return Part{}, Change{}, err
	}
	if id.Header == nil {
		return Part{}, Change{}, fmt.Errorf("%s: no identity", m.Label())
	}
	if err := id.check(m); err != nil {
		return Part{}, Change{}, err
	}
	installed, err := ecu.CheckBINInstalled(id.Header, id.Aux, image)
	if err != nil {
		return Part{}, Change{}, fmt.Errorf("%s: %w", m.Label(), err)
	}
	header, records := firmware.NativeRecords(image, true)
	part := Part{Module: m, Size: len(image), Records: records, Transformed: true, Installed: id.Header, Aux: id.Aux,
		Target: image[0x1000:0x1024], Header: header, Finalizer: plan.Finalizer[:]}
	part.useStock(id)
	return part, Change{Module: m, Installed: installed, Target: plan.Calibration, Records: len(records), Plan: plan, BIN: true}, nil
}

// The steps a CUW job on the WiCAN takes, shared by the CLI and the web UI:
// check the WiCAN, identify the cores with an identify run, apply the gates,
// stage the records and follow the run, and say what to do when it ends.

// MinRuntimeMS is the script engine's max runtime a verify or write needs: a
// verify pass runs before any commit, so the whole run counts against it.
const MinRuntimeMS = 600000

// DryRunRuntimeMS reserves the full five-minute authorization window in
// addition to the existing pre-commit transfer budget. The device's flash_ask
// keeps its run alive but still counts that wait against max_runtime_ms.
const DryRunRuntimeMS = MinRuntimeMS + 300000

// ReadRuntimeMS is the script engine's max runtime a read needs. The ECU
// sends one consecutive frame about every 3 ms whatever the flow control asks
// (115 ms for a 250-byte block, measured on the bench engine on 2026-11-29), so
// a 2 MiB engine read takes about 16 minutes on the WiCAN as over any adapter,
// and a read never commits: all of it counts against the budget.
const ReadRuntimeMS = 1200000

// JobDir is a new job's folder on the SD card.
func JobDir(now time.Time) string { return "/sd/yotaflash/" + now.UTC().Format("20060102-150405") }

// Problem is why the WiCAN cannot run a job in mode now, or "" when it can.
func Problem(sc Scripts, st Status, mode string, dryRunFirst ...bool) string {
	switch {
	case !sc.Enabled:
		return "turn on the WiCAN's script engine (Settings, Scripts)"
	case st.AllowReflash != nil && !*st.AllowReflash:
		return "turn on Allow reflash in the WiCAN's script settings"
	case st.Running || sc.Busy:
		return "a script is running on the WiCAN"
	case st.Lock != "idle":
		return fmt.Sprintf("the WiCAN holds a flash lock (%s, ECU %s): recover or release it first", st.Lock, st.ECUState)
	case mode == ModeWrite && len(dryRunFirst) > 0 && dryRunFirst[0] && sc.MaxRuntimeMS < DryRunRuntimeMS:
		return fmt.Sprintf("raise the script engine's max runtime to at least %d ms (now %d): the full dry run and five-minute write confirmation precede commit", DryRunRuntimeMS, sc.MaxRuntimeMS)
	case mode == ModeRead && sc.MaxRuntimeMS < ReadRuntimeMS:
		return fmt.Sprintf("raise the script engine's max runtime to at least %d ms (now %d): a 2 MiB read takes about 16 minutes", ReadRuntimeMS, sc.MaxRuntimeMS)
	case mode != ModeIdentify && mode != ModeRead && sc.MaxRuntimeMS < MinRuntimeMS:
		return fmt.Sprintf("raise the script engine's max runtime to at least %d ms (now %d): a verify pass runs before any commit", MinRuntimeMS, sc.MaxRuntimeMS)
	}
	return ""
}

// Check reads the WiCAN's script engine and flash state. A firmware without
// the flash bindings has no /api/scripts/status.
func Check(ctx context.Context, c *Client) (Scripts, Status, error) {
	sc, err := c.Scripts(ctx)
	if err != nil {
		return sc, Status{}, fmt.Errorf("the WiCAN's script engine: %w", err)
	}
	st, err := c.Status(ctx, 0)
	if err != nil {
		return sc, st, fmt.Errorf("the WiCAN has no flash support (GET /api/scripts/status): %w", err)
	}
	return sc, st, nil
}

// Preflight refuses a WiCAN that cannot run a job in mode.
func Preflight(ctx context.Context, c *Client, mode string, dryRunFirst ...bool) error {
	sc, st, err := Check(ctx, c)
	if err != nil {
		return err
	}
	if p := Problem(sc, st, mode, dryRunFirst...); p != "" {
		return errors.New(p)
	}
	return nil
}

// Upload makes dir and uploads files in path order, calling note (when not
// nil) before each. It reads every file back and compares it with what it
// sent, so the script on the WiCAN uses its copies without checking them.
func Upload(ctx context.Context, c *Client, dir string, files map[string][]byte, note func(path string, size int)) error {
	if err := c.Mkdir(ctx, dir); err != nil {
		return err
	}
	var paths []string
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		if note != nil {
			note(p, len(files[p]))
		}
		if err := c.Upload(ctx, p, files[p]); err != nil {
			return err
		}
		back, err := c.Download(ctx, p, len(files[p]))
		if err != nil {
			return fmt.Errorf("read back %s: %w", p, err)
		}
		if !bytes.Equal(back, files[p]) {
			return fmt.Errorf("the WiCAN's copy of %s differs from what was sent", p)
		}
	}
	return nil
}

// Identify runs the script's identify mode for the cores (Source.Cores),
// staged in dir, and returns each one's identity. Explicit blocked 23 reads
// permit a strict live F181 identity plus registry-authenticated stock metadata.
// An optional resolver supplies the same contract for synthetic integration tests;
// nil or omitted uses stockcuw.Lookup. Readable metadata never consults stock.
func Identify(ctx context.Context, c *Client, dir string, cores []Part, note func(path string, size int), resolvers ...stockcuw.Resolver) (map[string]Identity, error) {
	resolve := stockcuw.Lookup
	if len(resolvers) > 1 {
		return nil, errors.New("identify accepts at most one stock resolver")
	}
	if len(resolvers) == 1 && resolvers[0] != nil {
		resolve = resolvers[0]
	}
	parts := cores
	job := Job{Mode: ModeIdentify, Parts: parts, Dir: dir}
	files, params, err := job.Stage()
	if err != nil {
		return nil, err
	}
	if err := Upload(ctx, c, dir, files, note); err != nil {
		return nil, err
	}
	before, err := c.Status(ctx, 0)
	if err != nil {
		return nil, err
	}
	run, err := c.Run(ctx, job.ScriptPath(), params)
	if err != nil {
		return nil, err
	}
	evidence := newIdentityCollector()
	res, err := c.Follow(ctx, run, before.Next, 300*time.Millisecond, evidence.add, nil, nil)
	if err != nil {
		return nil, err
	}
	if !res.OK {
		return nil, fmt.Errorf("identify: %s", res.FullError())
	}
	return evidence.resolve(parts, resolve)
}

// ReadResult is a read run's image, checked against what the run logged.
type ReadResult struct {
	Image []byte
	IDs   []byte // the 22 F1 81 reply (calibration IDs), or nil
	Path  string // the image's copy on the WiCAN's SD card
	Log   []string
}

// readSilence is how long a read is followed through a WiCAN that stopped
// answering: the run does not need this computer, so a dropped link only
// delays the download.
const readSilence = 30 * time.Minute

// Read runs the script's read mode for one module (size 0: the script finds
// the size), staged in dir, then follows it and downloads the image
// (FollowRead). A read never commits, so when ctx ends the run is stopped.
func Read(ctx context.Context, c *Client, dir string, m ecu.Module, size int, logf func(string), show func(Status)) (ReadResult, error) {
	part := Part{Module: m, Size: size}
	job := Job{Mode: ModeRead, Parts: []Part{part}, Dir: dir}
	files, params, err := job.Stage()
	if err != nil {
		return ReadResult{}, err
	}
	if err := Upload(ctx, c, dir, files, nil); err != nil {
		return ReadResult{}, err
	}
	before, err := c.Status(ctx, 0)
	if err != nil {
		return ReadResult{}, err
	}
	run, err := c.Run(ctx, job.ScriptPath(), params)
	if err != nil {
		return ReadResult{}, err
	}
	return FollowRead(ctx, c, run, before.Next, m, size, logf, show)
}

// ReadingModule is the module a running read run reads, from its phase
// ("engine read", "TCM read"); false when the WiCAN runs no read.
func ReadingModule(st Status) (ecu.Module, bool) {
	if !st.Running {
		return ecu.Module{}, false
	}
	for _, m := range []ecu.Module{ecu.Engine, ecu.Transmission} {
		if st.Phase == PartLabel(m.Name)+" read" {
			return m, true
		}
	}
	return ecu.Module{}, false
}

// FollowRead follows a read run from the log cursor since (0: every line the
// WiCAN still holds, to take over a run another program started), then
// downloads the image from the SD card and checks it against the run's last
// line: its size (size 0: any) and the word sums of the bytes the WiCAN
// received (WordSum). logf gets each log line and show each status
// while the run goes on. When ctx ends the run is stopped.
func FollowRead(ctx context.Context, c *Client, run, since int, m ecu.Module, size int, logf func(string), show func(Status)) (ReadResult, error) {
	if since == 0 {
		// start at the run's first line, not at earlier runs' still in the log
		if st, err := c.Status(ctx, 0); err == nil {
			for _, l := range st.Log {
				if _, _, ok := ParseReading(l.Msg); ok {
					since = l.N
				}
			}
		}
	}
	var out ReadResult
	var end ReadLine
	var ended bool
	patient := *c
	patient.Silence = readSilence
	res, err := patient.Follow(ctx, run, since, time.Second, func(line string) {
		if logf != nil {
			logf(line)
		}
		// a run's first line: what came before it is an earlier run's
		if mod, path, ok := ParseReading(line); ok {
			if mod == m.Name {
				out.Path = path
			}
			end, ended, out.IDs = ReadLine{}, false, nil
		}
		if r, ok := ParseRead(line); ok && r.Module == m.Name {
			end, ended = r, true
		}
		if mod, reply, ok := ParseIDs(line); ok && mod == m.Name {
			out.IDs = reply
		}
	}, show, nil)
	out.Log = res.Log
	if err != nil {
		if ctx.Err() != nil {
			sctx, cancel := context.WithTimeout(context.Background(), pollTimeout)
			c.Stop(sctx) // nothing is committed: the read just ends
			cancel()
		}
		return out, err
	}
	if !res.OK {
		return out, fmt.Errorf("read: %s", res.FullError())
	}
	if !ended || out.Path == "" {
		return out, errors.New("read: the run's log has no read line, or no longer its first line")
	}
	if size != 0 && end.Size != size {
		return out, fmt.Errorf("read: %d bytes, not the %d asked for", end.Size, size)
	}
	// the image stays on the card, so a download the link cut is tried again
	var data []byte
	for try := 1; ; try++ {
		data, err = c.Download(ctx, out.Path, 0x200000)
		var he *HTTPError
		if err == nil || ctx.Err() != nil || errors.As(err, &he) || try == 5 {
			break
		}
		if logf != nil {
			logf(fmt.Sprintf("(the download of %s failed: %v; trying again)", out.Path, err))
		}
		select {
		case <-ctx.Done():
		case <-time.After(3 * time.Second):
		}
	}
	if err != nil {
		return out, fmt.Errorf("download %s (it stays on the WiCAN's card): %w", out.Path, err)
	}
	switch {
	case len(data) != end.Size:
		return out, fmt.Errorf("download %s: %d bytes, the run read %d", out.Path, len(data), end.Size)
	case WordSum(data) != end.Sums:
		return out, fmt.Errorf("download %s: it differs from the bytes the WiCAN received (word sums %016x, the run's %016x)", out.Path, WordSum(data), end.Sums)
	}
	out.Image = data
	return out, nil
}

// Change is one part of a job, as the gates found it.
type Change struct {
	Module    ecu.Module
	Installed string // the calibration the core runs
	Target    string // the destination
	Records   int
	Plan      firmware.Plan // the destination's plan (its SHA-256, size and finalizer)
	BIN       bool          // a BIN write rather than a CUW update
}

// Reflash reports a part that writes the calibration the core already runs.
func (c Change) Reflash() bool { return c.Installed == c.Target }

// Gate applies YotaFlash's gates to each part's identity, in the update's
// order: the identity block must be mirrored at the end of flash, and the
// installed calibration a source the CUW lists (or its destination, with
// identical metadata). It returns the job's parts and what each changes.
func Gate(update ecu.CUWUpdate, ids map[string]Identity) ([]Part, []Change, error) {
	var parts []Part
	var changes []Change
	for _, p := range update.Parts {
		id, ok := ids[p.Module.Name]
		if !ok {
			return nil, nil, fmt.Errorf("%s: no identity", p.Module.Label())
		}
		if err := id.check(p.Module); err != nil {
			return nil, nil, err
		}
		installed, err := p.CheckInstalled(id.Header, id.Header, id.Aux)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", p.Module.Label(), err)
		}
		parts = append(parts, Part{Module: p.Module, Size: len(p.Image.Data), Records: p.Image.Records,
			Transformed: true, Installed: id.Header, Aux: id.Aux, Target: p.Image.Data[0x1000:0x1024]})
		parts[len(parts)-1].useStock(id)
		changes = append(changes, Change{Module: p.Module, Installed: installed, Target: p.Plan.Calibration, Records: len(p.Image.Records), Plan: p.Plan})
	}
	return parts, changes, nil
}

// FindRun looks for a run newer than last for about ten seconds: after Run's
// request failed on the link, the WiCAN may still have started it. 0 if none.
func (c *Client) FindRun(last int) int {
	for i := 0; i < 10; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		s, err := c.Status(ctx, 0)
		cancel()
		if err == nil && (s.Run > last || s.Running) {
			return s.Run
		}
		time.Sleep(time.Second)
	}
	return 0
}

// Saved is a write's job, kept so a recovery reruns it with the files it
// staged on the SD card.
type Saved struct {
	Device string         `json:"device"`
	Script string         `json:"script"`
	Params map[string]any `json:"params"`
}

// Parts are the job's parts, in its order.
func (s Saved) Parts() []string {
	if s.Params["parts"] == nil {
		return nil
	}
	return strings.Split(fmt.Sprint(s.Params["parts"]), ",")
}

// RecoverParams are the job's params for recovering part ("" picks the only
// one), with the password a login after a power cycle sends: "installed" or
// "target". It returns the part it chose.
func (s Saved) RecoverParams(part, password string) (map[string]any, string, error) {
	parts := s.Parts()
	switch {
	case part == "" && len(parts) == 1:
		part = parts[0]
	case part == "":
		return nil, "", fmt.Errorf("the job has parts %v: name the interrupted one", parts)
	case !slices.Contains(parts, part):
		return nil, "", fmt.Errorf("the job has no %s part (it has %v)", part, parts)
	}
	if password != "installed" && password != "target" {
		return nil, "", errors.New("the recovery password is installed or target")
	}
	params := map[string]any{}
	for k, v := range s.Params {
		params[k] = v
	}
	params["mode"] = ModeRecover
	params["parts"] = part
	params["recover_password"] = password
	return params, part, nil
}

// RecoverProblem is why a recovery should not run now, or "". force skips the
// checks that the WiCAN holds a failed write's lock and that the ECU is not
// reported untouched.
func RecoverProblem(sc Scripts, st Status, force bool) string {
	switch {
	case st.Running || sc.Busy:
		return "a script is running on the WiCAN"
	case !sc.Enabled || st.AllowReflash != nil && !*st.AllowReflash:
		return "the WiCAN's script engine and Allow reflash must be on"
	case sc.MaxRuntimeMS < MinRuntimeMS:
		return fmt.Sprintf("raise the script engine's max runtime to at least %d ms (now %d)", MinRuntimeMS, sc.MaxRuntimeMS)
	case st.Lock != "failed" && st.Lock != "recovery" && !force:
		return fmt.Sprintf("the WiCAN holds no failed flash (lock %s): there is nothing to recover", st.Lock)
	case st.ECUState == "untouched" && !force:
		return "the last run reported the ECU untouched: power-cycle it and release the lock instead"
	case st.ECUState == "unknown" && st.Lock == "failed" && !force:
		// the script sets "unknown" only when a part was written but its end went
		// unanswered: the TCM's 65 (next: check-tcm) or a BIN's finalizer
		// (next: check-bin); a WiCAN restarted mid-write shows "unknown" under
		// the lock "recovery" instead
		return "the last run wrote the part but its end of programming (65 or the finalizer) went unanswered: power-cycle the ECM and check that it runs before anything else; recover only one that does not boot (-force)"
	}
	return ""
}

// Releasable reports a lock Release may leave: a failed or interrupted flash's.
func Releasable(st Status) bool {
	return !st.Running && st.Lock != "idle" && st.Lock != "committed" && st.Lock != ""
}

// Outcome is what a run that ended leaves the operator to do.
type Outcome struct {
	// Step is one of:
	//   done         the run did what it was asked;
	//   nothing      nothing was committed or erased;
	//   recover      Part is half-written: keep the ECM powered and recover it;
	//   power-cycle  nothing is half-written: power-cycle the ECM;
	//   check-tcm    the TCM is verified but its 65 went unanswered: never recover;
	//   check-bin    a BIN's records are written, its finalizer unanswered:
	//                power-cycle and look; recover only a core that does not boot;
	//   late-stop    every part was written and verified, Stop came too late;
	//   inspect      the script gave no next step: read the log first.
	Step string
	Part string // the part the step concerns, when the script named it
	Held bool   // the WiCAN still holds its flash lock: release it afterwards
	ECU  string // the ECU state the script last reported
}

// Advise reads how a run ended.
func Advise(res Result) Outcome {
	o := Outcome{Held: res.Lock != "idle", ECU: res.ECU}
	step, part := res.Next()
	o.Part = part
	switch {
	case res.OK:
		o.Step = "done"
	case res.Written() && strings.Contains(res.Error, "aborted after flash_commit"):
		o.Step = "late-stop"
	case !o.Held && step == "":
		o.Step = "nothing"
	case step == "recover" || step == "" && res.ECU == "loader":
		o.Step = "recover"
	case step == "power-cycle" || step == "" && res.ECU == "untouched":
		o.Step = "power-cycle"
	case step == "check-tcm", step == "check-bin":
		o.Step = step
	default:
		o.Step = "inspect"
	}
	return o
}

// HeaderWritten reads a BIN write's log: whether its last header event was
// the header record written (the loader then takes the destination's
// password after a power cycle) or the header page erased (the installed
// one's). seen is false when the log has neither.
func HeaderWritten(log []string) (written, seen bool) {
	for _, l := range log {
		switch {
		case strings.HasSuffix(l, ": header record written"):
			written, seen = true, true
		case strings.HasSuffix(l, ": header page erased"):
			written, seen = false, true
		}
	}
	return written, seen
}

// MemoryMap is the last memory map a run logged for a part's core label
// ("engine", "TCM"), as hex, or "".
func MemoryMap(log []string, label string) string {
	m := ""
	for _, l := range log {
		if rest, ok := strings.CutPrefix(l, label+" memory map "); ok && len(rest) == 18 {
			m = rest
		}
	}
	return m
}

// PartLabel names a part for the operator.
func PartLabel(part string) string {
	switch part {
	case ecu.Engine.Name:
		return "engine"
	case ecu.Transmission.Name:
		return "TCM"
	}
	return "part being written"
}
