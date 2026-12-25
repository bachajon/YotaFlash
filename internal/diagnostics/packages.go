package diagnostics

import (
	"bytes"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"

	"github.com/bachajon/YotaFlash/internal/registry"
)

//go:embed data/cuw-applicability.json
var packageJSON []byte

type PackageController struct {
	Attachment  string   `json:"attachment"`
	Destination string   `json:"destination"`
	Sources     []string `json:"sources"`
}

type DiagnosticPackage struct {
	File        string              `json:"file"`
	SHA256      string              `json:"sha256"`
	Model       string              `json:"model"`
	ModelYears  string              `json:"model_years"`
	Engine      string              `json:"engine"`
	VehicleType string              `json:"vehicle_type"`
	Protocol    string              `json:"protocol"`
	IssueDate   string              `json:"issue_date"`
	Controllers []PackageController `json:"controllers"`
}

type PackageReference struct {
	SchemaVersion int                 `json:"schema_version"`
	Executable    bool                `json:"executable"`
	Scope         string              `json:"scope"`
	Packages      []DiagnosticPackage `json:"packages"`
}

type CalibrationPackageLink struct {
	File        string `json:"file"`
	SHA256      string `json:"sha256"`
	Attachment  string `json:"attachment"`
	Destination string `json:"destination"`
	Relation    string `json:"relation"` // source or destination; never write authorization
}

// Packages returns independent reference records. VehicleType and ModelYears
// preserve the vendor's notation; no wildcard or trim semantics are guessed.
func Packages() (*PackageReference, error) {
	var result PackageReference
	decoder := json.NewDecoder(bytes.NewReader(packageJSON))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&result); err != nil {
		return nil, err
	}
	if result.SchemaVersion != 1 || result.Executable {
		return nil, fmt.Errorf("invalid diagnostic package reference")
	}
	if err := registry.Err(); err != nil {
		return nil, err
	}
	known := make(map[string]bool)
	for _, calibration := range registry.Calibrations() {
		for _, cuw := range calibration.CUWs {
			known[cuw.SHA256] = true
		}
	}
	seen := make(map[string]bool)
	cid := regexp.MustCompile(`^[0-9A-Z]{12}$`)
	for _, pkg := range result.Packages {
		hash, err := hex.DecodeString(pkg.SHA256)
		if err != nil || len(hash) != 32 || !known[pkg.SHA256] || seen[pkg.SHA256] ||
			pkg.Model == "" || pkg.ModelYears == "" || pkg.Engine == "" || len(pkg.Controllers) == 0 {
			return nil, fmt.Errorf("invalid diagnostic CUW reference %q", pkg.File)
		}
		seen[pkg.SHA256] = true
		for _, controller := range pkg.Controllers {
			if controller.Attachment == "" || !cid.MatchString(controller.Destination) {
				return nil, fmt.Errorf("invalid CUW controller reference %q", pkg.File)
			}
			for _, source := range controller.Sources {
				if !cid.MatchString(source) {
					return nil, fmt.Errorf("invalid source calibration in %q", pkg.File)
				}
			}
		}
	}
	return &result, nil
}

// LinksForCalibration reports exact manifest CID relations. A matching engine
// CID does not establish the installed TCM, optional equipment, or write safety.
func (r *PackageReference) LinksForCalibration(cid string) []CalibrationPackageLink {
	var result []CalibrationPackageLink
	for _, pkg := range r.Packages {
		for _, controller := range pkg.Controllers {
			relation := ""
			if cid == controller.Destination {
				relation = "destination"
			} else if slices.Contains(controller.Sources, cid) {
				relation = "source"
			}
			if relation != "" {
				result = append(result, CalibrationPackageLink{pkg.File, pkg.SHA256, controller.Attachment, controller.Destination, relation})
			}
		}
	}
	return result
}
