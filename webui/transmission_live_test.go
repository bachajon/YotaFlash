package webui

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bachajon/YotaFlash/internal/diagnostics"
	"github.com/bachajon/YotaFlash/internal/ecu"
)

type transmissionOnlyLink struct{ *liveFixtureLink }

func (l *transmissionOnlyLink) Send(f ecu.Frame) error {
	if f.ID != 0x701 {
		return fmt.Errorf("wrong module: %X", f.ID)
	}
	return l.liveFixtureLink.Send(f)
}

func TestTransmissionLiveUsesOwnRouteAndRestoresSession(t *testing.T) {
	h := testBackend()
	data, err := ecu.NewVirtualDataList(map[uint16][]byte{
		0x1f0c: {0x27, 0x10}, 0x1f0d: {64}, 0x1627: {0x78, 0}, 0x1628: {0x80, 0},
		0x161a: {0x09, 0x29}, 0x161b: {0x04, 0xd2}, 0x1620: {1}, 0x1621: {4},
	})
	if err != nil {
		t.Fatal(err)
	}
	v := ecu.NewVirtual(ecu.VirtualImage(0x200000))
	v.TransmissionDataList = data
	l := &transmissionOnlyLink{&liveFixtureLink{Link: v}}
	h.open = func(string) (ecu.Link, error) { return l, nil }
	r := httptest.NewRequest("POST", "http://"+h.host+"/api/diagnostics/live", strings.NewReader(`{"transport":"sim://","target":"transmission"}`))
	r.Header.Set("X-YF-Token", h.token)
	w := &stopLiveWriter{ResponseRecorder: httptest.NewRecorder(), backend: h, wantSamples: 8}
	h.ServeHTTP(w, r)
	values := map[int]string{}
	events := decodeDiagnosticEvents(t, w.Body)
	for _, e := range events {
		if string(e["type"]) != `"sample"` {
			continue
		}
		var p diagnostics.LiveParameter
		var value string
		json.Unmarshal(e["parameter"], &p)
		json.Unmarshal(e["value"], &value)
		values[p.SignalKey] = value
	}
	for key, want := range map[int]string{211: "2500", 212: "64", 180: "80.0", 503: "88.0", 929: "2345", 930: "1234", 178: "ON", 179: "4th"} {
		if values[key] != want {
			t.Fatalf("%d: %s; report %s", key, values[key], w.Body.String())
		}
	}
	if !l.closed || w.stopCode != 200 || fmt.Sprint(l.sessions) != "[1 3 1]" || string(events[len(events)-1]["state"]) != `"stopped"` {
		t.Fatalf("session not cleaned up: %s", w.Body.String())
	}
}

func TestLiveRejectsUnknownModuleBeforeOpeningAdapter(t *testing.T) {
	h := testBackend()
	h.open = func(string) (ecu.Link, error) { t.Fatal("opened adapter for unreviewed module"); return nil, nil }
	call(t, h, "POST", "/api/diagnostics/live", `{"transport":"sim://","target":"body"}`, h.token, 400)
}
