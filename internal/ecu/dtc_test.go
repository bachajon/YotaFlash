package ecu

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestDTCCodes(t *testing.T) {
	for _, tc := range []struct {
		bytes [3]byte
		id    string
	}{{[3]byte{0x21, 0x20, 0x14}, "P2120-14"}, {[3]byte{0xc1, 0x55, 0x87}, "U0155-87"}, {[3]byte{0xa7, 0x9a, 0x12}, "B279A-12"}, {[3]byte{0x01, 0x71, 0}, "P0171-00"}} {
		if got := fmt.Sprintf("%s-%02X", DTCCode(tc.bytes[0], tc.bytes[1]), tc.bytes[2]); got != tc.id {
			t.Errorf("% X gave %s, want %s", tc.bytes, got, tc.id)
		}
		if parsed, err := ParseDTCID(tc.id); err != nil || parsed != tc.bytes {
			t.Errorf("ParseDTCID(%s) = % X, %v", tc.id, parsed, err)
		}
	}
	for _, bad := range []string{"", "X0171-00", "P4171-00", "P01"} {
		if _, err := ParseDTCID(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestOBDDoesNotChooseBetweenMultipleFailureTypes(t *testing.T) {
	v := NewVirtual(VirtualImage(0x200000))
	var err error
	v.Faults, err = NewVirtualFaultsFor([]string{"P2120-14", "P2120-1F", "P0171-00"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	dtcs, err := ReadDTCs(context.Background(), v)
	if err != nil {
		t.Fatal(err)
	}
	if len(dtcs) != 4 {
		t.Fatalf("expected separate OBD base-code row: %+v", dtcs)
	}
	for _, d := range dtcs {
		if d.UDS && d.Code == "P2120" && len(d.OBD) != 0 {
			t.Fatalf("ambiguous OBD association: %+v", d)
		}
		if (!d.UDS || d.Code == "P0171") && !slices.Equal(d.OBD, []string{"stored", "pending"}) {
			t.Fatalf("lost OBD statuses: %+v", d)
		}
	}
}

// The virtual ECM answers as the bench 04B82 ECM did: UDS codes with their
// own numbering, OBD codes in the legacy numbering, no UDS 14, and a
// functional OBD mode 04 clear that leaves the permanent codes.
func TestVirtualDTCsMatchTheBenchCapture(t *testing.T) {
	v := NewVirtual(VirtualFlashImage(0x200000))
	ctx := context.Background()
	dtcs, err := ReadDTCs(ctx, v)
	if err != nil {
		t.Fatal(err)
	}
	find := func(id string) *DTC {
		for i := range dtcs {
			if dtcs[i].ID() == id {
				return &dtcs[i]
			}
		}
		return nil
	}
	uds := 0
	for _, d := range dtcs {
		if d.UDS {
			uds++
		}
	}
	if uds != 26 {
		t.Fatalf("UDS faults = %d, want the 26 captured", uds)
	}
	if d := find("P2120-14"); d == nil || d.Status != 0xaf || len(d.OBD) != 0 {
		t.Fatalf("P2120-14 = %+v", d)
	}
	if d := find("P2138-2B"); d == nil || !slices.Equal(d.OBD, []string{"stored", "pending", "permanent"}) {
		t.Fatalf("P2138-2B should carry its OBD modes: %+v", d)
	}
	if d := find("P0087-00"); d == nil || d.UDS || !slices.Equal(d.OBD, []string{"permanent"}) {
		t.Fatalf("P0087 is an OBD-only permanent code: %+v", d)
	}

	if _, err := ClearDTCs(ctx, v, [][3]byte{{0x05, 0x04, 0x2b}}); err == nil || !strings.Contains(err.Error(), "cannot clear individual codes") {
		t.Fatalf("individual clear: %v", err)
	}
	how, err := ClearDTCs(ctx, v, nil)
	if err != nil || how != "OBD 04, engine and transmission" {
		t.Fatalf("clear all: %q, %v", how, err)
	}
	if dtcs, err = ReadDTCs(ctx, v); err != nil {
		t.Fatal(err)
	}
	var left []string
	for _, d := range dtcs {
		if d.UDS || !slices.Equal(d.OBD, []string{"permanent"}) {
			t.Fatalf("after a clear only permanent codes remain, got %+v", d)
		}
		left = append(left, d.Code)
	}
	if strings.Join(left, ",") != "P0087,P2122,P2127,P2138" {
		t.Fatalf("permanent codes = %v", left)
	}
}

// Like the bench ECM, the virtual one answers OBD only on the functional address.
func TestVirtualIgnoresPhysicalOBD(t *testing.T) {
	v := NewVirtual(VirtualFlashImage(0x200000))
	if _, err := transact(context.Background(), v, address{0x7e0, 0x7e0, 0x7e8}, []byte{0x01, 0x00}); err == nil {
		t.Fatal("answered OBD on 0x7E0")
	}
	if r, err := RequestTo(context.Background(), v, "obd", []byte{0x01, 0x00}); err != nil || r[0] != 0x41 {
		t.Fatalf("functional 01 00 = % X, %v", r, err)
	}
	if r, err := RequestTo(context.Background(), v, "transmission", []byte{0x22, 0xf1, 0x81}); err != nil || !strings.Contains(string(r), "896650410100") {
		t.Fatalf("gearbox calibration = % X, %v", r, err)
	}
}

// clearLink records the single-frame requests a clear sends.
type clearLink struct {
	*Virtual
	sent []string
}

func (l *clearLink) Send(f Frame) error {
	if d := f.Data; d[0] >= 1 && d[0] <= 7 {
		l.sent = append(l.sent, fmt.Sprintf("%03X:% X", f.ID, d[1:1+d[0]]))
	}
	return l.Virtual.Send(f)
}

// Clear all sends what Techstream sends, captured on the 2019 bench ECM: the
// default session and the functional OBD clear, per module, and never UDS 14.
func TestClearAllMatchesTechstream(t *testing.T) {
	ctx := context.Background()
	l := &clearLink{Virtual: NewVirtual(VirtualImage(0x200000))}
	how, err := ClearDTCs(ctx, l, nil)
	if err != nil || how != "OBD 04, engine and transmission" {
		t.Fatalf("clear all: %q, %v", how, err)
	}
	if got := strings.Join(l.sent, " "); got != "700:10 01 7DF:04 701:10 01 7DF:04" {
		t.Fatalf("sent %s", got)
	}

	// Without a TCM, 0x701 stays silent and only the engine is cleared.
	l = &clearLink{Virtual: NewVirtual(VirtualImage(0x200000))}
	l.SetIdentity(VirtualIdentity{VIN: DemoIdentity.VIN, Hardware: DemoIdentity.Hardware})
	if how, err = ClearDTCs(ctx, l, nil); err != nil || how != "OBD 04" {
		t.Fatalf("clear all without a TCM: %q, %v", how, err)
	}
	if got := strings.Join(l.sent, " "); got != "700:10 01 7DF:04 701:10 01" {
		t.Fatalf("sent %s", got)
	}
}
