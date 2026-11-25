package webui

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/bachajon/YotaFlash/internal/ecu"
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
	enrichment := summary.Maps[0]
	if enrichment.Name != "After-start enrichment" || enrichment.Confidence != "" || enrichment.X.Unit != "°C" || enrichment.Data.Unit != "%" {
		t.Fatalf("after-start enrichment = %+v", enrichment)
	}

	// Raise the first after-start enrichment cell by 12.5 % (64 counts).
	edited := bytes.Clone(stock)
	at := enrichment.Data.Offset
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

// tuneOpenedReply decodes /api/tune/open's answer with its built-in definition.
type tuneOpenedReply struct {
	tune.Summary
	Savable    bool
	SaveError  string
	Writable   bool
	WriteError string
	Builtin    *struct {
		File, Title, Reason string
		Items               int
		Applies             bool
		Definition          *tune.Definition
	}
}

func openTuneReply(t *testing.T, h *backend, image []byte) tuneOpenedReply {
	t.Helper()
	var opened tuneOpenedReply
	if err := json.Unmarshal(call(t, h, "POST", "/api/tune/open", string(image), h.token, 200).Body.Bytes(), &opened); err != nil {
		t.Fatal(err)
	}
	return opened
}

// headerImage is a synthetic image the built-in XDF for calibration accepts:
// blank, with mirrored metadata carrying the calibration and a dims header
// before every table with a 16-bit X axis.
func headerImage(t *testing.T, calibration string) []byte {
	t.Helper()
	b := tune.BuiltinFor(calibration)
	if b == nil {
		t.Fatalf("no built-in XDF for %s", calibration)
	}
	d, err := b.Definition()
	if err != nil {
		t.Fatal(err)
	}
	image := make([]byte, d.Size)
	meta := ecu.VirtualMetadata(calibration)
	copy(image[0x1000:], meta)
	copy(image[len(image)-36:], meta)
	for _, m := range d.Maps {
		if m.X.Labels != nil || m.X.Bits != 16 {
			continue
		}
		binary.LittleEndian.PutUint16(image[m.X.Offset-4:], uint16(m.X.Count))
		if m.Y.Labels == nil {
			binary.LittleEndian.PutUint16(image[m.X.Offset-2:], uint16(m.Y.Count))
		}
	}
	if err := b.Check(image); err != nil {
		t.Fatalf("the synthetic %s image: %v", calibration, err)
	}
	return image
}

// Opening an image reports its calibration's built-in XDF, and sends the
// definition, as /api/tune/xdf/import reads the file, only when the image has
// the file's table headers.
func TestTuneOpenReportsTheBuiltinDefinition(t *testing.T) {
	h := testBackend()
	// The virtual ECM's image carries 89663-04B82- but none of its tables.
	virtual := openTuneReply(t, h, h.virtualImage())
	if b := virtual.Builtin; b == nil || b.File != "89663-04B81-04B82-04B83.xdf" || b.Title == "" || b.Items != 334 || b.Applies ||
		b.Definition != nil || !regexp.MustCompile(`^\d+ of 286 table headers differ from 89663-04B81-04B82-04B83\.xdf$`).MatchString(b.Reason) {
		t.Fatalf("virtual image: %+v", virtual.Builtin)
	}
	if !virtual.Savable || virtual.SaveError != "" || !virtual.Writable || virtual.WriteError != "" {
		t.Fatalf("virtual image: savable %v %q, writable %v %q", virtual.Savable, virtual.SaveError, virtual.Writable, virtual.WriteError)
	}

	image := headerImage(t, "89663-04B83-")
	opened := openTuneReply(t, h, image)
	b := opened.Builtin
	if b == nil || !b.Applies || b.Reason != "" || b.File != "89663-04B81-04B82-04B83.xdf" || b.Items != 334 || b.Definition == nil {
		t.Fatalf("synthetic 04B83: %+v", b)
	}
	original := call(t, h, "GET", "/api/tune/xdf/builtin?file=89663-04B81-04B82-04B83.xdf&token="+h.token, "", "", 200).Body.String()
	var imported tune.Definition
	if err := json.Unmarshal(call(t, h, "POST", "/api/tune/xdf/import", original, h.token, 200).Body.Bytes(), &imported); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(*b.Definition, imported) || b.Title != imported.Title || len(imported.Maps) != 334 {
		t.Fatal("the built-in definition differs from the imported file")
	}

	// A calibration without a bundled file reports none.
	if s := openTuneReply(t, h, bytes.Repeat([]byte{0xff}, 0x8000)); s.Builtin != nil || s.Savable || s.SaveError == "" || s.Writable || s.WriteError != s.SaveError {
		t.Fatalf("junk: %+v, savable %v %q, writable %v %q", s.Builtin, s.Savable, s.SaveError, s.Writable, s.WriteError)
	}
}

// Save BIN applies the writer's offline checks to an engine image, so open
// says Save and Send are both off for one the writer refuses, with finalize's
// reason.
func TestTuneOpenReportsWhatSaveRefuses(t *testing.T) {
	h := testBackend()
	image := headerImage(t, "89663-04B83-")
	clear(image[len(image)-36:]) // no mirrored metadata
	opened := openTuneReply(t, h, image)
	var refused struct{ Error string }
	if err := json.Unmarshal(call(t, h, "POST", "/api/tune/finalize", string(image), h.token, 400).Body.Bytes(), &refused); err != nil {
		t.Fatal(err)
	}
	if opened.Savable || opened.Writable || opened.SaveError == "" || opened.SaveError != refused.Error || opened.WriteError != refused.Error ||
		opened.Builtin == nil || !opened.Builtin.Applies {
		t.Fatalf("savable %v %q, writable %v %q, finalize %q, built-in %+v", opened.Savable, opened.SaveError, opened.Writable, opened.WriteError, refused.Error, opened.Builtin)
	}
}

