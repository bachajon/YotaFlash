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
			if !ok || len(report.Passes) != 1 || report.Passes[0].Last != report.Records-1 || report.Passes[0].Bytes == 0 {
				t.Fatalf("incomplete verify: %+v", ev)
			}
			job.mu.Lock()
			events := append([]event(nil), job.events...)
			job.mu.Unlock()
			for _, e := range events {
				if e["type"] == "confirm" || e["phase"] == "flash_started" || e["phase"] == "header_started" {
					t.Fatalf("dry run entered writer: %+v", e)
				}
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

func TestWritePreverifyDefaultAndOptOut(t *testing.T) {
	for _, q := range []string{"", "&verify=1", "&verify=0"} {
		t.Run(q, func(t *testing.T) {
			h := writeBackend(t)
			image := programFixture(t)
			job := startRun(t, h, "/api/write?transport=sim%3A%2F%2F"+q, image)
			confirmation := waitEvent(t, job, "confirm")
			want := q != "&verify=0"
			if confirmation["dry_checked"] != want {
				t.Fatalf("dry check=%v", confirmation)
			}
			j, _, _ := h.pendingFiles()
			if fileExists(j) {
				t.Fatal("erase journal before hold")
			}
			confirmRun(t, h, job, writePhrase)
			waitEvent(t, job, "done")
			waitForAdapterRelease(t, h)
			s := call(t, h, "GET", "/api/write/stream?job="+job.id+"&token="+h.token, "", "", 200).Body.String()
			verify := strings.Index(s, `"phase":"verifying"`)
			hold := strings.Index(s, `"type":"confirm"`)
			erase := strings.Index(s, `"phase":"header_started"`)
			if want && (verify < 0 || hold < verify || erase < hold) {
				t.Fatal("dry run must finish before hold and erase")
			}
			if !want && verify >= 0 {
				t.Fatal("bypass still verified")
			}
		})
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

func TestBothDryRunOneSessionAndWriteHold(t *testing.T) {
	for _, mode := range []string{"dry only", "cancel after dry", "write after dry"} {
		t.Run(mode, func(t *testing.T) {
			h := writeBackend(t)
			data, engine, tcm := bothDryFixture(t)
			h.setVirtualImage(engine)
			withGearbox(h, tcm)
			suffix := ""
			if mode == "dry only" {
				suffix = "&dry=1"
			}
			job := startRun(t, h, "/api/write?transport=sim%3A%2F%2F"+suffix, data)
			j, _, _ := h.pendingFiles()
			if mode != "dry only" {
				c := waitEvent(t, job, "confirm")
				if c["dry_checked"] != true {
					t.Fatal(c)
				}
				job.mu.Lock()
				checkedBeforeHold := 0
				for _, e := range job.events {
					if e["type"] == "confirm" {
						break
					}
					if e["type"] == "log" && strings.HasPrefix(fmt.Sprint(e["msg"]), "Dry run complete —") {
						checkedBeforeHold++
					}
					if e["phase"] == "flash_started" || e["phase"] == "header_started" {
						t.Error("erase before hold")
					}
				}
				job.mu.Unlock()
				if checkedBeforeHold != 2 {
					t.Errorf("write hold before both dry results: %d", checkedBeforeHold)
				}
				if !bytes.Equal(h.sim.Engine(), engine) || !bytes.Equal(h.sim.Gearbox(), tcm) || fileExists(j) {
					t.Fatal("flash changed before authorization")
				}
				if mode == "cancel after dry" {
					h.confirmFloor = 5 * time.Second
					call(t, h, "POST", "/api/write/confirm?job="+job.id, `{"phrase":"WRITE THE BENCH ECM"}`, h.token, 409)
					call(t, h, "POST", "/api/write/abort?job="+job.id, "", h.token, 200)
					done := waitEvent(t, job, "done")
					if done["cancelled"] != true || !strings.Contains(fmt.Sprint(done["msg"]), "before Read IDs") {
						t.Fatalf("missing post-cancellation power-cycle guidance: %v", done)
					}
				} else {
					confirmRun(t, h, job, writePhrase)
					waitEvent(t, job, "done")
				}
			} else {
				ev := waitEvent(t, job, "done")
				if len(ev["reports"].([]ecu.ThroughputReport)) != 2 {
					t.Fatal(ev)
				}
			}
			job.mu.Lock()
			var comparisons []string
			for _, e := range job.events {
				if e["type"] == "prompt" || e["phase"] == "power_cycle" {
					t.Errorf("unexpected power-cycle prompt: %v", e)
				}
				if e["phase"] == "verifying" && strings.Contains(fmt.Sprint(e["msg"]), "comparing the complete transfer") {
					comparisons = append(comparisons, fmt.Sprint(e["msg"]))
				}
			}
			job.mu.Unlock()
			if len(comparisons) != 2 || !strings.Contains(strings.ToLower(comparisons[0]), "engine") {
				t.Errorf("expected engine then TCM before write, got %v", comparisons)
			}
			waitForAdapterRelease(t, h)
			if !bytes.Equal(h.sim.Engine(), engine) || !bytes.Equal(h.sim.Gearbox(), tcm) {
				t.Fatal("unexpected flash")
			}
			if mode == "dry only" {
				assertNoVerifyJournal(t, h)
			}
		})
	}
}

func TestWiCANFullDryThenHold(t *testing.T) {
	sim := os.Getenv("YOTAFLASH_WICAN_SIM")
	if sim == "" {
		t.Skip("requires Berry simulator")
	}
	for _, mode := range []string{"dry only", "cancel after dry", "write after dry"} {
		t.Run(mode, func(t *testing.T) {
			h := writeBackend(t)
			h.wicanSim = sim
			t.Cleanup(h.closeVirtualWiCAN)
			data, engine, tcm := bothDryFixture(t)
			h.setVirtualImage(engine)
			withGearbox(h, tcm)
			suffix := ""
			if mode == "dry only" {
				suffix = "&dry=1"
			}
			job := startRun(t, h, "/api/write?route=wican&device=virtual"+suffix, data)
			if mode != "dry only" {
				c := waitFor(t, job, "confirm")
				if c["dry_checked"] != true {
					t.Fatal("hold before full dry run")
				}
				if strings.Contains(eventLog(job), "erasing") {
					t.Fatal("erase before hold")
				}
				if mode == "cancel after dry" {
					h.confirmFloor = 5 * time.Second
					call(t, h, "POST", "/api/write/confirm?job="+job.id, `{"phrase":"WRITE THE BENCH ECM"}`, h.token, 409)
					call(t, h, "POST", "/api/write/abort?job="+job.id, "", h.token, 200)
				} else {
					confirmRun(t, h, job, writePhrase)
				}
			}
			waitFor(t, job, "done")
			waitForAdapterRelease(t, h)
			if !bytes.Equal(h.sim.Engine(), engine) || !bytes.Equal(h.sim.Gearbox(), tcm) {
				t.Fatal("unexpected result")
			}
			if mode != "write after dry" && strings.Contains(eventLog(job), "erasing") {
				t.Fatal("dry run erased")
			}
		})
	}
}
