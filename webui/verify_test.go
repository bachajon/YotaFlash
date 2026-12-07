package webui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/bachajon/YotaFlash/internal/ecu"
	"github.com/bachajon/YotaFlash/internal/firmware"
)

func assertNoVerifyJournal(t *testing.T, h *backend) {
	t.Helper()
	j, target, record := h.pendingFiles()
	for _, p := range []string{j, target, record} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("verify staged recovery file %s: %v", p, err)
		}
	}
}

func TestIntegrationHostDryRunPreservesFlashAndCreatesNoJournal(t *testing.T) {
	for _, kind := range []string{"engine BIN", "TCM BIN", "CUW"} {
		t.Run(kind, func(t *testing.T) {
			h := writeBackend(t)
			engine := programFixture(t)
			h.setVirtualImage(engine)
			tcm := tcmFixture(t, "89665-04014-")
			withGearbox(h, tcm)
			image := engine
			if kind == "TCM BIN" {
				image = tcm
			}
			if kind == "CUW" {
				image = cuwFixture(t)
			}
			job := startRun(t, h, "/api/write?transport=sim%3A%2F%2F&dry=1", image)
			ev := waitEvent(t, job, "done")
			waitForAdapterRelease(t, h)
			if !job.dry || ev["dry"] != true {
				t.Fatal("dry status lost")
			}
			report, ok := ev["report"].(ecu.ThroughputReport)
			if !ok || len(report.Passes) != report.Records || len(report.Blocks) != report.Records || report.Passes[len(report.Passes)-1].Last != report.Records-1 || report.Passes[len(report.Passes)-1].Bytes == 0 {
				t.Fatalf("incomplete verify: %+v", ev)
			}
			job.mu.Lock()
			events := append([]event(nil), job.events...)
			job.mu.Unlock()
			blockComplete := false
			for _, e := range events {
				if e["type"] == "confirm" || e["phase"] == "flash_started" || e["phase"] == "header_started" {
					t.Fatalf("dry run entered writer: %+v", e)
				}
				if e["type"] == "block_progress" && e["done"] == e["total"] {
					blockComplete = true
				}
			}
			if !blockComplete {
				t.Fatal("dry run did not publish completed native-block progress")
			}
			if !bytes.Equal(h.sim.Engine(), engine) {
				t.Fatal("engine flash changed")
			}
			if kind == "TCM BIN" && !bytes.Equal(h.sim.Gearbox(), tcm) {
				t.Fatal("TCM flash changed")
			}
			assertNoVerifyJournal(t, h)
			var status struct{ Active struct{ Dry bool } }
			json.Unmarshal(call(t, h, "GET", "/api/write/status?token="+h.token, "", "", 200).Body.Bytes(), &status)
			if !status.Active.Dry {
				t.Fatal("reattach would show a write instead of dry run")
			}
		})
	}
}

func TestHostDryRunMismatchDoesNotProgram(t *testing.T) {
	for _, differentCID := range []bool{true, false} {
		h := writeBackend(t)
		installed := programFixture(t)
		h.setVirtualImage(installed)
		image := bytes.Clone(installed)
		if differentCID {
			image = engineFixture(t, "89663-04B81-")
		} else {
			image[0x40000] ^= 1
			p, _ := firmware.Lookup(image)
			var err error
			image, err = firmware.Fix(image, p)
			if err != nil {
				t.Fatal(err)
			}
		}
		job := startRun(t, h, "/api/write?transport=sim%3A%2F%2F&dry=1", image)
		ev := waitEvent(t, job, "done")
		if !h.adapter.TryLock() {
			t.Fatal("dry-run completion was published before releasing the adapter")
		}
		h.adapter.Unlock()
		waitForAdapterRelease(t, h)
		if ev["recoverable"] != false || ev["dry"] != true {
			t.Fatalf("incorrect failure: %v", ev)
		}
		if !bytes.Equal(h.sim.Engine(), installed) {
			t.Fatal("mismatch changed flash")
		}
		assertNoVerifyJournal(t, h)
	}
}

