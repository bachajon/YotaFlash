package diagnostics

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// Native Techstream 18.00.008, configuration 12044, synthetic dtc-known
// fixture. Each full code appeared as a separate row; P3FFF99 showed "???".
func TestDTCDescriptionsMatchNativeOracle(t *testing.T) {
	for _, tc := range []struct {
		code          [3]byte
		name, failure string
	}{
		{[3]byte{0, 0x10, 0x13}, "A Camshaft Position Actuator Bank 1", "Circuit Open"},
		{[3]byte{1, 0x71, 0}, "System Too Lean Bank 1", ""},
		{[3]byte{0x21, 0x20, 0x14}, `Throttle/Pedal Position Sensor/Switch "D"`, "Circuit Short to Ground or Open"},
		{[3]byte{0x21, 0x20, 0x1f}, `Throttle/Pedal Position Sensor/Switch "D"`, "Circuit Intermittent"},
		{[3]byte{0xc1, 0x55, 0x87}, "Lost Communication with Instrument Panel Cluster (IPC) Control Module", "Missing Message"},
	} {
		got, ok := DescribeP5DTC("engine", tc.code)
		if !ok || got.Name != tc.name || got.FailureType != tc.failure || got.SourceSHA256 == "" {
			t.Fatalf("% X: %+v, %v", tc.code, got, ok)
		}
	}
	for _, code := range [][3]byte{{0x3f, 0xff, 0x99}, {0x21, 0x20, 0xff}, {0xd1, 4, 0x87}, {0xd3, 0x17, 0x57}} {
		if got, ok := DescribeP5DTC("engine", code); ok {
			t.Fatalf("resolved unknown or ambiguous % X: %+v", code, got)
		}
	}
	if _, ok := DescribeP5DTC("other", [3]byte{1, 0x71, 0}); ok {
		t.Fatal("unknown module used engine catalog")
	}
	// The ECT reference has one unconditional row for this code. The Engine
	// reference has an additional exception variant and must remain unresolved.
	if _, ok := DescribeP5DTC("transmission", [3]byte{0xd1, 4, 0x87}); !ok {
		t.Fatal("module-scoped reference lost")
	}
}

func TestAdditionalP5ReferencesLoadAsReadOnlyCatalogs(t *testing.T) {
	for _, module := range []string{"abs", "a_b_can", "a_c", "brk_bst", "centralgw", "epb", "jbunity", "meter", "psc"} {
		if _, ok := DescribeP5DTC(module, [3]byte{0x01, 0x71, 0x00}); !ok {
			// Not every module has this particular code; the lookup must still
			// accept the catalog and remain reference-only.
			if _, err := dtcCatalogs(); err != nil {
				t.Fatalf("load %s: %v", module, err)
			}
		}
	}
}

func TestDTCDescriptionIDRequiresExactRenderedCode(t *testing.T) {
	if got, ok := DescribeP5DTCID("abs", "P0555-12"); !ok || got.Name == "" || got.Module != "abs" {
		t.Fatalf("exact body DTC lookup failed: %+v %v", got, ok)
	}
	if _, ok := DescribeP5DTCID("abs", "P0555"); ok {
		t.Fatal("base-code lookup unexpectedly matched an exact P5 identifier")
	}
}

func TestDTCReferenceBoundsAndVariants(t *testing.T) {
	indexes, err := dtcCatalogs()
	if err != nil {
		t.Fatal(err)
	}
	if len(indexes["engine"].reference.Records) != 1506 || len(indexes["transmission"].reference.Records) != 1505 {
		t.Fatal("source row counts changed")
	}
	base := indexes["engine"].reference
	base.Records = append([]dtcRecord(nil), base.Records[:1]...)
	for _, mutate := range []func(*dtcReference){
		func(r *dtcReference) { r.Executable = true },
		func(r *dtcReference) { r.Module = "transmission" },
		func(r *dtcReference) { r.SourceSHA256 = "missing" },
		func(r *dtcReference) { r.Records[0].Key = 0x1000000 },
		func(r *dtcReference) { r.Records[0].ID = "P0000-00" },
		func(r *dtcReference) { r.Records[0].RawRecord = "00" },
	} {
		ref := base
		ref.Records = append([]dtcRecord(nil), base.Records...)
		mutate(&ref)
		data, _ := json.Marshal(ref)
		if _, err := loadDTCReference(bytes.NewReader(data), "engine"); err == nil {
			t.Fatal("accepted invalid catalog")
		}
	}
	data, _ := json.Marshal(base)
	if _, err := loadDTCReference(strings.NewReader(string(data)+" {}"), "engine"); err == nil {
		t.Fatal("accepted trailing JSON")
	}
	// A sole conditional row is not universal either.
	base.Records[0].ExceptionID = 9
	data, _ = json.Marshal(base)
	c, err := loadDTCReference(bytes.NewReader(data), "engine")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := c.lookup(base.Records[0].Key); ok {
		t.Fatal("conditional row treated as universal")
	}
}
