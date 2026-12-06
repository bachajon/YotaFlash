package registry

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/bachajon/YotaFlash/internal/apppaths"
	"github.com/bachajon/YotaFlash/internal/firmware"
)

// Fingerprints identify files by exact bytes. Local labels never enter the
// calibrated stock-image lookup used by the writer.
type Fingerprint struct {
	Name         string         `json:"name"`
	SHA256       string         `json:"sha256"`
	Format       string         `json:"format"`
	Label        string         `json:"label"`
	Calibrations []string       `json:"calibrations,omitempty"`
	Children     []PackageImage `json:"children,omitempty"`
}

// PackageImage identifies a plaintext BIN decoded from this exact CUW.
type PackageImage struct {
	SHA256      string `json:"sha256"`
	Calibration string `json:"calibration"`
	Module      string `json:"module"`
}

func fileDigest(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

// Fingerprints includes the embedded hashes even on installations with no
// Toyota files. The optional local metadata file can identify privately held
// tunes by hash without distributing their contents.
func Fingerprints() ([]Fingerprint, error) {
	if err := Err(); err != nil {
		return nil, err
	}
	byHash := map[string]Fingerprint{}
	add := func(ref Fingerprint, cal string) {
		if prior, ok := byHash[ref.SHA256]; ok {
			for _, image := range ref.Children {
				if !slices.Contains(prior.Children, image) {
					prior.Children = append(prior.Children, image)
				}
			}
			ref = prior
		}
		if cal != "" && !slices.Contains(ref.Calibrations, cal) {
			ref.Calibrations = append(ref.Calibrations, cal)
		}
		byHash[ref.SHA256] = ref
	}
	for _, cal := range Calibrations() {
		for _, pkg := range cal.CUWs {
			ref := Fingerprint{Name: pkg.File, SHA256: pkg.SHA256, Format: "CUW", Label: "Stock package"}
			if validDigest(pkg.ImageSHA256) {
				ref.Children = []PackageImage{{SHA256: pkg.ImageSHA256, Calibration: cal.ID, Module: pkg.Attachment}}
			}
			add(ref, cal.ID)
		}
		for _, hash := range cal.Images {
			add(Fingerprint{Name: cal.ID, SHA256: hash, Format: "BIN", Label: "Known calibration"}, cal.ID)
		}
	}

	// Keep returning usable entries if a local reference file or package
	// directory cannot be read. Saved BINs can still be exported.
	var warnings []error
	local, err := os.ReadFile(filepath.Join(LocalDir(), "references.json"))
	if err == nil {
		var refs []Fingerprint
		if err := json.Unmarshal(local, &refs); err != nil {
			warnings = append(warnings, fmt.Errorf("references.json: %w", err))
		} else {
			for _, f := range refs {
				if !validDigest(f.SHA256) || f.Name == "" || (f.Format != "CUW" && f.Format != "BIN") {
					warnings = append(warnings, fmt.Errorf("invalid reference %q in references.json", f.Name))
					continue
				}
				if f.Label == "" {
					f.Label = "Local reference"
				}
				add(f, "")
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		warnings = append(warnings, err)
	}

	dirs := apppaths.CUWDirs()
	if os.Getenv("YOTAFLASH_CUW_DIR") == "" && os.Getenv("YOTAFLASH_STATE_DIR") == "" {
		if home, err := os.UserHomeDir(); err == nil {
			dirs = append(dirs, filepath.Join(home, "git", "yotaflash", "cuw"))
		}
	}
	seen := map[string]bool{}
	for _, dir := range dirs {
		if seen[dir] {
			continue
		}
		seen[dir] = true
		files, err := os.ReadDir(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			warnings = append(warnings, err)
			continue
		}
		for _, f := range files {
			if !f.Type().IsRegular() || !strings.EqualFold(filepath.Ext(f.Name()), ".cuw") {
				continue
			}
			path := filepath.Join(dir, f.Name())
			hash, err := fileDigest(path)
			if err != nil {
				warnings = append(warnings, err)
				continue
			}
			if len(byHash[hash].Children) != 0 {
				continue
			}
			children, err := localPackageImages(path, hash)
			if err != nil {
				warnings = append(warnings, err)
			}
			add(Fingerprint{Name: f.Name(), SHA256: hash, Format: "CUW", Label: "Local package", Children: children}, "")
		}
	}

	out := make([]Fingerprint, 0, len(byHash))
	for _, f := range byHash {
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Format != out[j].Format {
			return out[i].Format == "CUW"
		}
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].SHA256 < out[j].SHA256
	})
	return out, errors.Join(warnings...)
}

// Keep opaque and oversized CUWs searchable by their container hash. Only
// decode complete packages within the UI's supported 8 MiB import size.
func localPackageImages(path, digest string) ([]PackageImage, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	const limit = 8 << 20
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(data) > limit {
		return nil, err
	}
	if fmt.Sprintf("%x", sha256.Sum256(data)) != digest {
		return nil, fmt.Errorf("%s changed while reading its attachments", filepath.Base(path))
	}
	images, err := firmware.DecodeImages(data, filepath.Base(path))
	if err != nil {
		return nil, nil
	}
	out := make([]PackageImage, 0, len(images))
	for _, image := range images {
		module := image.Module
		if module == "gearbox" {
			module = "transmission"
		}
		out = append(out, PackageImage{SHA256: fmt.Sprintf("%x", sha256.Sum256(image.Data)), Calibration: image.Calibration, Module: module})
	}
	return out, nil
}
