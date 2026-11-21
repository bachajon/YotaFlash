package webui

import (
	"fmt"
	"mime"
	"net/http"
	"time"

	"github.com/bachajon/YotaFlash/internal/ecu"
	"github.com/bachajon/YotaFlash/internal/tune"
)

// serveTune handles the tune page's offline requests. They work on the image
// in the request body and need no adapter, so they run during a read or write.
//
//	POST /api/tune/open      the image's calibration, checksum state and maps
//	POST /api/tune/finalize  the image with its ROM checksums corrected
func (b *backend) serveTune(w http.ResponseWriter, r *http.Request) {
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
