// Package wican holds what YotaFlash puts on a WiCAN Pro to flash there: the
// Berry script its script engine runs (toyota_gen2.be). See README.md.
package wican

import _ "embed"

// ToyotaGen2 is the Toyota Denso Gen-2 reflash script.
//
//go:embed toyota_gen2.be
var ToyotaGen2 []byte