func TestHostDryRunRefusesBusyPendingAndBadSelection(t *testing.T) {
	h := writeBackend(t)
	image := programFixture(t)
	call(t, h, "POST", "/api/write?transport=sim%3A%2F%2F&dry=typo", string(image), h.token, 400)
	call(t, h, "POST", "/api/write?transport=sim%3A%2F%2F&dry=1&module=transmission", string(image), h.token, 400)
	h.adapter.Lock()
	call(t, h, "POST", "/api/write?transport=sim%3A%2F%2F&dry=1", string(image), h.token, 409)
	h.adapter.Unlock()
	assertNoVerifyJournal(t, h)
	if err := os.MkdirAll(h.pendingDir(), 0700); err != nil {
		t.Fatal(err)
	}
	j, _, record := h.pendingFiles()
	journal := []byte(`{"Phase":"flash_started"}`)
	os.WriteFile(j, journal, 0600)
	os.WriteFile(record, []byte(`{"transport":"sim://"}`), 0600)
	call(t, h, "POST", "/api/write?transport=sim%3A%2F%2F&dry=1", string(image), h.token, 409)
	got, _ := os.ReadFile(j)
	if !bytes.Equal(got, journal) {
		t.Fatal("pending journal changed")
	}
}

func TestHostDryRunRejectsDuplicateCUWParts(t *testing.T) {
	h := writeBackend(t)
	update, err := ecu.CheckCUW(cuwFixture(t))
	if err != nil {
		t.Fatal(err)
	}
	update.Parts = append(update.Parts, update.Parts[0])
	// Exercise the server validation before it opens any transport.
	recorder := httptest.NewRecorder()
	h.startVerify(recorder, "sim://", programFixture(t), &update, "")
	if recorder.Code != 400 || !strings.Contains(recorder.Body.String(), "distinct cores") {
		t.Fatal(recorder.Body.String())
	}
	assertNoVerifyJournal(t, h)
}

func TestWriteIsIndependentAndRejectsCombinedRequests(t *testing.T) {
	for _, query := range []string{"", "&verify=0"} {
		h := writeBackend(t)
		job := startRun(t, h, "/api/write?transport=sim%3A%2F%2F"+query, programFixture(t))
		confirmation := waitEvent(t, job, "confirm")
		if confirmation["dry_checked"] == true {
			t.Fatal("write unexpectedly performed a dry run")
		}
		confirmRun(t, h, job, writePhrase)
		waitEvent(t, job, "done")
		waitForAdapterRelease(t, h)
		stream := call(t, h, "GET", "/api/write/stream?job="+job.id+"&token="+h.token, "", "", 200).Body.String()
		if strings.Contains(stream, `"phase":"verifying"`) || strings.Contains(stream, `"phase":"dry_complete"`) {
			t.Fatal("BIN write ran a comparison")
		}
		if strings.Index(stream, `"type":"confirm"`) > strings.Index(stream, `"phase":"header_started"`) {
			t.Fatal("erase before confirmation")
		}
	}
	for _, route := range []string{"transport=sim%3A%2F%2F", "route=wican&device=virtual"} {
		h := writeBackend(t)
		for _, selection := range []string{"&verify=1", "&verify=1&dry=1"} {
			r := call(t, h, "POST", "/api/write?"+route+selection, string(programFixture(t)), h.token, 400)
			if !strings.Contains(r.Body.String(), "separate actions") {
				t.Fatal(r.Body.String())
			}
			assertNoVerifyJournal(t, h)
		}
	}
}

