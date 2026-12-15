package webui

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bachajon/YotaFlash/internal/ecu"
	"github.com/bachajon/YotaFlash/internal/vehicle"
)

func call(t *testing.T, h *backend, method, path, body, token string, status int) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "http://"+h.host+path, strings.NewReader(body))
	req.Header.Set("X-YF-Token", token)
	ctx, cancel := context.WithTimeout(req.Context(), 5*time.Second)
	defer cancel()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req.WithContext(ctx))
	if rec.Code != status {
		t.Fatalf("%s %s: HTTP %d, want %d, body %.200s", method, path, rec.Code, status, rec.Body.Bytes())
	}
	return rec
}

func testBackend() *backend {
	h := NewHandler("127.0.0.1:8765", "sim://").(*backend)
	h.simPacing = false
	return h
}

func startVirtualRead(t *testing.T, h *backend) string {
	t.Helper()
	rec := call(t, h, "POST", "/api/read", `{"transport":"sim://","size":"Auto"}`, h.token, 202)
	var job struct{ Job string }
	if err := json.Unmarshal(rec.Body.Bytes(), &job); err != nil || job.Job == "" {
		t.Fatalf("read job: %v, %s", err, rec.Body.Bytes())
	}
	return "?job=" + url.QueryEscape(job.Job) + "&token=" + url.QueryEscape(h.token)
}

func TestIntegrationVirtualBrowserWorkflow(t *testing.T) {
	h := testBackend()
	page := call(t, h, "GET", "/", "", "", 200).Body.String()
	if !strings.Contains(page, h.token) || strings.Contains(page, "{{TOKEN}}") {
		t.Fatal("page token missing")
	}
	call(t, h, "GET", "/static/app.js", "", "", 200)
	legal := call(t, h, "GET", "/static/legal.txt", "", "", 200).Body.String()
	if !strings.Contains(legal, "YotaFlash Noncommercial License 1.0") || !strings.Contains(legal, "bachajon@protonmail.com") {
		t.Fatal("embedded license or commercial contact missing")
	}
	call(t, h, "POST", "/api/selftest", "", "", 403)
	call(t, h, "POST", "/api/read", `{"size":"bogus"}`, h.token, 400)
	var ids struct {
		Fields []struct{ Name, Value, Source string }
	}
	json.Unmarshal(call(t, h, "POST", "/api/identify", `{"transport":"sim://"}`, h.token, 200).Body.Bytes(), &ids)
	got := map[string]string{}
	var order []string
	for _, f := range ids.Fields {
		got[f.Name] = f.Value
		order = append(order, f.Name)
	}
	flash := virtualFlash()
	cvn := fmt.Sprintf("%02X%02X%02X%02X", flash[0x3087], flash[0x3086], flash[0x3085], flash[0x3084])
	if got["VIN"] != "3TMCZ5AN6LM000001" || got["Software"] != "8966304B8200_89663-04B82" || got["Hardware"] != "SIM01" ||
		got["CVN"] != cvn || got["Flash"] != "2048 KB" || got["Read lock"] != "Unlocked" || got["Gateway"] != "Not detected" || strings.Join(order, ",") != "VIN,Software,Hardware,CVN,Flash,Gateway,Read lock" {
		t.Fatalf("identification = %+v", ids.Fields)
	}
	call(t, h, "POST", "/api/send", `{"transport":"sim://","hex":"10 02"}`, h.token, 400)
	query := startVirtualRead(t, h)
	sse := call(t, h, "GET", "/api/read/stream"+query, "", "", 200).Body.String()
	image := virtualFlash()
	if !strings.Contains(sse, "Detected flash size: 2097152 bytes") || !strings.Contains(sse, `"type":"progress"`) || !strings.Contains(sse, `"type":"done"`) ||
		!strings.Contains(sse, fmt.Sprintf("%x", sha256.Sum256(image))) {
		t.Fatal("missing progress or verified completion")
	}
	result := call(t, h, "GET", "/api/read/download"+query, "", "", 200)
	named := regexp.MustCompile(`filename=8966304B8200_89663-04B82-\d{8}-\d{6}\.bin$`)
	if !bytes.Equal(result.Body.Bytes(), image) || !named.MatchString(result.Header().Get("Content-Disposition")) {
		t.Fatalf("download bytes or filename differ: %q", result.Header().Get("Content-Disposition"))
	}
}

