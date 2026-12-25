package webui

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/bachajon/YotaFlash/internal/diagnostics"
	"github.com/bachajon/YotaFlash/internal/ecu"
)

func serveDiagnosticTraceReview(w http.ResponseWriter, r *http.Request) {
	trace, err := diagnostics.LoadOperationTrace(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		failure(w, 400, err)
		return
	}
	registry, err := diagnostics.Operations()
	if err != nil {
		failure(w, 500, err)
		return
	}
	for _, operation := range registry.Operations {
		if operation.Key == trace.OperationKey {
			if err := trace.ValidateAgainstOperation(operation); err != nil {
				failure(w, 400, err)
				return
			}
			reply(w, 200, event{"validated": true, "operation_key": trace.OperationKey, "source": trace.Source, "events": len(trace.Events), "executable": false})
			return
		}
	}
	failure(w, 400, errors.New("trace operation is not in the reference registry"))
}

func serveDiagnosticCatalog(w http.ResponseWriter) {
	if err := diagnostics.Err(); err != nil {
		failure(w, 500, err)
		return
	}
	p, err := diagnostics.Probes()
	if err != nil {
		failure(w, 500, err)
		return
	}
	packages, err := diagnostics.Packages()
	if err != nil {
		failure(w, 500, err)
		return
	}
	configurations, err := diagnostics.Configurations()
	if err != nil {
		failure(w, 500, err)
		return
	}
	plans, err := diagnostics.ConfigurationPlans()
	if err != nil {
		failure(w, 500, err)
		return
	}
	operations, err := diagnostics.Operations()
	if err != nil {
		failure(w, 500, err)
		return
	}
	monitorReferences, err := diagnostics.MonitorReferences()
	if err != nil {
		failure(w, 500, err)
		return
	}
	activeReferences, err := diagnostics.ActiveReferences()
	if err != nil {
		failure(w, 500, err)
		return
	}
	activeSignalReferences, err := diagnostics.ActiveSignalReferences()
	if err != nil {
		failure(w, 500, err)
		return
	}
	managementReferences, err := diagnostics.ManagementReferences()
	if err != nil {
		failure(w, 500, err)
		return
	}
	techstreamDDBManifest, err := diagnostics.LoadTechstreamDDBManifest()
	if err != nil {
		failure(w, 500, err)
		return
	}
	dtcReferences, err := diagnostics.DTCReferenceSummaries()
	if err != nil {
		failure(w, 500, err)
		return
	}
	capabilities, err := diagnostics.Capabilities()
	if err != nil {
		failure(w, 500, err)
		return
	}
	overlaps := make(map[int][]string)
	for _, configuration := range configurations.Configurations {
		overlaps[configuration.Key] = []string{}
		for _, pkg := range packages.Packages {
			if pkg.OverlapsConfiguration(configuration) {
				overlaps[configuration.Key] = append(overlaps[configuration.Key], pkg.SHA256)
			}
		}
	}
	reply(w, 200, event{"reference": diagnostics.Default, "probes": p, "cuw_reference": packages,
		"configurations": configurations, "package_overlaps": overlaps, "route_plans": plans,
		"operations": operations, "monitor_references": monitorReferences,
		"active_references": activeReferences, "active_signal_references": activeSignalReferences,
		"management_references": managementReferences, "techstream_ddb_manifest": techstreamDDBManifest,
		"dtc_references": dtcReferences, "capabilities": capabilities})
}

// Streaming is owned by this HTTP request. A disconnected or cancelling client
// cancels the probe context; the adapter lock remains held until Close finishes.
func (b *backend) scanDiagnosticConfiguration(w http.ResponseWriter, r *http.Request, transport string, key int) {
	plan, err := diagnostics.PlanConfiguration(key)
	if err != nil {
		failure(w, 400, err)
		return
	}
	if err := r.Context().Err(); err != nil {
		failure(w, 400, err)
		return
	}
	link, err := b.connect(transport, "diagnostic configuration scan")
	if err != nil {
		failure(w, 400, err)
		return
	}
	defer link.Close()
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	encoder := json.NewEncoder(w)
	emit := func(value any) error {
		if err := encoder.Encode(value); err != nil {
			cancel()
			return err
		}
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		return nil
	}
	if err := emit(event{"type": "started", "configuration_key": key, "total": len(plan.Probes), "skipped": plan.Skipped}); err != nil {
		return
	}
	completed := 0
	result, err := diagnostics.DiscoverConfiguration(ctx, key, func(ctx context.Context, route diagnostics.RouteReference, request []byte) ([]byte, error) {
		return ecu.TesterPresent(ctx, link, ecu.PresenceRoute{RequestID: route.Address, ResponseID: *route.ResponseID, AddressExtension: route.AddressExtension}, len(request) == 2)
	}, func(o diagnostics.RouteObservation) error {
		completed++
		return emit(event{"type": "observation", "completed": completed, "total": len(plan.Probes), "observation": o})
	})
	state, detail := "complete", "Communication check complete; supported functions have not been queried."
	if err != nil {
		state, detail = "error", err.Error()
		if errors.Is(err, context.Canceled) {
			state, detail = "cancelled", "Communication check cancelled."
		}
	}
	_ = emit(event{"type": "finished", "state": state, "detail": detail, "completed": completed,
		"total": len(plan.Probes), "started": result.Started, "finished": result.Finished})
}

// Called under the backend adapter lock; the request context owns the scan.
func (b *backend) scanDiagnostics(w http.ResponseWriter, r *http.Request, transport string) {
	link, err := b.connect(transport, "diagnostic core scan")
	if err != nil {
		failure(w, 400, err)
		return
	}
	defer link.Close()
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	s, err := diagnostics.Discover(ctx, func(ctx context.Context, target string, request []byte) ([]byte, error) {
		return ecu.RequestTo(ctx, link, target, request)
	})
	if err != nil {
		failure(w, 502, err)
		return
	}
	reply(w, 200, s)
}

