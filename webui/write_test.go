package webui

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bachajon/YotaFlash/internal/ecu"
	"github.com/bachajon/YotaFlash/internal/firmware"
)

// programFixture is a checksum-correct 2 MiB 04B82 image, built like the ecu tests'.
func programFixture(t *testing.T) []byte {
	t.Helper()
	return engineFixture(t, "89663-04B82-")
}

// engineFixture is a checksum-correct 2 MiB engine image of a calibration.
func engineFixture(t *testing.T, calibration string) []byte {
	t.Helper()
	image := make([]byte, 0x200000)
	copy(image[0x1000:], ecu.VirtualMetadata(calibration))
	copy(image[len(image)-36:], image[0x1000:0x1024])
	copy(image[0x40000:], ecu.VirtualImage(4096))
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

func writeBackend(t *testing.T) *backend {
	h := testBackend()
	h.state = t.TempDir()
	h.confirmFloor = 0 // tests answer at once; TestConfirmationNeedsTheHold covers the floor
	return h
}

func startRun(t *testing.T, h *backend, path string, body []byte) *writeJob {
	t.Helper()
	rec := call(t, h, "POST", path, string(body), h.token, 202)
	var out struct{ Job string }
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	job := h.findWrite(out.Job)
	if job == nil {
		t.Fatalf("job %q not registered", out.Job)
	}
	return job
}

// waitEvent returns the first event of the given type, waiting up to 5 s.
func waitEvent(t *testing.T, job *writeJob, kind string) event {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		job.mu.Lock()
		events := append([]event(nil), job.events...)
		changes := job.changes
		job.mu.Unlock()
		for _, e := range events {
			if e["type"] == kind {
				return e
			}
		}
		select {
		case <-changes:
		case <-deadline:
			t.Fatalf("no %q event; got %v", kind, events)
		}
	}
}

// A terminal event can arrive while the worker is still closing the adapter.
// Wait for it to release the lock before starting the next operation.
func waitForAdapterRelease(t *testing.T, h *backend) {
	t.Helper()
	waitUntil(t, h.adapter.TryLock)
	h.adapter.Unlock()
}

func confirmRun(t *testing.T, h *backend, job *writeJob, phrase string) {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"phrase": phrase})
	call(t, h, "POST", "/api/write/confirm?job="+job.id, string(body), h.token, 200)
}

