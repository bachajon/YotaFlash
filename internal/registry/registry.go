// Package registry is YotaFlash's catalogue of known calibrations and the
// vehicles they belong to, as data (calibrations.json, vehicles.json), with
// no image content: users contribute verified SHA-256 hashes by pull
// request, so the project can identify a CUW package, a read or a BIN
// without shipping Toyota's files.
package registry

import (
	_ "embed"
	"encoding/json"
	"slices"
	"strings"
	"sync"
)

// CUWRef is one Toyota package that installs a calibration: its file name as
// Toyota ships it, the SHA-256 of the package, and the attachment that holds
// this calibration.
type CUWRef struct {
	File               string `json:"file"`
	SHA256             string `json:"sha256"`
	Attachment         string `json:"attachment"`
	ImageSHA256        string `json:"image_sha256,omitempty"`        // SHA-256 of this decoded attachment
	ProgrammingProfile string `json:"programming_profile,omitempty"` // exact CUW configuration key, not inferred from hardware
}

// OBDReference records a diagnostic observation associated with a specific BIN.
type OBDReference struct {
	Value string `json:"value"`
	Note  string `json:"note"`
}

// Entry is one known calibration.
type Entry struct {
	ID           string                  `json:"id"`                    // as firmware.Calibration reports it, e.g. 89663-04B33-
	Module       string                  `json:"module"`                // engine or transmission
	Size         int                     `json:"size"`                  // image bytes
	XDF          string                  `json:"xdf,omitempty"`         // the bundled XDF that describes it
	Images       []string                `json:"images,omitempty"`      // SHA-256 of verified plaintext images
	ROMChecksums []string                `json:"rom_adler32,omitempty"` // stored Adler-32 values of catalogued images
	OBDCVNs      map[string]OBDReference `json:"obd_cvn_by_sha256,omitempty"`
	Updates      []string                `json:"updates,omitempty"`
	CUWs         []CUWRef                `json:"cuws,omitempty"`
	Hardware     []string                `json:"hardware,omitempty"` // DID 0105 forms, e.g. 04L01
	Notes        string                  `json:"notes,omitempty"`
}

// Vehicle is one model the tool applies to.
type Vehicle struct {
	Make                     string   `json:"make"`
	Model                    string   `json:"model"`
	Years                    string   `json:"years"`
	Engine                   string   `json:"engine"`
	Status                   string   `json:"status"` // verified, candidate or lower-confidence
	Hardware                 []string `json:"hardware,omitempty"`
	EngineCalibrations       []string `json:"engine_calibrations,omitempty"`
	TransmissionCalibrations []string `json:"transmission_calibrations,omitempty"`
	Notes                    string   `json:"notes,omitempty"`
}

// ECUFamily groups catalogued calibrations by Denso MCU family.
type ECUFamily struct {
	Name         string   `json:"name"`
	Calibrations []string `json:"calibrations"`
}

//go:embed calibrations.json
var calibrationsJSON []byte

//go:embed vehicles.json
var vehiclesJSON []byte

var (
	once         sync.Once
	calibrations []Entry
	vehicles     []Vehicle
	ecuFamilies  []ECUFamily
	byID         map[string]*Entry
	byImage      map[string]*Entry
	byCUW        map[string][]*Entry
	loadErr      error
)

func load() {
	once.Do(func() {
		var c struct {
			Calibrations []Entry `json:"calibrations"`
		}
		if loadErr = json.Unmarshal(calibrationsJSON, &c); loadErr != nil {
			return
		}
		calibrations = c.Calibrations
		var v struct {
			Vehicles    []Vehicle   `json:"vehicles"`
			ECUFamilies []ECUFamily `json:"ecu_families"`
		}
		if loadErr = json.Unmarshal(vehiclesJSON, &v); loadErr != nil {
			return
		}
		vehicles = v.Vehicles
		ecuFamilies = v.ECUFamilies
		byID = map[string]*Entry{}
		byImage = map[string]*Entry{}
		byCUW = map[string][]*Entry{}
		for i := range calibrations {
			e := &calibrations[i]
			byID[e.ID] = e
			for _, sha := range e.Images {
				byImage[sha] = e
			}
			for _, ref := range e.CUWs {
				byCUW[ref.SHA256] = append(byCUW[ref.SHA256], e)
			}
		}
		loadErr = loadGatewayProfiles()
	})
}

// Err reports why the embedded registry does not parse, if it does not.
func Err() error { load(); return loadErr }

// Calibrations lists every known calibration, by ID.
func Calibrations() []Entry { load(); return calibrations }

// Calibration returns the entry for a calibration ID as firmware.Calibration
// reports it, or nil.
func Calibration(id string) *Entry { load(); return byID[id] }

// ByImage identifies a plaintext image by its SHA-256 (hex, lower case), or nil.
func ByImage(sha string) *Entry { load(); return byImage[sha] }

// ByCUW identifies a CUW package by its SHA-256 (hex, lower case): the
// calibrations it installs, or nil for an unknown package.
func ByCUW(sha string) []*Entry { load(); return byCUW[sha] }

// ByROMChecksum lists calibrations with the given stored Adler-32. Multiple
// images may share this checksum; exact file identity uses SHA-256.
func ByROMChecksum(checksum, module string) []*Entry {
	load()
	checksum = strings.ToUpper(strings.TrimSpace(checksum))
	var out []*Entry
	for i := range calibrations {
		e := &calibrations[i]
		if module != "" && e.Module != module {
			continue
		}
		if slices.Contains(e.ROMChecksums, checksum) {
			out = append(out, e)
		}
	}
	return out
}

// Vehicles lists the known vehicles.
func Vehicles() []Vehicle { load(); return vehicles }

// ECUFamilies lists the documented assignments used to browse the registry.
func ECUFamilies() []ECUFamily { load(); return ecuFamilies }
