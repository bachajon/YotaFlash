package diagnostics

import (
	"encoding/json"
	"testing"
)

func TestFreezeCatalogProvenanceAndSharedSignals(t *testing.T) {
	live, _ := PreviewCatalog()
	params, err := decodeFreezeCatalog(p5FreezeJSON, live)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, group := range params {
		count += len(group)
	}
	if count != 27 || len(params[0x3057]) != 6 || len(params[0x3059]) != 6 || len(params[0x3f6d]) != 4 {
		t.Fatalf("lost shared signals: %d %+v", count, params)
	}
	for _, p := range params[0x3f6d] {
		if p.Condition == nil || p.Condition.DataID != 0x3f6d {
			t.Fatal("live predicate leaked into snapshot", p)
		}
	}
	for _, kind := range []string{"hash", "variables", "schema", "missing", "duplicate", "condition", "mode", "source-row", "predicate"} {
		var raw map[string]any
		if err := json.Unmarshal(p5FreezeJSON, &raw); err != nil {
			t.Fatal(err)
		}
		entries := raw["parameters"].([]any)
		first := entries[0].(map[string]any)
		switch kind {
		case "hash":
			raw["source_sha256"] = "wrong"
		case "variables":
			raw["variables_source_sha256"] = "wrong"
		case "schema":
			raw["schema_version"] = 1
		case "missing":
			raw["parameters"] = entries[1:]
		case "duplicate":
			entries[1] = entries[0]
		case "condition":
			first["condition_key"] = 1
		case "mode":
			first["support_mode"] = 3
		case "source-row":
			first["source_row"] = -1
		case "predicate":
			first["condition_key"] = 1
			first["condition"] = map[string]any{"data_id": 0, "first_bit": 0, "last_bit": 0}
		}
		mutated, _ := json.Marshal(raw)
		if _, err := decodeFreezeCatalog(mutated, live); err == nil {
			t.Fatalf("accepted %s", kind)
		}
	}
}

// Snapshot and live values are deliberately different. Shared fields must
// decode independently, and clearing availability must not fabricate zeros.
func TestFreezeSharedValuesAndAvailability(t *testing.T) {
	parameters, _ := freezeParameters()
	payload := freezeHex("5904017100AF0108" +
		"04030402003039" + "365F020101" + "3F6D0A1B0064005A00001E0019" +
		"30040102" + "3005020101" + "30570620406080A0C0" + "30590730501018200007" + "3F0E0164")
	records, err := parseP5Freeze(payload, [3]byte{1, 0x71, 0}, map[byte]bool{1: true}, parameters)
	if err != nil {
		t.Fatal(err)
	}
	values := records[0].Values
	want := []string{"12345", "1", "1000", "900", "300", "250", "Sport", "ON", "0.625", "1.250", "1.875", "2.500", "3.125", "3.750", "0.937", "1.562", "7.8", "11.7", "50.0", "7", "-14.0"}
	if len(values) != len(want) {
		t.Fatalf("%d %+v", len(values), values)
	}
	for i, v := range values {
		if v.Value != want[i] || v.State != "decoded" {
			t.Fatalf("field %d: %+v want %s", i, v, want[i])
		}
	}
	if values[0].Unit != "mile" {
		t.Fatal("unit selector not decoded", values[0])
	}
	for _, input := range []struct {
		raw   string
		count int
	}{
		{"365F020001", 1}, {"3F6D0A000064005A00001E0019", 4}, {"3005020001", 1},
	} {
		vals, _, err := parseFreezeValues(freezeHex(input.raw), 0, 1, parameters)
		if err != nil || len(vals) != input.count {
			t.Fatalf("%+v %v", vals, err)
		}
		for _, v := range vals {
			if v.State != "unsupported" || v.Value != "" || v.Unit != "" || v.Raw == "" {
				t.Fatalf("unsupported displayed as value: %+v", v)
			}
		}
	}
}

func TestFreezePrerequisitesAreLocalToEachRecord(t *testing.T) {
	// Deliberately use a separate condition DID after its dependent value. This
	// proves field order does not matter and a preceding event cannot fill gaps.
	p := LiveParameter{ID: "1234", Name: "Synthetic", BodyBytes: 1, FirstBit: 0, LastBit: 7,
		Conversion: IntegerConversion{Width: 8, Multiplier: 1, Divisor: 1},
		Condition:  &P5BitCondition{DataID: 0xabcd, FirstBit: 7, LastBit: 7}}
	params := freezeParameterMap{0x1234: {p}}
	records, err := parseP5Freeze(freezeHex("5904017100AF01021234012AABCD010102011234012B"), [3]byte{1, 0x71, 0}, map[byte]bool{1: true, 2: true}, params)
	if err != nil {
		t.Fatal(err)
	}
	if records[0].Values[0].Value != "42" || records[0].Values[1].State != "raw" {
		t.Fatal(records[0])
	}
	if v := records[1].Values[0]; v.State != "unknown" || v.Value != "" {
		t.Fatal("borrowed prerequisite from another event", v)
	}
	// No remembered state on the next call either.
	vals, _, err := parseFreezeValues(freezeHex("1234012C"), 0, 1, params)
	if err != nil || vals[0].State != "unknown" {
		t.Fatalf("%+v %v", vals, err)
	}
}
