package ecu

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func monitorLine(r Readiness) string {
	var parts []string
	for _, m := range r.Monitors {
		parts = append(parts, fmt.Sprintf("%s:%t/%t/%t", m.Name, m.Complete, m.Enabled, m.CycleComplete))
	}
	return strings.Join(parts, " ")
}

// Techstream's Monitor screen on the 2019 bench ECM (04B33), November 25,
// 2026: 41 01 96 27 E5 E5 and 41 41 00 25 40 E5.
func TestDecodeReadinessFromTheBench(t *testing.T) {
	r := DecodeReadiness(unhex("9627e5e5"), unhex("002540e5"))
	if !r.MIL || r.Codes != 0x16 || r.Diesel || !r.ThisCycle {
		t.Fatalf("header %+v", r)
	}
	want := "Misfire:true/true/true Fuel system:false/false/false Comprehensive components:true/true/true " +
		"Catalyst:false/false/false Evaporative system:false/false/false Oxygen sensor:false/false/false " +
		"Oxygen sensor heater:false/true/false EGR/VVT system:false/false/false"
	if got := monitorLine(r); got != want {
		t.Fatalf("monitors\n got %s\nwant %s", got, want)
	}
	if !r.Monitors[0].Continuous || r.Monitors[3].Continuous {
		t.Fatal("continuous flags")
	}

	// A diesel names its monitors differently; no PID 41 leaves the cycle blank.
	r = DecodeReadiness([]byte{0, 0x08, 0x81, 0x01}, nil)
	if !r.Diesel || r.ThisCycle || monitorLine(r) != "NMHC catalyst:false/false/false EGR/VVT system:true/false/false" {
		t.Fatalf("diesel %+v", r)
	}
}

func TestReadReadinessFromTheVirtualECM(t *testing.T) {
	ctx := context.Background()
	v := NewVirtual(VirtualImage(0x200000))
	r, err := ReadReadiness(ctx, v)
	if err != nil {
		t.Fatal(err)
	}
	if !r.MIL || r.Codes != 0x17 || !r.ThisCycle || len(r.Monitors) != 8 {
		t.Fatalf("before a clear %+v", r)
	}
	if _, err := ClearDTCs(ctx, v, nil); err != nil {
		t.Fatal(err)
	}
	if r, err = ReadReadiness(ctx, v); err != nil || r.MIL || r.Codes != 0 {
		t.Fatalf("after a clear %+v, %v", r, err)
	}
}
