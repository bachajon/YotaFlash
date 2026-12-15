package stockcuw

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"strings"

	"github.com/bachajon/YotaFlash/internal/registry"
)

// PreferCUW tries the selected CUW's authenticated destination attachment before
// next (nil means Lookup). It snapshots data, trusts only a registry-known raw
// package hash for the exact installed calibration/module/size, and never uses
// update source lists or a patched BIN as a stock identity. Nonmatches and invalid
// attachments fall through to next without attempting any loader passwords.
func PreferCUW(data []byte, next Resolver) Resolver {
	return preferCUW(data, next, registry.Calibrations())
}

type stockKey struct {
	calibration, module string
	size                int
}

// preferCUW accepts a private catalog for tests, without mutating the registry.
func preferCUW(data []byte, next Resolver, entries []registry.Entry) Resolver {
	if next == nil {
		next = Lookup
	}
	if len(data) == 0 || len(data) > maxPackageBytes {
		return next
	}
	data = bytes.Clone(data)
	sum := fmt.Sprintf("%x", sha256.Sum256(data))
	known := make(map[stockKey]string)
	for _, entry := range entries {
		for _, ref := range entry.CUWs {
			if strings.EqualFold(ref.SHA256, sum) && ref.Attachment == entry.Module {
				known[stockKey{entry.ID, entry.Module, entry.Size}] = ref.File
			}
		}
	}
	// Avoid an unnecessary resolver layer for unregistered packages (including
	// synthetic updates and modified CUWs) or updates assembled from BINs.
	if len(known) == 0 {
		return next
	}
	return func(calibration, module string, size int) (Match, error) {
		if file, ok := known[stockKey{calibration, module, size}]; ok {
			if image, err := decode(data, calibration, module, size); err == nil {
				return Match{Data: image, File: "selected CUW: " + file, SHA256: sum}, nil
			}
		}
		return next(calibration, module, size)
	}
}
