package webui

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/bachajon/YotaFlash/internal/ecu"
)

// startVerify is a separate execution path from the writer: it neither stages
// a recovery target nor calls ProgramBIN/ProgramCUW. The native 17 command only
// compares records against installed flash.
func (b *backend) startVerify(w http.ResponseWriter, transport string, image []byte, update *ecu.CUWUpdate, module string) {
	if transport == "" {
		failure(w, 400, errors.New("transport required"))
		return
	}
	m, err := ecu.ModuleOf(image)
	source := ecu.ThroughputSource{Data: image}
	if update != nil {
		if len(update.Parts) == 0 || len(update.Parts) > 2 || (len(update.Parts) == 2 && update.Parts[0].Module.Name == update.Parts[1].Module.Name) {
			failure(w, 400, errors.New("a dry run needs one or two distinct cores"))
			return
		}
		part := update.Parts[0]
		m, source = part.Module, ecu.ThroughputSource{Data: part.Image.Data, Records: part.Image.Records}
	} else {
		if err == nil && module != "" && module != m.Name {
			err = errors.New("selected module does not match the BIN")
		}
		if err == nil {
			_, err = ecu.CheckProgrammable(image)
		}
	}
	if err != nil {
		failure(w, 400, err)
		return
	}
	if !b.adapter.TryLock() {
		failure(w, 409, errors.New("an ECU operation is in progress"))
		return
	}
	if err = b.refusePending(); err != nil {
		b.adapter.Unlock()
		failure(w, 409, err)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	job := &writeJob{readJob: readJob{id: randomID(), cancel: cancel, changes: make(chan struct{})}, dry: true, cuw: update != nil, transport: transport, answers: make(chan answer, 1)}
	b.mu.Lock()
	b.writer = job
	b.mu.Unlock()
	go b.runVerify(ctx, job, m, source, update)
	reply(w, 202, event{"job": job.id, "dry": true})
}

func (b *backend) runVerify(ctx context.Context, job *writeJob, m ecu.Module, source ecu.ThroughputSource, update *ecu.CUWUpdate) {
	// Do not publish the terminal event while the adapter mutex is still held.
	// The browser enables Differential write as soon as it receives "done";
	// releasing first prevents an immediate follow-up request from seeing a
	// phantom ECU operation in progress.
	released := false
	release := func() {
		if !released {
			b.adapter.Unlock()
			released = true
		}
	}
	defer release()
	defer job.cancel()
	job.phase("connect", "Connecting for a verify-only dry run")
	link, err := b.programLink(job.transport, source.Data, false, update)
	var reports []ecu.ThroughputReport
	if err == nil {
		link = b.traffic.tap(link, "dry run · "+job.transport)
		defer b.closeAdapter(link)
		reports, err = b.compareAll(ctx, job, link, source.Data, update)
	}
	ev := event{"dry": true, "recoverable": false, "reports": reports}
	if saveErr := b.saveDryRunReports(reports, source.Data, update, job.transport, err == nil); saveErr != nil {
		job.log("could not save dry-run block map: " + saveErr.Error())
		ev["dry_run_saved"] = false
	} else if len(reports) > 0 {
		ev["dry_run_saved"] = err == nil
	}
	if len(reports) > 0 {
		ev["report"] = reports[len(reports)-1]
	}
	if err != nil {
		ev["type"] = "error"
		ev["msg"] = "Dry run stopped: " + err.Error() + ". Nothing was erased. Power-cycle the ECM before another operation."
	} else {
		ev["type"] = "done"
		ev["msg"] = drySummary(reports) + " Nothing was erased. Power-cycle the ECM before another operation."
	}
	release()
	job.publish(ev, true, nil)
}

func drySummary(reports []ecu.ThroughputReport) string {
	var parts []string
	for _, r := range reports {
		result := "matches"
		for _, p := range r.Passes {
			if p.Mismatch {
				result = "differs (02); transfer completed"
			}
		}
		parts = append(parts, fmt.Sprintf("%s: %d records, %s", r.Module, r.Records, result))
	}
	return "Dry run complete — " + strings.Join(parts, "; ") + "."
}

func (b *backend) compareAll(ctx context.Context, job *writeJob, link ecu.Link, image []byte, update *ecu.CUWUpdate) ([]ecu.ThroughputReport, error) {
	var targets []ecu.VerifyTarget
	if update != nil {
		for _, p := range update.Parts {
			targets = append(targets, ecu.VerifyTarget{Module: p.Module, Source: ecu.ThroughputSource{
				Data: p.Image.Data, Records: p.Image.Records, AllowMismatch: true,
				Progress: b.programmed(job, job.transport), BlockProgress: b.blockProgress(job),
			}})
		}
	} else {
		m, err := ecu.ModuleOf(image)
		if err != nil {
			return nil, err
		}
		targets = append(targets, ecu.VerifyTarget{Module: m, Source: ecu.ThroughputSource{
			Data: image, AllowMismatch: true, Progress: b.programmed(job, job.transport), BlockProgress: b.blockProgress(job),
		}})
	}
	notify := func(m ecu.Module, note string) {
		switch {
		case note == "arming":
			job.phase("arming", "Arming for dry run; no erase")
		case note == "login":
			job.phase("login", m.Label()+": reading loader identity and memory map")
		case strings.HasPrefix(note, "verify records "):
			job.phase("verifying", m.Label()+": comparing the complete transfer; no erase")
		case note == "closing":
			job.phase("verifying", m.Label()+": closing comparison session (65)")
		default:
			job.log(note)
		}
	}
	lookup := b.stockLookup
	if update != nil {
		lookup = update.StockResolver(lookup)
	}
	reports, err := ecu.VerifyAll(ctx, link, targets, nil, notify, ecu.ProgramOptions{Detailed: true, StockLookup: lookup})
	for _, report := range reports {
		job.log(drySummary([]ecu.ThroughputReport{report}))
	}
	return reports, err
}