// status reads the write status; active is a running write (an ended one is
// listed too until a stream sends its end, for a reloaded page).
func status(t *testing.T, h *backend) (pending *pendingWrite, active bool) {
	t.Helper()
	rec := call(t, h, "GET", "/api/write/status?token="+h.token, "", "", 200)
	var out struct {
		Pending *pendingWrite
		Active  *struct {
			Job  string
			Done bool
		}
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out.Pending, out.Active != nil && !out.Active.Done
}

// A write that ended while no page watched is listed for a reloaded page
// until a stream sends its end.
func TestWriteStatusListsAnUnseenEnd(t *testing.T) {
	h := writeBackend(t)
	image := programFixture(t)
	job := startRun(t, h, "/api/write?transport=sim%3A%2F%2F&verify=0", image)
	waitEvent(t, job, "confirm")
	call(t, h, "POST", "/api/write/abort?job="+job.id, "", h.token, 200)
	waitEvent(t, job, "error")
	listed := func() (id string, done bool) {
		var out struct {
			Active *struct {
				Job  string
				Done bool
			}
		}
		json.Unmarshal(call(t, h, "GET", "/api/write/status?token="+h.token, "", "", 200).Body.Bytes(), &out)
		if out.Active == nil {
			return "", false
		}
		return out.Active.Job, out.Active.Done
	}
	if id, done := listed(); id != job.id || !done {
		t.Fatalf("an unseen end: %q %v", id, done)
	}
	call(t, h, "GET", "/api/write/stream?job="+job.id+"&token="+h.token, "", "", 200)
	if id, _ := listed(); id != "" {
		t.Fatalf("listed after a stream sent its end: %q", id)
	}
}

func TestWriteCheckReportsReadiness(t *testing.T) {
	h := writeBackend(t)
	image := programFixture(t)
	var ok struct {
		OK          bool
		Calibration string
		Adler32     string `json:"stored_adler32"`
		CVN         *string
		Error       string
	}
	json.Unmarshal(call(t, h, "POST", "/api/write/check", string(image), h.token, 200).Body.Bytes(), &ok)
	stored, _ := firmware.StoredAdler32(image)
	if !ok.OK || ok.Calibration != "89663-04B82-" || ok.Adler32 != stored || ok.CVN != nil {
		t.Fatalf("valid image rejected: %+v", ok)
	}
	broken := append([]byte(nil), image...)
	broken[0x50000] ^= 1
	for name, img := range map[string][]byte{"checksum": broken, "short": image[:4096]} {
		var bad struct {
			OK    bool
			Error string
		}
		json.Unmarshal(call(t, h, "POST", "/api/write/check", string(img), h.token, 200).Body.Bytes(), &bad)
		if bad.OK || bad.Error == "" {
			t.Fatalf("%s image accepted: %+v", name, bad)
		}
	}
	call(t, h, "POST", "/api/write/check", "", h.token, 400)
	call(t, h, "POST", "/api/write/check", string(image), "wrong", 403)
}

func TestIntegrationWriteRejectsWrongPhraseAndAbort(t *testing.T) {
	h := writeBackend(t)
	image := programFixture(t)
	for _, abort := range []bool{false, true} {
		job := startRun(t, h, "/api/write?transport=sim%3A%2F%2F&verify=0", image)
		e := waitEvent(t, job, "confirm")
		if e["phrase"] != writePhrase || e["calibration"] != "89663-04B82-" {
			t.Fatalf("confirm event = %v", e)
		}
		// The adapter stays held while the run waits for the user, and the run is
		// reported active so a reloaded page can reattach to it.
		call(t, h, "POST", "/api/identify", `{"transport":"sim://"}`, h.token, 409)
		if _, active := status(t, h); !active {
			t.Fatal("a run awaiting confirmation must be reported active")
		}
		if abort {
			call(t, h, "POST", "/api/write/abort?job="+job.id, "", h.token, 200)
		} else {
			confirmRun(t, h, job, strings.ToLower(writePhrase)) // the server compares exactly
		}
		e = waitEvent(t, job, "error")
		if e["recoverable"] != false {
			t.Fatalf("a run stopped before erase must not be recoverable: %v", e)
		}
		waitForAdapterRelease(t, h)
		call(t, h, "POST", "/api/write/confirm?job="+job.id, `{"phrase":"x"}`, h.token, 409)
		if pending, active := status(t, h); pending != nil || active {
			t.Fatalf("stale state after a declined run: %+v %v", pending, active)
		}
		if _, target, _ := h.pendingFiles(); fileExists(target) {
			t.Fatal("staged target left behind after a declined run")
		}
	}
	call(t, h, "POST", "/api/identify", `{"transport":"sim://"}`, h.token, 200)
}

func TestWriteRefusedWhileAdapterBusy(t *testing.T) {
	h := writeBackend(t)
	h.adapter.Lock()
	defer h.adapter.Unlock()
	call(t, h, "POST", "/api/write?transport=sim%3A%2F%2F&verify=0", string(programFixture(t)), h.token, 409)
	call(t, h, "POST", "/api/recover", "", h.token, 409)
}

func TestIntegrationVirtualWrite(t *testing.T) {
	h := writeBackend(t)
	job := startRun(t, h, "/api/write?transport=sim%3A%2F%2F&verify=0", programFixture(t))
	waitEvent(t, job, "confirm")
	confirmRun(t, h, job, writePhrase)
	waitEvent(t, job, "done")
	sse := call(t, h, "GET", "/api/write/stream?job="+job.id+"&token="+h.token, "", "", 200).Body.String()
	order := []string{"preflight", "confirm", "arming", "header_started", "flash_started", `"type":"progress"`,
		`"done":2097152,"pct":100`, "flash_committed", "finalizing", `"type":"done"`}
	at := 0
	for _, want := range order {
		i := strings.Index(sse[at:], want)
		if i < 0 {
			t.Fatalf("missing %q after offset %d in stream:\n%s", want, at, sse[:min(len(sse), 4000)])
		}
		at += i
	}
	if pending, active := status(t, h); pending != nil || active {
		t.Fatalf("state after a completed write: %+v %v", pending, active)
	}
	journal, target, record := h.pendingFiles()
	for _, path := range []string{journal, target, record} {
		if fileExists(path) {
			t.Fatalf("%s left behind after a completed write", path)
		}
	}
}

// A running write has a journal on disk but is not interrupted: status reports
// it active, with nothing pending, so a reloaded page reattaches and shows no
// recovery banner.
func TestStatusDuringAWriteIsActiveNotPending(t *testing.T) {
	h := writeBackend(t)
	held, release := make(chan struct{}), make(chan struct{})
	h.phaseHook = func(job *writeJob, phase string) {
		if phase == "flash_committed" {
			close(held)
			<-release
		}
	}
	job := startRun(t, h, "/api/write?transport=sim%3A%2F%2F&verify=0", programFixture(t))
	waitEvent(t, job, "confirm")
	confirmRun(t, h, job, writePhrase)
	<-held
	if journal, _, _ := h.pendingFiles(); !fileExists(journal) {
		t.Fatal("the journal must exist mid-write")
	}
	pending, active := status(t, h)
	close(release)
	if pending != nil || !active {
		t.Fatalf("mid-write status: pending %+v, active %v", pending, active)
	}
	waitEvent(t, job, "done")
}

func TestIntegrationInterruptedWriteRecovers(t *testing.T) {
	h := writeBackend(t)
	image := programFixture(t)
	// Simulate a pulled cable the moment the journal says flash programming began.
	h.phaseHook = func(job *writeJob, phase string) {
		if phase == "flash_started" && !job.recover {
			job.cancel()
		}
	}
	job := startRun(t, h, "/api/write?transport=sim%3A%2F%2F&verify=0", image)
	waitEvent(t, job, "confirm")
	confirmRun(t, h, job, writePhrase)
	if e := waitEvent(t, job, "error"); e["recoverable"] != true {
		t.Fatalf("interruption after the journal must be recoverable: %v", e)
	}
	waitForAdapterRelease(t, h)
	pending, _ := status(t, h)
	if pending == nil || pending.Transport != "sim://" || pending.Calibration != "89663-04B82-" || pending.Phase != "flash_started" {
		t.Fatalf("pending = %+v", pending)
	}
	call(t, h, "POST", "/api/write?transport=sim%3A%2F%2F&verify=0", string(image), h.token, 409)

	recovery := startRun(t, h, "/api/recover", nil)
	if e := waitEvent(t, recovery, "confirm"); e["phrase"] != recoverPhrase || e["recover"] != true {
		t.Fatalf("recovery confirm event = %v", e)
	}
	confirmRun(t, h, recovery, recoverPhrase)
	waitEvent(t, recovery, "done")
	if pending, active := status(t, h); pending != nil || active {
		t.Fatalf("state after recovery: %+v %v", pending, active)
	}
	call(t, h, "POST", "/api/recover", "", h.token, 409)
}

// The server refuses a confirmation that arrives before the hold could finish;
// an abort needs no hold.
func TestConfirmationNeedsTheHold(t *testing.T) {
	h := writeBackend(t)
	h.confirmFloor = 300 * time.Millisecond
	job := startRun(t, h, "/api/write?transport=sim%3A%2F%2F&verify=0", programFixture(t))
	waitEvent(t, job, "confirm")
	early := call(t, h, "POST", "/api/write/confirm?job="+job.id, `{"phrase":"`+writePhrase+`"}`, h.token, 409)
	if !strings.Contains(early.Body.String(), "hold") {
		t.Fatalf("early confirmation: %s", early.Body.String())
	}
	time.Sleep(350 * time.Millisecond)
	confirmRun(t, h, job, writePhrase)
	waitEvent(t, job, "done")

	waitForAdapterRelease(t, h)
	job = startRun(t, h, "/api/write?transport=sim%3A%2F%2F&verify=0", programFixture(t))
	waitEvent(t, job, "confirm")
	call(t, h, "POST", "/api/write/abort?job="+job.id, "", h.token, 200)
	if e := waitEvent(t, job, "error"); e["recoverable"] != false {
		t.Fatalf("abort = %v", e)
	}
}

// The virtual bench ECM accepts its own dump, and a readback shows what was written.
func TestIntegrationVirtualDumpWritesBackAndReadsBack(t *testing.T) {
	h := writeBackend(t)
	readBack := func() []byte {
		t.Helper()
		query := startVirtualRead(t, h)
		call(t, h, "GET", "/api/read/stream"+query, "", "", 200)
		return call(t, h, "GET", "/api/read/download"+query, "", "", 200).Body.Bytes()
	}
	dump := readBack()
	var check struct {
		OK          bool
		Calibration string
		Error       string
	}
	json.Unmarshal(call(t, h, "POST", "/api/write/check", string(dump), h.token, 200).Body.Bytes(), &check)
	if !check.OK || check.Calibration != "89663-04B82-" {
		t.Fatalf("the virtual ECM's own dump must be writable: %+v", check)
	}
	for _, image := range [][]byte{dump, programFixture(t)} {
		waitForAdapterRelease(t, h)
		job := startRun(t, h, "/api/write?transport=sim%3A%2F%2F&verify=0", image)
		waitEvent(t, job, "confirm")
		confirmRun(t, h, job, writePhrase)
		waitEvent(t, job, "done")
		waitForAdapterRelease(t, h)
		if got := readBack(); !bytes.Equal(got, image) {
			t.Fatal("readback differs from the image just written")
		}
	}
}

func TestCheckShowsUnprintableCalibrationSafely(t *testing.T) {
	h := writeBackend(t)
	image := ecu.VirtualFlashImage(0x200000) // calibration field ends in fixture bytes
	var check struct {
		OK          bool
		Calibration string
		Error       string
	}
	json.Unmarshal(call(t, h, "POST", "/api/write/check", string(image), h.token, 200).Body.Bytes(), &check)
	for _, s := range []string{check.Calibration, check.Error} {
		for _, c := range []byte(s) {
			if c < 0x20 || c > 0x7e {
				t.Fatalf("unprintable byte %#x in %q", c, s)
			}
		}
	}
	if check.OK || !strings.HasPrefix(check.Calibration, "89663-SIM00-") {
		t.Fatalf("check = %+v", check)
	}
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return !errors.Is(err, os.ErrNotExist)
}

// cuwFixture packs programFixture into a CUW that updates 04B80 and 04B81.
func cuwFixture(t *testing.T) []byte {
	t.Helper()
	payload, err := firmware.EncodeCUWPayload(programFixture(t))
	if err != nil {
		t.Fatal(err)
	}
	manifest := "[Vehicle]\nContactType=P5-CAN\n[CPU01]\nNewCID=8966304B8200\nCPUType=86\nNumberOfTargets=2\n" +
		"1_TargetCalibration=8966304B8000\n2_TargetCalibration=8966304B8100\n"
	data, err := firmware.BuildCUW(firmware.CUW{Metadata: []byte(manifest), Attachments: []firmware.Attachment{{Name: "engine", Payload: payload}}})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestIntegrationVirtualCUWUpdate(t *testing.T) {
	h := writeBackend(t)
	data := cuwFixture(t)
	var check struct {
		OK    bool
		Kind  string
		Parts []struct {
			Module, Calibration string
			Sources             []string
		}
	}
	json.Unmarshal(call(t, h, "POST", "/api/write/check", string(data), h.token, 200).Body.Bytes(), &check)
	if !check.OK || check.Kind != "cuw" || len(check.Parts) != 1 || check.Parts[0].Module != "engine" ||
		check.Parts[0].Calibration != "89663-04B82-" || strings.Join(check.Parts[0].Sources, ",") != "89663-04B80-,89663-04B81-" {
		t.Fatalf("check = %+v", check)
	}
	// The bench plan: downgrade the 04B82 virtual ECM with a 04B81 BIN, then update it with the CUW.
	downgrade := startRun(t, h, "/api/write?transport=sim%3A%2F%2F&verify=0", engineFixture(t, "89663-04B81-"))
	if e := waitEvent(t, downgrade, "confirm"); e["from"] != "89663-04B82-" || e["calibration"] != "89663-04B81-" || e["downgrade"] != true {
		t.Fatalf("downgrade confirm event = %v", e)
	}
	confirmRun(t, h, downgrade, writePhrase)
	waitEvent(t, downgrade, "done")
	waitForAdapterRelease(t, h)
	job := startRun(t, h, "/api/write?transport=sim%3A%2F%2F&verify=0", data)
	if e := waitEvent(t, job, "confirm"); e["from"] != "89663-04B81-" || e["calibration"] != "89663-04B82-" || e["downgrade"] != false || e["cuw"] != true {
		t.Fatalf("confirm event = %v", e)
	}
	if _, active := status(t, h); !active {
		t.Fatal("update not reported active")
	}
	confirmRun(t, h, job, writePhrase)
	waitEvent(t, job, "done")
	sse := call(t, h, "GET", "/api/write/stream?job="+job.id+"&token="+h.token, "", "", 200).Body.String()
	at := 0
	for _, want := range []string{"flash_started", `"done":2097152`, "flash_committed", "verifying", `"type":"progress"`, `"done":2097152`, "finalizing", `"type":"done"`} {
		i := strings.Index(sse[at:], want)
		if i < 0 {
			t.Fatalf("missing %q after offset %d", want, at)
		}
		at += i
	}
	if strings.Contains(sse, "header_started") {
		t.Fatal("a CUW update writes no header record")
	}
	if !bytes.Equal(h.virtualImage(), programFixture(t)) {
		t.Fatal("the virtual ECM does not hold the CUW's destination")
	}
}

// slowClose is an adapter whose Close blocks until released.
type slowClose struct {
	ecu.Link
	release chan struct{}
}

func (s *slowClose) Close() error     { <-s.release; return s.Link.Close() }
func (s *slowClose) Unwrap() ecu.Link { return s.Link }

// A write reports its result before its adapter has closed, holds the
// adapter until it has, and notes a slow close on the console.
func TestWriteReportsDoneBeforeTheAdapterCloses(t *testing.T) {
	h := writeBackend(t)
	image := programFixture(t)
	h.mu.Lock()
	installed := h.currentVirtualImage()
	h.mu.Unlock()
	v, err := ecu.NewVirtualProgram(installed, image)
	if err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(release) })
	h.open = func(string) (ecu.Link, error) { return &slowClose{Link: v, release: release}, nil }
	job := startRun(t, h, "/api/write?transport=serial%3A%2F%2F%2Fdev%2Fcu.slow&verify=0", image)
	waitEvent(t, job, "confirm")
	confirmRun(t, h, job, writePhrase)
	waitEvent(t, job, "done")
	if h.adapter.TryLock() {
		t.Fatal("the adapter was released before it closed")
	}
	time.Sleep(1100 * time.Millisecond)
	once.Do(func() { close(release) })
	waitForAdapterRelease(t, h)
	if log := string(h.traffic.download()); !strings.Contains(log, "closing the adapter took 1.") {
		t.Fatalf("no slow-close note in the console log:\n%s", log[max(0, len(log)-400):])
	}
}
