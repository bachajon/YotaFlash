package ecu

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"
)

// The throughput probe verifies the installed image without erasing it, at
// each frame spacing over its own records, then over every record.
func TestThroughputVerifiesWithoutErasing(t *testing.T) {
	image := writeFixture(t, true)
	update, err := CheckCUW(cuwFixture(t, image, "86"))
	if err != nil {
		t.Fatal(err)
	}
	for name, source := range map[string]ThroughputSource{
		"BIN": {Data: image},
		"CUW": {Data: image, Records: onlyPart(t, update).Image.Records},
	} {
		v, err := NewVirtualProgram(image, image)
		if err != nil {
			t.Fatal(err)
		}
		gaps := []time.Duration{time.Millisecond, 300 * time.Microsecond}
		report, err := MeasureThroughput(context.Background(), v, Engine, source, gaps, 8, true, nil)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(report.Passes) != 3 || !report.Transformed || report.Records != len(image)/4096 || report.RecordBytes == 0 {
			t.Fatalf("%s: report %+v", name, report)
		}
		for i, want := range [][2]int{{0, 7}, {8, 15}, {0, report.Records - 1}} {
			p := report.Passes[i]
			if p.First != want[0] || p.Last != want[1] || p.Error != "" || p.Frames == 0 || p.Bytes == 0 {
				t.Fatalf("%s: pass %d %+v", name, i, p)
			}
		}
		if report.Passes[2].Gap != 300*time.Microsecond {
			t.Fatalf("%s: the full pass uses the fastest spacing: %v", name, report.Passes[2].Gap)
		}
		if !bytes.Equal(v.Engine(), image) {
			t.Fatalf("%s: flash changed", name)
		}
	}
}

// A record unlike flash fails its pass and ends the run.
func TestThroughputStopsOnAMismatch(t *testing.T) {
	image := writeFixture(t, true)
	v, err := NewVirtualProgram(image, image)
	if err != nil {
		t.Fatal(err)
	}
	other := bytes.Clone(image)
	other[0x9000] ^= 1 // record 9, in the second pass
	gaps := []time.Duration{time.Millisecond, 500 * time.Microsecond, 300 * time.Microsecond}
	report, err := MeasureThroughput(context.Background(), v, Engine, ThroughputSource{Data: other}, gaps, 8, true, nil)
	if err == nil || len(report.Passes) != 2 || report.Passes[0].Error != "" || report.Passes[1].Error == "" || report.Passes[1].Bytes != 0 {
		t.Fatalf("mismatch: %v, %+v", err, report.Passes)
	}
}

// Another calibration is refused before the arm.
func TestThroughputNeedsTheInstalledCalibration(t *testing.T) {
	image := writeFixture(t, true)
	v, err := NewVirtualProgram(sourceFixture(image, "89663-04B81-"), image)
	if err != nil {
		t.Fatal(err)
	}
	_, err = MeasureThroughput(context.Background(), v, Engine, ThroughputSource{Data: image}, []time.Duration{time.Millisecond}, 8, false, nil)
	if err == nil || !strings.Contains(err.Error(), "verify the installed calibration's own image") {
		t.Fatalf("other calibration: %v", err)
	}
}

func TestThroughputTCMFullPassPreservesBothCores(t *testing.T) {
	image := tcmTarget(t, "89665-04014-")
	v := tcmBench(t, image, image)
	engine := bytes.Clone(v.Engine())
	report, err := MeasureThroughput(context.Background(), v, Transmission, ThroughputSource{Data: image}, []time.Duration{time.Millisecond}, 0, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Passes) != 1 || report.Records != 320 || report.Passes[0].First != 0 || report.Passes[0].Last != 319 {
		t.Fatalf("incomplete pass %+v", report)
	}
	if !bytes.Equal(v.Engine(), engine) || !bytes.Equal(v.Gearbox(), image) {
		t.Fatal("verify changed flash")
	}
	if v.tcm.stage == 14 {
		t.Fatal("dry run finalized the loader")
	}
}
