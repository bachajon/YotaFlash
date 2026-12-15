// Package vecu holds the Virtual ECU's vehicle profiles and its listener: the
// vehicle sim:// and the reverse-engineering listener present, where its
// calibrations come from, and the annotated capture of what a tool sends.
package vecu

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/bachajon/YotaFlash/internal/apppaths"
	"github.com/bachajon/YotaFlash/internal/ecu"
)

// Profile is a vehicle the Virtual ECU presents.
type Profile struct {
	Name     string  `json:"name"`
	VIN      string  `json:"vin"`      // DID F190 and OBD 09 02; empty reports an unprogrammed spare
	Hardware string  `json:"hardware"` // DID 0105, e.g. "04L01"
	Notes    string  `json:"notes,omitempty"`
	Modules  Modules `json:"modules"`
	Engine   Source  `json:"engine"`
	TCM      Source  `json:"tcm"`
	Codes    Codes   `json:"codes"`
	// Write makes the arm routine start the native loader, so a write plays
	// along (in memory only). Without it the ECM refuses the arm.
	Write bool `json:"write"`
	// StartErased starts one core in the blank-app cold-boot loader for
	// recovery captures. Its source supplies size and the header password.
	StartErased string `json:"start_erased,omitempty"`
}

// Modules are the controllers on the bus besides the engine ECM, which every
// profile has.
type Modules struct {
	TCM      bool                       `json:"tcm"`                // the transmission core on 0x701/0x709
	Gateway  bool                       `json:"gateway"`            // the central gateway on 0x750 (extended addressing); the bench ECM has none
	Ignition *ecu.VirtualIgnitionConfig `json:"ignition,omitempty"` // optional E9 responder for CUW preparation captures
}

// Source is where a module's calibration comes from.
type Source struct {
	Kind string `json:"kind"` // synthetic, image, bin or cuw
	// Kind image: a stored image (the store under the state directory),
	// named by its SHA-256, or by calibration ID to take any stored image
	// of that calibration.
	SHA256      string `json:"sha256,omitempty"`
	Calibration string `json:"calibration,omitempty"`
	// Kinds bin and cuw: a file on this computer.
	Path string `json:"path,omitempty"`
	// Attachment picks a CUW's engine or transmission image.
	Attachment string `json:"attachment,omitempty"`
}

// Codes are the trouble codes the vehicle reports.
type Codes struct {
	Bench        bool     `json:"bench,omitempty"` // the bench 04B82 ECM's capture (November 21, 2026)
	Engine       []string `json:"engine,omitempty"`
	Transmission []string `json:"transmission,omitempty"`
}

// Source kinds.
const (
	Synthetic = "synthetic"
	Image     = "image"
	BIN       = "bin"
	CUW       = "cuw"
)

// DefaultName is the profile sim:// presents until another is chosen.
const DefaultName = "Synthetic demo"

var vinPattern = regexp.MustCompile(`^[A-HJ-NPR-Z0-9]{17}$`)

// Validate checks a profile before it is saved or used.
func (p Profile) Validate() error {
	if strings.TrimSpace(p.Name) != p.Name || p.Name == "" || len(p.Name) > 64 || !printable(p.Name) {
		return fmt.Errorf("a profile name is 1 to 64 printable characters without leading or trailing spaces")
	}
	if p.VIN != "" && !vinPattern.MatchString(p.VIN) {
		return fmt.Errorf("a VIN is 17 characters of A-Z (not I, O or Q) and 0-9")
	}
	if len(p.Hardware) > 16 || !printable(p.Hardware) {
		return fmt.Errorf("the hardware ID is at most 16 printable characters")
	}
	if len(p.Notes) > 2000 {
		return fmt.Errorf("notes are at most 2000 characters")
	}
	if p.StartErased != "" {
		if p.StartErased != "engine" && p.StartErased != "transmission" {
			return fmt.Errorf("start_erased must be engine or transmission")
		}
		if !p.Write {
			return fmt.Errorf("start_erased requires virtual writes enabled")
		}
		if p.StartErased == "transmission" && (!p.Modules.TCM || p.TCM.Kind == Synthetic) {
			return fmt.Errorf("start_erased transmission requires a TCM image")
		}
	}
	if err := p.Engine.validate("engine"); err != nil {
		return err
	}
	if p.Modules.TCM {
		if err := p.TCM.validate("transmission"); err != nil {
			return err
		}
	}
	if len(p.Codes.Engine)+len(p.Codes.Transmission) > 64 {
		return fmt.Errorf("at most 64 trouble codes")
	}
	for _, code := range append(append([]string(nil), p.Codes.Engine...), p.Codes.Transmission...) {
		if _, err := ecu.ParseDTCID(code); err != nil {
			return err
		}
	}
	return nil
}

