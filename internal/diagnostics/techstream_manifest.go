package diagnostics

import (
	_ "embed"
	"encoding/json"
	"errors"
)

//go:embed data/techstream-p5-ddb-manifest.json
var techstreamP5DDBManifestJSON []byte

type TechstreamDDBManifest struct {
	SchemaVersion int               `json:"schema_version"`
	Executable    bool              `json:"executable"`
	Source        string            `json:"source"`
	Scope         string            `json:"scope"`
	Files         []DDBManifestFile `json:"files"`
	Limitations   []string          `json:"limitations"`
}

type DDBManifestFile struct {
	File   string `json:"file"`
	Size   int    `json:"size"`
	SHA256 string `json:"sha256"`
}

func LoadTechstreamDDBManifest() (TechstreamDDBManifest, error) {
	var manifest TechstreamDDBManifest
	if err := json.Unmarshal(techstreamP5DDBManifestJSON, &manifest); err != nil {
		return manifest, err
	}
	if manifest.SchemaVersion != 1 || manifest.Executable || len(manifest.Files) != 142 {
		return manifest, errors.New("invalid Techstream P5 DDB manifest")
	}
	for _, file := range manifest.Files {
		if file.File == "" || file.Size <= 0 || len(file.SHA256) != 64 {
			return manifest, errors.New("invalid Techstream DDB manifest entry")
		}
	}
	return manifest, nil
}
