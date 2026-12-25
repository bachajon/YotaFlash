package diagnostics

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

//go:embed data/tacoma-configurations.json
var configurationJSON []byte

type ConfigurationOption struct {
	Name      string `json:"name"`
	Root      int    `json:"root"`
	Level     int    `json:"level"`
	Choice    int    `json:"choice"`
	SourceRow int    `json:"source_row"`
}

type CandidateECU struct {
	Number          int                 `json:"ecu_number"`
	Name            string              `json:"name"`
	SourceRow       int                 `json:"source_row"`
	DatabaseFile    string              `json:"database_file"`
	ProtocolCode    int                 `json:"category_protocol_code"`
	UnresolvedBytes string              `json:"unresolved_bytes_8_21"`
	OrderingKey     int                 `json:"ordering_key"`
	Connection      ConnectionReference `json:"connection_check"`
}

type CandidateGroup struct {
	Key             int            `json:"group_key"`
	Name            string         `json:"name"`
	SourceRow       int            `json:"source_row"`
	Type            int            `json:"group_type"`
	UnresolvedBytes string         `json:"unresolved_bytes_8_10"`
	Candidates      []CandidateECU `json:"candidates"`
}

type Configuration struct {
	Key             int                   `json:"vehicle_key"`
	Make            string                `json:"make"`
	Model           string                `json:"model"`
	Year            int                   `json:"year"`
	Engine          string                `json:"engine"`
	Options         []ConfigurationOption `json:"options"`
	VINDecisionRows []int                 `json:"vin_decision_rows"`
	Groups          []CandidateGroup      `json:"groups"`
}

type ConfigurationReference struct {
	SchemaVersion  int             `json:"schema_version"`
	Executable     bool            `json:"executable"`
	SourceFile     string          `json:"source_file"`
	SourceSHA256   string          `json:"source_sha256"`
	StringsSHA256  string          `json:"expanded_strings_sha256"`
	Scope          string          `json:"scope"`
	Configurations []Configuration `json:"configurations"`
}

// Configurations returns named database selections with their candidate groups.
// No configuration selects a transport, authorizes commands, or proves presence.
func Configurations() (*ConfigurationReference, error) {
	var result ConfigurationReference
	d := json.NewDecoder(bytes.NewReader(configurationJSON))
	d.DisallowUnknownFields()
	if err := d.Decode(&result); err != nil {
		return nil, err
	}
	if result.SchemaVersion != 1 || result.Executable {
		return nil, fmt.Errorf("invalid configuration reference schema")
	}
	seen := make(map[int]bool)
	for _, c := range result.Configurations {
		if c.Key <= 0 || seen[c.Key] || c.Model == "" || c.Engine == "" || c.Year < 1980 || c.Year > 2100 || len(c.Groups) == 0 {
			return nil, fmt.Errorf("invalid or duplicate configuration %d", c.Key)
		}
		seen[c.Key] = true
		for _, group := range c.Groups {
			if group.Key <= 0 || (group.Type != 1 && group.Type != 2) {
				return nil, fmt.Errorf("invalid group in configuration %d", c.Key)
			}
			for _, ecu := range group.Candidates {
				if ecu.Number <= 0 || ecu.Name == "" || ecu.DatabaseFile == "" {
					return nil, fmt.Errorf("invalid candidate in configuration %d", c.Key)
				}
				if err := ecu.Connection.validate(); err != nil {
					return nil, fmt.Errorf("configuration %d ECU %d connection: %w", c.Key, ecu.Number, err)
				}
			}
		}
	}
	return &result, nil
}

// OverlapsConfiguration checks only explicit model, year, and engine metadata.
// It deliberately does not infer vehicle-type notation, hardware, transmission
// variant, current calibration, installed options, or update eligibility.
func (p DiagnosticPackage) OverlapsConfiguration(c Configuration) bool {
	if !strings.EqualFold(p.Model, c.Model) || !strings.EqualFold(p.Engine, c.Engine) {
		return false
	}
	parts := strings.Split(p.ModelYears, "-")
	if len(parts) < 1 || len(parts) > 2 {
		return false
	}
	years := make([]int, len(parts))
	for i, part := range parts {
		// The current source packages use 2000s two-digit years. Other forms
		// require an explicit importer/schema update rather than a guess.
		if len(part) != 2 || part[0] < '0' || part[0] > '9' || part[1] < '0' || part[1] > '9' {
			return false
		}
		year, err := strconv.Atoi(part)
		if err != nil {
			return false
		}
		years[i] = 2000 + year
	}
	return years[0] <= c.Year && c.Year <= years[len(years)-1]
}
