package webui

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/bachajon/YotaFlash/internal/ecu"
	"github.com/bachajon/YotaFlash/internal/firmware"
	"github.com/bachajon/YotaFlash/internal/registry"
)

// dryRunRecord is the durable proof used to offer a differential write. The
// raw target hash identifies the exact file even if two stored checksums match.
type dryRunRecord struct {
	Version         int                   `json:"version"`
	Module          string                `json:"module"`
	Installed       string                `json:"installed"`
	Target          string                `json:"target"`
	InstalledCVN    string                `json:"installed_cvn,omitempty"`
	TargetAdler32   string                `json:"target_adler32,omitempty"`
	TargetSHA256    string                `json:"target_sha256"`
	ImageBytes      int                   `json:"image_bytes"`
	Records         int                   `json:"records"`
	Blocks          []ecu.BlockComparison `json:"blocks"`
	Complete        bool                  `json:"complete"`
	Transport       string                `json:"transport"`
	RegistryMatches []string              `json:"registry_matches,omitempty"`
	SavedAt         time.Time             `json:"saved_at"`
}

func (b *backend) dryRunDir() string { return filepath.Join(b.state, "dry-runs") }

func dryRunImage(module string, image []byte, update *ecu.CUWUpdate) []byte {
	if update != nil {
		for _, part := range update.Parts {
			if part.Module.Name == module {
				return part.Image.Data
			}
		}
	}
	return image
}

func dryRunTargetName(module string, image []byte) string {
	cal := firmware.Calibration(image)
	if cal == "" {
		cal = "unknown"
	}
	return module + "-" + safeName(cal)
}

func safeName(value string) string {
	value = strings.TrimSpace(value)
	value = strings.NewReplacer("/", "_", "\\", "_", " ", "_").Replace(value)
	if value == "" {
		return "unknown"
	}
	return value
}

func (b *backend) saveDryRunReports(reports []ecu.ThroughputReport, image []byte, update *ecu.CUWUpdate, transport string, complete bool) error {
	if len(reports) == 0 {
		return nil
	}
	if err := os.MkdirAll(b.dryRunDir(), 0o700); err != nil {
		return err
	}
	for _, report := range reports {
		target := dryRunImage(report.Module, image, update)
		if len(target) == 0 || len(report.Blocks) == 0 {
			continue
		}
		sum := sha256.Sum256(target)
		targetSHA := fmt.Sprintf("%x", sum)
		targetAdler32, _ := firmware.StoredAdler32(target)
		if report.TargetSHA256 != "" {
			targetSHA = report.TargetSHA256
		}
		if report.TargetAdler32 != "" {
			targetAdler32 = report.TargetAdler32
		}
		matches := registry.ByROMChecksum(targetAdler32, report.Module)
		ids := make([]string, 0, len(matches))
		for _, entry := range matches {
			ids = append(ids, entry.ID)
		}
		sort.Strings(ids)
		completeReport := complete && len(report.Blocks) == report.Records
		for _, block := range report.Blocks {
			if block.Status == "error" {
				completeReport = false
			}
		}
		record := dryRunRecord{
			Version: 1, Module: report.Module, Installed: report.Installed,
			Target: firmware.Calibration(target), TargetAdler32: targetAdler32,
			TargetSHA256: targetSHA, ImageBytes: len(target), Records: report.Records,
			Blocks: append([]ecu.BlockComparison(nil), report.Blocks...), Complete: completeReport,
			Transport: transport, RegistryMatches: ids, SavedAt: time.Now().UTC(),
		}
		name := fmt.Sprintf("%s-%s-%s.json", dryRunTargetName(report.Module, target), targetAdler32, targetSHA[:16])
		data, err := json.MarshalIndent(record, "", "  ")
		if err != nil {
			return err
		}
		if err := writeDurable(filepath.Join(b.dryRunDir(), safeName(name)), append(data, '\n')); err != nil {
			return err
		}
	}
	return nil
}

func (b *backend) findDryRun(image []byte, module string) (dryRunRecord, error) {
	sum := sha256.Sum256(image)
	sha := fmt.Sprintf("%x", sum)
	files, err := os.ReadDir(b.dryRunDir())
	if errors.Is(err, os.ErrNotExist) {
		return dryRunRecord{}, fmt.Errorf("no completed dry run is saved for %s", firmware.Calibration(image))
	}
	if err != nil {
		return dryRunRecord{}, err
	}
	var found *dryRunRecord
	for _, file := range files {
		if file.IsDir() || filepath.Ext(file.Name()) != ".json" {
			continue
		}
		data, readErr := os.ReadFile(filepath.Join(b.dryRunDir(), file.Name()))
		if readErr != nil {
			continue
		}
		var record dryRunRecord
		if json.Unmarshal(data, &record) != nil || !record.Complete || record.Module != module || record.TargetSHA256 != sha {
			continue
		}
		if found == nil || record.SavedAt.After(found.SavedAt) {
			copy := record
			found = &copy
		}
	}
	if found == nil {
		return dryRunRecord{}, fmt.Errorf("no completed dry run matches the selected %s image; run Dry run first", firmware.Calibration(image))
	}
	// Older records called the stored checksum "target_cvn". Take it from
	// the exact file that matched the saved SHA-256 for either record format.
	found.TargetAdler32, _ = firmware.StoredAdler32(image)
	return *found, nil
}

func (r dryRunRecord) differentPages() []int {
	pages := make([]int, 0)
	for _, block := range r.Blocks {
		if block.Status == "different" {
			pages = append(pages, block.Page)
		}
	}
	return pages
}
