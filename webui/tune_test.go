package webui

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/bachajon/YotaFlash/internal/ecu"
	"github.com/bachajon/YotaFlash/internal/firmware"
	"github.com/bachajon/YotaFlash/internal/tune"
	"github.com/bachajon/YotaFlash/internal/vecu"
)

func TestTuneRuntimeAssets(t *testing.T) {
	h := writeBackend(t)
	for _, name := range []string{"editor.js", "worker.js", "editor.css", "flash-shell.css", "LICENSE.txt", "NOTICE.txt"} {
		if call(t, h, "GET", "/static/tunerbro/"+name, "", "", 200).Body.Len() == 0 {
			t.Fatalf("empty Tune asset %s", name)
		}
	}
}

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

	job := startRun(t, h, "/api/write?transport=sim%3A%2F%2F&verify=0", tuned)
	waitEvent(t, job, "confirm")
	confirmRun(t, h, job, writePhrase)
	waitEvent(t, job, "done")
	waitForAdapterRelease(t, h)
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

	// An image without a checksum rule cannot be finalized; opening it still lists nothing.
	junk := bytes.Repeat([]byte{0xff}, 0x8000)
	if s := openTune(t, h, junk); s.Checksums != "unknown" || len(s.Maps) != 0 {
		t.Fatalf("junk = %+v", s)
	}
	if rec := call(t, h, "POST", "/api/tune/finalize", string(junk), h.token, 400); !strings.Contains(rec.Body.String(), "no ROM checksum rule") {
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
		Families            []tune.Family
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
	if b := virtual.Builtin; b == nil || b.File != "89663-04B81-04B82-04B83.xdf" || b.Title == "" || b.Items != 338 || b.Applies ||
		b.Definition != nil || !regexp.MustCompile(`^\d+ of 290 table headers differ from 89663-04B81-04B82-04B83\.xdf$`).MatchString(b.Reason) {
		t.Fatalf("virtual image: %+v", virtual.Builtin)
	}
	if !virtual.Savable || virtual.SaveError != "" || !virtual.Writable || virtual.WriteError != "" {
		t.Fatalf("virtual image: savable %v %q, writable %v %q", virtual.Savable, virtual.SaveError, virtual.Writable, virtual.WriteError)
	}

	image := headerImage(t, "89663-04B83-")
	opened := openTuneReply(t, h, image)
	b := opened.Builtin
	if b == nil || !b.Applies || b.Reason != "" || b.File != "89663-04B81-04B82-04B83.xdf" || b.Items != 338 || b.Definition == nil {
		t.Fatalf("synthetic 04B83: %+v", b)
	}
	original := call(t, h, "GET", "/api/tune/xdf/builtin?file=89663-04B81-04B82-04B83.xdf&token="+h.token, "", "", 200).Body.String()
	var imported tune.Definition
	if err := json.Unmarshal(call(t, h, "POST", "/api/tune/xdf/import", original, h.token, 200).Body.Bytes(), &imported); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(*b.Definition, imported) || b.Title != imported.Title || len(imported.Maps) != 338 {
		t.Fatal("the built-in definition differs from the imported file")
	}
	// Its families name the definition's items by ID.
	if !reflect.DeepEqual(b.Families, tune.Families(imported)) || len(b.Families) != 9 {
		t.Fatalf("%d families", len(b.Families))
	}
	ids := map[string]bool{}
	for _, m := range b.Definition.Maps {
		ids[m.ID] = true
	}
	for _, f := range b.Families {
		for _, member := range f.Members {
			if !ids[member.ID] {
				t.Fatalf("%s names %s, which the definition lacks", f.ID, member.ID)
			}
		}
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

// Every calibration with a built-in XDF saves and, engine or TCM, passes the
// writer's offline checks once its checksums are corrected.
func TestTuneSavesEveryBuiltinCalibration(t *testing.T) {
	h := testBackend()
	for _, b := range tune.Builtins() {
		for _, calibration := range b.Calibrations() {
			image := headerImage(t, calibration)
			opened := openTuneReply(t, h, image)
			if opened.Builtin == nil || !opened.Builtin.Applies || opened.Checksums != "stale" || !opened.Savable || opened.SaveError != "" ||
				!opened.Writable || opened.WriteError != "" {
				t.Fatalf("%s: %+v, checksums %s, savable %v %q, writable %v %q", calibration, opened.Builtin, opened.Checksums,
					opened.Savable, opened.SaveError, opened.Writable, opened.WriteError)
			}
			saved := call(t, h, "POST", "/api/tune/finalize", string(image), h.token, 200).Body.Bytes()
			if got := openTuneReply(t, h, saved).Checksums; got != "ok" || !bytes.Equal(saved[:0x3080], image[:0x3080]) || !bytes.Equal(saved[0x3088:], image[0x3088:]) {
				t.Fatalf("%s: saved with checksums %s", calibration, got)
			}
			var check struct{ OK bool }
			json.Unmarshal(call(t, h, "POST", "/api/write/check", string(saved), h.token, 200).Body.Bytes(), &check)
			if !check.OK {
				t.Fatalf("%s: the write check says %v", calibration, check.OK)
			}
		}
	}
}

func TestEditorGetsOnlyAMatchingLocalDefinition(t *testing.T) {
	h := testBackend()
	const path = "/api/tune/definition"
	call(t, h, "POST", path, string(h.virtualImage()), "", 403)
	call(t, h, "POST", path, string(h.virtualImage()), h.token, 409)
	call(t, h, "POST", path, string(make([]byte, 0x200000)), h.token, 204)
	image := headerImage(t, "89663-04B83-")
	response := call(t, h, "POST", path, string(image), h.token, 200)
	source, err := tune.BuiltinFor("89663-04B83-").Original()
	if err != nil || !bytes.Equal(response.Body.Bytes(), source) {
		t.Fatal("expected the original XDF after checking the table layout", err)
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
// it unchanged, writable (engine and TCM images alike).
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
		if !b.Applies || b.Definition == nil || len(b.Definition.Maps) != b.Items || opened.Checksums != "ok" || !opened.Savable || !opened.Writable {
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

// bank1 writes made-up words into the ten bank-1 shift lines of a synthetic
// image: the stock side, or the new values in the five lines 04C21 changes.
func bank1(t *testing.T, image []byte, calibration string, changed bool) {
	t.Helper()
	d, err := tune.BuiltinFor(calibration).Definition()
	if err != nil {
		t.Fatal(err)
	}
	lines := 0
	for _, m := range d.Maps {
		line, ok := strings.CutPrefix(m.Name, "Bank 1 ECT PWR: ")
		if !ok {
			continue
		}
		lines++
		bump := 0
		if changed && slices.Contains([]string{"3-4 upshift", "4-5 upshift", "4-3 downshift", "5-4 downshift", "6-5 downshift"}, line) {
			bump = 300
		}
		for i := range m.X.Count {
			binary.LittleEndian.PutUint16(image[m.X.Offset+2*i:], uint16(512*(i+lines)+bump))
			binary.LittleEndian.PutUint16(image[m.Data.Offset+2*i:], uint16(2000+40*i+100*lines+bump))
		}
	}
	if lines != 10 {
		t.Fatalf("%s: %d bank-1 lines", calibration, lines)
	}
}

// tunePackage writes a synthetic image as a Toyota update package.
func tunePackage(t *testing.T, dir, file string, image []byte) {
	t.Helper()
	payload, err := firmware.EncodeCUWPayload(image)
	if err != nil {
		t.Fatal(err)
	}
	cid := strings.ReplaceAll(firmware.Calibration(image)[:11], "-", "") + "00"
	manifest := "[Vehicle]\nContactType=P5-CAN\n[CPU01]\nNewCID=" + cid + "\nCPUType=86\nNumberOfTargets=1\n1_TargetCalibration=8966304B3100\n"
	data, err := firmware.BuildCUW(firmware.CUW{Metadata: []byte(manifest), Attachments: []firmware.Attachment{{Name: "engine", Payload: payload}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, file), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

type tuneToggle struct {
	ID, Name, State, Reason string
	Items                   []struct {
		Title, State string
		Runs         [][2]int
	}
}

func tuneToggles(t *testing.T, h *backend, image []byte) map[string]tuneToggle {
	t.Helper()
	var reply struct{ Toggles []tuneToggle }
	if err := json.Unmarshal(call(t, h, "POST", "/api/tune/toggles", string(image), h.token, 200).Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	out := map[string]tuneToggle{}
	for _, toggle := range reply.Toggles {
		out[toggle.ID] = toggle
	}
	return out
}

// tuneEdits posts to apply or revert and writes the edits it returns into a copy of onto.
func tuneEdits(t *testing.T, h *backend, path string, body, onto []byte) ([]byte, tuneToggle) {
	t.Helper()
	var reply struct {
		Edits  []tune.Edit
		Toggle tuneToggle
	}
	if err := json.Unmarshal(call(t, h, "POST", path, string(body), h.token, 200).Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	out := bytes.Clone(onto)
	for _, e := range reply.Edits {
		b, err := hex.DecodeString(e.Hex)
		if err != nil {
			t.Fatal(err)
		}
		copy(out[e.Offset:], b)
	}
	return out, reply.Toggle
}

// The toggles also read stock values from the Virtual ECU's image store
// (an uploaded package or a verified read) when the cuw folder has none.
func TestTuneTogglesFromTheImageStore(t *testing.T) {
	t.Setenv("YOTAFLASH_STATE_DIR", t.TempDir())
	t.Setenv("YOTAFLASH_CUW_DIR", t.TempDir()) // empty: no packages
	h := testBackend()
	image := headerImage(t, "89663-04B31-")
	bank1(t, image, "89663-04B31-", false)
	for _, calibration := range []string{"89663-04B33-", "89663-04C21-", "89663-04B82-"} {
		pkg := headerImage(t, calibration)
		bank1(t, pkg, calibration, calibration == "89663-04C21-")
		if _, err := vecu.StoreImages([]firmware.Image{{Calibration: calibration, Module: "engine", Data: pkg}}, "test"); err != nil {
			t.Fatal(err)
		}
	}
	toggles := tuneToggles(t, h, image)
	if b := toggles["pwr-2021"]; b.State != "stock" || len(b.Items) != 10 {
		t.Fatalf("pwr-2021 from the store: %+v", b)
	}
	if a := toggles["tsb-0092-20"]; a.State == "unavailable" {
		t.Fatalf("tsb-0092-20 from the store: %+v", a)
	}
}

// The toggle endpoints read the packages in YOTAFLASH_CUW_DIR, apply and
// revert with edits for the page, and refuse what does not match.
func TestTuneToggleEndpoints(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("YOTAFLASH_CUW_DIR", dir)
	h := testBackend()
	image := headerImage(t, "89663-04B31-")
	bank1(t, image, "89663-04B31-", false)

	// Without the packages both toggles are unavailable, and say where they looked.
	missing := tuneToggles(t, h, image)
	for id, toggle := range missing {
		if toggle.State != "unavailable" || !strings.Contains(toggle.Reason, "is not in YOTAFLASH_CUW_DIR "+dir) || len(toggle.Items) == 0 {
			t.Fatalf("%s without packages: %+v", id, toggle)
		}
	}
	for _, p := range []struct{ file, calibration string }{
		{"T-0022-20 - 04B33.cuw", "89663-04B33-"}, {"T-0011-21 - 04C21.cuw", "89663-04C21-"}, {"T-0012-21 - 04B82.cuw", "89663-04B82-"},
	} {
		pkg := headerImage(t, p.calibration)
		bank1(t, pkg, p.calibration, p.calibration == "89663-04C21-")
		if p.calibration == "89663-04B33-" { // made-up TSB values
			for _, item := range missing["tsb-0092-20"].Items {
				for _, r := range item.Runs {
					copy(pkg[r[0]:r[0]+r[1]], bytes.Repeat([]byte{0x5a}, r[1]))
				}
			}
		}
		tunePackage(t, dir, p.file, pkg)
	}
	toggles := tuneToggles(t, h, image)
	// The synthetic tables are not 04B31's, so the TSB toggle refuses them.
	if a := toggles["tsb-0092-20"]; a.State != "incompatible" || !strings.HasSuffix(a.Reason, " and 13 more hold neither the stock values nor the toggle's") {
		t.Fatalf("toggle A: %+v", a)
	}
	if b := toggles["pwr-2021"]; b.State != "stock" || len(b.Items) != 10 || b.Name != "Toyota 2021 gear-holding ECT PWR schedule" {
		t.Fatalf("toggle B: %+v", b)
	}
	applied, after := tuneEdits(t, h, "/api/tune/toggles/apply?id=pwr-2021", image, image)
	if after.State != "applied" || bytes.Equal(applied, image) || tuneToggles(t, h, applied)["pwr-2021"].State != "applied" {
		t.Fatalf("after apply: %+v", after)
	}
	reverted, back := tuneEdits(t, h, "/api/tune/toggles/revert?id=pwr-2021", image, applied)
	if back.State != "stock" || !bytes.Equal(reverted, image) {
		t.Fatalf("after revert: %+v", back)
	}
	// The applied image saves with corrected checksums.
	saved := call(t, h, "POST", "/api/tune/finalize", string(applied), h.token, 200).Body.Bytes()
	if !bytes.Equal(saved[:0x3080], applied[:0x3080]) || !bytes.Equal(saved[0x3088:], applied[0x3088:]) {
		t.Fatal("Save changed more than the checksums")
	}

	rec := call(t, h, "POST", "/api/tune/toggles/apply?id=tsb-0092-20", string(image), h.token, 409)
	if !strings.Contains(rec.Body.String(), "Toyota T-SB-0092-20 drivability values is incompatible on this image: ") {
		t.Fatalf("toggle A apply: %s", rec.Body.String())
	}
	call(t, h, "POST", "/api/tune/toggles/apply?id=nothing", string(image), h.token, 404)
	call(t, h, "POST", "/api/tune/toggles/revert?id=pwr-2021", string(headerImage(t, "89663-04C21-")), h.token, 409)
	call(t, h, "POST", "/api/tune/toggles", string(image), "wrong", 403)
	call(t, h, "POST", "/api/tune/toggles", "", h.token, 400)
}

// A calibration outside the verified list opens, saves and writes on its own
// checksums: Save BIN sends the opened image as the rule's reference.
func TestTuneAndWriteTrustSelfCheckedCalibrations(t *testing.T) {
	h := writeBackend(t)
	opened := make([]byte, 0x180000)
	copy(opened[0x1000:], ecu.VirtualMetadata("89663-04B03-"))
	copy(opened[len(opened)-36:], opened[0x1000:0x1024])
	opened, err := firmware.Fix(opened, firmware.Profile{Size: len(opened), UsesU16: true})
	if err != nil {
		t.Fatal(err)
	}
	if o := openTuneReply(t, h, opened); o.Checksums != "ok" || o.Verified || !o.Savable || !o.Writable {
		t.Fatalf("opened: checksums %s, verified %v, savable %v %q, writable %v", o.Checksums, o.Verified, o.Savable, o.SaveError, o.Writable)
	}
	var check struct {
		OK, Verified bool
		Error        string
	}
	json.Unmarshal(call(t, h, "POST", "/api/write/check", string(opened), h.token, 200).Body.Bytes(), &check)
	if !check.OK || check.Verified {
		t.Fatalf("write check: %+v", check)
	}
	edited := bytes.Clone(opened)
	edited[0x50000] = 0x42
	if o := openTuneReply(t, h, edited); o.Checksums != "stale" || o.Savable {
		t.Fatalf("an edited image of an unlisted calibration cannot vouch for itself: %s, savable %v", o.Checksums, o.Savable)
	}
	call(t, h, "POST", "/api/tune/finalize", string(edited), h.token, 400)
	saved := call(t, h, "POST", "/api/tune/finalize?reference=opened", string(edited)+string(opened), h.token, 200).Body.Bytes()
	if len(saved) != len(opened) || saved[0x50000] != 0x42 {
		t.Fatal("the saved tune lost the edit")
	}
	json.Unmarshal(call(t, h, "POST", "/api/write/check", string(saved), h.token, 200).Body.Bytes(), &check)
	if !check.OK {
		t.Fatalf("the saved tune is not writable: %s", check.Error)
	}
}
