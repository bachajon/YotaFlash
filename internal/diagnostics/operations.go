package diagnostics

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
)

//go:embed data/p5-operation-registry.json
var operationRegistryJSON []byte

type Operation struct {
	Key             string   `json:"key"`
	Name            string   `json:"name"`
	Module          string   `json:"module"`
	Protocol        string   `json:"protocol"`
	Kind            string   `json:"kind"`
	Executable      bool     `json:"executable"`
	Status          string   `json:"status"`
	Source          string   `json:"source"`
	SourceSHA256    []string `json:"source_sha256"`
	Evidence        []string `json:"evidence"`
	Missing         []string `json:"missing"`
	SideEffects     []string `json:"side_effects"`
	RequiredSignals []string `json:"required_signals"`
}

type OperationRegistry struct {
	SchemaVersion int         `json:"schema_version"`
	Executable    bool        `json:"executable"`
	Operations    []Operation `json:"operations"`
}

func loadOperations() (*OperationRegistry, error) {
	var registry OperationRegistry
	decoder := json.NewDecoder(bytes.NewReader(operationRegistryJSON))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&registry); err != nil {
		return nil, err
	}
	if registry.SchemaVersion != 1 || registry.Executable {
		return nil, fmt.Errorf("unsupported operation registry version or executable flag")
	}
	seen := make(map[string]bool)
	for _, operation := range registry.Operations {
		if operation.Key == "" || operation.Name == "" || operation.Module == "" || operation.Protocol == "" || operation.Kind == "" || operation.Status == "" || len(operation.SourceSHA256) == 0 || len(operation.Evidence) == 0 || len(operation.Missing) == 0 || seen[operation.Key] || operation.Executable {
			return nil, fmt.Errorf("invalid or executable operation %q", operation.Key)
		}
		for _, hash := range operation.SourceSHA256 {
			if len(hash) != 64 {
				return nil, fmt.Errorf("invalid source hash for operation %q", operation.Key)
			}
		}
		seen[operation.Key] = true
	}
	return &registry, nil
}

var operationRegistry, operationRegistryError = loadOperations()

func Operations() (*OperationRegistry, error) { return operationRegistry, operationRegistryError }
