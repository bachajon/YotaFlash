package webui

import (
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"time"

	"github.com/bachajon/YotaFlash/internal/ecu"
	"github.com/bachajon/YotaFlash/internal/tune"
)

// The largest definition or XDF the tune page may send: far above a 2 MiB
// image's few hundred maps, and small enough to refuse nonsense.
const maxDefinitionBytes = 16 << 20

// serveTune handles the tune page's offline requests. They work on the request
// body and need no adapter, so they run during a read or write.
//
//	POST /api/tune/open        an image: its calibration, checksum state, model profile and maps
//	POST /api/tune/finalize    an image: the same with its ROM checksums corrected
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
		summary := tune.Describe(image)
		summary.Calibration = printable(summary.Calibration)
		reply(w, 200, summary)
	case "/api/tune/finalize":
		fixed, err := tune.Finalize(image)
		if err == nil {
			// The same offline gates the writer applies, so a saved tune is writable.
			_, err = ecu.CheckProgrammable(fixed)
		}
		if err != nil {
			failure(w, 400, fmt.Errorf("%s", printable(err.Error())))
			return
		}
		name := "tune"
		if part := partNumber(fixed); part != "" {
			name = part + "-tune"
		}
		name += "-" + time.Now().Format("20060102-150405") + ".bin"
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Write(fixed)
	default:
		http.NotFound(w, r)
	}
}
