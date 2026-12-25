package webui

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bachajon/YotaFlash/internal/diagnostics"
	"github.com/bachajon/YotaFlash/internal/ecu"
)

func TestPowertrainEndpointOwnsAdapterAndSessions(t *testing.T) {
	h := testBackend()
	asset := call(t, h, "GET", "/static/health.js", "", "", 200)
	if !strings.Contains(asset.Body.String(), "async function readPowertrainReport()") {
		t.Fatal("report script not served")
	}
	faults, err := ecu.NewVirtualFaultsWithStatuses([]ecu.VirtualFaultStatus{{Code: "P0171-00", Status: 4}}, []ecu.VirtualFaultStatus{{Code: "P0715-14", Status: 8}})
	if err != nil {
		t.Fatal(err)
	}
	v := ecu.NewVirtual(ecu.VirtualImage(0x200000))
	v.Faults = faults
	l := &liveFixtureLink{Link: v}
	opens := 0
	h.open = func(string) (ecu.Link, error) { opens++; return l, nil }
	const body = `{"transport":"sim://"}`
	call(t, h, "POST", "/api/diagnostics/health", body, "", 403)
	h.adapter.Lock()
	call(t, h, "POST", "/api/diagnostics/health", body, h.token, 409)
	h.adapter.Unlock()
	if opens != 0 {
		t.Fatal("unauthorized/busy request opened adapter")
	}
	r := call(t, h, "POST", "/api/diagnostics/health", body, h.token, 200)
	var report diagnostics.PowertrainReport
	if err := json.Unmarshal(r.Body.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.State != "complete" || len(report.Modules) != 2 {
		t.Fatal(r.Body.String())
	}
	for i, id := range []string{"P0171-00", "P0715-14"} {
		m := report.Modules[i]
		if len(m.Faults) != 1 || m.Faults[0].ID != id || m.Cleanup != "default_session" {
			t.Fatal(r.Body.String())
		}
	}
	if !l.closed || !reflect.DeepEqual(l.sessions, []byte{1, 3, 1, 1, 3, 1}) {
		t.Fatalf("closed %v sessions %v", l.closed, l.sessions)
	}
	if !h.adapter.TryLock() {
		t.Fatal("adapter retained")
	}
	h.adapter.Unlock()
}

func TestDiagnosticSnapshotCombinesReviewedReports(t *testing.T) {
	h := testBackend()
	v := ecu.NewVirtual(ecu.VirtualImage(0x200000))
	l := &liveFixtureLink{Link: v}
	h.open = func(string) (ecu.Link, error) { return l, nil }
	body := `{"transport":"sim://"}`
	call(t, h, "POST", "/api/diagnostics/snapshot", body, "", 403)
	r := call(t, h, "POST", "/api/diagnostics/snapshot", body, h.token, 200)
	var report struct {
		SchemaVersion int    `json:"schema_version"`
		State         string `json:"state"`
		Discovery     struct {
			Observations []any `json:"observations"`
		} `json:"discovery"`
		Powertrain struct {
			Modules []any `json:"modules"`
		} `json:"powertrain"`
		Readiness struct {
			Monitors []any `json:"monitors"`
		} `json:"readiness"`
	}
	if err := json.Unmarshal(r.Body.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.SchemaVersion != 1 || report.State != "complete" || len(report.Discovery.Observations) != 2 || len(report.Powertrain.Modules) != 2 || len(report.Readiness.Monitors) == 0 {
		t.Fatalf("unexpected snapshot: %s", r.Body.String())
	}
	if !l.closed || !h.adapter.TryLock() {
		t.Fatalf("snapshot did not release resources")
	}
	h.adapter.Unlock()
}

type refusingTCMLink struct {
	ecu.Link
	response *ecu.Frame
}

func (l *refusingTCMLink) Send(f ecu.Frame) error {
	if f.ID == 0x701 && len(f.Data) >= 3 && f.Data[0] == 2 && f.Data[1] == 0x10 && f.Data[2] == 3 {
		l.response = &ecu.Frame{ID: 0x709, Data: []byte{3, 0x7f, 0x10, 0x12, 0, 0, 0, 0}}
		return nil
	}
	return l.Link.Send(f)
}
func (l *refusingTCMLink) Receive(deadline time.Time) (ecu.Frame, error) {
	if l.response != nil {
		f := *l.response
		l.response = nil
		return f, nil
	}
	return l.Link.Receive(deadline)
}

func TestPowertrainEndpointRetainsEngineWhenTCMRefuses(t *testing.T) {
	h := testBackend()
	v := ecu.NewVirtual(ecu.VirtualImage(0x200000))
	l := &liveFixtureLink{Link: &refusingTCMLink{Link: v}}
	h.open = func(string) (ecu.Link, error) { return l, nil }
	r := call(t, h, "POST", "/api/diagnostics/health", `{"transport":"sim://"}`, h.token, 502)
	var report diagnostics.PowertrainReport
	if err := json.Unmarshal(r.Body.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.State != "partial" || len(report.Modules) != 2 || report.Modules[0].State != "complete" || report.Modules[1].State != "refused" {
		t.Fatal(r.Body.String())
	}
	if !l.closed || report.Modules[1].Cleanup != "default_session" {
		t.Fatal("connection/session retained")
	}
	if !h.adapter.TryLock() {
		t.Fatal("adapter retained")
	}
	h.adapter.Unlock()
}
