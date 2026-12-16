// Package definitions contains YotaFlash's checked-in, independently decoded
// calibration definitions. The registry is deliberately model-scoped so a new
// vehicle family can add its own definition set without changing Toyota
// detection or the editor protocol.
package definitions

import (
	"embed"
	"encoding/json"
	"fmt"
	"path"
	"strings"
	"sync"
)

// Source records the immutable image or package from which a definition was
// derived. A SHA-256 is required so provenance never depends on a filename.
type Source struct {
	Kind       string `json:"kind"`
	File       string `json:"file,omitempty"`
	SHA256     string `json:"sha256"`
	Attachment string `json:"attachment,omitempty"`
}

// Definition is one model/module definition pack and its decode evidence.
type Definition struct {
	ID            string   `json:"id"`
	Model         string   `json:"model"`
	PlatformID    string   `json:"platformId"`
	Module        string   `json:"module"`
	Calibrations  []string `json:"calibrations"`
	File          string   `json:"file"`
	Documentation string   `json:"documentation"`
	Sources       []Source `json:"sources"`
	Evidence      []string `json:"evidence"`
	Validation    string   `json:"validation"`
}

type manifest struct {
	Version int     `json:"version"`
	Models  []model `json:"models"`
}

type model struct {
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	PlatformID  string       `json:"platformId"`
	Definitions []Definition `json:"definitions"`
}

//go:embed independent
var files embed.FS

var (
	loadOnce sync.Once
	loadErr  error
	all      []Definition
)

func load() {
	loadOnce.Do(func() {
		data, err := files.ReadFile("independent/manifest.json")
		if err != nil {
			loadErr = err
			return
		}
		var m manifest
		if err := json.Unmarshal(data, &m); err != nil {
			loadErr = err
			return
		}
		if m.Version != 1 {
			loadErr = fmt.Errorf("unsupported definition manifest version %d", m.Version)
			return
		}
		for _, md := range m.Models {
			for _, d := range md.Definitions {
				if d.Model == "" {
					d.Model = md.Name
				}
				if d.PlatformID == "" {
					d.PlatformID = md.PlatformID
				}
				all = append(all, d)
			}
		}
	})
}

// Err reports a malformed embedded manifest, if any.
func Err() error { load(); return loadErr }

// All lists the embedded definitions in manifest order.
func All() []Definition {
	load()
	return append([]Definition(nil), all...)
}

func normalizeCalibration(id string) string {
	return strings.TrimSuffix(strings.ToUpper(strings.TrimSpace(id)), "-")
}

// ForCalibration returns the reviewed definition whose calibration ID exactly
// matches id, allowing only the trailing-hyphen spelling used by some ECU
// identification responses.
func ForCalibration(id string) (Definition, bool) {
	load()
	if loadErr != nil {
		return Definition{}, false
	}
	want := normalizeCalibration(id)
	for _, d := range all {
		for _, candidate := range d.Calibrations {
			if normalizeCalibration(candidate) == want {
				return d, true
			}
		}
	}
	return Definition{}, false
}

// File returns the XDF bytes for d. The manifest is trusted only after the
// path is resolved beneath the embedded independent directory.
func File(d Definition) ([]byte, error) {
	if d.File == "" || path.IsAbs(d.File) || strings.Contains(d.File, "..") {
		return nil, fmt.Errorf("invalid definition path %q", d.File)
	}
	return files.ReadFile(path.Join("independent", d.File))
}

// Documentation returns the Markdown bin-decode note for d.
func Documentation(d Definition) ([]byte, error) {
	if d.Documentation == "" || path.IsAbs(d.Documentation) || strings.Contains(d.Documentation, "..") {
		return nil, fmt.Errorf("invalid documentation path %q", d.Documentation)
	}
	return files.ReadFile(path.Join("independent", d.Documentation))
}
