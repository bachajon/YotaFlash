package webui

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bachajon/YotaFlash/internal/ecu"
	"github.com/bachajon/YotaFlash/internal/firmware"
	"github.com/bachajon/YotaFlash/internal/registry"
	"github.com/bachajon/YotaFlash/internal/wicanjob"
)

// The confirmation phrases match the CLI's. The page sends the phrase after a
// press-and-hold; the server compares it and refuses an answer that arrives
// sooner than holdToConfirm after asking, so no client bug can confirm instantly.
const (
	writePhrase   = "WRITE THE BENCH ECM"
	recoverPhrase = "RECOVER THE SAME BENCH ECM"
	holdToConfirm = 5 * time.Second
	maxImageBytes = 8 << 20 // a CUW with engine and gearbox attachments is about 4 MB
	confirmWindow = 5 * time.Minute
)

const dryRunDeclinedMessage = "Dry run complete. Writing cancelled; nothing was erased or written. Power-cycle the ECM now (switch its power off, then back on) before Read IDs or another operation. It may still be in programming mode and unable to answer normal diagnostic requests."

var errWriteDeclined = errors.New("aborted before programming began")

var errNotAwaiting = errors.New("this run is not waiting for confirmation")

// phaseText labels the journal phases ProgramBIN and ProgramCUW report, and a
// CUW update's module notes.
var phaseText = map[string]string{
	"preverifying":        "Verifying transfer before erase (17)",
	"preverify_match":     "Transfer verified: target matches installed flash",
	"preverify_mismatch":  "Transfer verified: target differs from installed flash; continuing with write",
	"header_started":      "Writing the header record",
	"header_committed":    "Header committed",
	"flash_started":       "Erasing and programming flash",
	"flash_committed":     "Flash committed",
	"verifying":           "Loader verifying the written flash (17)",
	"finalizing":          "Finalizing",
	"module_transmission": "Updating the transmission (TCM) on its loader (0x003/0x004)",
	"module_engine":       "Updating the engine ECM on its loader (0x001/0x002)",
	"security_delay":      "The ECM's security lockout after power-up has not expired (7F 27 37); asking again every second for up to 10 s",
}

type answer struct {
	phrase string
	abort  bool
}

// writeJob is one write or recovery run. It reuses the read job's event log, so
// the same SSE stream serves it, and adds the typed-confirmation handshake.
type writeJob struct {
	readJob
	dry          bool // host-managed verify only; never stages a recovery journal
	differential bool // opt-in native-record patch using a completed dry run
	recover      bool
	cuw          bool // a CUW update rather than a BIN write
	transport    string
	phrase       string
	answers      chan answer
	awaiting     bool      // guarded by readJob.mu
	askedAt      time.Time // guarded by readJob.mu: when confirmation was requested
	wican        *wicanRun // a run on the WiCAN's script engine (wican.go); nil for this computer's adapter
}

// pendingWrite describes a write that stopped after erase may have begun.
type pendingWrite struct {
	Transport   string `json:"transport"`
	Calibration string `json:"calibration"`
	SHA256      string `json:"sha256"`
	Started     string `json:"started"`
	Phase       string `json:"phase,omitempty"`
}

func (b *backend) pendingDir() string {
	if b.legacyRecoveryRoot != "" {
		return filepath.Join(b.legacyRecoveryRoot, "pending")
	}
	return filepath.Join(b.state, "pending")
}

// pendingFiles are the recovery journal (owned by ecu.ProgramBIN), the exact
// target image, and the record naming the adapter the write went through.
func (b *backend) pendingFiles() (journal, target, record string) {
	dir := b.pendingDir()
	return filepath.Join(dir, "journal.json"), filepath.Join(dir, "target.bin"), filepath.Join(dir, "write.json")
}

// pending reports an interrupted write, or nil when nothing awaits recovery.
func (b *backend) pending() (*pendingWrite, error) {
	journal, _, record := b.pendingFiles()
	data, err := os.ReadFile(journal)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	var phase struct{ Phase string }
	_ = json.Unmarshal(data, &phase)
	if data, err = os.ReadFile(record); err != nil {
		return nil, fmt.Errorf("recovery journal exists but its write record is unreadable: %w", err)
	}
	var p pendingWrite
	if err = json.Unmarshal(data, &p); err != nil {
		return nil, err
	}
	p.Phase = phase.Phase
	return &p, nil
}