// liveDiagnostics uses the single adapter lease held by ServeHTTP. Stop cancels
// only this operation; the stream stays open until session cleanup has finished.
func (b *backend) liveDiagnostics(w http.ResponseWriter, r *http.Request, transport, target string) {
	if target == "" {
		target = "engine"
	}
	catalog, err := diagnostics.PreviewCatalogFor(target)
	if err != nil {
		failure(w, 400, err)
		return
	}
	if err := r.Context().Err(); err != nil {
		failure(w, 400, err)
		return
	}
	link, err := b.connect(transport, target+" live data")
	if err != nil {
		failure(w, 400, err)
		return
	}
	defer link.Close()
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	id := randomID()
	b.mu.Lock()
	b.diagnosticLiveID = id
	b.diagnosticLiveCancel = cancel
	b.mu.Unlock()
	defer func() { b.mu.Lock(); b.diagnosticLiveID = ""; b.diagnosticLiveCancel = nil; b.mu.Unlock() }()
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	encoder := json.NewEncoder(w)
	emit := func(v any) error {
		if err := encoder.Encode(v); err != nil {
			cancel()
			return err
		}
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		return nil
	}
	if err := emit(event{"type": "started", "job": id, "seconds": 30, "module": target, "source_sha256": catalog.SourceSHA256}); err != nil {
		return
	}
	err = diagnostics.RunP5PreviewFor(ctx, target, func(ctx context.Context, q []byte) ([]byte, error) { return ecu.RequestTo(ctx, link, target, q) }, func(e diagnostics.LiveEvent) error { return emit(e) })
	state, detail := "complete", "Sampling finished; displayed values are the last samples."
	if err == context.Canceled {
		state, detail = "stopped", "Sampling stopped; default session restored."
	} else if err != nil && err != context.DeadlineExceeded {
		state, detail = "error", err.Error()
	}
	_ = emit(event{"type": "finished", "state": state, "detail": detail})
}

func (b *backend) stopDiagnosticLive(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.diagnosticLiveCancel == nil || r.URL.Query().Get("job") != b.diagnosticLiveID {
		failure(w, 404, errors.New("live-data session not found"))
		return
	}
	b.diagnosticLiveCancel()
	reply(w, 200, event{"ok": true})
}

func (b *backend) readFreezeFrames(w http.ResponseWriter, r *http.Request, transport string) {
	if err := r.Context().Err(); err != nil {
		failure(w, 400, err)
		return
	}
	link, err := b.connect(transport, "engine freeze frames")
	if err != nil {
		failure(w, 400, err)
		return
	}
	defer link.Close()
	report, err := diagnostics.ReadP5FreezeFrames(r.Context(), func(ctx context.Context, q []byte) ([]byte, error) {
		return ecu.RequestTo(ctx, link, "engine", q)
	})
	// Preserve the failure state and any earlier complete records. Never turn
	// an unavailable or malformed snapshot into a successful empty result.
	status := http.StatusOK
	if err != nil {
		status = http.StatusBadGateway
	}
	reply(w, status, report)
}

func (b *backend) readPowertrainFaults(w http.ResponseWriter, r *http.Request, transport string) {
	if err := r.Context().Err(); err != nil {
		failure(w, 400, err)
		return
	}
	link, err := b.connect(transport, "powertrain fault report")
	if err != nil {
		failure(w, 400, err)
		return
	}
	defer link.Close()
	report, err := diagnostics.ReadPowertrainFaults(r.Context(), func(ctx context.Context, target string, q []byte) ([]byte, error) {
		return ecu.RequestTo(ctx, link, target, q)
	})
	status := http.StatusOK
	if err != nil {
		status = http.StatusBadGateway
	}
	reply(w, status, report)
}

func errorString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// readDiagnosticSnapshot combines reviewed discovery and powertrain health.
// Each subreport retains its own state so silence is never presented as clean.
func (b *backend) readDiagnosticSnapshot(w http.ResponseWriter, r *http.Request, transport string) {
	link, err := b.connect(transport, "diagnostic vehicle snapshot")
	if err != nil {
		failure(w, 400, err)
		return
	}
	defer link.Close()
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	discovery, discoveryErr := diagnostics.Discover(ctx, func(ctx context.Context, target string, q []byte) ([]byte, error) {
		return ecu.RequestTo(ctx, link, target, q)
	})
	health, healthErr := diagnostics.ReadPowertrainFaults(ctx, func(ctx context.Context, target string, q []byte) ([]byte, error) {
		return ecu.RequestTo(ctx, link, target, q)
	})
	readiness, readinessErr := ecu.ReadReadiness(ctx, link)
	state, detail := "complete", "Discovery and powertrain health report complete; silence does not prove absence."
	if discoveryErr != nil || healthErr != nil || readinessErr != nil {
		state, detail = "partial", "One or more report paths failed; inspect each subreport independently."
	}
	if errors.Is(ctx.Err(), context.Canceled) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		state, detail = "cancelled", "Vehicle snapshot cancelled or timed out; partial results are retained."
	}
	status := http.StatusOK
	if state == "cancelled" {
		status = http.StatusGatewayTimeout
	}
	reply(w, status, event{"schema_version": 1, "state": state, "detail": detail,
		"discovery": discovery, "powertrain": health,
		"readiness": readiness, "discovery_error": errorString(discoveryErr),
		"powertrain_error": errorString(healthErr), "readiness_error": errorString(readinessErr)})
}
