package vecu

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bachajon/YotaFlash/internal/ecu"
	"github.com/bachajon/YotaFlash/internal/firmware"
	"github.com/bachajon/YotaFlash/internal/tune"
)

// SyntheticEngine is the synthetic demo's engine flash: the reader's
// deterministic virtual image, stamped as a 04B82 calibration with demo maps
// and valid ROM checksums so it can be tuned and written.
func SyntheticEngine() []byte {
	image := ecu.VirtualFlashImage(0x200000)
	meta := ecu.VirtualMetadata("89663-04B82-") // the shared loader layout and a 04B82 password
	copy(image[0x1000:], meta)
	copy(image[len(image)-36:], meta)
	clear(image[0x3082:0x3084]) // the 0x3082 field is zero in factory images
	tune.DemoMaps(image)        // synthetic maps, so the tune page has something to edit
	profile, err := firmware.Lookup(image)
	if err == nil {
		image, err = firmware.Fix(image, profile)
	}
	if err != nil {
		panic("synthetic engine image: " + err.Error()) // fixed inputs, so a failure is a bug
	}
	return image
}

// Vehicle is a resolved profile: its images and what a tool reads from them.
type Vehicle struct {
	programmedVIN *atomic.Pointer[string] // persistent within this simulated vehicle, across diagnostic connections
	Profile       Profile
	Engine        []byte
	Gearbox       []byte // nil for the synthetic transmission core or none
	Info          Identity
}

// Identity is what a tool reads from the vehicle, for the page.
type Identity struct {
	Engine       ModuleInfo  `json:"engine"`
	Transmission *ModuleInfo `json:"transmission,omitempty"`
}

// ModuleInfo describes one module's calibration as its image reports it.
type ModuleInfo struct {
	Source      string `json:"source"`
	Calibration string `json:"calibration"` // 89663-04B33-, ROM 0x100C
	CID         string `json:"cid"`         // DID F181's form, 8966304B3300
	CVN         string `json:"cvn,omitempty"`
	Bytes       int    `json:"bytes,omitempty"`
	Checksums   string `json:"checksums,omitempty"` // match, differ, or why they cannot be checked
}

// Resolve loads a profile's images.
func Resolve(p Profile) (Vehicle, error) {
	if err := p.Validate(); err != nil {
		return Vehicle{}, err
	}
	v := Vehicle{Profile: p, programmedVIN: new(atomic.Pointer[string])}
	var err error
	if v.Engine, v.Info.Engine.Source, err = load(p.Engine, "engine"); err != nil {
		return Vehicle{}, fmt.Errorf("engine: %w", err)
	}
	v.Info.Engine = describe(v.Engine, v.Info.Engine.Source)
	if p.Modules.TCM {
		var source string
		if v.Gearbox, source, err = load(p.TCM, "gearbox"); err != nil {
			return Vehicle{}, fmt.Errorf("transmission: %w", err)
		}
		info := ModuleInfo{Source: source, Calibration: "89665-04101-", CID: "896650410100"}
		if v.Gearbox != nil {
			info = describe(v.Gearbox, source)
		}
		v.Info.Transmission = &info
	}
	return v, nil
}

func describe(image []byte, source string) ModuleInfo {
	info := ModuleInfo{Source: source, Calibration: firmware.Calibration(image), Bytes: len(image)}
	if len(info.Calibration) >= 11 {
		info.CID = strings.ReplaceAll(info.Calibration[:11], "-", "") + "00"
	}
	if len(image) >= 0x3088 {
		c := image[0x3084:0x3088]
		info.CVN = fmt.Sprintf("%02X%02X%02X%02X", c[3], c[2], c[1], c[0])
	}
	switch _, err := firmware.SelfCheck(image); {
	case err == nil && firmware.Verified(image):
		info.Checksums = "match"
	case err == nil:
		info.Checksums = "match (unverified calibration, self-checked)"
	default:
		if _, err := firmware.Rule(image); err != nil {
			info.Checksums = "no checksum rule for this part number and size"
		} else {
			info.Checksums = "differ"
		}
	}
	return info
}

