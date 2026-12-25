package diagnostics

import (
	_ "embed"
	"encoding/json"
	"errors"
)

//go:embed data/p5-active-reference.json
var p5ActiveReferenceJSON []byte

type ActiveReference struct {
	SchemaVersion int                        `json:"schema_version"`
	Executable    bool                       `json:"executable"`
	Scope         string                     `json:"scope"`
	References    map[string]ActiveModuleRef `json:"references"`
	NativeLabels  []NativeLabel              `json:"native_label_inventory"`
}

// NativeLabel is an unassigned string recovered from Techstream's language
// table. It is a search aid only and is never treated as a routine binding.
type NativeLabel struct {
	ID   int    `json:"id"`
	Text string `json:"text"`
}

type ActiveModuleRef struct {
	SchemaVersion int           `json:"schema_version"`
	Executable    bool          `json:"executable"`
	SourceSHA256  string        `json:"source_sha256"`
	Scope         string        `json:"scope"`
	Limitations   []string      `json:"limitations"`
	Tables        []ActiveTable `json:"tables"`
}

type ActiveTable struct {
	Table       string         `json:"table"`
	RecordWidth int            `json:"record_width"`
	Records     []ActiveRecord `json:"records"`
}

type ActiveRecord struct {
	SourceRow int    `json:"source_row"`
	RawRecord string `json:"raw_record"`
	U16LE     []int  `json:"u16_le"`
}

func ActiveReferences() (ActiveReference, error) {
	var ref ActiveReference
	if err := json.Unmarshal(p5ActiveReferenceJSON, &ref); err != nil {
		return ref, err
	}
	if ref.SchemaVersion != 1 || ref.Executable || len(ref.References) != 2 {
		return ref, errors.New("invalid active-test reference")
	}
	for _, module := range ref.References {
		if module.Executable || len(module.SourceSHA256) != 64 || len(module.Tables) != 2 {
			return ref, errors.New("invalid active-test module reference")
		}
	}
	return ref, nil
}
