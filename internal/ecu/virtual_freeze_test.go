package ecu

import (
	"bytes"
	"testing"
)

func TestVirtualFreezeIsolationAndCopy(t *testing.T) {
	input := []VirtualFreezeRecord{{DTC: [3]byte{1, 0x71, 0}, Number: 1, Status: 0xaf, Values: []VirtualFreezeValue{{0x3f05, []byte{125}}}}}
	f, err := NewVirtualFreezeFrames(input)
	if err != nil {
		t.Fatal(err)
	}
	input[0].Values[0].Data[0] = 0
	b, err := NewVirtualBench(BenchConfig{Engine: VirtualImage(0x200000), Identity: DemoIdentity, EngineFreezeFrames: f})
	if err != nil {
		t.Fatal(err)
	}
	p := b.Connect()
	defer p.Close()
	for _, tc := range []struct {
		id      uint16
		q, want []byte
	}{
		{0x700, []byte{0x19, 3}, []byte{0x59, 3, 1, 0x71, 0, 1}},
		{0x701, []byte{0x19, 3}, []byte{0x7f, 0x19, 0x12}},
		{0x700, []byte{0x19, 4, 1, 0x71, 0, 255}, []byte{0x59, 4, 1, 0x71, 0, 0xaf, 1, 1, 0x3f, 5, 1, 125}},
		{0x700, []byte{0x19, 4, 1, 0x71, 0, 2}, []byte{0x7f, 0x19, 0x31}},
		{0x700, []byte{0x19, 5, 255}, []byte{0x7f, 0x19, 0x12}},
	} {
		got := p.Request(tc.id, -1, tc.q)
		if len(got) != 1 || !bytes.Equal(got[0].Data, tc.want) {
			t.Fatalf("%X: %+v", tc.q, got)
		}
	}
	first := f.read([]byte{0x19, 3})
	first[2] = 255
	if f.read([]byte{0x19, 3})[2] != 1 {
		t.Fatal("response aliased fixture")
	}
	empty, _ := NewVirtualFreezeFrames(nil)
	if !bytes.Equal(empty.read([]byte{0x19, 3}), []byte{0x59, 3}) {
		t.Fatal("empty fixture not distinguishable")
	}
}

func TestSnapshotCaptureAnnotations(t *testing.T) {
	for _, tc := range []struct {
		data []byte
		want string
	}{
		{[]byte{0x59, 3}, "ReadDTCInformation: 0 snapshot references"},
		{[]byte{0x59, 3, 1, 0x71, 0, 1}, "ReadDTCInformation: 1 snapshot references"},
		{[]byte{0x59, 4, 1, 0x71, 0, 0xaf, 1, 0}, "ReadDTCInformation: snapshot data for DTC 017100, status AF"},
		{[]byte{0x59, 2, 0xff, 1, 0x71, 0, 0xaf}, "ReadDTCInformation: 1 codes"},
	} {
		if got := (BenchMessage{ID: 0x708, AE: -1, Data: tc.data}).Describe(); got != tc.want {
			t.Fatalf("%X: %s", tc.data, got)
		}
	}
}

func TestVirtualFreezeNumberedAndRefusal(t *testing.T) {
	records := []VirtualFreezeRecord{{DTC: [3]byte{1, 0x71, 0}, Number: 1, Status: 0xaf, Values: []VirtualFreezeValue{{0x3f05, []byte{125}}}}}
	f, err := NewVirtualFreezeFramesWithOptions(records, VirtualFreezeOptions{NumberedRecords: records, AllRecordsNRC: 0x31})
	if err != nil {
		t.Fatal(err)
	}
	records[0].Values[0].Data[0] = 0
	for _, tc := range []struct{ q, want []byte }{
		{[]byte{0x19, 4, 1, 0x71, 0, 255}, []byte{0x7f, 0x19, 0x31}},
		{[]byte{0x19, 5, 255}, []byte{0x7f, 0x19, 0x31}},
		{[]byte{0x19, 5, 1}, []byte{0x59, 5, 1, 1, 0x71, 0, 0xaf, 1, 0x3f, 5, 1, 125}},
		{[]byte{0x19, 5, 2}, []byte{0x7f, 0x19, 0x31}},
		{[]byte{0x19, 5}, []byte{0x7f, 0x19, 0x13}},
	} {
		if got := f.read(tc.q); !bytes.Equal(got, tc.want) {
			t.Fatalf("%X: %X", tc.q, got)
		}
	}
	empty, err := NewVirtualFreezeFramesWithOptions(nil, VirtualFreezeOptions{NumberedRecords: []VirtualFreezeRecord{}})
	if err != nil || !bytes.Equal(empty.read([]byte{0x19, 5, 255}), []byte{0x59, 5}) {
		t.Fatal("empty numbered path not exposed", err)
	}
	records = append(records, records[0])
	records[1].DTC[1] = 0x72
	if _, err = NewVirtualFreezeFramesWithOptions(nil, VirtualFreezeOptions{NumberedRecords: records}); err == nil {
		t.Fatal("accepted ambiguous numbered records")
	}
}
