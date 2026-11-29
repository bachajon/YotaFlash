package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/bachajon/YotaFlash/internal/ecu"
	"github.com/bachajon/YotaFlash/internal/wicanjob"
)

// runWiCAN is "yotaflash wican <identify|verify|write|recover|read>": a CUW
// update run by the WiCAN Pro's script engine, which keeps going without this
// computer once it starts. The CUW is checked here, the ECU identified by an
// identify run, the gates applied, the records staged on the SD card, and the
// run followed until it ends. read reads one module's flash on the WiCAN
// into its SD card and downloads it.
func runWiCAN(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: yotaflash wican identify|verify|write|recover|read|follow|release -device <wican-ip> [-image <cuw>] [-module transmission|engine]")
	}
	mode, args := args[0], args[1:]
	fs := flag.NewFlagSet("wican "+mode, flag.ContinueOnError)
	device := fs.String("device", "", "the WiCAN's IP address or host name, e.g. 10.0.0.210")
	input := fs.String("image", "", "a CUW update, or a BIN (one engine or TCM image)")
	module := fs.String("module", "", "transmission or engine; empty: every part of the CUW, the transmission first")
	gap := fs.Int("gap", 0, "frame spacing on the loaders in µs (250-1000; 0: the script's 300)")
	verify := fs.String("verify", "match", "verify mode: match (every record equal) or any (a 02 mismatch still proves the transfer)")
	journal := fs.String("journal", "", "write: where to keep the job for a recovery (default: next to -image); recover: that file")
	yes := fs.Bool("yes", false, "verify and identify: do not ask before arming")
	part := fs.String("part", "", "recover: the part to recover (transmission or engine) when the job had two")
	password := fs.String("password", "installed", "recover after a power cycle: the one password its single login sends, installed or target (a BIN's loader takes target once its header record was written)")
	force := fs.Bool("force", false, "recover without a held flash lock, or with the ECU reported untouched")
	out := fs.String("out", "ecu_dump.bin", "read: the new file the image is saved to")
	size := fs.String("size", "auto", "read: flash size: auto, 1.28M, 1.5M or 2M")
	if err := fs.Parse(args); err != nil {
		return err
	}
	bare := mode == wicanjob.ModeRecover || mode == wicanjob.ModeRead || mode == "follow" || mode == "release"
	if *device == "" || (*input == "" && !bare) {
		return errors.New("-device and -image are required")
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	ses := &session{c: wicanjob.NewClient(*device), device: *device, journal: *journal, signals: cancel}
	c := ses.c
	switch mode {
	case wicanjob.ModeRecover:
		return ses.recover(ctx, *part, *password, *force)
	case "follow":
		return ses.follow(ctx)
	case "release":
		return releaseWiCAN(ctx, c)
	case wicanjob.ModeRead:
		return readWiCAN(ctx, c, *module, *size, *out)
	}
	if mode != wicanjob.ModeIdentify && mode != wicanjob.ModeVerify && mode != wicanjob.ModeWrite {
		return fmt.Errorf("unknown mode %q", mode)
	}
	data, err := os.ReadFile(*input)
	if err != nil {
		return err
	}
	// a CUW update (Toyota's records), or one BIN as ProgramBIN writes it
	src, err := wicanjob.SourceOf(data, *module)
	if err != nil {
		return err
	}
	if mode == wicanjob.ModeVerify && len(src.Cores()) > 1 {
		return fmt.Errorf("%w (-module transmission or engine)", wicanjob.ErrVerifyOnePart)
	}
	if err := wicanjob.Preflight(ctx, c, mode); err != nil {
		return err
	}
	dir := wicanjob.JobDir(time.Now())
	identities, err := wicanjob.Identify(ctx, c, dir, src.Cores(), printUpload)
	if err != nil {
		return err
	}
	parts, changes, err := src.Gate(identities)
	if err != nil {
		return err
	}
	for _, ch := range changes {
		kind := "update"
		if ch.Reflash() {
			kind = "reflash"
		}
		what := "CUW destination"
		if ch.BIN {
			what = "BIN"
		}
		fmt.Printf("%s: installed %s, %s %s (%s), %d records\n", ch.Module.Label(), ch.Installed, what, ch.Target, kind, ch.Records)
	}
	if mode == wicanjob.ModeIdentify {
		return nil
	}
	job := wicanjob.Job{Mode: mode, Parts: parts, Dir: dir, GapUS: *gap, Verify: *verify}
	files, params, err := job.Stage()
	if err != nil {
		return err
	}
	switch {
	case mode == wicanjob.ModeWrite:
		if err := confirm("This erases and reprograms the ECM. Keep it and the WiCAN powered until the end.\nType WRITE to start: ", "WRITE"); err != nil {
			return err
		}
	case !*yes:
		if err := confirm("Verify arms the ECM (cold boot needed) and erases nothing; it waits in its loaders afterwards.\nPress Enter to start: ", ""); err != nil {
			return err
		}
	}
	if err := wicanjob.Upload(ctx, c, dir, files, printUpload); err != nil {
		return err
	}
	ses.journal = ""
	if mode == wicanjob.ModeWrite {
		ses.journal = *journal
		if ses.journal == "" {
			ses.journal = strings.TrimSuffix(*input, filepath.Ext(*input)) + ".wican-job.json"
		}
		if err := saveJob(ses.journal, *device, job.ScriptPath(), params); err != nil {
			return fmt.Errorf("save the job for a recovery: %w", err)
		}
		fmt.Printf("Job saved to %s\n", ses.journal)
	}
	return ses.start(ctx, job.ScriptPath(), params)
}

