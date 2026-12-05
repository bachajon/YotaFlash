package webui

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/bachajon/YotaFlash/internal/ecu"
	"github.com/bachajon/YotaFlash/internal/firmware"
)

// Exercise the same offline check that previously displayed "Not writable",
// then program a changed 04B04 image through the browser backend and read it back.
func TestIntegrationWebWrite04B04(t *testing.T) {
	data, err := os.ReadFile("../cuw/T-0034-18 - 04B04.cuw")
	if err != nil {
		t.Skip("the repository ships no CUW packages; this needs one in cuw/")
	}
	update, err := ecu.CheckCUW(data)
	if err != nil {
		t.Fatal(err)
	}
	engine, _ := update.Part("engine")
	h := writeBackend(t)
	h.setVirtualImage(engine.Image.Data)
	target := bytes.Clone(engine.Image.Data)
	target[0x40000] ^= 1
	profile, err := firmware.Lookup(target)
	if err != nil {
		t.Fatal(err)
	}
	target, err = firmware.Fix(target, profile)
	if err != nil {
		t.Fatal(err)
	}
	for _, input := range [][]byte{target, data} {
		var result struct {
			OK                       bool
			Kind, Calibration, Error string
			Parts                    []struct{ Module, Calibration string }
		}
		response := call(t, h, "POST", "/api/write/check", string(input), h.token, 200)
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		bin := result.Kind == "bin" && result.Calibration == "89663-04B04-"
		cuw := result.Kind == "cuw" && len(result.Parts) == 2 && result.Parts[0].Calibration == "89665-04014-" && result.Parts[1].Calibration == "89663-04B04-"
		if !result.OK || !bin && !cuw {
			t.Fatalf("04B04 check: %+v", result)
		}
	}
	job := startRun(t, h, "/api/write?transport=sim%3A%2F%2F&verify=0", target)
	waitEvent(t, job, "confirm")
	confirmRun(t, h, job, writePhrase)
	waitEvent(t, job, "done")
	link, err := h.openLink("sim://")
	if err != nil {
		t.Fatal(err)
	}
	defer link.Close()
	size, err := ecu.DetectFlashSize(context.Background(), link)
	if err != nil || size != 0x180000 {
		t.Fatalf("size=%#x: %v", size, err)
	}
	got, err := ecu.Dump(context.Background(), link, 0, size, nil)
	if err != nil || !bytes.Equal(got, target) {
		t.Fatalf("04B04 readback mismatch: %v", err)
	}
}
