package webui

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"time"

	"github.com/bachajon/YotaFlash/internal/ecu"
	"github.com/bachajon/YotaFlash/internal/firmware"
	"github.com/bachajon/YotaFlash/internal/registry"
	"github.com/bachajon/YotaFlash/internal/tune"
)

// The largest definition or XDF the tune page may send: far above a 2 MiB
// image's few hundred maps, and small enough to refuse nonsense.
const maxDefinitionBytes = 16 << 20

// serveTune handles the tune page's offline requests. They work on the request
// body and need no adapter, so they run during a read or write.
//
//	POST /api/tune/open        an image: its calibration, checksum state, model profile, maps,
//	                           whether finalize and the writer take it, and its built-in definition
//	POST /api/tune/finalize    an image: the same with its ROM checksums corrected (finalized)
//	POST /api/tune/xdf/export  a definition as JSON: the XDF file
//	POST /api/tune/xdf/import  an XDF file: its definition as JSON
//	GET  /api/tune/xdf/builtin a bundled XDF as shipped (serveBuiltinXDF)
//	POST /api/tune/toggles     an image: every calibration toggle's state on it
//	POST /api/tune/toggles/apply?id=   the edited image: the edits that apply the toggle
//	POST /api/tune/toggles/revert?id=  the image as opened: the edits that put its
//	                           own bytes back in the toggle's tables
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
	case "/api/tune/definition":
		// A recognized ID alone is insufficient. Virtual and revised images
		// can have that ID with different tables.
		pack := tune.BuiltinFor(firmware.Calibration(image))
		if pack == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if err := pack.Check(image); err != nil {
			failure(w, http.StatusConflict, err)
			return
		}
		file, err := pack.Original()
		if err != nil {
			failure(w, http.StatusInternalServerError, err)
			return
		}
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": pack.File()}))
		w.Write(file)
	case "/api/tune/open":
		reply(w, 200, tuneOpenReply(image))
	case "/api/tune/toggles":
		reply(w, 200, event{"toggles": tune.Toggles(image)})
	case "/api/tune/toggles/apply", "/api/tune/toggles/revert":
		change := tune.ApplyToggle
		if r.URL.Path == "/api/tune/toggles/revert" {
			change = tune.RevertToggle
		}
		edits, state, err := change(image, r.URL.Query().Get("id"))
		var refused tune.ToggleRefused
		switch {
		case errors.Is(err, tune.ErrNoToggle):
			failure(w, 404, err)
		case errors.As(err, &refused):
			failure(w, 409, fmt.Errorf("%s", printable(err.Error())))
		case err != nil:
			failure(w, 400, err)
		default:
			if edits == nil {
				edits = []tune.Edit{}
			}
			reply(w, 200, event{"edits": edits, "toggle": state})
		}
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
	Savable    bool          `json:"savable"`
	SaveError  string        `json:"saveError,omitempty"`
	Writable   bool          `json:"writable"`
	WriteError string        `json:"writeError,omitempty"`
	Builtin    *builtinState `json:"builtin,omitempty"`
}

// builtinState is the bundled XDF for the image's calibration. Definition, in
// /api/tune/xdf/import's shape, is there only when the image passes the
// file's layout check; Reason says why it did not.
type builtinState struct {
	File       string           `json:"file"`
	Title      string           `json:"title"`
	Items      int              `json:"items"`
	Applies    bool             `json:"applies"`
	Reason     string           `json:"reason,omitempty"`
	Definition *tune.Definition `json:"definition,omitempty"`
	// Families fold the definition's related items into one list entry with
	// dropdowns (tune.Families), by the definition's item IDs.
	Families []tune.Family `json:"families,omitempty"`
}

func tuneOpenReply(image []byte) tuneOpened {
	calibration := firmware.Calibration(image)
	out := tuneOpened{Summary: tune.Describe(image), Savable: true, Writable: true}
	out.Calibration = printable(out.Calibration)
	// The image as opened is its own checksum reference.
	if _, err := finalized(image, image); err != nil {
		out.Savable, out.SaveError = false, printable(err.Error())
		out.Writable, out.WriteError = false, out.SaveError
	}
	if b := tune.BuiltinFor(calibration); b != nil {
		state := &builtinState{File: b.File()}
		definition, err := b.Definition()
		if err == nil {
			state.Title, state.Items = definition.Title, len(definition.Maps)
			err = b.Check(image)
		}
		if err != nil {
			state.Reason = err.Error()
		} else {
			state.Applies, state.Definition, state.Families = true, &definition, tune.Families(definition)
		}
		out.Builtin = state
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

// serveBuiltinXDF sends a bundled XDF as shipped, for TunerPro:
// GET /api/tune/xdf/builtin?file=<name>&token=<token>. The name must be one in
// the index; the file comes from the executable.
func (b *backend) serveBuiltinXDF(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	if !b.authorized(query.Get("token")) {
		failure(w, 403, errors.New("invalid token"))
		return
	}
	builtin := tune.BuiltinNamed(query.Get("file"))
	if builtin == nil {
		failure(w, 404, errors.New("no built-in XDF has that name"))
		return
	}
	file, err := builtin.Original()
	if err != nil {
		failure(w, 500, err)
		return
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": builtin.File()}))
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.Write(file)
}
