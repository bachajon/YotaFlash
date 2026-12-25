package diagnostics

import (
	_ "embed"
	"encoding/json"
	"errors"
)

//go:embed data/toyota-p5-management-full-reference.json
var toyotaP5ManagementReferenceJSON []byte

type ManagementReference struct {
	SchemaVersion            int                  `json:"schema_version"`
	Executable               bool                 `json:"executable"`
	SourceFile               string               `json:"source_file"`
	SourceSHA256             string               `json:"source_sha256"`
	SourceTotalECUCategories int                  `json:"source_total_ecu_categories"`
	SourceP5CategoryCount    int                  `json:"source_p5_category_count"`
	Scope                    string               `json:"scope"`
	Categories               []ManagementCategory `json:"categories"`
	Limitations              []string             `json:"limitations"`
}

type ManagementCategory struct {
	ECUNumber    int    `json:"ecu_number"`
	Name         string `json:"name"`
	DatabaseFile string `json:"database_file"`
	LabelID      int    `json:"label_id"`
	ProtocolCode int    `json:"protocol_code"`
}

func ManagementReferences() (ManagementReference, error) {
	var ref ManagementReference
	if err := json.Unmarshal(toyotaP5ManagementReferenceJSON, &ref); err != nil {
		return ref, err
	}
	if ref.SchemaVersion != 1 || ref.Executable || len(ref.SourceSHA256) != 64 || ref.SourceTotalECUCategories != 2002 || ref.SourceP5CategoryCount != 366 || len(ref.Categories) == 0 {
		return ref, errors.New("invalid management reference")
	}
	for _, category := range ref.Categories {
		if category.ECUNumber <= 0 || category.ProtocolCode != 20 {
			return ref, errors.New("invalid management category")
		}
	}
	return ref, nil
}
