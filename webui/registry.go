package webui

import (
	"errors"
	"mime"
	"net/http"
	"os"

	"github.com/bachajon/YotaFlash/internal/apppaths"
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
	if r.URL.Path != "/api/registry" {
		var data []byte
		var err error
		if r.URL.Path == "/api/registry/download" {
			var entry registry.SavedBIN
			entry, data, err = registry.ExportBIN(q.Get("sha256"), q.Get("source"))
			if err == nil {
				w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": entry.Name}))
			}
		} else {
			data, err = registry.OpenFile(q.Get("sha256"))
		}
		if err != nil {
			switch {
			case errors.Is(err, os.ErrInvalid):
				failure(w, http.StatusBadRequest, err)
			case errors.Is(err, os.ErrNotExist):
				failure(w, http.StatusNotFound, errors.New("file is missing from the local registry"))
			default:
				failure(w, http.StatusInternalServerError, err)
			}
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Write(data)
		return
	}
	saved, saveErr := registry.SavedBINs()
	refs, refErr := registry.Fingerprints()
	result := event{"saved": saved, "references": refs, "directory": registry.LocalDir(), "temporary": b.virtualOnly, "cuwDirectory": apppaths.CUWDirs()[0], "scanIncomplete": refErr != nil || saveErr != nil}
	result["vehicles"] = registry.Vehicles()
	result["ecuFamilies"] = registry.ECUFamilies()
	if err := errors.Join(saveErr, refErr); err != nil {
		result["warning"] = err.Error()
	}
	reply(w, 200, result)
}

func (b *backend) importRegistryCUW(w http.ResponseWriter, r *http.Request) {
	data, err := readImage(w, r)
	if err != nil {
		var limit *http.MaxBytesError
		if errors.As(err, &limit) {
			failure(w, http.StatusRequestEntityTooLarge, err)
		} else {
			failure(w, http.StatusBadRequest, err)
		}
		return
	}
	entry, err := registry.ImportCUW(r.URL.Query().Get("name"), data)
	if err != nil {
		if errors.Is(err, os.ErrInvalid) {
			failure(w, http.StatusBadRequest, err)
		} else {
			failure(w, http.StatusInternalServerError, err)
		}
		return
	}
	reply(w, http.StatusOK, entry)
}