// load reads one module's image ("engine" or "gearbox"); a synthetic
// transmission core has none.
func load(s Source, module string) ([]byte, string, error) {
	if s.Kind == Synthetic {
		if module == "engine" {
			return syntheticEngine(), "synthetic", nil
		}
		return nil, "synthetic (the bench capture's ID, no flash)", nil
	}
	var path, label string
	if s.Kind == Image {
		sha := s.SHA256
		if sha == "" {
			stored, ok := FindImage(s.Calibration, module)
			if !ok {
				return nil, "", needImage(s.Calibration, module)
			}
			sha = stored.SHA256
		} else if _, err := LoadImage(sha); err != nil {
			name := s.Calibration
			if name == "" {
				name = "image"
			}
			return nil, "", needImage(name+" "+sha[:12]+"…", module)
		}
		path = imagePath(sha)
		label = "stored " + sha[:12] + "…"
	} else {
		var err error
		path, err = resolvePath(s.Path)
		if err != nil {
			return nil, "", err
		}
		label = path
	}
	if s.Kind == CUW {
		label = fmt.Sprintf("%s (%s attachment)", path, s.Attachment)
		if (s.Attachment == "engine") != (module == "engine") {
			return nil, "", fmt.Errorf("the %s attachment cannot be the %s's calibration", s.Attachment, moduleName[module])
		}
	}
	images, err := cachedImages(path)
	if err != nil {
		return nil, "", err
	}
	image, err := firmware.SelectImage(images, module, "")
	if err != nil {
		var found []string
		for _, im := range images {
			found = append(found, moduleName[im.Module]+" "+im.Calibration)
		}
		return nil, "", fmt.Errorf("%s holds no %s image (it has %s)", path, moduleName[module], strings.Join(found, ", "))
	}
	return bytes.Clone(image.Data), label, nil
}

// moduleName is the page's name for an internal/firmware module.
var moduleName = map[string]string{"engine": "engine", "gearbox": "transmission"}

var (
	synthetic     []byte
	syntheticOnce sync.Once
)

func syntheticEngine() []byte {
	syntheticOnce.Do(func() { synthetic = SyntheticEngine() })
	return bytes.Clone(synthetic)
}

// The decoded images of recently used files, so listing profiles does not
// decode every CUW each time. A changed file is decoded again.
var cache = struct {
	sync.Mutex
	entries map[string]cacheEntry
}{entries: map[string]cacheEntry{}}

type cacheEntry struct {
	size    int64
	modTime time.Time
	images  []firmware.Image
}

func cachedImages(path string) ([]firmware.Image, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%s is a directory", path)
	}
	if info.Size() > 64<<20 {
		return nil, fmt.Errorf("%s is too large for a calibration (%d bytes)", path, info.Size())
	}
	cache.Lock()
	entry, ok := cache.entries[path]
	cache.Unlock()
	if ok && entry.size == info.Size() && entry.modTime.Equal(info.ModTime()) {
		return entry.images, nil
	}
	images, err := firmware.LoadImages(path)
	if err != nil {
		return nil, err
	}
	cache.Lock()
	if len(cache.entries) >= 16 {
		clear(cache.entries)
	}
	cache.entries[path] = cacheEntry{info.Size(), info.ModTime(), images}
	cache.Unlock()
	return images, nil
}

// Faults are the trouble codes the profile reports, in a new store.
func (v Vehicle) Faults() *ecu.VirtualFaults {
	if v.Profile.Codes.Bench {
		return ecu.NewVirtualFaults()
	}
	f, err := ecu.NewVirtualFaultsFor(v.Profile.Codes.Engine, v.Profile.Codes.Transmission)
	if err != nil { // Validate parsed every code
		panic(err)
	}
	return f
}

// Identity is what the ECM reports besides the engine flash.
func (v Vehicle) Identity() ecu.VirtualIdentity {
	return ecu.VirtualIdentity{VIN: v.Profile.VIN, ProgrammedVIN: v.programmedVIN, Hardware: v.Profile.Hardware, TCM: v.Profile.Modules.TCM, Gearbox: v.Gearbox}
}

// Bench builds the listener's virtual bus from the vehicle's current images.
func (v Vehicle) Bench(engine, gearbox []byte, faults *ecu.VirtualFaults) (*ecu.VirtualBench, error) {
	id := v.Identity()
	id.Gearbox = gearbox
	return ecu.NewVirtualBench(ecu.BenchConfig{Engine: engine, Identity: id, Gateway: v.Profile.Modules.Gateway,
		Ignition: v.Profile.Modules.Ignition, Write: v.Profile.Write, Faults: faults, StartErased: v.Profile.StartErased})
}