func (b *backend) findWrite(id string) *writeJob {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.writer != nil && b.writer.id == id {
		return b.writer
	}
	return nil
}

func (b *backend) serveWriteGet(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	if !b.authorized(query.Get("token")) {
		failure(w, 403, errors.New("invalid token"))
		return
	}
	if r.URL.Path == "/api/write/stream" {
		job := b.findWrite(query.Get("job"))
		if job == nil {
			failure(w, 404, errors.New("write job not found"))
			return
		}
		stream(w, r, &job.readJob)
		return
	}
	pending, err := b.pending()
	if err != nil {
		failure(w, 500, err)
		return
	}
	rec, err := b.wicanPending()
	if err != nil {
		failure(w, 500, err)
		return
	}
	status := event{"pending": pending, "wican": rec, "wican_virtual": b.wicanSim != ""}
	b.mu.Lock()
	job := b.writer
	b.mu.Unlock()
	if job != nil {
		job.mu.Lock()
		running, unseen := !job.done, job.done && !job.delivered
		job.mu.Unlock()
		// a reloaded page reattaches to a running write, or to one that ended
		// since no page saw its end (its stream replays it to the result)
		if running || unseen {
			active := event{"job": job.id, "recover": job.recover, "cuw": job.cuw, "differential": job.differential, "transport": job.transport, "done": !running, "dry": job.dry}
			if running {
				// A running write keeps its journal; it is not interrupted.
				status["pending"] = nil
			}
			if job.wican != nil {
				if running {
					status["wican"] = nil // the running job is its record's run
				}
				active["wican"], active["dry"], active["bin"] = true, job.wican.dry, job.wican.bin
			}
			status["active"] = active
		}
	}
	reply(w, 200, status)
}