func bothDryFixture(t *testing.T) ([]byte, []byte, []byte) {
	t.Helper()
	engine := programFixture(t)
	tcm := tcmFixture(t, "89665-04014-")
	var a []firmware.Attachment
	for i, image := range [][]byte{tcm, engine} {
		p, e := firmware.EncodeCUWPayload(image)
		if e != nil {
			t.Fatal(e)
		}
		a = append(a, firmware.Attachment{Name: fmt.Sprintf("part%d", i), Payload: p})
	}
	manifest := "[Vehicle]\nContactType=P5-CAN\n[CPU01]\nNewCID=896650401400\nCPUType=89\nNumberOfTargets=1\n1_TargetCalibration=896650401300\n[CPU02]\nNewCID=8966304B8200\nCPUType=86\nNumberOfTargets=1\n1_TargetCalibration=8966304B8100\n"
	data, e := firmware.BuildCUW(firmware.CUW{Metadata: []byte(manifest), Attachments: a})
	if e != nil {
		t.Fatal(e)
	}
	return data, engine, tcm
}

// Trace the actual outgoing native commands, not just progress labels.
type operationTrace struct {
	*ecu.VirtualProgram
	sent []ecu.Frame
}

func (v *operationTrace) Send(f ecu.Frame) error {
	v.sent = append(v.sent, ecu.Frame{ID: f.ID, Data: bytes.Clone(f.Data)})
	return v.VirtualProgram.Send(f)
}

func TestIndependentCUWDryRunAndWrite(t *testing.T) {
	for _, mode := range []string{"dry", "write", "cancel write"} {
		t.Run(mode, func(t *testing.T) {
			h := writeBackend(t)
			data, engine, tcm := bothDryFixture(t)
			v, err := ecu.NewVirtualProgram(bytes.Clone(engine), engine)
			if err != nil {
				t.Fatal(err)
			}
			if err := v.SetTransmission(bytes.Clone(tcm), tcm); err != nil {
				t.Fatal(err)
			}
			trace := &operationTrace{VirtualProgram: v}
			h.open = func(string) (ecu.Link, error) { return trace, nil }
			route := "/api/write?transport=test-virtual"
			if mode == "dry" {
				route += "&dry=1"
			}
			job := startRun(t, h, route, data)
			if mode != "dry" {
				c := waitEvent(t, job, "confirm")
				if c["dry_checked"] == true {
					t.Fatal("write included a dry run")
				}
				if mode == "cancel write" {
					h.confirmFloor = 5 * time.Second
					call(t, h, "POST", "/api/write/confirm?job="+job.id, `{"phrase":"WRITE THE BENCH ECM"}`, h.token, 409)
					call(t, h, "POST", "/api/write/abort?job="+job.id, "", h.token, 200)
					waitEvent(t, job, "error")
				} else {
					confirmRun(t, h, job, writePhrase)
					waitEvent(t, job, "done")
				}
			} else {
				done := waitEvent(t, job, "done")
				if len(done["reports"].([]ecu.ThroughputReport)) != 2 || !strings.Contains(fmt.Sprint(done["msg"]), "Power-cycle") {
					t.Fatal(done)
				}
			}
			waitForAdapterRelease(t, h)
			erased, compared, closed := map[uint16]int{}, map[uint16]int{}, map[uint16]int{}
			for _, f := range trace.sent {
				if f.ID != 1 && f.ID != 3 || len(f.Data) < 2 {
					continue
				}
				if f.Data[0] == 6 && f.Data[1] == 0x42 {
					erased[f.ID]++
				}
				if f.Data[0] == 6 && f.Data[1] == 0x17 {
					compared[f.ID]++
					if mode == "write" && erased[f.ID] == 0 {
						t.Fatal("write ran pre-erase comparison")
					}
				}
				if f.Data[0] == 1 && f.Data[1] == 0x65 {
					closed[f.ID]++
				}
			}
			for _, id := range []uint16{1, 3} {
				switch mode {
				case "dry":
					wantCompared := len(engine) / firmware.PageSize
					if id == 3 {
						wantCompared = len(tcm) / firmware.PageSize
					}
					if erased[id] != 0 || compared[id] != wantCompared || closed[id] != 1 {
						t.Fatalf("core %d: erase %d compare %d close %d", id, erased[id], compared[id], closed[id])
					}
				case "write":
					if erased[id] != 1 || compared[id] != 1 {
						t.Fatalf("core %d: expected one write and one post-write verify, got %d/%d", id, erased[id], compared[id])
					}
				default:
					if erased[id] != 0 || compared[id] != 0 {
						t.Fatal("cancelled write sent erase/compare")
					}
				}
			}
			if !bytes.Equal(v.Engine(), engine) || !bytes.Equal(v.Gearbox(), tcm) {
				t.Fatal("unexpected flash contents")
			}
			if mode == "dry" {
				assertNoVerifyJournal(t, h)
				job.mu.Lock()
				defer job.mu.Unlock()
				for _, e := range job.events {
					if e["type"] == "confirm" {
						t.Fatal("dry run offered a write")
					}
				}
			}
		})
	}
}