// Every calibration with a built-in XDF saves: an engine image passes the
// writer's offline checks, and a TCM image, which the writer does not program,
// gets its checksums corrected and says it cannot be sent.
func TestTuneSavesEveryBuiltinCalibration(t *testing.T) {
	h := testBackend()
	for _, b := range tune.Builtins() {
		for _, calibration := range b.Calibrations() {
			image := headerImage(t, calibration)
			opened := openTuneReply(t, h, image)
			tcm := strings.HasPrefix(calibration, "89665-")
			if opened.Builtin == nil || !opened.Builtin.Applies || opened.Checksums != "stale" || !opened.Savable || opened.SaveError != "" ||
				opened.Writable == tcm || tcm != (opened.WriteError == "the writer programs engine ECMs only, and this is a TCM image") {
				t.Fatalf("%s: %+v, checksums %s, savable %v %q, writable %v %q", calibration, opened.Builtin, opened.Checksums,
					opened.Savable, opened.SaveError, opened.Writable, opened.WriteError)
			}
			saved := call(t, h, "POST", "/api/tune/finalize", string(image), h.token, 200).Body.Bytes()
			if got := openTuneReply(t, h, saved).Checksums; got != "ok" || !bytes.Equal(saved[:0x3080], image[:0x3080]) || !bytes.Equal(saved[0x3088:], image[0x3088:]) {
				t.Fatalf("%s: saved with checksums %s", calibration, got)
			}
			var check struct{ OK bool }
			json.Unmarshal(call(t, h, "POST", "/api/write/check", string(saved), h.token, 200).Body.Bytes(), &check)
			if check.OK == tcm {
				t.Fatalf("%s: the write check says %v", calibration, check.OK)
			}
		}
	}
}

func TestTuneBuiltinXDFDownload(t *testing.T) {
	h := testBackend()
	const path = "/api/tune/xdf/builtin?file="
	for _, b := range tune.Builtins() {
		want, err := b.Original()
		if err != nil {
			t.Fatal(err)
		}
		rec := call(t, h, "GET", path+url.QueryEscape(b.File())+"&token="+h.token, "", "", 200)
		if !bytes.Equal(rec.Body.Bytes(), want) || !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/xml") ||
			rec.Header().Get("Content-Disposition") != `attachment; filename=`+b.File() {
			t.Fatalf("%s: %q %q, %d bytes", b.File(), rec.Header().Get("Content-Type"), rec.Header().Get("Content-Disposition"), rec.Body.Len())
		}
	}
	call(t, h, "GET", path+"89665-04101.xdf", "", "", 403)
	call(t, h, "GET", path+"89665-04101.xdf&token=wrong", "", "", 403)
	// Only an index name is served: no path, no other file of the executable or the disk.
	for _, name := range []string{"", "89665-04101", "89665-04101.XDF", "xdfs/89665-04101.xdf", "../xdfs/89665-04101.xdf",
		"89663-04B33.xdf", "README.md", "../tune.go", "/etc/hosts", "static/index.html"} {
		call(t, h, "GET", path+url.QueryEscape(name)+"&token="+h.token, "", "", 404)
	}
}

// TestIntegrationTuneStockImages opens every stock image in
// YOTAFLASH_TUNE_IMAGES: it gets its built-in definition, and Save BIN returns
// it unchanged, writable for an engine image.
func TestIntegrationTuneStockImages(t *testing.T) {
	dir := os.Getenv("YOTAFLASH_TUNE_IMAGES")
	if dir == "" {
		t.Skip("set YOTAFLASH_TUNE_IMAGES to a directory of stock BINs")
	}
	paths, _ := filepath.Glob(filepath.Join(dir, "*.bin"))
	h := testBackend()
	checked := 0
	for _, path := range paths {
		image, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		name := filepath.Base(path)
		opened := openTuneReply(t, h, image)
		if opened.Builtin == nil {
			t.Logf("%s: %s has no built-in definition", name, opened.Calibration)
			continue
		}
		checked++
		b := opened.Builtin
		tcm := strings.HasPrefix(opened.Calibration, "89665-")
		if !b.Applies || b.Definition == nil || len(b.Definition.Maps) != b.Items || opened.Checksums != "ok" || !opened.Savable || opened.Writable == tcm {
			t.Errorf("%s: applies %v (%s), %d items, checksums %s, savable %v %q, writable %v %q", name, b.Applies, b.Reason, b.Items,
				opened.Checksums, opened.Savable, opened.SaveError, opened.Writable, opened.WriteError)
			continue
		}
		saved := call(t, h, "POST", "/api/tune/finalize", string(image), h.token, 200).Body.Bytes()
		if !bytes.Equal(saved, image) {
			t.Errorf("%s: Save BIN changed a stock image", name)
		}
		t.Logf("%s: %s, %d items, writable %v", name, b.File, b.Items, opened.Writable)
	}
	if checked == 0 {
		t.Fatal("no image in YOTAFLASH_TUNE_IMAGES has a built-in definition")
	}
}
