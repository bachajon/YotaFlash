package webui

import (
	"encoding/json"
	"testing"
)

func TestReadinessOnTheVirtualECM(t *testing.T) {
	h := testBackend()
	var out struct {
		MIL       bool
		Codes     int
		ThisCycle bool
		Monitors  []struct {
			Name                          string
			Continuous, Complete, Enabled bool
			CycleComplete                 bool
		}
	}
	read := func() {
		body := call(t, h, "POST", "/api/readiness", `{"transport":"sim://"}`, h.token, 200).Body.Bytes()
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatalf("%s: %v", body, err)
		}
	}
	read()
	if !out.MIL || out.Codes == 0 || !out.ThisCycle || len(out.Monitors) != 8 || out.Monitors[0].Name != "Misfire" || !out.Monitors[0].Continuous {
		t.Fatalf("readiness %+v", out)
	}
	call(t, h, "POST", "/api/dtc/clear", `{"transport":"sim://","all":true}`, h.token, 200)
	read()
	if out.MIL || out.Codes != 0 {
		t.Fatalf("after a clear %+v", out)
	}
}
