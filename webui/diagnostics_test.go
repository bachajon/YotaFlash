package webui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/bachajon/YotaFlash/internal/diagnostics"
	"github.com/bachajon/YotaFlash/internal/ecu"
)

func TestDiagnosticCatalogAuthorizationAndNoAdapter(t *testing.T) {
	h := testBackend()
	call(t, h, "GET", "/api/diagnostics/catalog", "", "", 403)
	h.adapter.Lock()
	defer h.adapter.Unlock()
	r := call(t, h, "GET", "/api/diagnostics/catalog?token="+h.token, "", "", 200)
	var result struct {
		Reference         diagnostics.Reference
		Probes            diagnostics.ProbeCatalog
		Plans             map[int]diagnostics.ConfigurationPlan   `json:"route_plans"`
		Operations        *diagnostics.OperationRegistry          `json:"operations"`
		MonitorReferences map[string]diagnostics.MonitorReference `json:"monitor_references"`
		ActiveSignalRefs  *diagnostics.ActiveSignalReference      `json:"active_signal_references"`
		ManagementRefs    *diagnostics.ManagementReference        `json:"management_references"`
		DDBManifest       *diagnostics.TechstreamDDBManifest      `json:"techstream_ddb_manifest"`
		Capabilities      []diagnostics.CapabilityReference       `json:"capabilities"`
	}
	if err := json.Unmarshal(r.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Reference.Settings) != 186 || result.Reference.Executable || len(result.Probes.Modules) != 2 {
		t.Fatalf("bad catalog response: %.300s", r.Body.String())
	}
	if len(result.Plans) != 36 || len(result.Plans[12044].Probes) != 27 || len(result.Plans[12044].Skipped) != 1 {
		t.Fatal("missing or incomplete reference route plans")
	}
	if result.Operations == nil || result.Operations.Executable || len(result.Operations.Operations) != 3 {
		t.Fatal("missing or executable operation registry")
	}
	if len(result.MonitorReferences) != 11 || result.MonitorReferences["engine"].Executable || len(result.MonitorReferences["engine"].Signals) < 2000 || len(result.MonitorReferences["transmission"].Signals) < 2000 || len(result.MonitorReferences["abs"].Signals) < 500 {
		t.Fatal("missing or executable monitor references")
	}
	if result.ActiveSignalRefs == nil || result.ActiveSignalRefs.Executable || len(result.ActiveSignalRefs.Sources) != 7 {
		t.Fatal("missing or executable active-signal provenance")
	}
	if result.ManagementRefs == nil || result.ManagementRefs.Executable || len(result.ManagementRefs.Categories) != 366 {
		t.Fatal("missing or executable ECU management references")
	}
	if result.DDBManifest == nil || result.DDBManifest.Executable || len(result.DDBManifest.Files) != 142 {
		t.Fatal("missing or executable Techstream DDB manifest")
	}
	if len(result.Capabilities) < 10 || result.Capabilities[0].Key == "" {
		t.Fatal("missing diagnostic capability matrix")
	}
	byKey := make(map[string]diagnostics.CapabilityReference, len(result.Capabilities))
	for _, capability := range result.Capabilities {
		byKey[capability.Key] = capability
	}
	if !byKey["live-engine"].Executable || byKey["live-body"].Executable || byKey["live-body"].Status != "unverified" {
		t.Fatalf("capability safety boundary changed: %+v", byKey)
	}
	call(t, h, "GET", "/static/diagnostics.js", "", "", 200)
}

func TestDiagnosticDTCReferenceLookupIsExactAndReadOnly(t *testing.T) {
	h := testBackend()
	call(t, h, "GET", "/api/diagnostics/dtc-reference?module=abs&id=P0555-12", "", "", 403)
	r := call(t, h, "GET", "/api/diagnostics/dtc-reference?token="+h.token+"&module=abs&id=P0555-12", "", "", 200)
	if !strings.Contains(r.Body.String(), "Brake Booster Pressure Sensor") || !strings.Contains(r.Body.String(), `"reference_only":true`) {
		t.Fatalf("unexpected exact reference response: %s", r.Body.String())
	}
	call(t, h, "GET", "/api/diagnostics/dtc-reference?token="+h.token+"&module=abs&id=P0555", "", "", 404)
	if !h.adapter.TryLock() {
		t.Fatal("reference lookup acquired the adapter lock")
	}
	h.adapter.Unlock()
}

