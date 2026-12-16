package webui

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"time"

	"github.com/bachajon/YotaFlash/definitions"
	"github.com/bachajon/YotaFlash/internal/ecu"
	"github.com/bachajon/YotaFlash/internal/registry"
	"github.com/bachajon/YotaFlash/internal/tune"
)

// The largest definition or XDF the tune page may send: far above a 2 MiB
// image's few hundred maps, and small enough to refuse nonsense.
const maxDefinitionBytes = 16 << 20

// serveIndependentDefinition exposes only the reviewed definition selected by
// an exact calibration ID. The editor can ask for metadata first, then fetch
// the XDF; an unknown calibration cleanly falls back to structural scanning.
func serveIndependentDefinition(w http.ResponseWriter, r *http.Request) {
	d, ok := definitions.ForCalibration(r.URL.Query().Get("calibration"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	if r.URL.Path == "/api/tune/independent" {
		reply(w, http.StatusOK, d)
		return
	}
	file, err := definitions.File(d)
	if err != nil {
		failure(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": pathBase(d.File)}))
	_, _ = w.Write(file)
}

func pathBase(file string) string {
	for i := len(file) - 1; i >= 0; i-- {
		if file[i] == '/' {
			return file[i+1:]
		}
	}
	return file
}

// serveTune handles the tune page's offline requests. They work on the request
// body and need no adapter, so they run during a read or write.
//
//	POST /api/tune/open        an image: its calibration, checksum state and scanned maps,
//	                           whether finalize and the writer take it
//	POST /api/tune/finalize    an image: the same with its ROM checksums corrected (finalized)
//	POST /api/tune/xdf/export  a definition as JSON: the XDF file
//	POST /api/tune/xdf/import  an XDF file: its definition as JSON
func (b *backend) serveTune(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/api/tune/xdf/export":
		var definition tune.Definition
		err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxDefinitionBytes)).Decode(&definition)
		var file []byte
		if err == nil {
			file, err = definition.XDF()
		}
		if err != nil {
			failure(w, 400, fmt.Errorf("%s", printable(err.Error())))
			return
		}
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		w.Write(file)
		return
	case "/api/tune/xdf/import":
		file, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxDefinitionBytes))
		var definition tune.Definition
		if err == nil {
			definition, err = tune.ParseXDF(file)
		}
		if err != nil {
			failure(w, 400, fmt.Errorf("%s", printable(err.Error())))
			return
		}
		reply(w, 200, definition)
		return
	}
	image, err := readImage(w, r)
	if err != nil {
		failure(w, 400, err)
		return
	}
	switch r.URL.Path {
	case "/api/tune/open":
		reply(w, 200, tuneOpenReply(image))
	case "/api/tune/finalize", "/api/tune/registry":
		// With ?reference=opened the body is the edited image followed by the
		// image as opened, of the same size.
		var reference []byte
		if r.URL.Query().Get("reference") == "opened" {
			if len(image)%2 != 0 {
				failure(w, 400, errors.New("the edited and opened images differ in size"))
				return
			}
			image, reference = image[:len(image)/2], image[len(image)/2:]
		}
		fixed, err := finalized(image, reference)
		if err != nil {
			failure(w, 400, fmt.Errorf("%s", printable(err.Error())))
			return
		}
		name := "tune"
		if part := partNumber(fixed); part != "" {
			name = part + "-tune"
		}
		name += "-" + time.Now().Format("20060102-150405") + ".bin"
		if r.URL.Path == "/api/tune/registry" {
			module, _ := ecu.ModuleOf(fixed)
			saved, err := registry.SaveBIN(fixed, name, "tune", module.Name)
			if err != nil {
				failure(w, 500, err)
				return
			}
			reply(w, 200, saved)
			return
		}
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Write(fixed)
	default:
		http.NotFound(w, r)
	}
}

// tuneOpened is /api/tune/open's answer.
type tuneOpened struct {
	tune.Summary
	// Savable says Save BIN (finalize) takes the image, and Writable that Send
	// to Read & Write does once its checksums are corrected; SaveError and
	// WriteError say why not.
	Savable    bool   `json:"savable"`
	SaveError  string `json:"saveError,omitempty"`
	Writable   bool   `json:"writable"`
	WriteError string `json:"writeError,omitempty"`
}

func tuneOpenReply(image []byte) tuneOpened {
	out := tuneOpened{Summary: tune.Describe(image), Savable: true, Writable: true}
	out.Calibration = printable(out.Calibration)
	// The image as opened is its own checksum reference.
	if _, err := finalized(image, image); err != nil {
		out.Savable, out.SaveError = false, printable(err.Error())
		out.Writable, out.WriteError = false, out.SaveError
	}
	return out
}

// finalized is what Save BIN downloads: the image with its ROM checksums
// corrected and past the offline gates the writer applies, so a saved engine
// or TCM tune is writable. reference, the image as opened, confirms the rule
// of a calibration outside the verified list.
func finalized(image, reference []byte) ([]byte, error) {
	fixed, err := tune.Finalize(image, reference)
	if err == nil {
		_, err = ecu.CheckProgrammable(fixed)
	}
	return fixed, err
}