func TestDevicesListAndProbe(t *testing.T) {
	h := testBackend()
	h.devices = func() []ecu.Device {
		return []ecu.Device{{Transport: "serial:///dev/cu.usbmodem1101", Kind: "usb", Name: "cu.usbmodem1101"},
			{Transport: "j2534dll://WiCAN%20J2534", Kind: "j2534", Name: "WiCAN J2534"}}
	}
	probed := 0
	h.probe = func() []ecu.Device {
		probed++
		return []ecu.Device{{Transport: "serial:///dev/cu.usbmodem1101", Kind: "usb", Name: "cu.usbmodem1101", Probe: "slcan", Detail: "SLCAN 1013"}}
	}
	call(t, h, "GET", "/api/devices", "", "", 403)
	var out struct {
		Devices []ecu.Device
		J2534   bool
	}
	json.Unmarshal(call(t, h, "GET", "/api/devices?token="+h.token, "", "", 200).Body.Bytes(), &out)
	if len(out.Devices) != 2 || out.Devices[0].Transport != "serial:///dev/cu.usbmodem1101" || out.Devices[1].Kind != "j2534" || probed != 0 {
		t.Fatalf("listing must not probe: %+v, probed %d", out, probed)
	}
	// The probe opens ports: POST only, token-gated, and never during an ECU operation.
	call(t, h, "GET", "/api/devices/probe?token="+h.token, "", "", 404)
	call(t, h, "POST", "/api/devices/probe", "", "wrong", 403)
	json.Unmarshal(call(t, h, "POST", "/api/devices/probe", "", h.token, 200).Body.Bytes(), &out)
	if probed != 1 || out.Devices[0].Probe != "slcan" {
		t.Fatalf("probe = %+v, probed %d", out, probed)
	}
	h.adapter.Lock()
	call(t, h, "POST", "/api/devices/probe", "", h.token, 409)
	h.adapter.Unlock()
	if probed != 1 {
		t.Fatal("probed during an ECU operation")
	}
	h.devices = func() []ecu.Device { return nil }
	if body := call(t, h, "GET", "/api/devices?token="+h.token, "", "", 200).Body.String(); !strings.Contains(body, `"devices":[]`) {
		t.Fatalf("no devices must be an empty list: %s", body)
	}
}

// Dumps are named like PCMflash's reads: 8966304B3100_89663-04B31-20261107-154003.bin.
func TestDumpNameMatchesPCMflash(t *testing.T) {
	truck, _ := hex.DecodeString("62f1810138393636333034423331303000") // the 04B31 truck's DID F181 reply
	image := make([]byte, 0x2000)
	copy(image[0x100c:], "89663-04B31-     ")
	at := time.Date(2026, 11, 7, 15, 40, 3, 0, time.Local)
	if got := dumpName(parseCalibrationIDs(truck), partNumber(image), at); got != "8966304B3100_89663-04B31-20261107-154003.bin" {
		t.Fatalf("name = %q", got)
	}
	if got := dumpName("", partNumber(image[:100]), at); got != "ecu_dump-20261107-154003.bin" {
		t.Fatalf("fallback name = %q", got)
	}
	copy(image[0x100c:], "89663/../x\x00     ")
	if got := partNumber(image); got != "" {
		t.Fatalf("unsafe part number %q", got)
	}
}