func TestDiagnosticTraceReviewIsReadOnlyAndAuthenticated(t *testing.T) {
	h := testBackend()
	trace := `{"operation_key":"p5.active-test.single","source":"capture","events":[{"phase":"discover","direction":"tx","request":"3e00","outcome":"positive"},{"phase":"support","direction":"rx","response":"7e00","outcome":"positive"},{"phase":"start","direction":"tx","request":"3101","outcome":"positive"},{"phase":"poll","direction":"rx","response":"7101","outcome":"positive"},{"phase":"stop","direction":"tx","request":"3102","outcome":"positive"},{"phase":"restore","direction":"tx","request":"1001","outcome":"positive"}]}`
	call(t, h, "POST", "/api/diagnostics/trace-review", trace, "", 403)
	r := call(t, h, "POST", "/api/diagnostics/trace-review?token="+h.token, trace, h.token, 200)
	var result map[string]any
	if err := json.Unmarshal(r.Body.Bytes(), &result); err != nil || result["validated"] != true || result["executable"] != false {
		t.Fatalf("unexpected trace review: %.300s", r.Body.String())
	}
	if !h.adapter.TryLock() {
		t.Fatal("trace review acquired the adapter lock")
	}
	h.adapter.Unlock()
}

// This fixture checks the scan's wire contract, not whether these optional
// modules are fitted on a particular truck. It accepts only TesterPresent.
type diagnosticRouteFixture struct {
	reply  ecu.Frame
	sends  int
	closed bool
	fail   error
}

func (l *diagnosticRouteFixture) Send(f ecu.Frame) error {
	l.sends++
	if l.fail != nil {
		return l.fail
	}
	pci := 0
	if f.ID == 0x750 {
		pci = 1
	}
	if len(f.Data) != 8 || (f.Data[pci] != 1 && f.Data[pci] != 2) || f.Data[pci+1] != 0x3e || f.Data[pci] == 2 && f.Data[pci+2] != 0 {
		return errors.New("unexpected service in communication scan")
	}
	if pci == 0 {
		l.reply = ecu.Frame{ID: f.ID | 8, Data: []byte{1, 0x7e}}
	} else {
		l.reply = ecu.Frame{ID: f.ID | 8, Data: []byte{f.Data[0], 1, 0x7e}}
	}
	return nil
}
func (l *diagnosticRouteFixture) Receive(time.Time) (ecu.Frame, error) {
	if l.reply.Data == nil {
		return ecu.Frame{}, os.ErrDeadlineExceeded
	}
	f := l.reply
	l.reply = ecu.Frame{}
	return f, nil
}
func (l *diagnosticRouteFixture) Close() error { l.closed = true; return nil }

func decodeDiagnosticEvents(t *testing.T, body io.Reader) []map[string]json.RawMessage {
	t.Helper()
	d := json.NewDecoder(body)
	var events []map[string]json.RawMessage
	for {
		var event map[string]json.RawMessage
		if err := d.Decode(&event); err == io.EOF {
			return events
		} else if err != nil {
			t.Fatal(err)
		}
		events = append(events, event)
	}
}

func TestConfigurationScanStreamsReviewedRoutesAndClosesAdapter(t *testing.T) {
	h := testBackend()
	l := &diagnosticRouteFixture{}
	opens := 0
	h.open = func(string) (ecu.Link, error) { opens++; return l, nil }
	body := `{"transport":"sim://","configuration_key":12044}`
	call(t, h, "POST", "/api/diagnostics/configuration-scan", body, "", 403)
	h.adapter.Lock()
	call(t, h, "POST", "/api/diagnostics/configuration-scan", body, h.token, 409)
	h.adapter.Unlock()
	call(t, h, "POST", "/api/diagnostics/configuration-scan", `{"transport":"sim://","configuration_key":0}`, h.token, 400)
	if opens != 0 {
		t.Fatal("invalid request opened adapter")
	}
	r := call(t, h, "POST", "/api/diagnostics/configuration-scan", body, h.token, 200)
	events := decodeDiagnosticEvents(t, r.Body)
	if r.Header().Get("Content-Type") != "application/x-ndjson" || len(events) != 29 || string(events[0]["total"]) != "27" || string(events[28]["state"]) != `"complete"` || l.sends != 27 || !l.closed {
		t.Fatalf("events=%d sends=%d closed=%v", len(events), l.sends, l.closed)
	}
	if !h.adapter.TryLock() {
		t.Fatal("adapter lock leaked")
	}
	h.adapter.Unlock()
}

type cancelDiagnosticWriter struct {
	*httptest.ResponseRecorder
	cancel  context.CancelFunc
	flushes int
}

func (w *cancelDiagnosticWriter) Flush() {
	w.ResponseRecorder.Flush()
	w.flushes++
	if w.flushes == 2 {
		w.cancel()
	}
}

