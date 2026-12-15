package webui

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bachajon/YotaFlash/internal/ecu"
	"github.com/bachajon/YotaFlash/internal/firmware"
	"github.com/bachajon/YotaFlash/internal/vecu"
)

// vecuBackend has its own state directory, so saved profiles stay per test.
func vecuBackend(t *testing.T) *backend {
	t.Helper()
	h := writeBackend(t)
	h.profiles = vecu.OpenStore(h.state)
	t.Cleanup(h.listener.Stop)
	return h
}

func profileJSON(t *testing.T, p vecu.Profile, replace string) string {
	t.Helper()
	body, err := json.Marshal(vecuInput{Profile: &p, Replace: replace})
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

type profileList struct {
	Active   string
	Note     string
	Profiles []struct {
		Profile  vecu.Profile
		Builtin  bool
		Identity *vecu.Identity
		Error    string
	}
}

func listProfiles(t *testing.T, h *backend) profileList {
	t.Helper()
	var out profileList
	if err := json.Unmarshal(call(t, h, "GET", "/api/vecu/profiles?token="+h.token, "", "", 200).Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func identifyFields(t *testing.T, h *backend, transport string) map[string]string {
	t.Helper()
	var ids struct {
		Fields []struct{ Name, Value string }
	}
	json.Unmarshal(call(t, h, "POST", "/api/identify", `{"transport":"`+transport+`"}`, h.token, 200).Body.Bytes(), &ids)
	got := map[string]string{}
	for _, f := range ids.Fields {
		got[f.Name] = f.Value
	}
	return got
}

// ownProfile is a saved profile backed by a BIN written at test time.
func ownProfile(t *testing.T, h *backend, image []byte) vecu.Profile {
	t.Helper()
	path := filepath.Join(t.TempDir(), "own.bin")
	if err := os.WriteFile(path, image, 0o600); err != nil {
		t.Fatal(err)
	}
	return vecu.Profile{Name: "Bench mule", VIN: "3TMCZ5ANXKM000002", Hardware: "04L50",
		Modules: vecu.Modules{TCM: true, Gateway: true}, Engine: vecu.Source{Kind: vecu.BIN, Path: path},
		TCM: vecu.Source{Kind: vecu.Synthetic}, Codes: vecu.Codes{Engine: []string{"P0171-00"}}, Write: true}
}

// The page lists, saves, activates and deletes profiles; the active one
// drives sim://'s identification, reads and trouble codes.
func TestVirtualECUProfilesDriveSim(t *testing.T) {
	h := vecuBackend(t)
	list := listProfiles(t, h)
	if list.Active != vecu.DefaultName || len(list.Profiles) != 4 || !list.Profiles[0].Builtin || list.Profiles[0].Identity == nil ||
		list.Profiles[0].Identity.Engine.Calibration != "89663-04B82-" {
		t.Fatalf("list %+v", list)
	}
	if list.Profiles[3].Profile.Name != "Your own BIN" || list.Profiles[3].Error == "" {
		t.Fatalf("the BIN template resolved without a file: %+v", list.Profiles[3])
	}
	image := engineFixture(t, "89663-04B31-")
	mine := ownProfile(t, h, image)
	call(t, h, "POST", "/api/vecu/profile/save", profileJSON(t, vecu.Builtins()[1], ""), h.token, 400) // a built-in name
	bad := mine
	bad.VIN = "nope"
	call(t, h, "POST", "/api/vecu/profile/save", profileJSON(t, bad, ""), h.token, 400)
	call(t, h, "POST", "/api/vecu/profile/save", profileJSON(t, mine, ""), h.token, 200)
	if got := listProfiles(t, h); len(got.Profiles) != 5 || got.Profiles[4].Identity.Engine.Calibration != "89663-04B31-" {
		t.Fatalf("saved profile listed as %+v", got.Profiles[4:])
	}
	call(t, h, "GET", "/api/vecu/profile?name=Bench%20mule&token="+h.token, "", "", 200)
	call(t, h, "GET", "/api/vecu/profile?name=nobody&token="+h.token, "", "", 404)

	call(t, h, "POST", "/api/vecu/profile/activate", `{"name":"Bench mule"}`, h.token, 200)
	got := identifyFields(t, h, "sim://")
	if got["Gateway"] != "Detected" {
		t.Fatalf("saved profile gateway not detected: %v", got)
	}
	if got["VIN"] != mine.VIN || got["Hardware"] != "04L50" || got["Software"] != "8966304B3100_89663-04B31" {
		t.Fatalf("sim:// identifies as %v", got)
	}
	if !bytes.Equal(h.virtualImage(), image) {
		t.Fatal("sim:// does not hold the profile's image")
	}
	var codes struct{ DTCs []struct{ ID string } }
	json.Unmarshal(call(t, h, "POST", "/api/dtc/read", `{"transport":"sim://"}`, h.token, 200).Body.Bytes(), &codes)
	if len(codes.DTCs) != 1 || codes.DTCs[0].ID != "P0171-00" {
		t.Fatalf("codes %+v", codes.DTCs)
	}
	// The choice persists across launches.
	if again := NewHandler(h.host, "").(*backend); again.profiles.Active() == "" {
		t.Fatal("no active profile")
	}
	if active := vecu.OpenStore(h.state).Active(); active != "Bench mule" {
		t.Fatalf("persisted active %q", active)
	}

	// Renaming the active profile keeps it active.
	renamed := mine
	renamed.Name = "Mule"
	call(t, h, "POST", "/api/vecu/profile/save", profileJSON(t, renamed, "Bench mule"), h.token, 200)
	if list := listProfiles(t, h); list.Active != "Mule" || len(list.Profiles) != 5 {
		t.Fatalf("after the rename: active %q, %d profiles", list.Active, len(list.Profiles))
	}
	call(t, h, "POST", "/api/vecu/profile/delete", `{"name":"2020 Tacoma AT"}`, h.token, 400)
	call(t, h, "POST", "/api/vecu/profile/delete", `{"name":"Mule"}`, h.token, 200)
	if got := identifyFields(t, h, "sim://"); got["VIN"] != ecu.DemoIdentity.VIN || got["Hardware"] != "SIM01" {
		t.Fatalf("after deleting the active profile sim:// identifies as %v", got)
	}
	call(t, h, "POST", "/api/vecu/profile/activate", `{"name":"Your own BIN"}`, h.token, 400)
}

// Every Virtual ECU request needs the page's token, and POSTs a matching origin.
func TestVirtualECUTokenAndOrigin(t *testing.T) {
	h := vecuBackend(t)
	for _, path := range []string{"/api/vecu/profiles", "/api/vecu/profile?name=x", "/api/vecu/listener/status",
		"/api/vecu/listener/log?since=0", "/api/vecu/listener/download"} {
		call(t, h, "GET", path, "", "", 403)
		sep := "?"
		if strings.Contains(path, "?") {
			sep = "&"
		}
		call(t, h, "GET", path+sep+"token=wrong", "", "", 403)
	}
	for _, path := range []string{"/api/vecu/profile/save", "/api/vecu/profile/delete", "/api/vecu/profile/activate",
		"/api/vecu/listener/start", "/api/vecu/listener/stop", "/api/vecu/listener/powercycle"} {
		call(t, h, "POST", path, `{}`, "wrong", 403)
		req := httptest.NewRequest("POST", "http://"+h.host+path, strings.NewReader(`{"name":"2020 Tacoma AT"}`))
		req.Header.Set("X-YF-Token", h.token)
		req.Header.Set("Origin", "http://evil.example")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != 403 {
			t.Fatalf("%s with a foreign origin: HTTP %d", path, rec.Code)
		}
	}
	call(t, h, "POST", "/api/vecu/profile/activate", `{"name":`, h.token, 400)
	call(t, h, "GET", "/api/vecu/listener/download?token="+h.token, "", "", 404) // nothing captured yet
	call(t, h, "POST", "/api/vecu/listener/powercycle", "", h.token, 409)
}

// A profile's gateway and write setting carry into sim:// writes.
func TestIntegrationVirtualECUProfileWrites(t *testing.T) {
	h := vecuBackend(t)
	mine := ownProfile(t, h, programFixture(t))
	call(t, h, "POST", "/api/vecu/profile/save", profileJSON(t, mine, ""), h.token, 200)
	call(t, h, "POST", "/api/vecu/profile/activate", `{"name":"Bench mule"}`, h.token, 200)
	target := engineFixture(t, "89663-04B81-")
	job := startRun(t, h, "/api/write?transport=sim%3A%2F%2F&verify=0", target)
	waitEvent(t, job, "confirm")
	confirmRun(t, h, job, writePhrase)
	waitEvent(t, job, "done")
	waitForAdapterRelease(t, h)
	if !bytes.Equal(h.virtualImage(), target) || !h.sim.Gateway {
		t.Fatal("the gateway profile's virtual write did not land")
	}

	mine.Write = false
	call(t, h, "POST", "/api/vecu/profile/save", profileJSON(t, mine, ""), h.token, 200) // re-applies the active profile
	job = startRun(t, h, "/api/write?transport=sim%3A%2F%2F&verify=0", target)
	waitEvent(t, job, "confirm")
	confirmRun(t, h, job, writePhrase)
	if e := waitEvent(t, job, "error"); !strings.Contains(fmt.Sprint(e["msg"]), "7F 31 22") || e["recoverable"] != false {
		t.Fatalf("a profile without the write path: %v", e)
	}
}

func loopbackPort(t *testing.T) int {
	t.Helper()
	socket, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	return socket.Addr().(*net.TCPAddr).Port
}

// The listener serves the active profile to tools: YotaFlash's own J2534 and
// SLCAN clients identify through it, the page polls its capture, and a power
// cycle and the download work.
func TestIntegrationVirtualECUListenerAPI(t *testing.T) {
	h := vecuBackend(t)
	h.open = ecu.Open // the real adapters, so /api/identify reaches the listener over TCP
	port := loopbackPort(t)
	var status vecu.Status
	json.Unmarshal(call(t, h, "POST", "/api/vecu/listener/start", fmt.Sprintf(`{"mode":"j2534","bind":"127.0.0.1","port":%d}`, port), h.token, 200).Body.Bytes(), &status)
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	if !status.Running || status.Addr != addr || len(status.Targets) != 1 || status.Targets[0] != addr || status.Profile != vecu.DefaultName {
		t.Fatalf("status %+v", status)
	}
	call(t, h, "POST", "/api/vecu/listener/start", fmt.Sprintf(`{"bind":"127.0.0.1","port":%d}`, port), h.token, 409)
	call(t, h, "POST", "/api/vecu/profile/activate", `{"name":"Synthetic demo"}`, h.token, 409)

	got := identifyFields(t, h, "j2534://"+addr)
	if got["VIN"] != ecu.DemoIdentity.VIN || got["Software"] != "8966304B8200_89663-04B82" || got["Flash"] != "2048 KB" {
		t.Fatalf("identify through the listener: %v", got)
	}
	link, err := ecu.Open("j2534://" + addr)
	if err != nil {
		t.Fatal(err)
	}
	read, err := ecu.Dump(context.Background(), link, 0x20000, 0x20400, nil)
	link.Close()
	if err != nil || !bytes.Equal(read, h.virtualImage()[0x20000:0x20400]) {
		t.Fatalf("range read through the listener: %v", err)
	}
	var log struct {
		Lines []vecu.Line
		Seq   int
	}
	waitUntil(t, func() bool {
		json.Unmarshal(call(t, h, "GET", "/api/vecu/listener/log?since=0&token="+h.token, "", "", 200).Body.Bytes(), &log)
		return strings.Contains(fmt.Sprint(log.Lines), "tool disconnected") && strings.Count(fmt.Sprint(log.Lines), "tool disconnected") == 2
	})
	text := fmt.Sprint(log.Lines)
	for _, want := range []string{"WiCAN J2534 over TCP on " + addr, `ReadDataByIdentifier F190 = "3TMCZ5AN6LM000001"`, "OBD mode 09 (vehicle information) PID 06 CVN"} {
		if !strings.Contains(text, want) {
			t.Fatalf("capture lacks %q", want)
		}
	}
	var more struct{ Lines []vecu.Line }
	json.Unmarshal(call(t, h, "GET", fmt.Sprintf("/api/vecu/listener/log?since=%d&token=%s", log.Seq, h.token), "", "", 200).Body.Bytes(), &more)
	if len(more.Lines) != 0 {
		t.Fatalf("lines after the last sequence: %+v", more.Lines)
	}
	call(t, h, "POST", "/api/vecu/listener/powercycle", "", h.token, 200)
	call(t, h, "POST", "/api/vecu/listener/stop", "", h.token, 200)
	download := call(t, h, "GET", "/api/vecu/listener/download?token="+h.token, "", "", 200)
	if !strings.Contains(download.Body.String(), "# power cycle: cold boot") || !strings.Contains(download.Header().Get("Content-Disposition"), "yotaflash-virtual-ecu-") {
		t.Fatalf("download %q", download.Header().Get("Content-Disposition"))
	}
	files, _ := filepath.Glob(filepath.Join(h.state, "logs", "capture-*.log"))
	if len(files) != 1 {
		t.Fatalf("capture files %v", files)
	}

	// SLCAN over TCP serves the same vehicle.
	port = loopbackPort(t)
	call(t, h, "POST", "/api/vecu/listener/start", fmt.Sprintf(`{"mode":"slcan","bind":"127.0.0.1","port":%d}`, port), h.token, 200)
	if got := identifyFields(t, h, fmt.Sprintf("tcp://127.0.0.1:%d", port)); got["VIN"] != ecu.DemoIdentity.VIN {
		t.Fatalf("identify over SLCAN: %v", got)
	}
	call(t, h, "POST", "/api/vecu/listener/stop", "", h.token, 200)
	call(t, h, "POST", "/api/vecu/listener/start", `{"mode":"can"}`, h.token, 409)
}

func waitUntil(t *testing.T, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !ok(); {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A write a tool completes on the listener becomes sim://'s flash.
func TestIntegrationListenerWriteReachesSim(t *testing.T) {
	h := vecuBackend(t)
	port := loopbackPort(t)
	call(t, h, "POST", "/api/vecu/listener/start", fmt.Sprintf(`{"bind":"127.0.0.1","port":%d}`, port), h.token, 200)
	target := engineFixture(t, "89663-04B81-")
	bench := h.listener.Bench()
	link := bench.Connect() // in process, so the write runs at simulator speed
	err := ecu.ProgramBIN(context.Background(), link, "virtual", filepath.Join(t.TempDir(), "journal.json"), target, false,
		func(_ firmware.Plan, _ string) error { return nil }, nil, nil)
	link.Close()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(h.virtualImage(), target) {
		t.Fatal("sim:// does not hold what the tool wrote")
	}
	if got := identifyFields(t, h, "sim://"); got["Software"] != "8966304B8100_89663-04B81" {
		t.Fatalf("sim:// after the listener write: %v", got)
	}
}
