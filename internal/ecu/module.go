package ecu

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/bachajon/YotaFlash/internal/firmware"
)

// Module is one flash core of the Gen-2 powertrain ECM: the engine or the
// transmission controller (TCM). Both read over 23 15 01 on their diagnostic
// pair and program through the same native loader on their own CAN pair.
type Module struct {
	Name        string // "engine" or "transmission"
	diag        address
	tx, rx      uint16 // the native loader pair once armed
	setup, kind []byte // the login words before the password
	sizes       []int  // flash sizes of its calibrations
	calibration *regexp.Regexp
}

// The login words sit in every image's metadata block: setup is bytes 28-29
// and 32-35, kind is bytes 30-31 (engine 20 07 07 00 01 00 02 00, TCM 20 07 01
// 00 03 00 04 00), as Toyota's tool and PCMflash both send them.
var (
	Engine = Module{Name: "engine", diag: toyota, tx: 1, rx: 2,
		setup: []byte{0x20, 7, 1, 0, 2, 0}, kind: []byte{7, 0},
		sizes: []int{0x180000, 0x200000}, calibration: engineCalibration}
	Transmission = Module{Name: "transmission", diag: gearbox, tx: 3, rx: 4,
		setup: []byte{0x20, 7, 3, 0, 4, 0}, kind: []byte{1, 0},
		sizes: []int{tcmSize}, calibration: regexp.MustCompile(`^89665-[0-9A-Z]{5}-[0-9A-Z]?$`)}
)

// ModuleNamed resolves a module name: engine (ecm) or transmission (gearbox, tcm).
func ModuleNamed(name string) (Module, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "", "engine", "ecm":
		return Engine, nil
	case "transmission", "gearbox", "tcm":
		return Transmission, nil
	}
	return Module{}, fmt.Errorf("unknown module %q (engine or transmission)", name)
}

// ModuleOf is the module an image programs, by its calibration and size.
func ModuleOf(image []byte) (Module, error) {
	cal := firmware.Calibration(image)
	for _, m := range []Module{Engine, Transmission} {
		if m.calibration.MatchString(cal) {
			if !m.Sized(len(image)) {
				return Module{}, fmt.Errorf("%s is a %s calibration, but the image is %#x bytes", cal, m.Name, len(image))
			}
			return m, nil
		}
	}
	return Module{}, fmt.Errorf("not an engine or transmission calibration: %q", cal)
}

// Sized reports a flash size this module's calibrations use.
func (m Module) Sized(size int) bool { return slices.Contains(m.sizes, size) }

// Label names the module for people.
func (m Module) Label() string {
	if m.Name == "transmission" {
		return "transmission (TCM)"
	}
	return "engine ECM"
}

// Image is the firmware attachment name of the module's CUW images.
func (m Module) Image() string {
	if m.Name == "transmission" {
		return "gearbox"
	}
	return "engine"
}

// supportedFlashSize reports a flash size some module programs.
func supportedFlashSize(size int) bool { return Engine.Sized(size) || Transmission.Sized(size) }
