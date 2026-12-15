package vecu

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/bachajon/YotaFlash/internal/firmware"
	"github.com/bachajon/YotaFlash/internal/registry"
)

// The image store: calibration images the user provided — an uploaded CUW's
// attachments, an uploaded BIN, or a read of their own ECM — filed by
// SHA-256 under the state directory. Profiles reference them by hash or by
// calibration ID, so the repository ships no Toyota content: the registry
// (internal/registry) holds only the hashes, and users supply the files.

// StoredImage is one image in the store.
type StoredImage struct {
	SHA256      string `json:"sha256"`
	Calibration string `json:"calibration"`
	Module      string `json:"module"` // engine or transmission
	Size        int    `json:"size"`
	Source      string `json:"source,omitempty"` // where it came from: a file name, "a read", ...
}

// StoreDir is where the images live: <state>/vecu/images.
func StoreDir() string { return filepath.Join(StateDir(), "vecu", "images") }

func storeIndex() string { return filepath.Join(StoreDir(), "images.json") }

var storeMu sync.Mutex

func readIndex() []StoredImage {
	var index []StoredImage
	data, err := os.ReadFile(storeIndex())
	if err == nil {
		_ = json.Unmarshal(data, &index)
	}
	return index
}

func writeIndex(index []StoredImage) error {
	sort.Slice(index, func(a, b int) bool { return index[a].SHA256 < index[b].SHA256 })
	data, err := json.MarshalIndent(index, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(StoreDir(), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(StoreDir(), ".index-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(data); err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), storeIndex())
}

// StoreImages files decoded images (a CUW's attachments, a BIN, a read) by
// their SHA-256 and returns their entries. source says where they came from.
func StoreImages(images []firmware.Image, source string) ([]StoredImage, error) {
	storeMu.Lock()
	defer storeMu.Unlock()
	index := readIndex()
	known := map[string]bool{}
	for _, e := range index {
		known[e.SHA256] = true
	}
	var out []StoredImage
	for _, im := range images {
		sum := sha256.Sum256(im.Data)
		entry := StoredImage{SHA256: hex.EncodeToString(sum[:]), Calibration: im.Calibration,
			Module: im.Module, Size: len(im.Data), Source: source}
		out = append(out, entry)
		if known[entry.SHA256] {
			continue
		}
		if err := os.MkdirAll(StoreDir(), 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(imagePath(entry.SHA256), im.Data, 0o600); err != nil {
			return nil, err
		}
		index = append(index, entry)
		known[entry.SHA256] = true
	}
	return out, writeIndex(index)
}

// StoredImages lists the store.
func StoredImages() []StoredImage {
	storeMu.Lock()
	defer storeMu.Unlock()
	return readIndex()
}

func imagePath(sha string) string { return filepath.Join(StoreDir(), sha+".bin") }

// validSHA reports a lower-case hex SHA-256.
func validSHA(sha string) bool {
	if len(sha) != 64 {
		return false
	}
	_, err := hex.DecodeString(sha)
	return err == nil && sha == strings.ToLower(sha)
}

// LoadImage reads the stored image with this SHA-256.
func LoadImage(sha string) ([]byte, error) {
	if !validSHA(sha) {
		return nil, fmt.Errorf("an image is named by its SHA-256, not %q", sha)
	}
	data, err := os.ReadFile(imagePath(sha))
	if err != nil {
		return nil, err
	}
	if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != sha {
		return nil, fmt.Errorf("the stored image %s… does not match its hash", sha[:12])
	}
	return data, nil
}

// FindImage is the first stored image of a calibration (and module, when
// given), for profiles that name a calibration rather than one exact dump.
func FindImage(calibration, module string) (StoredImage, bool) {
	storeMu.Lock()
	defer storeMu.Unlock()
	for _, e := range readIndex() {
		if e.Calibration == calibration && (module == "" || e.Module == module) {
			if _, err := os.Stat(imagePath(e.SHA256)); err == nil {
				return e, true
			}
		}
	}
	return StoredImage{}, false
}

// needImage is the error for a profile whose image is not stored: the
// registry names the packages and hashes that provide the calibration.
func needImage(calibration, module string) error {
	msg := fmt.Sprintf("no stored %s image", calibration)
	if e := registry.Calibration(calibration); e != nil && len(e.CUWs) > 0 {
		msg += ": upload "
		for i, ref := range e.CUWs {
			if i > 0 {
				msg += " or "
			}
			msg += fmt.Sprintf("%s (%s attachment, SHA-256 %s)", ref.File, ref.Attachment, ref.SHA256[:12]+"…")
		}
		msg += ", a matching BIN, or a read of an ECM that runs it"
	} else {
		msg += ": upload a BIN or CUW that holds it, or a read of an ECM that runs it"
	}
	return fmt.Errorf("%s", msg)
}
