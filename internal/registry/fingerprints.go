package registry

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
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
	OBDCVN       *OBDReference  `json:"obd_cvn,omitempty"`
	Name         string         `json:"name"`
	SHA256       string         `json:"sha256"`
	Format       string         `json:"format"`
	Label        string         `json:"label"`
	Calibrations []string       `json:"calibrations,omitempty"`
	Children     []PackageImage `json:"children,omitempty"`
	LocalFiles   []string       `json:"localFiles,omitempty"` // paths verified during this disk scan
}

// PackageImage identifies a plaintext BIN decoded from this exact CUW.
type PackageImage struct {
	SHA256      string `json:"sha256"`
	Calibration string `json:"calibration"`
	Module      string `json:"module"`
}

func inspectFile(path string) (digest string, cuw bool, err error) {
	f, err := os.Open(path)
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	reader := bufio.NewReader(f)
	prefix, _ := reader.Peek(16)
	cuw = firmware.IsCUW(prefix)
	h := sha256.New()
	if _, err := io.Copy(h, reader); err != nil {
		return "", false, err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), cuw, nil
}

func localReferences() ([]Fingerprint, error) {
	data, err := os.ReadFile(filepath.Join(LocalDir(), "references.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var refs []Fingerprint
	if err := json.Unmarshal(data, &refs); err != nil {
		return nil, fmt.Errorf("references.json: %w", err)
	}
	return refs, nil
}

// BINCVN looks up observations by full file digest, independently of write checks.
func BINCVN(sha string) (*OBDReference, error) {
	var result *OBDReference
	if entry := ByImage(sha); entry != nil {
		if ref, ok := entry.OBDCVNs[sha]; ok {
			result = &ref
		}
	}
	local, err := localReferences()
	if err != nil {
		return nil, err
	}
	for _, f := range local {
		if f.Format != "BIN" || f.SHA256 != sha || f.OBDCVN == nil {
			continue
		}
		ref := *f.OBDCVN
		raw, err := hex.DecodeString(ref.Value)
		if err != nil || len(raw) != 4 || strings.TrimSpace(ref.Note) == "" {
			return nil, errors.New("invalid OBD CVN reference for this BIN")
		}
		ref.Value = strings.ToUpper(ref.Value)
		if result != nil && result.Value != ref.Value {
			return nil, errors.New("conflicting OBD CVN references for this BIN")
		}
		result = &ref
	}
	return result, nil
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
	local, err := localReferences()
	if err != nil {
		warnings = append(warnings, err)
	}
	for _, f := range local {
		if !validDigest(f.SHA256) || f.Name == "" || (f.Format != "CUW" && f.Format != "BIN") {
			warnings = append(warnings, fmt.Errorf("invalid reference %q in references.json", f.Name))
			continue
		}
		if f.Label == "" {
			f.Label = "Local reference"
		}
		f.LocalFiles = nil // only a successful disk scan establishes presence
		add(f, "")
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
			if strings.HasPrefix(f.Name(), ".yotaflash-import-") {
				continue
			}
			path := filepath.Join(dir, f.Name())
			if !f.Type().IsRegular() {
				if f.Type()&os.ModeSymlink == 0 {
					continue
				}
				info, err := os.Stat(path)
				if errors.Is(err, os.ErrNotExist) {
					continue
				}
				if err != nil {
					warnings = append(warnings, err)
					continue
				}
				if !info.Mode().IsRegular() {
					continue
				}
			}
			hash, isCUW, err := inspectFile(path)
			if err != nil {
				warnings = append(warnings, err)
				continue
			}
			ref, known := byHash[hash]
			if !known {
				if !isCUW && !strings.EqualFold(filepath.Ext(f.Name()), ".cuw") {
					continue
				}
				ref = Fingerprint{Name: f.Name(), SHA256: hash, Format: "CUW", Label: "Local package"}
			}
			if ref.Format == "CUW" && len(ref.Children) == 0 && isCUW {
				children, err := localPackageImages(path, hash)
				if err != nil {
					warnings = append(warnings, err)
				}
				ref.Children = children
			}
			if !slices.Contains(ref.LocalFiles, path) {
				ref.LocalFiles = append(ref.LocalFiles, path)
			}
			byHash[hash] = ref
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
	data, err := readVerifiedFile(path, digest)
	if err != nil {
		return nil, err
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

// Recheck the exact bytes used for a handoff even if a file was replaced
// between the directory scan and opening a row.
func readVerifiedFile(path, digest string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	const limit = 8 << 20
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if len(data) > limit {
		return nil, fmt.Errorf("%s exceeds the 8 MiB open limit", filepath.Base(path))
	}
	if fmt.Sprintf("%x", sha256.Sum256(data)) != digest {
		return nil, fmt.Errorf("%s changed on disk", filepath.Base(path))
	}
	return data, nil
}

// OpenFile returns a loose registry file or a decoded package attachment by
// digest. It uses only paths discovered in the configured package directories.
func OpenFile(digest string) ([]byte, error) {
	if !validDigest(digest) {
		return nil, os.ErrInvalid
	}
	refs, scanErr := Fingerprints()
	var warnings []error
	for _, ref := range refs {
		direct := ref.SHA256 == digest
		if !direct && !slices.ContainsFunc(ref.Children, func(c PackageImage) bool { return c.SHA256 == digest }) {
			continue
		}
		for _, path := range ref.LocalFiles {
			data, err := readVerifiedFile(path, ref.SHA256)
			if err != nil {
				warnings = append(warnings, err)
				continue
			}
			if direct {
				return data, nil
			}
			images, err := firmware.DecodeImages(data, filepath.Base(path))
			if err != nil {
				warnings = append(warnings, err)
				continue
			}
			for _, image := range images {
				if fmt.Sprintf("%x", sha256.Sum256(image.Data)) == digest {
					return image.Data, nil
				}
			}
			warnings = append(warnings, fmt.Errorf("%s does not contain the requested BIN fingerprint", filepath.Base(path)))
		}
	}
	if err := errors.Join(append(warnings, scanErr)...); err != nil {
		return nil, err
	}
	return nil, os.ErrNotExist
}