func TestConfigurationScanClientCancellationAndTransportFailure(t *testing.T) {
	for _, mode := range []string{"cancel", "transport"} {
		h := testBackend()
		l := &diagnosticRouteFixture{}
		if mode == "transport" {
			l.fail = errors.New("device disconnected")
		}
		h.open = func(string) (ecu.Link, error) { return l, nil }
		ctx, cancel := context.WithCancel(context.Background())
		r := httptest.NewRequest("POST", "http://"+h.host+"/api/diagnostics/configuration-scan", strings.NewReader(`{"transport":"sim://","configuration_key":12044}`)).WithContext(ctx)
		r.Header.Set("X-YF-Token", h.token)
		rec := httptest.NewRecorder()
		var w http.ResponseWriter = rec
		if mode == "cancel" {
			w = &cancelDiagnosticWriter{ResponseRecorder: rec, cancel: cancel}
		}
		h.ServeHTTP(w, r)
		cancel()
		events := decodeDiagnosticEvents(t, rec.Body)
		want := `"cancelled"`
		if mode == "transport" {
			want = `"error"`
		}
		if len(events) != 3 || string(events[2]["state"]) != want || l.sends != 1 || !l.closed {
			t.Fatalf("%s: sends=%d events=%v", mode, l.sends, events)
		}
		if !h.adapter.TryLock() {
			t.Fatal("adapter lock leaked")
		}
		h.adapter.Unlock()
	}
}

func TestDiagnosticScanVirtualECUAndExclusiveAdapter(t *testing.T) {
	h := testBackend()
	call(t, h, "POST", "/api/diagnostics/scan", `{"transport":"sim://"}`, "", 403)
	h.adapter.Lock()
	call(t, h, "POST", "/api/diagnostics/scan", `{"transport":"sim://"}`, h.token, 409)
	h.adapter.Unlock()
	r := call(t, h, "POST", "/api/diagnostics/scan", `{"transport":"sim://"}`, h.token, 200)
	var result diagnostics.Scan
	if err := json.Unmarshal(r.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Observations) != 2 || result.Observations[0].State != "responding" {
		t.Fatalf("scan: %s", r.Body.String())
	}
	if !h.adapter.TryLock() {
		t.Fatal("scan retained the adapter lock")
	}
	h.adapter.Unlock()
	// Origin protection applies equally to these new diagnostic operations.
	req := httptest.NewRequest("POST", "http://"+h.host+"/api/diagnostics/scan", strings.NewReader(`{"transport":"sim://"}`))
	req.Header.Set("X-YF-Token", h.token)
	req.Header.Set("Origin", "http://untrusted.example")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 403 {
		t.Fatalf("foreign origin returned %d", w.Code)
	}
}

type liveFixtureLink struct {
	ecu.Link
	sessions []byte
	closed   bool
}

func (l *liveFixtureLink) Send(f ecu.Frame) error {
	if len(f.Data) >= 3 && f.Data[0] == 2 && f.Data[1] == 0x10 {
		l.sessions = append(l.sessions, f.Data[2])
	}
	return l.Link.Send(f)
}
func (l *liveFixtureLink) Close() error { l.closed = true; return l.Link.Close() }

type stopLiveWriter struct {
	*httptest.ResponseRecorder
	backend     *backend
	stopped     bool
	stopCode    int
	wantSamples int
}

func (w *stopLiveWriter) Flush() {
	w.ResponseRecorder.Flush()
	want := w.wantSamples
	if want == 0 {
		want = 6
	}
	if !w.stopped && strings.Count(w.Body.String(), `"type":"sample"`) == want {
		w.stopped = true
		w.backend.mu.Lock()
		id := w.backend.diagnosticLiveID
		w.backend.mu.Unlock()
		r := httptest.NewRequest("POST", "http://"+w.backend.host+"/api/diagnostics/live-stop?job="+id, nil)
		r.Header.Set("X-YF-Token", w.backend.token)
		rec := httptest.NewRecorder()
		w.backend.ServeHTTP(rec, r)
		w.stopCode = rec.Code
	}
}

