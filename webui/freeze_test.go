package webui

import (
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/bachajon/YotaFlash/internal/diagnostics"
	"github.com/bachajon/YotaFlash/internal/ecu"
)

func TestFreezeEndpointOwnsAdapterAndSession(t *testing.T) {
	h := testBackend()
	asset := call(t, h, "GET", "/static/freeze.js", "", "", 200)
	if !strings.Contains(asset.Body.String(), "async function readFreezeFrames()") {
		t.Fatal("snapshot script not served")
	}
	fixture, err := ecu.NewVirtualFreezeFrames([]ecu.VirtualFreezeRecord{{DTC: [3]byte{1, 0x71, 0}, Status: 0xaf, Number: 1, Values: []ecu.VirtualFreezeValue{{ID: 0x3f05, Data: []byte{125}}}}})
	if err != nil {
		t.Fatal(err)
	}
	v := ecu.NewVirtual(ecu.VirtualImage(0x200000))
	v.EngineFreezeFrames = fixture
	l := &liveFixtureLink{Link: v}
	opens := 0
	h.open = func(string) (ecu.Link, error) { opens++; return l, nil }
	const body = `{"transport":"sim://"}`
	call(t, h, "POST", "/api/diagnostics/freeze", body, "", 403)
	h.adapter.Lock()
	call(t, h, "POST", "/api/diagnostics/freeze", body, h.token, 409)
	h.adapter.Unlock()
	req := httptest.NewRequest("POST", "http://"+h.host+"/api/diagnostics/freeze", strings.NewReader(body))
	req.Header.Set("X-YF-Token", h.token)
	req.Header.Set("Origin", "http://untrusted.example")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 403 || opens != 0 {
		t.Fatal("unauthorized request opened adapter")
	}
	response := call(t, h, "POST", "/api/diagnostics/freeze", body, h.token, 200)
	var report diagnostics.FreezeReport
	if err := json.Unmarshal(response.Body.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.State != "complete" || len(report.Records) != 1 || report.Records[0].Values[0].Value != "85" {
		t.Fatal(response.Body.String())
	}
	if !l.closed || !reflect.DeepEqual(l.sessions, []byte{1, 3, 1}) {
		t.Fatalf("closed %v sessions %v", l.closed, l.sessions)
	}
	if !h.adapter.TryLock() {
		t.Fatal("adapter retained")
	}
	h.adapter.Unlock()
}
