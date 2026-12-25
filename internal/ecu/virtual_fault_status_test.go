package ecu

import (
	"context"
	"testing"
)

func TestVirtualExplicitFaultStatuses(t *testing.T) {
	faults, err := NewVirtualFaultsWithStatuses([]VirtualFaultStatus{{"P0010-13", 1}, {"P0171-00", 4}, {"P2120-14", 8}, {"P2120-1F", 13}, {"P0300-00", 32}, {"P0420-00", 80}}, []VirtualFaultStatus{{"P0715-14", 8}})
	if err != nil {
		t.Fatal(err)
	}
	v := NewVirtual(VirtualImage(0x200000))
	v.Faults = faults
	for _, tc := range []struct {
		module  string
		records int
	}{{"engine", 4}, {"transmission", 1}} {
		r, err := RequestTo(context.Background(), v, tc.module, []byte{0x19, 2, 13})
		if err != nil || len(r) != 3+4*tc.records {
			t.Fatalf("%s %X %v", tc.module, r, err)
		}
	}
	if _, err := NewVirtualFaultsWithStatuses([]VirtualFaultStatus{{"P0010-13", 1}, {"P0010-13", 4}}, nil); err == nil {
		t.Fatal("duplicate accepted")
	}
	if _, err := NewVirtualFaultsWithStatuses([]VirtualFaultStatus{{"bogus", 1}}, nil); err == nil {
		t.Fatal("invalid code accepted")
	}
}
