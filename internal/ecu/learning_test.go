package ecu

import (
	"context"
	"strings"
	"testing"
)

// The resets replay Techstream's captures on the Virtual ECU: the engine's
// routine 0x1183 with the OBD clear, and the TCM's 0x1187 polled until done.
func TestResetLearningReplaysTechstream(t *testing.T) {
	v := NewVirtual(VirtualFlashImage(0x200000))
	v.SetIdentity(DemoIdentity)
	faults, err := NewVirtualFaultsFor([]string{"P0171-00"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	v.Faults = faults
	if err := ResetLearning(context.Background(), v, Engine, nil); err != nil {
		t.Fatal(err)
	}
	if !v.engineReset {
		t.Fatal("the engine reset routine did not run")
	}
	if dtcs, err := ReadDTCs(context.Background(), v); err != nil || len(dtcs) != 0 {
		t.Fatalf("the engine reset clears codes as Techstream's does: %v, %v", dtcs, err)
	}
	var notes []string
	if err := ResetLearning(context.Background(), v, Transmission, func(n string) { notes = append(notes, n) }); err != nil {
		t.Fatal(err)
	}
	if !v.tcmReset || v.tcmResetPolls != 0 || v.tcmExtended || len(notes) != 1 {
		t.Fatalf("TCM reset: started %v, polls left %d, still extended %v, notes %v", v.tcmReset, v.tcmResetPolls, v.tcmExtended, notes)
	}
	if reply := v.resetTransmissionLearning([]byte{0x31, 1, 0x11, 0x87}); reply[0] != 0x7f || reply[2] != 0x7f {
		t.Fatalf("the TCM must refuse the reset outside the extended session: % X", reply)
	}
	if err := ResetLearning(context.Background(), v, Module{Name: "radio"}, nil); err == nil || !strings.Contains(err.Error(), "no learned-value reset") {
		t.Fatalf("unknown module: %v", err)
	}
}
