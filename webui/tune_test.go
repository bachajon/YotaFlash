package webui

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/bachajon/YotaFlash/internal/tune"
)

func openTune(t *testing.T, h *backend, image []byte) tune.Summary {
	t.Helper()
	var summary tune.Summary
	if err := json.Unmarshal(call(t, h, "POST", "/api/tune/open", string(image), h.token, 200).Body.Bytes(), &summary); err != nil {
		t.Fatal(err)
	}
	return summary
}

// The virtual ECM's image carries demo maps; a cell edited in one survives
// finalize, a write and a readback.
func TestTuneEditFinalizeWriteReadBack(t *testing.T) {
	h := writeBackend(t)
	stock := h.virtualImage()
	summary := openTune(t, h, stock)
	if summary.Calibration != "89663-04B82-" || summary.Bytes != 0x200000 || summary.Checksums != "ok" || len(summary.Maps) != 3 {
		t.Fatalf("summary = %+v", summary)
	}
	idle := summary.Maps[0]
	if idle.Name != "Cold idle-up" || idle.Confidence != "candidate" || idle.X.Unit != "°C" || idle.Data.Unit != "rpm" {
		t.Fatalf("idle-up = %+v", idle)
	}

	// Raise the first cold idle-up cell by 50 rpm (64 counts).
	edited := bytes.Clone(stock)
	at := idle.Data.Offset
	binary.LittleEndian.PutUint16(edited[at:], binary.LittleEndian.Uint16(edited[at:])+64)
	if got := openTune(t, h, edited).Checksums; got != "stale" {
		t.Fatalf("an edited image reports checksums %q", got)
	}

	rec := call(t, h, "POST", "/api/tune/finalize", string(edited), h.token, 200)
	tuned := rec.Body.Bytes()
	if !regexp.MustCompile(`filename=89663-04B82-tune-\d{8}-\d{6}\.bin$`).MatchString(rec.Header().Get("Content-Disposition")) {
		t.Fatalf("file name: %q", rec.Header().Get("Content-Disposition"))
	}
	if len(tuned) != len(edited) || !bytes.Equal(tuned[:0x3080], edited[:0x3080]) || !bytes.Equal(tuned[0x3088:], edited[0x3088:]) ||
		bytes.Equal(tuned[0x3080:0x3088], edited[0x3080:0x3088]) {
		t.Fatal("finalize must change the checksum field and nothing else")
	}
	if got := openTune(t, h, tuned).Checksums; got != "ok" {
		t.Fatalf("the finalized image reports checksums %q", got)
	}
	if rec := call(t, h, "POST", "/api/write/check", string(tuned), h.token, 200); !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("the finalized image is not writable: %s", rec.Body.String())
	}

	job := startRun(t, h, "/api/write?transport=sim%3A%2F%2F", tuned)
	waitEvent(t, job, "confirm")
	confirmRun(t, h, job, writePhrase)
	waitEvent(t, job, "done")
	query := startVirtualRead(t, h)
	call(t, h, "GET", "/api/read/stream"+query, "", "", 200)
	if got := call(t, h, "GET", "/api/read/download"+query, "", "", 200).Body.Bytes(); !bytes.Equal(got, tuned) {
		t.Fatal("the readback differs from the tuned image")
	}
}

func TestTuneEndpointsAreOfflineAndGated(t *testing.T) {
	h := testBackend()
	stock := h.virtualImage()
	call(t, h, "POST", "/api/tune/open", string(stock), "wrong", 403)
	call(t, h, "POST", "/api/tune/open", "", h.token, 400)
	call(t, h, "POST", "/api/tune/nothing", string(stock), h.token, 404)
	// No adapter is needed, so they answer while an operation holds it.
	h.adapter.Lock()
	defer h.adapter.Unlock()
	if len(openTune(t, h, stock).Maps) != 3 {
		t.Fatal("open must work while the adapter is held")
	}
	call(t, h, "POST", "/api/tune/finalize", string(stock), h.token, 200)

	// An image without a checksum profile cannot be finalized; opening it still lists nothing.
	junk := bytes.Repeat([]byte{0xff}, 0x8000)
	if s := openTune(t, h, junk); s.Checksums != "unknown" || len(s.Maps) != 0 {
		t.Fatalf("junk = %+v", s)
	}
	if rec := call(t, h, "POST", "/api/tune/finalize", string(junk), h.token, 400); !strings.Contains(rec.Body.String(), "checksum profile") {
		t.Fatalf("finalizing junk: %s", rec.Body.String())
	}
}

func TestTuneXDFEndpoints(t *testing.T) {
	h := testBackend()
	const export = "/api/tune/xdf/export"
	const load = "/api/tune/xdf/import"
	call(t, h, "POST", export, "{}", "", 403)
	call(t, h, "POST", load, "<XDFFORMAT/>", "", 403)
	call(t, h, "POST", export, "{", h.token, 400)
	call(t, h, "POST", load, "<html/>", h.token, 400)
	body, err := json.Marshal(tune.Definition{Title: "Virtual definition", Maps: openTune(t, h, h.virtualImage()).Maps})
	if err != nil {
		t.Fatal(err)
	}
	file := call(t, h, "POST", export, string(body), h.token, 200)
	if !strings.HasPrefix(file.Header().Get("Content-Type"), "application/xml") {
		t.Fatal("expected an XML download")
	}
	var back tune.Definition
	err = json.Unmarshal(call(t, h, "POST", load, file.Body.String(), h.token, 200).Body.Bytes(), &back)
	if err != nil || back.Title != "Virtual definition" || len(back.Maps) == 0 || len(back.Warnings) != 0 {
		t.Fatalf("round trip: %+v, %v", back, err)
	}
}
