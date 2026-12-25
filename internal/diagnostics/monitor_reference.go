package diagnostics

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
)

// These catalogs are reference-only database extracts. They are deliberately
// separate from the small, reviewed live-preview catalogs below: a database
// row does not prove that a vehicle supports the signal or that its runtime
// packet layout is safe to poll.
//
//go:embed data/techstream-engine-monitor-reference.json
var techstreamEngineMonitorJSON []byte

//go:embed data/techstream-ect-monitor-reference.json
var techstreamECTMonitorJSON []byte

// Additional P5 body catalogs are reference-only. They are intentionally not
// accepted by PreviewCatalogFor, which is the executable live-data boundary.
//
//go:embed data/p5-*-monitor-reference.json
var bodyMonitorFiles embed.FS

type MonitorReference struct {
	SchemaVersion         int             `json:"schema_version"`
	Executable            bool            `json:"executable"`
	SourceSHA256          string          `json:"source_sha256"`
	ExpandedStringsSHA256 string          `json:"expanded_strings_sha256"`
	Scope                 string          `json:"scope"`
	Limitations           []string        `json:"limitations"`
	Signals               []MonitorSignal `json:"signals"`
}

type MonitorSignal struct {
	SourceRow           int               `json:"source_row"`
	SignalKey           int               `json:"signal_key"`
	LabelID             int               `json:"label_id"`
	Name                string            `json:"name"`
	DataID              int               `json:"data_id"`
	FirstBit            int               `json:"first_bit"`
	LastBit             int               `json:"last_bit"`
	PhysicalKey         int               `json:"physical_key"`
	PhysicalVariants    []MonitorPhysical `json:"physical_variants"`
	DataIDVariants      []MonitorDataID   `json:"data_id_variants"`
	DataIDResolution    string            `json:"data_id_resolution"`
	SupportConditionKey int               `json:"support_condition_key"`
	DisplayPatternKey   int               `json:"display_pattern_key"`
	SortKey             int               `json:"sort_key"`
}

type MonitorPhysical struct {
	SourceRow     int           `json:"source_row"`
	Multiplier    int           `json:"multiplier"`
	Divisor       int           `json:"divisor"`
	Offset        int           `json:"offset"`
	SignMode      int           `json:"sign_mode"`
	DecimalPlaces int           `json:"decimal_places"`
	UnitKey       int           `json:"unit_key"`
	UnitVariants  []MonitorUnit `json:"unit_variants"`
}

type MonitorUnit struct {
	SourceRow int    `json:"source_row"`
	LabelID   int    `json:"label_id"`
	Name      string `json:"name"`
}

type MonitorDataID struct {
	SourceRow   int `json:"source_row"`
	SupportMode int `json:"support_mode"`
}

func loadMonitorReference(raw []byte) (MonitorReference, error) {
	var ref MonitorReference
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&ref); err != nil {
		return ref, err
	}
	if ref.SchemaVersion != 1 || ref.Executable || ref.SourceSHA256 == "" || len(ref.Signals) == 0 {
		return ref, errors.New("invalid non-executable monitor reference")
	}
	if len(ref.SourceSHA256) != 64 || len(ref.ExpandedStringsSHA256) != 64 {
		return ref, errors.New("monitor reference has invalid source hash")
	}
	seen := map[int]bool{}
	for _, signal := range ref.Signals {
		if signal.SignalKey <= 0 || signal.Name == "" || signal.FirstBit < 0 || signal.LastBit < signal.FirstBit || seen[signal.SignalKey] {
			return ref, fmt.Errorf("invalid or duplicate monitor signal %d", signal.SignalKey)
		}
		seen[signal.SignalKey] = true
	}
	return ref, nil
}

func MonitorReferences() (map[string]MonitorReference, error) {
	engine, err := loadMonitorReference(techstreamEngineMonitorJSON)
	if err != nil {
		return nil, fmt.Errorf("engine monitor reference: %w", err)
	}
	ect, err := loadMonitorReference(techstreamECTMonitorJSON)
	if err != nil {
		return nil, fmt.Errorf("transmission monitor reference: %w", err)
	}
	result := map[string]MonitorReference{"engine": engine, "transmission": ect}
	entries, err := bodyMonitorFiles.ReadDir("data")
	if err != nil {
		return nil, fmt.Errorf("body monitor references: %w", err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if len(name) <= len("p5--monitor-reference.json") || name[:3] != "p5-" {
			continue
		}
		module := name[3 : len(name)-len("-monitor-reference.json")]
		if module == "" {
			return nil, errors.New("empty body monitor module")
		}
		raw, err := bodyMonitorFiles.ReadFile("data/" + name)
		if err != nil {
			return nil, err
		}
		ref, err := loadMonitorReference(raw)
		if err != nil {
			return nil, fmt.Errorf("%s monitor reference: %w", module, err)
		}
		result[module] = ref
	}
	return result, nil
}
