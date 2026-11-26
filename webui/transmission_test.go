package webui

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/bachajon/YotaFlash/internal/ecu"
	"github.com/bachajon/YotaFlash/internal/firmware"
)

// tcmFixture is a checksum-correct 1.25 MiB TCM image of a calibration with a
// checksum profile.
func tcmFixture(t *testing.T, calibration string) []byte {
	t.Helper()
	image := make([]byte, 0x140000)
	copy(image[0x1000:], ecu.VirtualMetadata(calibration))
	copy(image[len(image)-36:], image[0x1000:0x1024])
	copy(image[0x20000:], ecu.VirtualImage(4096))
	profile, err := firmware.Lookup(image)
	if err != nil {
		t.Fatal(err)
	}
	fixed, err := firmware.Fix(image, profile)
	if err != nil {
		t.Fatal(err)
	}
	return fixed
}

// relabel gives an image another calibration's identity block, as an
// installed core running that calibration with the same loader layout.
func relabel(image []byte, calibration string) []byte {
	out := bytes.Clone(image)
	for _, off := range []int{0x1000, len(out) - 36} {
		copy(out[off:], ecu.VirtualMetadata(calibration))
	}
	return out
}

// withGearbox makes sim:// a vehicle whose TCM runs image.
func withGearbox(h *backend, image []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.vehicleLocked()
	h.simGearbox = bytes.Clone(image)
}

func (h *backend) gearboxImage() []byte {
	h.mu.Lock()
	defer h.mu.Unlock()
	return bytes.Clone(h.simGearbox)
}

func TestIntegrationReadTheTCM(t *testing.T) {
	h := testBackend()
	image := tcmFixture(t, "89665-04014-")
	withGearbox(h, image)
	call(t, h, "POST", "/api/read", `{"transport":"sim://","size":"Auto","module":"gearshift"}`, h.token, 400)
	rec := call(t, h, "POST", "/api/read", `{"transport":"sim://","size":"Auto","module":"transmission"}`, h.token, 202)
	var job struct{ Job string }
	if err := json.Unmarshal(rec.Body.Bytes(), &job); err != nil {
		t.Fatal(err)
	}
	query := "?job=" + url.QueryEscape(job.Job) + "&token=" + url.QueryEscape(h.token)
	sse := call(t, h, "GET", "/api/read/stream"+query, "", "", 200).Body.String()
	if !strings.Contains(sse, "Reading the transmission (TCM)") || !strings.Contains(sse, "Detected flash size: 1310720 bytes") ||
		!strings.Contains(sse, fmt.Sprintf("%x", sha256.Sum256(image))) {
		t.Fatalf("TCM read events: %.400s", sse)
	}
	result := call(t, h, "GET", "/api/read/download"+query, "", "", 200)
	named := regexp.MustCompile(`filename=896650401400_89665-04014-\d{8}-\d{6}\.bin$`)
	if !bytes.Equal(result.Body.Bytes(), image) || !named.MatchString(result.Header().Get("Content-Disposition")) {
		t.Fatalf("TCM dump bytes or name differ: %q", result.Header().Get("Content-Disposition"))
	}
}

func TestIntegrationWriteTheTCM(t *testing.T) {
	h := writeBackend(t)
	target := tcmFixture(t, "89665-04014-")
	withGearbox(h, relabel(target, "89665-04013-"))
	engine := h.virtualImage()
	var check struct {
		OK                        bool
		Kind, Module, Calibration string
	}
	json.Unmarshal(call(t, h, "POST", "/api/write/check", string(target), h.token, 200).Body.Bytes(), &check)
	if !check.OK || check.Kind != "bin" || check.Module != "transmission" || check.Calibration != "89665-04014-" {
		t.Fatalf("check = %+v", check)
	}
	job := startRun(t, h, "/api/write?transport=sim%3A%2F%2F", target)
	if e := waitEvent(t, job, "confirm"); e["module"] != "transmission" || e["from"] != "89665-04013-" || e["calibration"] != "89665-04014-" {
		t.Fatalf("confirm event = %v", e)
	}
	confirmRun(t, h, job, writePhrase)
	if e := waitEvent(t, job, "done"); !strings.Contains(fmt.Sprint(e["msg"]), "read the TCM") {
		t.Fatalf("done event = %v", e)
	}
	if !bytes.Equal(h.gearboxImage(), target) || !bytes.Equal(h.virtualImage(), engine) {
		t.Fatal("the virtual TCM does not hold the target, or the engine changed")
	}
}