func TestWiCANIndependentDryRunAndWrite(t *testing.T) {
	sim := os.Getenv("YOTAFLASH_WICAN_SIM")
	if sim == "" {
		t.Skip("requires Berry simulator")
	}
	for _, mode := range []string{"dry", "write", "cancel write"} {
		t.Run(mode, func(t *testing.T) {
			h := writeBackend(t)
			h.wicanSim = sim
			t.Cleanup(h.closeVirtualWiCAN)
			data, engine, tcm := bothDryFixture(t)
			h.setVirtualImage(engine)
			withGearbox(h, tcm)
			route := "/api/write?route=wican&device=virtual"
			if mode == "dry" {
				route += "&dry=1"
			}
			job := startRun(t, h, route, data)
			if mode != "dry" {
				c := waitFor(t, job, "confirm")
				if c["dry_checked"] == true || strings.Contains(eventLog(job), "17 verify") {
					t.Fatal("comparison before write hold")
				}
				if mode == "cancel write" {
					h.confirmFloor = 5 * time.Second
					call(t, h, "POST", "/api/write/confirm?job="+job.id, `{"phrase":"WRITE THE BENCH ECM"}`, h.token, 409)
					call(t, h, "POST", "/api/write/abort?job="+job.id, "", h.token, 200)
					waitFor(t, job, "error")
				} else {
					confirmRun(t, h, job, writePhrase)
					waitFor(t, job, "done")
				}
			} else {
				done := waitFor(t, job, "done")
				if !strings.Contains(fmt.Sprint(done["msg"]), "Power-cycle") {
					t.Fatal(done)
				}
				reports, ok := done["reports"].([]ecu.ThroughputReport)
				if !ok || len(reports) != 2 || reports[0].Module != ecu.Engine.Name || reports[1].Module != ecu.Transmission.Name {
					t.Fatalf("detailed WiCAN reports: %#v", done["reports"])
				}
				for _, report := range reports {
					if report.Records == 0 || len(report.Blocks) != report.Records {
						t.Fatalf("incomplete detailed WiCAN report: %+v", report)
					}
					for _, block := range report.Blocks {
						if block.Status != "match" || block.Bytes != firmware.PageSize {
							t.Fatalf("unexpected detailed WiCAN block: %+v", block)
						}
					}
				}
			}
			waitForAdapterRelease(t, h)
			if !bytes.Equal(h.sim.Engine(), engine) || !bytes.Equal(h.sim.Gearbox(), tcm) {
				t.Fatal("unexpected result")
			}
			log := eventLog(job)
			if mode != "write" && strings.Contains(log, "erasing") {
				t.Fatal("non-write action erased")
			}
			if strings.Contains(log, "holding the final loader") || strings.Contains(log, "dry-run-ready") {
				t.Fatal("combined workflow still active")
			}
		})
	}
}
