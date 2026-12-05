package webui

import (
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestDTCReadAndClearOnTheVirtualECM(t *testing.T) {
	h := testBackend()
	var read struct {
		DTCs []struct {
			ID     string
			Status int
			UDS    bool
			OBD    []string
		}
	}
	json.Unmarshal(call(t, h, "POST", "/api/dtc/read", `{"transport":"sim://"}`, h.token, 200).Body.Bytes(), &read)
	if len(read.DTCs) < 26 || read.DTCs[0].ID != "P2120-14" || read.DTCs[0].Status != 0xaf || !read.DTCs[0].UDS {
		t.Fatalf("read = %+v", read.DTCs[:min(3, len(read.DTCs))])
	}
	rec := call(t, h, "POST", "/api/dtc/clear", `{"transport":"sim://","codes":["P2120-14"]}`, h.token, 502)
	if !strings.Contains(rec.Body.String(), "cannot clear individual codes") {
		t.Fatalf("individual clear: %s", rec.Body.String())
	}
	call(t, h, "POST", "/api/dtc/clear", `{"transport":"sim://","codes":["nonsense"]}`, h.token, 400)
	call(t, h, "POST", "/api/dtc/clear", `{"transport":"sim://"}`, h.token, 400)
	if rec := call(t, h, "POST", "/api/dtc/clear", `{"transport":"sim://","all":true}`, h.token, 200); !strings.Contains(rec.Body.String(), `"OBD 04, engine and transmission"`) {
		t.Fatalf("clear all: %s", rec.Body.String())
	}
	json.Unmarshal(call(t, h, "POST", "/api/dtc/read", `{"transport":"sim://"}`, h.token, 200).Body.Bytes(), &read)
	if len(read.DTCs) != 4 {
		t.Fatalf("a clear must last until the next read, leaving the permanent codes: %+v", read.DTCs)
	}
}

func TestConsoleTargetsAndLogDownload(t *testing.T) {
	h := testBackend()
	gearbox := hex.EncodeToString([]byte("896650410100")) // the gearbox core's calibration
	for target, want := range map[string]string{"": "62f181", "engine": "62f181", "transmission": gearbox} {
		body := `{"transport":"sim://","hex":"22 F1 81","target":"` + target + `"}`
		rec := call(t, h, "POST", "/api/send", body, h.token, 200)
		if !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("%q: %s", target, rec.Body.String())
		}
	}
	call(t, h, "POST", "/api/send", `{"transport":"sim://","hex":"04","target":"obd"}`, h.token, 400) // mode 04 clears codes
	if rec := call(t, h, "POST", "/api/send", `{"transport":"sim://","hex":"01 00","target":"obd"}`, h.token, 200); !strings.Contains(rec.Body.String(), "4100") {
		t.Fatalf("OBD 01 00: %s", rec.Body.String())
	}
	log := call(t, h, "GET", "/api/traffic/log?token="+h.token, "", "", 200)
	if !regexp.MustCompile(`(?m)^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d\.\d{3}  TX 701  22 F1 81$`).MatchString(log.Body.String()) ||
		!strings.Contains(log.Header().Get("Content-Disposition"), "yotaflash-can-") {
		t.Fatalf("log download:\n%s", log.Body.String())
	}
	call(t, h, "GET", "/api/traffic/log?token=wrong", "", "", 403)
}

func TestBusMonitorOnTheVirtualECM(t *testing.T) {
	h := testBackend()
	call(t, h, "POST", "/api/monitor/start", `{"transport":"sim://"}`, h.token, 200)
	defer h.stopMonitor()
	call(t, h, "POST", "/api/monitor/start", `{"transport":"sim://"}`, h.token, 409)
	if rec := call(t, h, "POST", "/api/identify", `{"transport":"sim://"}`, h.token, 409); !strings.Contains(rec.Body.String(), "bus monitor") {
		t.Fatalf("identify during the monitor: %s", rec.Body.String())
	}
	if rec := call(t, h, "POST", "/api/send", `{"transport":"sim://","hex":"3E 00"}`, h.token, 409); !strings.Contains(rec.Body.String(), "read-only while a bus monitor runs") {
		t.Fatalf("send during the monitor: %s", rec.Body.String())
	}
	var poll struct {
		Running bool
		Total   int
		IDs     []struct {
			ID    string
			Count int
		}
		Frames []struct{ ID, Data string }
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && len(poll.IDs) < 5 {
		json.Unmarshal(call(t, h, "GET", "/api/monitor?since=0&token="+h.token, "", "", 200).Body.Bytes(), &poll)
		time.Sleep(50 * time.Millisecond)
	}
	if !poll.Running || len(poll.IDs) != 5 || poll.IDs[0].ID != "0EE" || len(poll.Frames) == 0 {
		t.Fatalf("poll = running %v, %d IDs, %d frames", poll.Running, len(poll.IDs), len(poll.Frames))
	}
	dump := call(t, h, "GET", "/api/monitor/log?token="+h.token, "", "", 200).Body.String()
	if !regexp.MustCompile(`(?m)^\(\d+\.\d{6}\) can0 1C4#[0-9A-F]{16}$`).MatchString(dump) {
		t.Fatalf("candump log:\n%s", dump[:min(300, len(dump))])
	}
	call(t, h, "POST", "/api/monitor/stop", "", h.token, 200)
	json.Unmarshal(call(t, h, "GET", "/api/monitor?since=0&token="+h.token, "", "", 200).Body.Bytes(), &poll)
	if poll.Running {
		t.Fatal("monitor still running after stop")
	}
	call(t, h, "POST", "/api/identify", `{"transport":"sim://"}`, h.token, 200) // the adapter is free again
}