func (b *backend) serveWritePost(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	switch r.URL.Path {
	case "/api/write/check":
		image, err := readImage(w, r)
		if err != nil {
			failure(w, 400, err)
			return
		}
		if firmware.IsCUW(image) {
			// the WiCAN runs it too (route=wican)
			result := event{"kind": "cuw", "bytes": len(image), "wican": true}
			if update, err := ecu.CheckCUW(image); err != nil {
				result["ok"], result["error"] = false, printable(err.Error())
			} else {
				var parts []event
				for _, p := range update.Parts {
					adler32, _ := firmware.StoredAdler32(p.Image.Data)
					known := registry.ByROMChecksum(adler32, p.Module.Name)
					var knownIDs []string
					for _, entry := range known {
						knownIDs = append(knownIDs, entry.ID)
					}
					parts = append(parts, event{"module": p.Module.Name, "label": p.Module.Label(), "calibration": p.Plan.Calibration,
						"sources": p.Sources(), "sha256": p.Plan.SHA256, "bytes": p.Plan.Bytes, "verified": firmware.Verified(p.Image.Data), "stored_adler32": adler32, "registry_calibrations": knownIDs})
				}
				result["ok"], result["parts"] = true, parts
			}
			reply(w, 200, result)
			return
		}
		adler32, _ := firmware.StoredAdler32(image)
		digest := fmt.Sprintf("%x", sha256.Sum256(image))
		result := event{"kind": "bin", "bytes": len(image), "sha256": digest, "calibration": printable(firmware.Calibration(image)), "stored_adler32": adler32}
		if ref, err := registry.BINCVN(digest); err != nil {
			result["cvn_reference_error"] = err.Error()
		} else if ref != nil {
			result["obd_cvn"] = ref
		}
		if m, err := ecu.ModuleOf(image); err == nil {
			result["module"], result["label"] = m.Name, m.Label()
			var knownIDs []string
			for _, entry := range registry.ByROMChecksum(adler32, m.Name) {
				knownIDs = append(knownIDs, entry.ID)
			}
			result["registry_calibrations"] = knownIDs
			if saved, err := b.findDryRun(image, m.Name); err == nil {
				result["dry_run"] = event{"module": saved.Module, "installed": saved.Installed, "target_adler32": saved.TargetAdler32,
					"target_sha256": saved.TargetSHA256, "records": saved.Records, "blocks": saved.Blocks,
					"registry_calibrations": saved.RegistryMatches, "saved_at": saved.SavedAt}
			}
		}
		result["verified"] = firmware.Verified(image)
		result["wican"] = true // the WiCAN writes a BIN as ProgramBIN does
		if _, err := ecu.CheckProgrammable(image); err != nil {
			result["ok"], result["error"] = false, printable(err.Error())
		} else {
			result["ok"] = true
		}
		reply(w, 200, result)
	case "/api/write":
		if v := query.Get("verify"); v != "" && v != "0" {
			failure(w, 400, errors.New("dry run and write are separate actions; reload the app and choose one"))
			return
		}
		if d := query.Get("dry"); d != "" && d != "0" && d != "1" {
			failure(w, 400, errors.New("invalid dry-run selection"))
			return
		}
		if d := query.Get("diff"); d != "" && d != "0" && d != "1" {
			failure(w, 400, errors.New("invalid differential-write selection"))
			return
		}
		differential := query.Get("diff") == "1"
		image, err := readImage(w, r)
		if err != nil {
			failure(w, 400, err)
			return
		}
		if query.Get("route") == "wican" {
			if differential {
				failure(w, 400, errors.New("differential writing is currently available on the computer's adapter only"))
				return
			}
			// the WiCAN runs a CUW update (module: one part) or one BIN
			src, err := wicanjob.SourceOf(image, query.Get("module"))
			if err != nil {
				failure(w, 400, err)
				return
			}
			b.startWiCAN(w, query.Get("device"), src, query.Get("dry") == "1")
			return
		}
		var update *ecu.CUWUpdate
		if firmware.IsCUW(image) {
			// module picks one part of a two-part update; "" applies every part.
			checked, err := ecu.CheckCUW(image)
			if err == nil {
				checked, err = checked.Select(query.Get("module"))
			}
			if err != nil {
				failure(w, 400, err)
				return
			}
			// The first part's decoded destination is staged for recovery; each
			// part restages its own before its erase.
			update, image = &checked, checked.Parts[0].Image.Data
		}
		if query.Get("dry") == "1" {
			if differential {
				failure(w, 400, errors.New("choose either dry run or differential write"))
				return
			}
			b.startVerify(w, query.Get("transport"), image, update, query.Get("module"))
			return
		}
		b.startProgram(w, query.Get("transport"), image, false, update, differential)
	case "/api/recover":
		if query.Get("route") == "wican" {
			b.startWiCANRecover(w, r)
			return
		}
		b.startProgram(w, "", nil, true, nil, false)
	case "/api/write/stop", "/api/write/answer":
		job := b.findWrite(query.Get("job"))
		if job == nil {
			failure(w, 404, errors.New("job not found"))
			return
		}
		if r.URL.Path == "/api/write/stop" {
			if job.wican == nil {
				job.cancel()
				reply(w, 200, event{"ok": true})
				return
			}
			abort, err := b.stopWiCAN(r.Context(), job)
			if err != nil {
				failure(w, 409, err)
				return
			}
			reply(w, 200, event{"ok": true, "abort_requested": abort})
			return
		}
		var in struct{ Value string }
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil {
			failure(w, 400, err)
			return
		}
		if err := job.answerPrompt(in.Value); err != nil {
			failure(w, 409, err)
			return
		}
		reply(w, 200, event{"ok": true})
	case "/api/write/confirm", "/api/write/abort":
		job := b.findWrite(query.Get("job"))
		if job == nil {
			failure(w, 404, errors.New("write job not found"))
			return
		}
		a := answer{abort: true}
		if r.URL.Path == "/api/write/confirm" {
			var in struct{ Phrase string }
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil {
				failure(w, 400, err)
				return
			}
			a = answer{phrase: in.Phrase}
		}
		if err := job.answer(a, b.confirmFloor); err != nil {
			failure(w, 409, err)
			return
		}
		reply(w, 200, event{"ok": true})
	default:
		http.NotFound(w, r)
	}
}

// printable keeps text readable: a calibration field read from an arbitrary
// file can hold any bytes.
func printable(s string) string {
	out := []byte(s)
	for i, c := range out {
		if c < 0x20 || c > 0x7e {
			out[i] = '.'
		}
	}
	return string(out)
}

func readImage(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	image, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxImageBytes))
	if err == nil && len(image) == 0 {
		err = errors.New("no image supplied")
	}
	return image, err
}

