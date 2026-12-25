package diagnostics

import "fmt"

// DisplayPattern is a reviewed raw-value label table. It performs no numeric
// conversion and has no default label: an unlisted value stays unknown.
// Entries retain source-row identity; conflicting duplicates are rejected.
type DisplayPattern struct {
	Key     uint16              `json:"key"`
	Entries []DisplayPatternRow `json:"entries"`
}

type DisplayPatternRow struct {
	Value     uint32 `json:"value"`
	Label     string `json:"label"`
	SourceRow int    `json:"source_row"`
}

func (p DisplayPattern) Validate(width uint8) error {
	if p.Key == 0 || width == 0 || width > 32 || len(p.Entries) == 0 {
		return fmt.Errorf("invalid display pattern")
	}
	seen := make(map[uint32]string, len(p.Entries))
	for _, e := range p.Entries {
		if e.SourceRow < 0 || e.Label == "" || uint64(e.Value) >= uint64(1)<<width {
			return fmt.Errorf("invalid display pattern entry")
		}
		if previous, exists := seen[e.Value]; exists && previous != e.Label {
			return fmt.Errorf("ambiguous display pattern value %d", e.Value)
		}
		seen[e.Value] = e.Label
	}
	return nil
}

func (p DisplayPattern) Lookup(raw uint32) (label string, known bool) {
	for _, e := range p.Entries {
		if e.Value != raw {
			continue
		}
		if known && label != e.Label {
			return "", false
		}
		label, known = e.Label, e.Label != ""
	}
	return label, known
}
