package diagnostics

import (
	_ "embed"
	"encoding/json"
	"errors"
)

//go:embed data/p5-active-signal-reference.json
var p5ActiveSignalReferenceJSON []byte

type ActiveSignalReference struct {
	SchemaVersion int                  `json:"schema_version"`
	Executable    bool                 `json:"executable"`
	Scope         string               `json:"scope"`
	Sources       []ActiveSignalSource `json:"sources"`
}

type ActiveSignalSource struct {
	Module       string   `json:"module"`
	DLL          string   `json:"dll"`
	SourceSHA256 string   `json:"source_sha256"`
	Export       string   `json:"export"`
	Accessors    []string `json:"accessors"`
	OutputTypes  []string `json:"output_types"`
	Limitations  []string `json:"limitations"`
}

func ActiveSignalReferences() (ActiveSignalReference, error) {
	var ref ActiveSignalReference
	if err := json.Unmarshal(p5ActiveSignalReferenceJSON, &ref); err != nil {
		return ref, err
	}
	if ref.SchemaVersion != 1 || ref.Executable || len(ref.Sources) != 7 {
		return ref, errors.New("invalid active-signal reference")
	}
	for _, source := range ref.Sources {
		if source.DLL == "" || len(source.SourceSHA256) != 64 || source.Export == "" || len(source.Accessors) == 0 {
			return ref, errors.New("invalid active-signal source")
		}
	}
	return ref, nil
}
