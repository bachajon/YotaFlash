package webui

import (
	"encoding/json"
	"testing"
)

func TestLearningResetsOnTheVirtualECM(t *testing.T) {
	h := testBackend()
	call(t, h, "POST", "/api/learning/reset", `{"transport":"sim://"}`, h.token, 400)
	call(t, h, "POST", "/api/learning/reset", `{"transport":"sim://","module":"radio"}`, h.token, 400)
	for _, module := range []string{"engine", "transmission"} {
		var out struct {
			OK     bool
			Module string
			Notes  []string
		}
		body := call(t, h, "POST", "/api/learning/reset", `{"transport":"sim://","module":"`+module+`"}`, h.token, 200).Body.Bytes()
		if err := json.Unmarshal(body, &out); err != nil || !out.OK || out.Module != module {
			t.Fatalf("%s reset: %s", module, body)
		}
	}
	if lines, _, _ := h.traffic.since(0); len(lines) == 0 {
		t.Fatal("the resets are logged in the CAN logger")
	}
}
