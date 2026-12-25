package diagnostics

import "testing"

func TestMonitorReferencesAreReferenceOnlyAndComplete(t *testing.T) {
	refs, err := MonitorReferences()
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 11 {
		t.Fatalf("expected engine, transmission and nine body catalogs, got %d", len(refs))
	}
	for _, key := range []string{"engine", "transmission"} {
		ref, ok := refs[key]
		if !ok || ref.Executable || ref.SchemaVersion != 1 || len(ref.Signals) < 2000 {
			t.Fatalf("bad %s reference: %+v", key, ref)
		}
		seen := map[int]bool{}
		for _, signal := range ref.Signals {
			if seen[signal.SignalKey] {
				t.Fatalf("duplicate %s signal %d", key, signal.SignalKey)
			}
			seen[signal.SignalKey] = true
		}
	}
}
