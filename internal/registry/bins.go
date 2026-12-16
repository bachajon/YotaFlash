package registry

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bachajon/YotaFlash/internal/apppaths"
	"github.com/bachajon/YotaFlash/internal/firmware"
)

// Windows does not allow concurrent replacement of the same destination file.
// Serialize the short publish transaction so simultaneous reads/tunes sharing
// a digest cannot race while replacing the blob or its receipt.
var saveMu sync.Mutex

// LocalDir holds the user's private registry, including the BINs and any local
// fingerprint references. The browser demo supplies an isolated state directory.
func LocalDir() string {
	if dir := os.Getenv("YOTAFLASH_REGISTRY_DIR"); dir != "" {
		return dir
	}
	if os.Getenv("YOTAFLASH_STATE_DIR") == "" {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, "yotaflash", "registry")
		}
	}
	return filepath.Join(apppaths.Root(), "registry")
}

type SavedBIN struct {
	SHA256      string    `json:"sha256"`
	Name        string    `json:"name"`
	Source      string    `json:"source"`
	Module      string    `json:"module,omitempty"`
	Calibration string    `json:"calibration,omitempty"`
	Size        int       `json:"size"`
	SavedAt     time.Time `json:"savedAt"`
}

func validDigest(s string) bool {
	_, err := hex.DecodeString(s)
	return len(s) == sha256.Size*2 && s == strings.ToLower(s) && err == nil
}

func validSource(s string) bool { return s == "read" || s == "tune" || s == "virtual" }

func (s SavedBIN) receipt() string { return s.SHA256 + "." + s.Source + ".json" }

func replaceFile(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".saving-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return renameReplace(f.Name(), path)
}

// SaveBIN publishes the receipt only after the entire blob is on disk. Each
// digest and source has its own receipt, so two processes cannot lose other
// entries to a shared index update. Matching reads and tunes share one blob.
func SaveBIN(data []byte, name, source, module string) (SavedBIN, error) {
	saveMu.Lock()
	defer saveMu.Unlock()

	s := SavedBIN{SHA256: fmt.Sprintf("%x", sha256.Sum256(data)), Name: filepath.Base(name),
		Source: source, Module: module, Size: len(data), SavedAt: time.Now().UTC()}
	if !validSource(source) || len(data) == 0 {
		return s, errors.New("invalid BIN or save source")
	}
	dir := filepath.Join(LocalDir(), "bins")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return s, err
	}
	blob := filepath.Join(dir, s.SHA256+".bin")
	if err := replaceFile(blob, data); err != nil {
		return s, err
	}
	receipt, err := json.Marshal(s)
	if err == nil {
		err = replaceFile(filepath.Join(dir, s.receipt()), receipt)
	}
	return s, err
}

func readReceipt(dir, name string) (SavedBIN, error) {
	var s SavedBIN
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return s, err
	}
	if !validDigest(s.SHA256) || !validSource(s.Source) || s.receipt() != name {
		return s, fmt.Errorf("invalid registry receipt %q", name)
	}
	return s, nil
}

// Derive browsing metadata from the file so older saves and edited BINs
// can be filtered even when the digest has no stock reference.
func (s *SavedBIN) inspectBlob(dir string) error {
	f, err := os.Open(filepath.Join(dir, s.SHA256+".bin"))
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() != int64(s.Size) {
		return errors.New("saved BIN size differs from its receipt")
	}
	s.Calibration = ""
	var header [firmware.CalibrationHeaderSize]byte
	if s.Size < len(header) {
		return nil
	}
	if _, err := io.ReadFull(f, header[:]); err != nil {
		return err
	}
	cal := Calibration(firmware.Calibration(header[:]))
	if cal != nil && cal.Size == s.Size && (s.Module == "" || s.Module == cal.Module) {
		s.Calibration = cal.ID
	}
	return nil
}

func SavedBINs() ([]SavedBIN, error) {
	dir := filepath.Join(LocalDir(), "bins")
	files, err := os.ReadDir(dir)
	var saved []SavedBIN
	if errors.Is(err, os.ErrNotExist) {
		return saved, nil
	}
	if err != nil {
		return nil, err
	}
	var warnings []error
	for _, f := range files {
		if !f.Type().IsRegular() || !strings.HasSuffix(f.Name(), ".json") {
			continue
		}
		s, err := readReceipt(dir, f.Name())
		if err == nil {
			err = s.inspectBlob(dir)
		}
		if err != nil {
			warnings = append(warnings, fmt.Errorf("%s: %w", f.Name(), err))
			continue
		}
		saved = append(saved, s)
	}
	sort.SliceStable(saved, func(i, j int) bool { return saved[i].SavedAt.After(saved[j].SavedAt) })
	return saved, errors.Join(warnings...)
}

// ExportBIN verifies the bytes read from disk before they leave the registry.
func ExportBIN(digest, source string) (SavedBIN, []byte, error) {
	var s SavedBIN
	if !validDigest(digest) || !validSource(source) {
		return s, nil, os.ErrInvalid
	}
	dir := filepath.Join(LocalDir(), "bins")
	s, err := readReceipt(dir, digest+"."+source+".json")
	if err != nil {
		return s, nil, err
	}
	data, err := os.ReadFile(filepath.Join(dir, digest+".bin"))
	if err != nil {
		return s, nil, err
	}
	if len(data) != s.Size || fmt.Sprintf("%x", sha256.Sum256(data)) != digest {
		return s, nil, errors.New("the saved BIN failed SHA-256 verification")
	}
	return s, data, nil
}