func TestDiagnosticLiveSupportFlagsAndRawDistance(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprint(enabled), func(t *testing.T) {
			h := testBackend()
			flag := byte(0)
			want := 7
			if enabled {
				flag = 0x1b
				want = 12
			}
			data, err := ecu.NewVirtualDataList(map[uint16][]byte{
				0x1f05: {100}, 0x1f0c: {15, 160}, 0x1f0d: {0}, 0x1f0f: {65}, 0x1f10: {1, 94}, 0x1f42: {52, 188},
				0x0103: {flag & 1, 0, 0x30, 0x39}, 0x165f: {flag & 1, 1}, 0x1f6d: {flag, 0, 100, 0, 90, 0, 0, 30, 0, 25},
			})
			if err != nil {
				t.Fatal(err)
			}
			v := ecu.NewVirtual(ecu.VirtualImage(0x200000))
			v.EngineDataList = data
			l := &liveFixtureLink{Link: v}
			h.open = func(string) (ecu.Link, error) { return l, nil }
			r := httptest.NewRequest("POST", "http://"+h.host+"/api/diagnostics/live", strings.NewReader(`{"transport":"sim://"}`))
			r.Header.Set("X-YF-Token", h.token)
			w := &stopLiveWriter{ResponseRecorder: httptest.NewRecorder(), backend: h, wantSamples: want}
			h.ServeHTTP(w, r)
			if w.stopCode != 200 || !l.closed {
				t.Fatalf("stop=%d closed=%v", w.stopCode, l.closed)
			}
			values := map[int]string{}
			units := map[int]string{}
			unsupported := 0
			for _, e := range decodeDiagnosticEvents(t, w.Body) {
				if string(e["type"]) == `"parameter"` && string(e["state"]) == `"unsupported"` {
					unsupported++
				}
				if string(e["type"]) != `"sample"` {
					continue
				}
				var p diagnostics.LiveParameter
				var value, unit string
				json.Unmarshal(e["parameter"], &p)
				json.Unmarshal(e["value"], &value)
				json.Unmarshal(e["unit"], &unit)
				values[p.SignalKey] = value
				units[p.SignalKey] = unit
			}
			if len(values) != want || values[744] != "12345" {
				t.Fatal(values)
			}
			if enabled {
				if unsupported != 0 || units[744] != "km" || values[264] != "1000" || values[265] != "900" || values[266] != "300" || values[267] != "250" || values[1888] != "1" {
					t.Fatalf("%v %v", values, units)
				}
			} else if unsupported != 5 || units[744] != "Unknown" {
				t.Fatalf("unsupported=%d units=%v", unsupported, units)
			}
		})
	}
}
func TestDiagnosticLiveVirtualValuesStopAndSessionCleanup(t *testing.T) {
	h := testBackend()
	data, err := ecu.NewVirtualDataList(map[uint16][]byte{0x1f05: {100}, 0x1f0c: {15, 160}, 0x1f0d: {0}, 0x1f0f: {65}, 0x1f10: {1, 94}, 0x1f42: {52, 188}})
	if err != nil {
		t.Fatal(err)
	}
	v := ecu.NewVirtual(ecu.VirtualImage(0x200000))
	v.EngineDataList = data
	l := &liveFixtureLink{Link: v}
	opens := 0
	h.open = func(string) (ecu.Link, error) { opens++; return l, nil }
	body := `{"transport":"sim://"}`
	call(t, h, "POST", "/api/diagnostics/live", body, "", 403)
	call(t, h, "POST", "/api/diagnostics/live-stop?job=wrong", "", h.token, 404)
	h.adapter.Lock()
	call(t, h, "POST", "/api/diagnostics/live", body, h.token, 409)
	h.adapter.Unlock()
	if opens != 0 {
		t.Fatal("unauthorized or busy operation opened adapter")
	}
	r := httptest.NewRequest("POST", "http://"+h.host+"/api/diagnostics/live", strings.NewReader(body))
	r.Header.Set("X-YF-Token", h.token)
	w := &stopLiveWriter{ResponseRecorder: httptest.NewRecorder(), backend: h}
	h.ServeHTTP(w, r)
	events := decodeDiagnosticEvents(t, w.Body)
	if w.Code != 200 || w.stopCode != 200 || len(events) != 35 || string(events[len(events)-1]["state"]) != `"stopped"` {
		t.Fatalf("response %d stop %d: %s", w.Code, w.stopCode, w.Body.String())
	}
	values := map[string]string{}
	for _, e := range events {
		if string(e["type"]) == `"sample"` {
			var p diagnostics.LiveParameter
			var value string
			json.Unmarshal(e["parameter"], &p)
			json.Unmarshal(e["value"], &value)
			values[p.ID] = value
		}
	}
	if len(values) != 6 || values["1F0C"] != "1000" || values["1F10"] != "3.50" || values["1F42"] != "13.5" {
		t.Fatal(values)
	}
	if !l.closed || len(l.sessions) != 3 || l.sessions[0] != 1 || l.sessions[1] != 3 || l.sessions[2] != 1 {
		t.Fatalf("closed %v sessions %v", l.closed, l.sessions)
	}
	if !h.adapter.TryLock() {
		t.Fatal("adapter not released after cleanup")
	}
	h.adapter.Unlock()
	call(t, h, "POST", "/api/diagnostics/live-stop?job=wrong", "", h.token, 404)
}
