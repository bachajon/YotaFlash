package ecu

import (
	"bytes"
	"testing"
)

func TestPassThruReplySurvivesDriverBufferReuse(t *testing.T) {
	// The installed-metadata check retains the two bytes returned at 0x3082
	// while the following diagnostic request switches back to default session.
	slot := []byte{0, 0, 7, 8, 3, 0x63, 0, 0, 0, 0, 0, 0}
	reply, ok := unpackCAN(passthruCAN, 0, slot)
	if !ok {
		t.Fatal("expected a CAN reply")
	}
	copy(slot[4:], []byte{6, 0x50, 1, 0, 0x32, 1, 0xf4, 0})
	if !bytes.Equal(reply.Data[:4], []byte{3, 0x63, 0, 0}) {
		t.Fatalf("retained metadata reply changed to %x", reply.Data)
	}
}