// startProgram validates and stages a write (or loads the staged recovery), then
// runs it on its own goroutine, holding the adapter for the whole run. For a CUW
// update, image is its decoded destination: recovery writes that with the proven writer.
func (b *backend) startProgram(w http.ResponseWriter, transport string, image []byte, recover bool, update *ecu.CUWUpdate, differential bool) {
	if !b.adapter.TryLock() {
		failure(w, 409, errors.New("an ECU operation is in progress"))
		return
	}
	started := false
	defer func() {
		if !started {
			b.adapter.Unlock()
		}
	}()
	pending, err := b.pending()
	if err != nil {
		failure(w, 500, err)
		return
	}
	_, targetPath, _ := b.pendingFiles()
	phrase := writePhrase
	if recover {
		if pending == nil {
			failure(w, 409, errors.New("no interrupted write is pending"))
			return
		}
		if image, err = os.ReadFile(targetPath); err != nil {
			failure(w, 500, fmt.Errorf("read staged target image: %w", err))
			return
		}
		if fmt.Sprintf("%x", sha256.Sum256(image)) != pending.SHA256 {
			failure(w, 500, errors.New("staged target image does not match its write record"))
			return
		}
		transport, phrase = pending.Transport, recoverPhrase
	} else {
		if err := b.refusePending(); err != nil {
			failure(w, 409, err)
			return
		}
		if transport == "" {
			failure(w, 400, errors.New("transport required"))
			return
		}
		plan, err := ecu.CheckProgrammable(image)
		if update != nil {
			plan, err = update.Parts[0].Plan, nil
		}
		if err != nil {
			failure(w, 400, err)
			return
		}
		if differential {
			if update != nil && len(update.Parts) != 1 {
				failure(w, 400, errors.New("differential writing requires one selected CUW module"))
				return
			}
			module := moduleOf(plan)
			if _, err := b.findDryRun(image, module); err != nil {
				failure(w, 409, err)
				return
			}
		}
		// Stage the exact target before any bus traffic, so recovery never has to
		// ask for the file again.
		if !differential {
			if err = b.stage(transport, plan, image); err != nil {
				failure(w, 500, err)
				return
			}
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	job := &writeJob{readJob: readJob{id: randomID(), cancel: cancel, changes: make(chan struct{})},
		recover: recover, differential: differential, cuw: update != nil, transport: transport, phrase: phrase, answers: make(chan answer, 1)}
	b.mu.Lock()
	b.writer = job
	b.mu.Unlock()
	started = true
	go b.runProgram(ctx, job, transport, image, update)
	reply(w, 202, event{"job": job.id, "differential": differential})
}

// stage keeps a write's exact target and the record naming its adapter, for
// recovery. A rehearsal's virtual ECM follows the staged target, so it is the
// one a recovery finds.
func (b *backend) stage(transport string, plan firmware.Plan, image []byte) error {
	_, targetPath, recordPath := b.pendingFiles()
	record, _ := json.Marshal(pendingWrite{Transport: transport, Calibration: plan.Calibration, SHA256: plan.SHA256,
		Started: time.Now().UTC().Format(time.RFC3339)})
	err := os.MkdirAll(filepath.Dir(targetPath), 0o700)
	if err == nil {
		err = writeDurable(targetPath, image)
	}
	if err == nil {
		err = writeDurable(recordPath, record)
	}
	if err != nil {
		return fmt.Errorf("stage target for recovery: %w", err)
	}
	if transport == "sim://" {
		b.mu.Lock()
		if b.sim != nil {
			b.simSHA = plan.SHA256
		}
		b.mu.Unlock()
	}
	return nil
}

// writeDurable replaces path atomically with data, flushed to disk.
func writeDurable(path string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".yotaflash-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(data)
	if err == nil {
		err = file.Sync()
	}
	if err = errors.Join(err, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

// closeAdapter closes a write's adapter and notes on the console when that
// took more than a second.
func (b *backend) closeAdapter(link ecu.Link) {
	started := time.Now()
	link.Close()
	if took := time.Since(started); took > time.Second {
		b.traffic.note(fmt.Sprintf("closing the adapter took %v", took.Round(100*time.Millisecond)))
	}
}

func (b *backend) runProgram(ctx context.Context, job *writeJob, transport string, image []byte, update *ecu.CUWUpdate) {
	defer b.adapter.Unlock()
	defer job.cancel()
	journal, targetPath, recordPath := b.pendingFiles()
	job.phase("connect", "Connecting to "+transport)
	b.pace(transport, "connect")
	link, err := b.programLink(transport, image, job.recover, update)
	if err == nil {
		purpose := "write"
		if job.recover {
			purpose = "recovery"
		}
		link = b.traffic.tap(link, purpose+" · "+transport)
		// The result is published first: closing the serial adapter after a
		// write has taken from seconds to minutes, and the job is over.
		defer b.closeAdapter(link)
		if job.recover {
			job.phase("boot", "Listening for a recovery boot. Power on (cold-boot) the same ECM now.")
			b.pace(transport, "boot")
		} else if job.differential {
			job.phase("preflight", "Rechecking the saved dry-run blocks before erase")
			b.pace(transport, "preflight")
		} else {
			job.phase("preflight", "Comparing the installed ECM metadata with the target")
			b.pace(transport, "preflight")
		}
		options := ecu.ProgramOptions{StockLookup: b.stockLookup}
		confirm := func(plan firmware.Plan, installed string) error {
			err := job.confirmChanges(ctx, []ecu.Change{{Module: moduleOf(plan), Plan: plan, Installed: installed}})
			if err == nil {
				b.pace(transport, "arming")
			}
			return err
		}
		phase := func(phase string) {
			job.phase(phase, phaseText[phase])
			if b.phaseHook != nil {
				b.phaseHook(job, phase)
			}
			b.pace(transport, phase)
		}
		if job.differential {
			err = b.runDifferential(ctx, job, link, image, update)
		} else if update != nil {
			confirmChanges := func(changes []ecu.Change) error {
				err := job.confirmChanges(ctx, changes)
				if err == nil {
					b.pace(transport, "arming")
				}
				return err
			}
			stage := func(part ecu.CUWPart) error { return b.stage(transport, part.Plan, part.Image.Data) }
			err = ecu.ProgramCUW(ctx, link, transport, journal, *update, confirmChanges, stage, phase, b.programmed(job, transport), options)
		} else {
			err = ecu.ProgramBIN(ctx, link, transport, journal, image, job.recover, confirm, phase, b.programmed(job, transport), options)
		}
	}
	// ProgramBIN creates the journal just before erase and removes it after
	// finalization, so a journal left behind means the ECM needs recovery.
	_, statErr := os.Stat(journal)
	interrupted := err != nil && statErr == nil
	if !interrupted {
		os.Remove(targetPath)
		os.Remove(recordPath)
	}
	if err != nil {
		job.publish(event{"type": "error", "msg": err.Error(), "recoverable": interrupted}, true, nil)
		return
	}
	if transport == "sim://" {
		b.syncVirtual() // the virtual vehicle now holds what was written
	}
	msg := "Loader acknowledged finalization. Cold-boot the ECM and compare a full readback to the target."
	if job.differential {
		msg = "Differential write completed and each changed native record was verified. Cold-boot the ECM before Read IDs."
	}
	if m, err := ecu.ModuleOf(image); update == nil && err == nil && m.Name == ecu.Transmission.Name {
		msg = "The TCM loader acknowledged finalization. Cold-boot the ECM, then read the TCM and compare it to the target."
	}
	if update != nil {
		msg = "The loader verified the update and reprogramming ended (80; the loader does not acknowledge it). Cold-boot the ECM, then read IDs and compare a full readback of each updated module to the CUW's destination."
	}
	job.publish(event{"type": "done", "msg": msg, "differential": job.differential}, true, nil)
}

// runDifferential performs a fresh 0x17 check of only the records captured as
// different by a completed dry run, then asks for the normal five-second hold
// before erasing/programming those records. It deliberately refuses to infer a
// write plan from CVN alone.
func (b *backend) runDifferential(ctx context.Context, job *writeJob, link ecu.Link, image []byte, update *ecu.CUWUpdate) error {
	m, err := ecu.ModuleOf(image)
	if err != nil {
		return err
	}
	record := dryRunRecord{}
	if record, err = b.findDryRun(image, m.Name); err != nil {
		return err
	}
	pages := record.differentPages()
	if len(pages) == 0 {
		return errors.New("the saved dry run found no different native records; nothing was erased")
	}
	source := ecu.ThroughputSource{Data: image, AllowMismatch: true, Progress: b.programmed(job, job.transport)}
	if update != nil && len(update.Parts) == 1 {
		source.Records = update.Parts[0].Image.Records
	}
	notify := func(note string) {
		switch {
		case note == "arming":
			job.phase("arming", "Rechecking changed records; no erase")
		case note == "login":
			job.phase("login", m.Label()+": logging into the loader")
		case strings.HasPrefix(note, "verify"):
			job.log(note)
		default:
			job.log(note)
		}
	}
	preflight, err := ecu.VerifyPagesWithOptions(ctx, link, m, source, pages, notify, ecu.ProgramOptions{StockLookup: b.stockLookup})
	if err != nil {
		return fmt.Errorf("differential preflight: %w", err)
	}
	if preflight.Installed != record.Installed {
		return fmt.Errorf("installed calibration changed since the dry run (%s, expected %s)", preflight.Installed, record.Installed)
	}
	if len(preflight.Passes) != len(pages) {
		return errors.New("differential preflight did not check every selected record")
	}
	actual := make([]int, 0, len(pages))
	for i, pass := range preflight.Passes {
		if pass.Error != "" {
			return fmt.Errorf("differential preflight record 0x%03X: %s", pages[i], pass.Error)
		}
		if pass.Mismatch {
			actual = append(actual, pages[i])
		}
	}
	if len(actual) == 0 {
		return errors.New("the selected records already match; nothing was erased")
	}
	plan, err := ecu.CheckProgrammable(image)
	if update != nil && len(update.Parts) == 1 {
		plan = update.Parts[0].Plan
	}
	if err != nil {
		return err
	}
	if err := job.confirm(ctx, plan, preflight.Installed); err != nil {
		return err
	}
	return ecu.PatchNativePagesWithMemory(ctx, link, m, source, actual, preflight.MemoryInfo, func(note string) {
		job.log(note)
		if strings.HasPrefix(note, "erase and write") {
			job.phase("flash_started", "Erasing and programming only the changed native records")
		}
	})
}

// programLink opens the adapter. sim:// is a rehearsal bench ECM whose installed
// flash is the virtual ECU's current flash, so a calibration change, downgrade
// or CUW update is checked against it as on the bench. It persists so an
// interrupted rehearsal can be recovered, and recovery power-cycles it as the
// bench procedure does.
func (b *backend) programLink(transport string, image []byte, recover bool, update *ecu.CUWUpdate) (ecu.Link, error) {
	if transport != "sim://" {
		return b.open(transport)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	sum := fmt.Sprintf("%x", sha256.Sum256(image))
	if !recover || b.sim == nil || b.simSHA != sum {
		// Each core's loader expects its part of the write; a core not written
		// expects what it runs.
		engine, gearbox := b.currentVirtualImage(), []byte(nil)
		switch m, _ := ecu.ModuleOf(image); {
		case update != nil:
			if p, ok := update.Part(ecu.Engine.Name); ok {
				engine = p.Image.Data
			}
			if p, ok := update.Part(ecu.Transmission.Name); ok {
				gearbox = p.Image.Data
			}
		case m.Name == ecu.Transmission.Name:
			gearbox = image
		default:
			engine = image
		}
		v, err := ecu.NewVirtualProgram(b.currentVirtualImage(), engine)
		if err != nil {
			return nil, err
		}
		profile := b.vehicleLocked().Profile
		v.SetIdentity(b.simIdentityLocked())
		if gearbox != nil && b.simGearbox != nil {
			if err := v.SetTransmission(b.simGearbox, gearbox); err != nil {
				return nil, err
			}
		}
		v.Faults = b.simFaults
		v.Gateway, v.NoWrite = profile.Modules.Gateway, !profile.Write
		b.sim, b.simSHA = v, sum
	}
	if recover {
		b.sim.PowerCycle()
	}
	return b.sim, nil
}

func (j *writeJob) phase(phase, msg string) {
	j.publish(event{"type": "phase", "phase": phase, "msg": msg}, false, nil)
}

// programmed publishes flash programming progress in the read's event shape
// (rate in KiB/s). On sim:// it also spreads the instant transfer over
// simFlashPace so the bar fills visibly.
func (b *backend) programmed(job *writeJob, transport string) func(done, total int) {
	var start time.Time
	var shown throttle
	first, last := 0, 0
	return func(done, total int) {
		if start.IsZero() || done < last { // a CUW update's verify pass starts over
			start, first, shown = time.Now(), done, throttle{}
		}
		last = done
		rate := 0.0
		if elapsed := time.Since(start).Seconds(); elapsed > 0 {
			rate = float64(done-first) / 1024 / elapsed
		}
		if shown.due(done, total) {
			job.publish(event{"type": "progress", "done": done, "total": total,
				"pct": math.Round(float64(done)*1000/float64(total)) / 10, "rate": math.Round(rate*10) / 10}, false, nil)
		}
		if b.simPacing && transport == "sim://" {
			due := time.Duration(float64(simFlashPace) * float64(done) / float64(total))
			if ahead := due - time.Since(start); ahead > 0 {
				time.Sleep(ahead)
			}
		}
	}
}

// blockProgress publishes discrete native-record progress for a detailed dry
// run. The ordinary byte progress remains useful for rate/ETA, but it can sit
// part-way through a compressed record and should not be presented as a
// completed comparison.
func (b *backend) blockProgress(job *writeJob) func(done, total int) {
	return func(done, total int) {
		if total <= 0 {
			return
		}
		job.publish(event{"type": "block_progress", "done": done, "total": total,
			"pct": math.Round(float64(done)*1000/float64(total)) / 10}, false, nil)
	}
}

// confirm publishes the verified plan and waits for the typed phrase.
// ProgramBIN calls it after the installed-ECM preflight and before arming.
// installed is the calibration the running ECU reported; its loader layout
// already matched the target when this is asked.
func (j *writeJob) confirm(ctx context.Context, plan firmware.Plan, installed string) error {
	ev := j.change(ecu.Change{Module: moduleOf(plan), Plan: plan, Installed: installed})
	return j.ask(ctx, ev)
}

// confirmChanges asks for a CUW update's changes, one per module, in order.
// The first change also fills the single-target fields.
func (j *writeJob) confirmChanges(ctx context.Context, changes []ecu.Change) error {
	var list []event
	for _, c := range changes {
		list = append(list, j.change(c))
	}
	ev := j.change(changes[0])
	ev["changes"] = list
	return j.ask(ctx, ev)
}

// change describes one module's change for the confirmation.
func (j *writeJob) change(c ecu.Change) event {
	return event{"type": "confirm", "module": c.Module, "calibration": c.Plan.Calibration, "sha256": c.Plan.SHA256, "bytes": c.Plan.Bytes,
		"adapter": j.transport, "phrase": j.phrase, "recover": j.recover, "cuw": j.cuw, "from": c.Installed,
		"differential": j.differential, "downgrade": ecu.IsDowngrade(c.Installed, c.Plan.Calibration), "wican": j.wican != nil, "bin": j.wican != nil && j.wican.bin}
}

// moduleOf names the module a plan's calibration belongs to.
func moduleOf(plan firmware.Plan) string {
	if strings.HasPrefix(plan.Calibration, "89665-") {
		return ecu.Transmission.Name
	}
	return ecu.Engine.Name
}

// ask publishes a confirmation request and waits for the typed phrase.
func (j *writeJob) ask(ctx context.Context, ev event) error {
	j.mu.Lock()
	j.awaiting, j.askedAt = true, time.Now()
	j.mu.Unlock()
	j.publish(ev, false, nil)
	timer := time.NewTimer(confirmWindow)
	defer timer.Stop()
	select {
	case a := <-j.answers:
		switch {
		case a.abort:
			return errWriteDeclined
		case a.phrase != j.phrase:
			return errors.New("programming confirmation declined")
		}
		if j.wican != nil {
			j.phase("confirmed", "Confirmed. The WiCAN takes it from here")
		} else {
			j.phase("arming", "Confirmed. Taking control of the loader")
		}
		return nil
	case <-timer.C:
	case <-ctx.Done():
	}
	j.mu.Lock()
	j.awaiting = false
	j.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	return errors.New("confirmation timed out")
}

// answer delivers a confirmation or abort. A confirmation is accepted only once
// floor has passed since the request; an abort is accepted at once.
func (j *writeJob) answer(a answer, floor time.Duration) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if !j.awaiting {
		return errNotAwaiting
	}
	if !a.abort && time.Since(j.askedAt) < floor {
		return fmt.Errorf("confirmation must follow a %s hold", floor)
	}
	j.awaiting = false
	j.answers <- a
	return nil
}
