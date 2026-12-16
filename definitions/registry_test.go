package definitions

import (
	"strings"
	"testing"
)

func TestManifestResolvesEveryCalibrationAndEvidenceFile(t *testing.T) {
	if err := Err(); err != nil {
		t.Fatal(err)
	}
	defs := All()
	if len(defs) != 14 {
		t.Fatalf("definition count = %d, want 14", len(defs))
	}
	seen := map[string]bool{}
	for _, d := range defs {
		if seen[d.ID] {
			t.Errorf("duplicate definition %q", d.ID)
		}
		seen[d.ID] = true
		if _, err := File(d); err != nil {
			t.Errorf("%s XDF: %v", d.ID, err)
		}
		if _, err := Documentation(d); err != nil {
			t.Errorf("%s documentation: %v", d.ID, err)
		}
		if len(d.Sources) == 0 || len(d.Evidence) == 0 {
			t.Errorf("%s lacks provenance or evidence", d.ID)
		}
		for _, id := range d.Calibrations {
			got, ok := ForCalibration(id)
			if !ok || got.ID != d.ID {
				t.Errorf("%s does not resolve to %s", id, d.ID)
			}
			if got, ok := ForCalibration(strings.TrimSuffix(id, "-")); !ok || got.ID != d.ID {
				t.Errorf("hyphen-free %s does not resolve to %s", id, d.ID)
			}
		}
	}
}