func TestIntegrationBusyAndCancelledRead(t *testing.T) {
	h := testBackend()
	ready, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	releaseOpen := func() { once.Do(func() { close(release) }) }
	defer releaseOpen()
	h.open = func(string) (ecu.Link, error) {
		close(ready)
		<-release
		return ecu.NewVirtual(ecu.VirtualFlashImage(0x200000)), nil
	}
	query := startVirtualRead(t, h)
	select {
	case <-ready:
	case <-time.After(time.Second):
		t.Fatal("read did not start")
	}
	call(t, h, "POST", "/api/identify", `{"transport":"sim://"}`, h.token, 409)
	call(t, h, "POST", "/api/read", `{"transport":"sim://","size":"Auto"}`, h.token, 409)
	call(t, h, "GET", "/api/read/download"+query, "", "", 409)
	call(t, h, "POST", "/api/read/cancel"+query, "", h.token, 200)
	releaseOpen()
	rec := call(t, h, "GET", "/api/read/stream"+query, "", "", 200)
	data, _ := io.ReadAll(rec.Body)
	if !strings.Contains(string(data), `"type":"cancelled"`) {
		t.Fatalf("missing cancellation: %s", data)
	}
	call(t, h, "GET", "/api/read/download"+query, "", "", 409)
}

func TestHostAndOrigin(t *testing.T) {
	h := testBackend()
	for _, host := range []string{"example.org", "localhost:8765"} {
		req := httptest.NewRequest(http.MethodGet, "http://"+host+"/", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != 403 || strings.Contains(rec.Body.String(), h.token) {
			t.Fatalf("bad Host accepted: %s", host)
		}
	}
	req := httptest.NewRequest(http.MethodPost, "http://"+h.host+"/api/selftest", nil)
	req.Header.Set("Origin", "https://example.org")
	req.Header.Set("X-YF-Token", h.token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Fatal("cross-origin request accepted")
	}
}

// Progress reports arrive per block; the first, the last and one per interval are shown.
func TestThrottleShowsFirstLastAndSpaced(t *testing.T) {
	var shown throttle
	if !shown.due(250, 2000) || shown.due(500, 2000) || !shown.due(2000, 2000) {
		t.Fatal("throttle must show the first and last reports and drop one inside the interval")
	}
	shown.last = time.Now().Add(-progressEvery)
	if !shown.due(750, 2000) {
		t.Fatal("throttle must show a report once the interval has passed")
	}
}

// Read IDs also decodes the vehicle from the VIN and calibration, offline.
func TestIdentifyDecodesTheVehicle(t *testing.T) {
	h := testBackend()
	var out struct {
		Vehicle struct {
			Year                                  int
			Make, Model, Generation, Country, VIN string
			Valid                                 bool
			Image                                 string
		}
	}
	json.Unmarshal(call(t, h, "POST", "/api/identify", `{"transport":"sim://"}`, h.token, 200).Body.Bytes(), &out)
	v := out.Vehicle
	if v.Year != 2020 || v.Make != "Toyota" || v.Model != "Tacoma" || v.Country != "Mexico" || !v.Valid ||
		v.Generation != "third generation (2016–2023)" || v.VIN != "3TMCZ5AN6LM000001" {
		t.Fatalf("vehicle = %+v", v)
	}
	if _, err := assets.Open("static/vehicles/tacoma-2020-2023.webp"); (err == nil) != (v.Image != "") {
		t.Fatalf("image %q must be offered exactly when it is bundled", v.Image)
	}
	call(t, h, "GET", "/static/vehicles/missing.webp", "", "", 404)
	if rec := call(t, h, "GET", "/static/vehicles/tacoma-2016-2019.webp", "", "", 200); rec.Header().Get("Content-Type") != "image/webp" {
		t.Fatalf("picture content type %q", rec.Header().Get("Content-Type"))
	}
	call(t, h, "GET", "/static/vehicles/../index.html", "", "", 404)
}

// Every picture the decoder can name is bundled, and nothing else is.
func TestVehiclePicturesAreBundled(t *testing.T) {
	entries, err := assets.ReadDir("static/vehicles")
	if err != nil {
		t.Fatal(err)
	}
	var bundled []string
	for _, e := range entries {
		bundled = append(bundled, strings.TrimSuffix(e.Name(), ".webp"))
	}
	if strings.Join(bundled, ",") != strings.Join(vehicle.Images(), ",") {
		t.Fatalf("bundled %v\nnamed   %v", bundled, vehicle.Images())
	}
}