func (s Source) validate(module string) error {
	switch s.Kind {
	case Synthetic:
		return nil
	case Image:
		if s.SHA256 == "" && s.Calibration == "" {
			return fmt.Errorf("the %s needs a stored image's SHA-256 or a calibration ID", module)
		}
		if s.SHA256 != "" && !validSHA(s.SHA256) {
			return fmt.Errorf("the %s image is named by its SHA-256, 64 hex characters", module)
		}
		return nil
	case BIN:
		if s.Path == "" {
			return fmt.Errorf("choose the %s BIN file", module)
		}
	case CUW:
		if s.Path == "" {
			return fmt.Errorf("choose the %s CUW package", module)
		}
		if s.Attachment != "engine" && s.Attachment != "transmission" {
			return fmt.Errorf("choose the CUW's engine or transmission attachment for the %s", module)
		}
	default:
		return fmt.Errorf("the %s calibration source is synthetic, image, bin or cuw, not %q", module, s.Kind)
	}
	if len(s.Path) > 4096 || !printable(s.Path) {
		return fmt.Errorf("the %s file path is not a usable path", module)
	}
	return nil
}

func printable(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// Builtins are the profiles YotaFlash ships: the synthetic demo (sim://'s
// original behavior), two stock Tacomas by calibration ID — resolved from the
// image store, so the repository ships no Toyota files; upload the package
// (the registry names it and its SHA-256) or a matching read once — and a
// template for the user's own BIN.
func Builtins() []Profile {
	return []Profile{
		{
			Name: DefaultName, VIN: ecu.DemoIdentity.VIN, Hardware: ecu.DemoIdentity.Hardware,
			Notes:   "The synthetic 2 MiB image stamped 89663-04B82- with demo maps and valid ROM checksums, the bench ECM's trouble codes and its transmission core. No gateway, as on the bench.",
			Modules: Modules{TCM: true}, Engine: Source{Kind: Synthetic}, TCM: Source{Kind: Synthetic},
			Codes: Codes{Bench: true}, Write: true,
		},
		{
			Name: "2019 Tacoma AT after T-SB-0092-20", VIN: "3TMCZ5ANXKM000002", Hardware: "04L01",
			Notes:   "Stock 89663-04B33- engine and 89665-04072- transmission, behind a central gateway. Hardware 04L01 is what the 04B31 truck reports in DID 0105. The images come from the store: upload T-0022-20 - 04B33.cuw or matching reads once.",
			Modules: Modules{TCM: true, Gateway: true},
			Engine:  Source{Kind: Image, Calibration: "89663-04B33-"},
			TCM:     Source{Kind: Image, Calibration: "89665-04072-"},
			Write:   true,
		},
		{
			Name: "2020 Tacoma AT", VIN: "3TMCZ5ANXLM000003", Hardware: "04L50",
			Notes:   "Stock 89663-04B82- engine and 89665-04101- transmission, behind a central gateway. The 04B8x bench mule is hardware 89661-04L50. The images come from the store: upload T-0012-21 - 04B82.cuw or matching reads once.",
			Modules: Modules{TCM: true, Gateway: true},
			Engine:  Source{Kind: Image, Calibration: "89663-04B82-"},
			TCM:     Source{Kind: Image, Calibration: "89665-04101-"},
			Write:   true,
		},
		{
			Name: "Your own BIN", VIN: "", Hardware: "04L01",
			Notes:   "Choose a 1.5 or 2 MiB engine BIN, such as a dump of your own ECM, then save the profile under a new name.",
			Modules: Modules{TCM: true}, Engine: Source{Kind: BIN}, TCM: Source{Kind: Synthetic},
			Write: true,
		},
	}
}

// Builtin returns the shipped profile of that name.
func Builtin(name string) (Profile, bool) {
	for _, p := range Builtins() {
		if strings.EqualFold(p.Name, name) {
			return p, true
		}
	}
	return Profile{}, false
}

// CUWDir is the preferred directory for user-supplied Toyota packages.
func CUWDir() string { return apppaths.CUWDirs()[0] }

// CUWFiles lists each available package once, including legacy locations.
func CUWFiles() []string {
	names := make(map[string]bool)
	var out []string
	for _, dir := range apppaths.CUWDirs() {
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if !e.IsDir() && strings.EqualFold(filepath.Ext(e.Name()), ".cuw") && !names[e.Name()] {
				names[e.Name()] = true
				out = append(out, e.Name())
			}
		}
	}
	sort.Strings(out)
	return out
}

func resolvePath(path string) (string, error) {
	if filepath.IsAbs(path) {
		return path, nil
	}
	if _, err := os.Stat(path); err == nil {
		return filepath.Abs(path)
	}
	for _, dir := range apppaths.CUWDirs() {
		candidate := filepath.Join(dir, path)
		if _, err := os.Stat(candidate); err == nil {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("%s: file not found in the working directory or CUW directories", path)
}

func StateDir() string { return apppaths.ProfileRoot() }
