package ecu

import (
	"bytes"
	"testing"
)

func TestVirtualDataListAdvertisesOnlyExplicitValues(t *testing.T) {
	values := map[uint16][]byte{0x1f05: {100}, 0x1f0c: {0x0f, 0xa0}, 0x12ff: {1}}
	d, err := NewVirtualDataList(values)
	if err != nil {
		t.Fatal(err)
	}
	values[0x1f05][0] = 0
	delete(values, 0x1f0c)
	root := d.read(0x0101)
	if len(root) != 35 || root[3+2] != 0x20 || root[3+3] != 1 {
		t.Fatalf("root %X", root)
	}
	page := d.read(0x1f00)
	if len(page) != 35 || page[3] != 0x08 || page[4] != 0x10 {
		t.Fatalf("page %X", page)
	}
	if last := d.read(0x1200); last[34] != 2 {
		t.Fatalf("last bit %X", last)
	}
	if got := d.read(0x1f05); !bytes.Equal(got, []byte{0x62, 0x1f, 5, 100}) {
		t.Fatalf("value %X", got)
	}
	root[3] = 255
	if d.read(0x0101)[3] != 0 {
		t.Fatal("response aliases internal state")
	}
	if d.read(0x1300) != nil || d.read(0x1f06) != nil {
		t.Fatal("advertised missing data")
	}
}

func TestVirtualDataListValidation(t *testing.T) {
	for _, id := range []uint16{0, 0x0101, 0x0105, 0x1f00, 0xf181, 0xf190, 0xffff} {
		if _, err := NewVirtualDataList(map[uint16][]byte{id: {1}}); err == nil {
			t.Fatalf("accepted %04X", id)
		}
	}
	for _, n := range []int{0, 4093} {
		if _, err := NewVirtualDataList(map[uint16][]byte{0x1f05: make([]byte, n)}); err == nil {
			t.Fatalf("accepted size %d", n)
		}
	}
	var absent *VirtualDataList
	if absent.read(0x0101) != nil {
		t.Fatal("nil advertised support")
	}
}

func TestVirtualDataListBenchIsolation(t *testing.T) {
	d, err := NewVirtualDataList(map[uint16][]byte{0x1f05: {100}})
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewVirtualBench(BenchConfig{Engine: make([]byte, 0x200000), Identity: DemoIdentity, EngineDataList: d})
	if err != nil {
		t.Fatal(err)
	}
	p := b.Connect()
	defer p.Close()
	for _, tc := range []struct {
		id            uint16
		request, want []byte
	}{
		{0x700, []byte{0x22, 0x1f, 5}, []byte{0x62, 0x1f, 5, 100}},
		{0x700, []byte{0x22, 0x1f, 6}, []byte{0x7f, 0x22, 0x31}},
		{0x701, []byte{0x22, 0x1f, 5}, []byte{0x7f, 0x22, 0x11}},
	} {
		got := p.Request(tc.id, -1, tc.request)
		if len(got) != 1 || !bytes.Equal(got[0].Data, tc.want) {
			t.Fatalf("%03X %X: %+v", tc.id, tc.request, got)
		}
	}
	b.PowerCycle()
	if got := p.Request(0x700, -1, []byte{0x22, 0x1f, 5}); len(got) != 1 || got[0].Data[3] != 100 {
		t.Fatalf("power cycle: %+v", got)
	}
	checkSession := func(want byte) {
		t.Helper()
		got := p.Request(0x700, -1, []byte{0x22, 0xf1, 0x86})
		if len(got) != 1 || !bytes.Equal(got[0].Data, []byte{0x62, 0xf1, 0x86, want}) {
			t.Fatalf("session %d: %+v", want, got)
		}
	}
	checkSession(1)
	p.Request(0x700, -1, []byte{0x10, 3})
	checkSession(3)
	p.Request(0x700, -1, []byte{0x10, 1})
	checkSession(1)
	p.Request(0x700, -1, []byte{0x10, 3})
	b.PowerCycle()
	checkSession(1)
}
