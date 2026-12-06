package webui

import (
	"errors"
	"mime"
	"net/http"
	"os"

	"github.com/bachajon/YotaFlash/internal/registry"
)

func (job *readJob) completeRead(name string, image []byte, module string) {
	source := "read"
	device, _ := job.about["device"].(string)
	if device == wicanVirtual || (device == "" && job.about["transport"] == "sim://") {
		source = "virtual"
	}
	saved, err := registry.SaveBIN(image, name, source, module)
	done := event{"type": "done", "bytes": len(image), "sha256": saved.SHA256, "name": name, "saved": err == nil}
	if err != nil {
		done["saveError"] = err.Error()
	}
	job.publish(done, true, image)
}

func (b *backend) serveRegistry(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if !b.authorized(q.Get("token")) {
		failure(w, http.StatusForbidden, errors.New("invalid token"))
		return
	}
	if r.URL.Path == "/api/registry/download" {
		entry, data, err := registry.ExportBIN(q.Get("sha256"), q.Get("source"))
		if err != nil {
			switch {
			case errors.Is(err, os.ErrInvalid):
				failure(w, http.StatusBadRequest, err)
			case errors.Is(err, os.ErrNotExist):
				failure(w, http.StatusNotFound, errors.New("saved BIN not found"))
			default:
				failure(w, http.StatusInternalServerError, err)
			}
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": entry.Name}))
		w.Write(data)
		return
	}
	saved, saveErr := registry.SavedBINs()
	refs, refErr := registry.Fingerprints()
	result := event{"saved": saved, "references": refs, "directory": registry.LocalDir(), "temporary": b.virtualOnly}
	if err := errors.Join(saveErr, refErr); err != nil {
		result["warning"] = err.Error()
	}
	reply(w, 200, result)
}