// A two-part CUW updates the TCM, then the engine; ?module= applies one part.
func TestIntegrationVirtualCUWUpdatesTCMAndEngine(t *testing.T) {
	tcm, engine := tcmFixture(t, "89665-04014-"), programFixture(t)
	var attachments []firmware.Attachment
	for _, image := range [][]byte{tcm, engine} {
		payload, err := firmware.EncodeCUWPayload(image)
		if err != nil {
			t.Fatal(err)
		}
		attachments = append(attachments, firmware.Attachment{Name: firmware.Calibration(image), Payload: payload})
	}
	manifest := "[Vehicle]\nContactType=P5-CAN\n[CPU01]\nNewCID=896650401400\nCPUType=89\nNumberOfTargets=1\n1_TargetCalibration=896650401300\n" +
		"[CPU02]\nNewCID=8966304B8200\nCPUType=86\nNumberOfTargets=1\n1_TargetCalibration=8966304B8100\n"
	data, err := firmware.BuildCUW(firmware.CUW{Metadata: []byte(manifest), Attachments: attachments})
	if err != nil {
		t.Fatal(err)
	}
	var check struct {
		OK    bool
		Parts []struct{ Module, Calibration string }
	}
	h := writeBackend(t)
	json.Unmarshal(call(t, h, "POST", "/api/write/check", string(data), h.token, 200).Body.Bytes(), &check)
	if !check.OK || len(check.Parts) != 2 || check.Parts[0].Module != "transmission" || check.Parts[1].Calibration != "89663-04B82-" {
		t.Fatalf("check = %+v", check)
	}

	t.Run("both", func(t *testing.T) {
		h := writeBackend(t)
		h.setVirtualImage(relabel(engine, "89663-04B81-"))
		withGearbox(h, relabel(tcm, "89665-04013-"))
		job := startRun(t, h, "/api/write?transport=sim%3A%2F%2F", data)
		e := waitEvent(t, job, "confirm")
		changes, _ := e["changes"].([]event)
		if len(changes) != 2 || changes[0]["module"] != "transmission" || changes[0]["from"] != "89665-04013-" || changes[1]["from"] != "89663-04B81-" {
			t.Fatalf("confirm event = %v", e)
		}
		confirmRun(t, h, job, writePhrase)
		waitEvent(t, job, "done")
		sse := call(t, h, "GET", "/api/write/stream?job="+job.id+"&token="+h.token, "", "", 200).Body.String()
		if a, b := strings.Index(sse, "module_transmission"), strings.Index(sse, "module_engine"); a < 0 || b < a {
			t.Fatal("the TCM must be updated before the engine")
		}
		if !bytes.Equal(h.gearboxImage(), tcm) || !bytes.Equal(h.virtualImage(), engine) {
			t.Fatal("the virtual vehicle does not hold both destinations")
		}
	})
	t.Run("engine only", func(t *testing.T) {
		h := writeBackend(t)
		h.setVirtualImage(relabel(engine, "89663-04B81-"))
		installed := relabel(tcm, "89665-04013-")
		withGearbox(h, installed)
		job := startRun(t, h, "/api/write?transport=sim%3A%2F%2F&module=engine", data)
		if e := waitEvent(t, job, "confirm"); e["module"] != "engine" || len(e["changes"].([]event)) != 1 {
			t.Fatalf("confirm event = %v", e)
		}
		confirmRun(t, h, job, writePhrase)
		waitEvent(t, job, "done")
		if !bytes.Equal(h.gearboxImage(), installed) || !bytes.Equal(h.virtualImage(), engine) {
			t.Fatal("an engine-only update must leave the TCM")
		}
	})
}

// The loader probe on sim:// reads both loaders' maps and leaves the virtual
// vehicle's flash as it was.
func TestProbeLoadersOnTheVirtualVehicle(t *testing.T) {
	h := testBackend()
	tcm := tcmFixture(t, "89665-04014-")
	withGearbox(h, tcm)
	engine := h.virtualImage()
	var out struct {
		Loaders []struct {
			Module, Installed, Loader, MemoryInfo, Error string
			End                                          int
			Transformed                                  bool
		}
	}
	if err := json.Unmarshal(call(t, h, "POST", "/api/probe", `{"transport":"sim://"}`, h.token, 200).Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Loaders) != 2 || out.Loaders[0].Module != "transmission" || out.Loaders[0].MemoryInfo != "00 00 00 13 FF FF 04 9E 01" ||
		out.Loaders[0].Installed != "89665-04014-" || out.Loaders[1].Module != "engine" || out.Loaders[1].End != len(engine)-1 ||
		out.Loaders[1].Error != "" || !out.Loaders[1].Transformed {
		t.Fatalf("probe = %+v", out.Loaders)
	}
	if !bytes.Equal(h.virtualImage(), engine) || !bytes.Equal(h.gearboxImage(), tcm) {
		t.Fatal("the probe must not change the virtual vehicle")
	}
	if lines, _, _ := h.traffic.since(0); len(lines) == 0 {
		t.Fatal("the probe is logged in the CAN logger")
	}
}
