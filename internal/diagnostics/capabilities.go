package diagnostics

import (
	_ "embed"
	"encoding/json"
	"fmt"
)

// CapabilityReference is the human-readable scope ledger exposed to the UI.
// It is descriptive only; Executable is true only for reviewed live paths.
type CapabilityReference struct {
	Key        string `json:"key"`
	Label      string `json:"label"`
	Scope      string `json:"scope"`
	Status     string `json:"status"`
	Executable bool   `json:"executable"`
	Evidence   string `json:"evidence"`
}

//go:embed data/diagnostic-capabilities.json
var capabilityJSON []byte

func Capabilities() ([]CapabilityReference, error) {
	var result []CapabilityReference
	if err := json.Unmarshal(capabilityJSON, &result); err != nil {
		return nil, fmt.Errorf("diagnostic capability reference: %w", err)
	}
	if len(result) == 0 {
		return nil, fmt.Errorf("diagnostic capability reference is empty")
	}
	seen := make(map[string]bool, len(result))
	for _, capability := range result {
		if capability.Key == "" || capability.Label == "" || capability.Status == "" || capability.Evidence == "" {
			return nil, fmt.Errorf("invalid diagnostic capability reference %q", capability.Key)
		}
		if seen[capability.Key] {
			return nil, fmt.Errorf("duplicate diagnostic capability reference %q", capability.Key)
		}
		seen[capability.Key] = true
		switch capability.Status {
		case "implemented", "preview", "reference-only", "unverified":
		default:
			return nil, fmt.Errorf("unknown diagnostic capability status %q", capability.Status)
		}
		if (capability.Status == "reference-only" || capability.Status == "unverified") && capability.Executable {
			return nil, fmt.Errorf("unverified capability %q is executable", capability.Key)
		}
		if (capability.Status == "implemented" || capability.Status == "preview") && !capability.Executable {
			return nil, fmt.Errorf("executable capability %q is not enabled", capability.Key)
		}
	}
	return result, nil
}
