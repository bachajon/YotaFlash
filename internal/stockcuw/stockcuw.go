// Package stockcuw resolves an installed calibration to its registry-authenticated
// stock CUW image. It does not infer installed identities from update source lists.
package stockcuw

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/bachajon/YotaFlash/internal/apppaths"
	"github.com/bachajon/YotaFlash/internal/firmware"
	"github.com/bachajon/YotaFlash/internal/registry"
)

// Match is a decoded stock image and the authenticated package it came from.
// SHA256 is the package hash, not the image hash. File is the actual file path
// or a "selected CUW: <registry filename>" provenance label for supplied bytes.
type Match struct {
	Data   []byte
	File   string
	SHA256 string
}

// Resolver resolves exactly the installed ROM calibration, module (engine or
// transmission), and byte size. Overrides must uphold Lookup's trust contract.
type Resolver func(calibration, module string, size int) (Match, error)

// Lookup searches apppaths.CUWDirs for a registry-known package installing this
// exact calibration. A familiar filename alone never authenticates a package.
func Lookup(calibration, module string, size int) (Match, error) {
	if err := registry.Err(); err != nil {
		return Match{}, err
	}
	entry := registry.Calibration(calibration)
	if entry == nil {
		return Match{}, fmt.Errorf("no stock CUW registered for installed %s", calibration)
	}
	return lookup(calibration, module, size, []registry.Entry{*entry}, apppaths.CUWDirs())
}

const maxPackageBytes = 32 << 20
const maxScanFiles = 256

// lookup keeps synthetic catalogs private to tests; production registry data is
// never mutated. Scan bounds limit work on renamed, unrelated user packages.
func lookup(calibration, module string, size int, entries []registry.Entry, dirs []string) (Match, error) {
	var refs []registry.CUWRef
	for _, entry := range entries {
		if entry.ID == calibration && entry.Module == module && entry.Size == size {
			refs = append(refs, entry.CUWs...)
		}
	}
	known := make(map[string]bool)
	var names []string
	for _, ref := range refs {
		hash, err := hex.DecodeString(ref.SHA256)
		if err != nil || len(hash) != sha256.Size || ref.Attachment != module {
			continue
		}
		known[strings.ToLower(ref.SHA256)] = true
		if ref.File != "" && filepath.Base(ref.File) == ref.File {
			names = append(names, ref.File)
		}
	}
	if len(known) == 0 {
		return Match{}, fmt.Errorf("no stock CUW registered for installed %s %s (%#x bytes)", module, calibration, size)
	}
	seen := make(map[string]bool)
	var failures []error
	try := func(path string) (Match, bool) {
		path = filepath.Clean(path)
		if seen[path] {
			return Match{}, false
		}
		seen[path] = true
		data, err := readPackage(path)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				failures = append(failures, fmt.Errorf("%s: %w", path, err))
			}
			return Match{}, false
		}
		sum := fmt.Sprintf("%x", sha256.Sum256(data))
		if !known[sum] {
			failures = append(failures, fmt.Errorf("%s: package SHA256 is not registered for %s", path, calibration))
			return Match{}, false
		}
		image, err := decode(data, calibration, module, size)
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", path, err))
			return Match{}, false
		}
		return Match{Data: image, File: path, SHA256: sum}, true
	}
	// Prefer expected filenames in directory priority order, then accept the
	// identical package under a different .cuw name based solely on its hash.
	for _, dir := range dirs {
		for _, name := range names {
			if match, ok := try(filepath.Join(dir, name)); ok {
				return match, nil
			}
		}
	}
	scanned := 0
	for _, dir := range dirs {
		files, err := os.ReadDir(dir)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				failures = append(failures, err)
			}
			continue
		}
		for _, file := range files {
			if file.IsDir() || !strings.EqualFold(filepath.Ext(file.Name()), ".cuw") {
				continue
			}
			path := filepath.Join(dir, file.Name())
			if seen[filepath.Clean(path)] {
				continue
			}
			if scanned >= maxScanFiles {
				break
			}
			scanned++
			if match, ok := try(path); ok {
				return match, nil
			}
		}
	}
	return Match{}, fmt.Errorf("no authenticated stock CUW found for installed %s %s (%#x bytes): %w", module, calibration, size, errors.Join(append([]error{os.ErrNotExist}, failures...)...))
}

func readPackage(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxPackageBytes {
		return nil, errors.New("CUW is not a regular file within the 32 MiB limit")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxPackageBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxPackageBytes {
		return nil, errors.New("CUW exceeds 32 MiB")
	}
	return data, nil
}

func decode(data []byte, calibration, module string, size int) ([]byte, error) {
	container, err := firmware.ParseCUW(data)
	if err != nil {
		return nil, err
	}
	images, err := container.Images()
	if err != nil {
		return nil, err
	}
	imageModule := module
	if module == "transmission" {
		imageModule = "gearbox"
	}
	var selected []byte
	for _, image := range images {
		if image.Calibration != calibration || image.Module != imageModule || len(image.Data) != size {
			continue
		}
		if selected != nil {
			return nil, errors.New("multiple matching stock attachments")
		}
		selected = image.Data
	}
	if selected == nil {
		return nil, errors.New("package has no exact installed calibration/module/size attachment")
	}
	if len(selected) < 0x3088 || !bytes.Equal(selected[0x1000:0x1024], selected[len(selected)-36:]) {
		return nil, errors.New("stock attachment lacks mirrored metadata")
	}
	if _, err := firmware.SelfCheck(selected); err != nil {
		return nil, fmt.Errorf("stock attachment self-check: %w", err)
	}
	return selected, nil
}