func printUpload(path string, size int) { fmt.Printf("Uploading %s (%d bytes)\n", path, size) }

// readWiCAN reads a module's flash on the WiCAN (into its SD card), then
// downloads and checks the image and saves it to out. Ctrl-C stops the run:
// a read commits nothing.
func readWiCAN(ctx context.Context, c *wicanjob.Client, module, size, out string) error {
	m, err := ecu.ModuleNamed(module)
	if err != nil {
		return err
	}
	n, ok := map[string]int{"auto": 0, "1.28M": 0x140000, "1.5M": 0x180000, "2M": 0x200000}[size]
	if !ok {
		return fmt.Errorf("unknown flash size %q (auto, 1.28M, 1.5M or 2M)", size)
	}
	if _, err := os.Stat(out); err == nil {
		return fmt.Errorf("%s exists", out)
	}
	if err := wicanjob.Preflight(ctx, c, wicanjob.ModeRead); err != nil {
		return err
	}
	fmt.Printf("Reading the %s on the WiCAN; it goes on if this computer stops (Ctrl-C stops it).\n", m.Label())
	res, err := wicanjob.Read(ctx, c, wicanjob.JobDir(time.Now()), m, n, printLine, showProgress)
	endProgress()
	if err != nil {
		if ctx.Err() != nil {
			return errors.New("read stopped")
		}
		return err
	}
	fmt.Printf("Downloaded %s from the WiCAN (a copy stays on its card)\n", res.Path)
	return saveImage(out, res.Image)
}

// session is one CLI command against a WiCAN.
type session struct {
	c       *wicanjob.Client
	device  string
	journal string // the saved write job, for the recovery advice
	signals func() // gives Ctrl-C back to the terminal: a second one leaves
}

// start runs a staged job and follows it to its end.
func (ses *session) start(ctx context.Context, script string, params map[string]any) error {
	before, err := ses.c.Status(ctx, 0)
	if err != nil {
		return err
	}
	// the run is posted even when Ctrl-C comes meanwhile; it is then stopped
	run, err := ses.c.Run(context.WithoutCancel(ctx), script, params)
	if err != nil {
		var he *wicanjob.HTTPError
		if errors.As(err, &he) {
			return err // refused: nothing started
		}
		// the request may have reached the WiCAN, which starts the run before it answers
		if run = ses.c.FindRun(before.Run); run == 0 {
			lostTrack(ses, wicanjob.Result{Lock: "unknown"}, err)
			return err
		}
	}
	fmt.Printf("Run %d started on the WiCAN; it goes on if this computer stops.\n", run)
	done := make(chan struct{})
	defer close(done)
	go ses.stopOnInterrupt(ctx, done)
	res, err := ses.c.Follow(context.WithoutCancel(ctx), run, before.Next, 500*time.Millisecond, printLine, showProgress, askLine)
	endProgress()
	return ses.report(res, err)
}

