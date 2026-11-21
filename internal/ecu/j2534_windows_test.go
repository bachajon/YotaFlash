package ecu

import (
	"testing"
	"unsafe"
)

func TestPassThruMessageLayout(t *testing.T) {
	var message passthruMessage
	if unsafe.Sizeof(message) != 4152 || unsafe.Offsetof(message.Data) != 24 {
		t.Fatal("PassThru message must match the J2534 04.04 DLL layout")
	}
}
