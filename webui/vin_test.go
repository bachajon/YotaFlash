package webui

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/bachajon/YotaFlash/internal/vecu"
)

func TestIntegrationBrowserVINWrite(t *testing.T) {
	h := writeBackend(t)
	v, err := vecu.Resolve(vecu.Builtins()[0])
	if err != nil {
		t.Fatal(err)
	}
	h.applyVehicleLocked(v)
	const current = "3TMCZ5AN6LM000001"
	const next = "3TMCZ5ANXHM000042"
	read := func(want string) {
		t.Helper()
		var out struct{ VIN string }
		body := call(t, h, "POST", "/api/vin/read", `{"transport":"sim://"}`, h.token, 200).Body
		if err := json.Unmarshal(body.Bytes(), &out); err != nil || out.VIN != want {
			t.Fatalf("readback %s", body)
		}
	}
	read(current)
	const path = "/api/vin/write"
	const body = `{"transport":"sim://","expectedVIN":"` + current + `","vin":"` + next + `","clearEmissions":true}`
	call(t, h, "POST", path, body, "", 403)
	call(t, h, "POST", path, strings.Replace(body, "true", "false", 1), h.token, 400)
	call(t, h, "POST", path, strings.Replace(body, "expectedVIN", "missing", 1), h.token, 400)
	h.adapter.Lock()
	call(t, h, "POST", path, body, h.token, 409)
	h.adapter.Unlock()
	read(current)
	call(t, h, "POST", path, body, h.token, 200)
	read(next)
	call(t, h, "POST", path, body, h.token, 502)
}
