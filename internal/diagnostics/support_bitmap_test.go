package diagnostics

import (
	"reflect"
	"testing"
)

func TestP5SupportGroupsMSBOrderAndPartialCoverage(t *testing.T) {
	r, err := DecodeP5SupportGroups([]byte{0x81, 0x80})
	if err != nil || r.CoveredGroups != 16 || !reflect.DeepEqual(r.Groups, []uint16{0, 0x700, 0x800}) {
		t.Fatalf("groups: %+v, %v", r, err)
	}
	b := make([]byte, 32)
	b[30], b[31] = 0x10, 1
	r, err = DecodeP5SupportGroups(b)
	if err != nil || !reflect.DeepEqual(r.Groups, []uint16{0xf300, 0xff00}) {
		t.Fatalf("high groups must be preserved: %+v, %v", r, err)
	}
}

func TestP5SupportPageDoesNotCrossGroupBoundary(t *testing.T) {
	b := make([]byte, 32)
	b[0], b[31] = 0x81, 3
	r, err := DecodeP5SupportPage(0xff00, b)
	if err != nil || r.CoveredIDs != 255 || !reflect.DeepEqual(r.Supported, []uint16{0xff01, 0xff08, 0xffff}) {
		t.Fatalf("page: %+v, %v", r, err)
	}
	r, err = DecodeP5SupportPage(0x1f00, []byte{0, 1})
	if err != nil || r.CoveredIDs != 16 || !reflect.DeepEqual(r.Supported, []uint16{0x1f10}) {
		t.Fatalf("short-page coverage: %+v, %v", r, err)
	}
}

func TestP5SupportBitmapBoundsAndEmptySupport(t *testing.T) {
	for _, b := range [][]byte{nil, make([]byte, 33)} {
		if _, err := DecodeP5SupportGroups(b); err == nil {
			t.Fatal("invalid groups accepted")
		}
		if _, err := DecodeP5SupportPage(0x1000, b); err == nil {
			t.Fatal("invalid page accepted")
		}
	}
	if _, err := DecodeP5SupportPage(0x1001, []byte{0}); err == nil {
		t.Fatal("unaligned base accepted")
	}
	r, err := DecodeP5SupportPage(0x1000, []byte{0})
	if err != nil || r.CoveredIDs != 8 || len(r.Supported) != 0 {
		t.Fatalf("empty support: %+v, %v", r, err)
	}
}

func TestP5SupportEveryBit(t *testing.T) {
	for n := 0; n < 256; n++ {
		b := make([]byte, 32)
		b[n/8] = 0x80 >> uint(n%8)
		g, _ := DecodeP5SupportGroups(b)
		if !reflect.DeepEqual(g.Groups, []uint16{uint16(n) << 8}) {
			t.Fatalf("group bit %d: %+v", n, g)
		}
		p, _ := DecodeP5SupportPage(0x1000, b)
		if n == 255 {
			if len(p.Supported) != 0 {
				t.Fatal("reserved final bit became a data ID")
			}
		} else if !reflect.DeepEqual(p.Supported, []uint16{0x1001 + uint16(n)}) {
			t.Fatalf("data bit %d: %+v", n, p)
		}
	}
}