// stopOnInterrupt sends Stop on the first Ctrl-C until it is delivered, says
// what it did, and then gives Ctrl-C back so a second one leaves the CLI.
func (ses *session) stopOnInterrupt(ctx context.Context, done chan struct{}) {
	select {
	case <-done:
		return
	case <-ctx.Done():
	}
	fmt.Println("\nAsking the WiCAN to stop. Before the erase the run stops; after it, only a part that has not started is kept from starting.")
	for try := 0; ; try++ {
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		abort, err := ses.c.Stop(sctx)
		cancel()
		switch {
		case err == nil && abort:
			fmt.Println("Stop delivered: the run was asked to stop; the part being written finishes.")
		case err == nil:
			fmt.Println("Stop delivered: the run is stopped (nothing was erased).")
		case try < 5:
			select {
			case <-done:
				return
			case <-time.After(time.Second):
				continue
			}
		default:
			fmt.Printf("Stop NOT delivered (%v): the run goes on.\n", err)
		}
		break
	}
	ses.signals()
	fmt.Printf("Following on; Ctrl-C again leaves this program (the run goes on: yotaflash wican follow -device %s).\n", ses.device)
}

func printLine(line string) { fmt.Printf("\r\033[K  %s\n", line) }

// endProgress clears a progress line still on screen; the log's last lines
// already say how the run ended.
func endProgress() { fmt.Print("\r\033[K") }

func showProgress(s wicanjob.Status) {
	if s.Progress.Total > 0 {
		fmt.Printf("\r\033[K%s  %d/%d bytes (%d%%)", s.Phase, s.Progress.Done, s.Progress.Total, 100*s.Progress.Done/s.Progress.Total)
	}
}

func askLine(text, choices string) (string, error) {
	fmt.Printf("\n%s [%s]: ", text, choices)
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	return strings.TrimSpace(line), err
}

// report tells the operator how the run ended and what to do next, from the
// script's own "next:" line where it gave one.
func (ses *session) report(res wicanjob.Result, err error) error {
	if err != nil {
		lostTrack(ses, res, err)
		return err
	}
	o := wicanjob.Advise(res)
	release := ""
	if o.Held {
		release = fmt.Sprintf(", then release the WiCAN's lock: yotaflash wican release -device %s", ses.device)
	}
	switch o.Step {
	case "done":
		fmt.Println("Done. Power-cycle the ECM.")
		return nil
	case "late-stop":
		fmt.Printf("Every part was written and verified; Stop came too late to keep any from starting.\nPower-cycle the ECM%s\n", release)
		return nil
	case "nothing":
		fmt.Println("Nothing was committed and nothing erased. Power-cycle the ECM if it was armed.")
	case "recover":
		fmt.Printf("Keep the ECM powered: the %s is half-written. The WiCAN holds its flash lock.\n", wicanjob.PartLabel(o.Part))
		if ses.journal != "" {
			fmt.Printf("Recover with: yotaflash wican recover -device %s -journal %s", ses.device, ses.journal)
			if o.Part != "" {
				fmt.Printf(" -part %s", o.Part)
			}
			if written, _ := wicanjob.HeaderWritten(res.Log); written {
				// a BIN's header record holds the destination's password, which a
				// blank loader takes after a power cycle
				fmt.Print(" [-password target after a power cycle]")
			}
			fmt.Println()
		}
	case "power-cycle":
		fmt.Printf("Nothing on the ECM is half-written. Power-cycle it%s\n", release)
	case "check-tcm":
		fmt.Printf("Do not run recover. Power-cycle the ECM and check that the TCM answers%s\n", release)
	case "check-bin":
		fmt.Printf("Every record was written, but the finalizer went unanswered. Do not recover now: power-cycle the ECM and read its IDs. If it runs%s; if it does not boot: yotaflash wican recover -device %s -journal %s -force -password target\n", release, ses.device, ses.journal)
	default:
		fmt.Printf("The ECU state is %q. Keep the ECM powered and look at the log above before doing anything else.\n", res.ECU)
	}
	return fmt.Errorf("the run failed (lock %s, ECU %s): %s", res.Lock, res.ECU, res.FullError())
}

