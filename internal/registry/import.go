package registry

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/bachajon/YotaFlash/internal/apppaths"
	"github.com/bachajon/YotaFlash/internal/firmware"
)

type ImportedCUW struct {
	Name           string `json:"name"`
	SHA256         string `json:"sha256"`
	AlreadyPresent bool   `json:"alreadyPresent"`
}

var importMu sync.Mutex

// ImportCUW identifies the uploaded bytes before choosing a storage name.
// Registering a package does not select it for writing.
func ImportCUW(name string, data []byte) (ImportedCUW, error) {
	hash := fmt.Sprintf("%x", sha256.Sum256(data))
	result := ImportedCUW{SHA256: hash}
	pkg, err := firmware.ParseCUW(data)
	if err != nil {
		return result, fmt.Errorf("%w: %v", os.ErrInvalid, err)
	}
	if len(pkg.Attachments) == 0 {
		return result, fmt.Errorf("%w: CUW contains no attachments", os.ErrInvalid)
	}

	importMu.Lock()
	defer importMu.Unlock()
	refs, _ := Fingerprints() // A read error in another folder need not prevent this import.
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	if !filepath.IsLocal(name) || strings.HasPrefix(name, ".") || len(name) > 180 || strings.ContainsAny(name, "<>:\"|?*") || strings.IndexFunc(name, func(r rune) bool { return r < 32 || r == 127 }) >= 0 {
		name = hash + ".cuw"
	}
	if !strings.EqualFold(filepath.Ext(name), ".cuw") {
		name += ".cuw"
	}
	for _, ref := range refs {
		if ref.Format != "CUW" {
			continue
		}
		if ref.SHA256 == hash {
			if len(ref.LocalFiles) != 0 {
				result.Name, result.AlreadyPresent = filepath.Base(ref.LocalFiles[0]), true
				return result, nil
			}
			if len(ByCUW(hash)) > 0 {
				name = ref.Name // canonical name from the embedded stock catalog
			}
		} else if strings.EqualFold(name, ref.Name) {
			name = hash + ".cuw"
		}
	}

	dir := apppaths.CUWDirs()[0]
	if err := os.MkdirAll(dir, 0700); err != nil {
		return result, err
	}
	tmp, err := os.CreateTemp(dir, ".yotaflash-import-*")
	if err != nil {
		return result, err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync()
	}
	closeErr := tmp.Close()
	if err != nil {
		return result, err
	}
	if closeErr != nil {
		return result, closeErr
	}

	for _, candidate := range []string{name, hash + ".cuw"} {
		path := filepath.Join(dir, candidate)
		// Publish the complete file without replacing anything at the destination.
		if err := os.Link(tmp.Name(), path); err == nil {
			result.Name = candidate
			return result, nil
		} else if !errors.Is(err, os.ErrExist) {
			return result, err
		}
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		existing, _, err := inspectFile(path)
		if err == nil && existing == hash {
			result.Name, result.AlreadyPresent = candidate, true
			return result, nil
		}
	}
	return result, fmt.Errorf("a different file already occupies the destination for %s", hash)
}
