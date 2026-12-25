package diagnostics

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestDiagnosticReferenceIntegrity(t *testing.T) {
	if err := Err(); err != nil {
		t.Fatal(err)
	}
	if got := Default.ECUNumbers(); len(got) != 4 || got[0] != 372 || got[3] != 454 {
		t.Fatalf("ECUs: %v", got)
	}
	want := map[int]int{372: 165, 405: 3, 450: 3, 454: 15}
	for id, n := range want {
		rows := Default.Settings(id)
		if len(rows) != n {
			t.Fatalf("ECU %d: %d rows, want %d", id, len(rows), n)
		}
		original := rows[0].Value
		rows[0].Value = "mutated"
		if Default.Settings(id)[0].Value != original {
			t.Fatal("catalog mutable through returned rows")
		}
	}
	if len(Default.Settings(99999)) != 0 {
		t.Fatal("unknown ECU has settings")
	}
}

func TestDiagnosticReferenceRejectsUnsafeOrBrokenData(t *testing.T) {
	for _, mutate := range []func(*Reference){
		func(r *Reference) { r.Executable = true },
		func(r *Reference) { r.SchemaVersion = 99 },
		func(r *Reference) { r.ECUs = append(r.ECUs, r.ECUs[0]) },
		func(r *Reference) { r.Settings[0].ECUNumber = 99999 },
		func(r *Reference) { r.Settings = append(r.Settings, r.Settings[0]) },
	} {
		var r Reference
		if err := json.Unmarshal(referenceJSON, &r); err != nil {
			t.Fatal(err)
		}
		mutate(&r)
		data, _ := json.Marshal(r)
		if _, err := Load(bytes.NewReader(data)); err == nil {
			t.Fatal("accepted invalid catalog")
		}
	}
	if _, err := Load(strings.NewReader(string(referenceJSON) + "{}")); err == nil {
		t.Fatal("accepted trailing JSON")
	}
}