// lostTrack tells the operator what to do when following a started run failed.
func lostTrack(ses *session, res wicanjob.Result, err error) {
	fmt.Printf("Lost track of the run (%v).\n", err)
	fmt.Printf("Last seen: lock %s, ECU %s, %s %d/%d.\n", res.Lock, res.ECU, res.Phase, res.Progress[0], res.Progress[1])
	fmt.Println("The run may still be going on the WiCAN. Do NOT power-cycle the ECM.")
	fmt.Printf("Follow it again with: yotaflash wican follow -device %s\n", ses.device)
	if ses.journal != "" {
		fmt.Printf("If it has stopped with the lock held and the ECU half-written: yotaflash wican recover -device %s -journal %s\n", ses.device, ses.journal)
	}
}

// follow re-attaches to the WiCAN's current or last run; Ctrl-C leaves.
func (ses *session) follow(ctx context.Context) error {
	s, err := ses.c.Status(ctx, 0)
	if err != nil {
		return err
	}
	if s.Run == 0 && s.Result == nil {
		fmt.Printf("Nothing has run on the WiCAN since it started (lock %s, ECU %q).\n", s.Lock, s.ECUState)
		return nil
	}
	fmt.Printf("Run %d: lock %s, ECU %s, phase %q, running %v.\n", s.Run, s.Lock, s.ECUState, s.Phase, s.Running)
	res, err := ses.c.Follow(ctx, s.Run, 0, 500*time.Millisecond, printLine, showProgress, askLine)
	endProgress()
	if ctx.Err() != nil {
		fmt.Printf("Left; the run goes on (yotaflash wican follow -device %s).\n", ses.device)
		return nil
	}
	return ses.report(res, err)
}

// releaseWiCAN leaves a failed or interrupted flash's lock, after confirmation.
func releaseWiCAN(ctx context.Context, c *wicanjob.Client) error {
	s, err := c.Status(ctx, 0)
	if err != nil {
		return err
	}
	if !wicanjob.Releasable(s) {
		return fmt.Errorf("nothing to release (lock %s, running %v)", s.Lock, s.Running)
	}
	fmt.Printf("The WiCAN's lock is %s; the last run said the ECU is %q (commit %q).\n", s.Lock, s.ECUState, s.Commit)
	if err := confirm("Release only if the ECM holds a complete image or you are done with it. Type RELEASE: ", "RELEASE"); err != nil {
		return err
	}
	return c.Release(ctx)
}

func confirm(prompt, want string) error {
	fmt.Print(prompt)
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil {
		return err
	}
	if strings.TrimSpace(line) != want {
		return errors.New("not confirmed")
	}
	return nil
}

func saveJob(path, device, script string, params map[string]any) error {
	data, err := json.MarshalIndent(wicanjob.Saved{Device: device, Script: script, Params: params}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

// recover reruns a saved write's job in recover mode for one part, with the
// staged files it left on the SD card.
func (ses *session) recover(ctx context.Context, part, password string, force bool) error {
	if ses.journal == "" {
		return errors.New("recover needs -journal, the job a write saved")
	}
	data, err := os.ReadFile(ses.journal)
	if err != nil {
		return err
	}
	var job wicanjob.Saved
	if err := json.Unmarshal(data, &job); err != nil {
		return err
	}
	params, part, err := job.RecoverParams(part, password)
	if err != nil {
		return err
	}
	status, err := ses.c.Status(ctx, 0)
	if err != nil {
		return err
	}
	scripts, err := ses.c.Scripts(ctx)
	if err != nil {
		return err
	}
	if p := wicanjob.RecoverProblem(scripts, status, force); p != "" {
		if !force && (status.Lock != "failed" && status.Lock != "recovery" || status.ECUState == "untouched") {
			p += "; -force to recover anyway"
		}
		return errors.New(p)
	}
	fmt.Printf("WiCAN lock: %s, ECU: %s, commit %q. Recovering the %s with the staged files on the SD card.\n",
		status.Lock, status.ECUState, status.Commit, wicanjob.PartLabel(part))
	if err := confirm("Recovery erases and reprograms the part. Type RECOVER to start: ", "RECOVER"); err != nil {
		return err
	}
	if job.Device != ses.device {
		fmt.Printf("(the job was staged on %s)\n", job.Device)
	}
	return ses.start(ctx, job.Script, params)
}
