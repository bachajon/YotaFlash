package main

import (
	"bytes"
	"github.com/bachajon/YotaFlash/internal/ecu"
	"testing"
)

func TestObservedDiscovery(t *testing.T) {
	var m simulator
	for _, tc := range []struct {
		id         uint16
		data, want []byte
	}{
		{0x700, []byte{2, 0x27, 1}, nil},
		{0x700, []byte{2, 0x10, 2, 0, 0, 0, 0, 0}, []byte{0x50, 2, 0, 0x32, 1, 0xf4}},
		{0x777, []byte{2, 0x3e, 0x80}, nil},
		{0x700, []byte{2, 0x27, 1}, []byte{0x7f, 0x27, 0x22}},
		{0x700, []byte{2, 0x10, 1}, []byte{0x50, 1, 0, 0x32, 1, 0xf4}},
		{0x700, []byte{2, 0x27, 1}, nil},
		{0x700, []byte{7, 0x10}, nil},
		{0x708, []byte{2, 0x10, 2}, nil},
	} {
		got, _ := m.receive(ecu.Frame{ID: tc.id, Data: tc.data})
		if !bytes.Equal(got, tc.want) {
			t.Fatalf("%03X#%X: got %X, want %X", tc.id, tc.data, got, tc.want)
		}
	}
}
