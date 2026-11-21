package ecu

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"testing"
)

func TestIntegrationVirtualFullImage(t *testing.T) {
	image := VirtualImage(0x200000)
	const expected = "a544b9bce16f18bd206b6e574a726e561d067bd68d1a44bc45dcedbfda80352b"
	if digest := fmt.Sprintf("%x", sha256.Sum256(image)); digest != expected {
		t.Fatalf("fixture differs from the Python simulator: %s", digest)
	}
	link := NewVirtual(image)
	actual, err := Dump(context.Background(), link, 0, len(image), nil)
	if err != nil || !bytes.Equal(image, actual) {
		t.Fatalf("full virtual dump len=%d err=%v", len(actual), err)
	}
	if link.extended {
		t.Fatal("extended session leaked")
	}
	id, err := Request(context.Background(), link, []byte{0x22, 0xf1, 0x90})
	if err != nil || string(id[3:]) != "SIMULATEDECU00001" {
		t.Fatalf("VIN % X: %v", id, err)
	}
	denied, err := Request(context.Background(), link, []byte{0x23, 0x15, 1, 0, 0, 0, 0, 1})
	if err != nil || !bytes.Equal(denied, []byte{0x7f, 0x23, 0x7f}) {
		t.Fatalf("unexpected default-session reply % X: %v", denied, err)
	}
}

func TestIntegrationVirtualCancelledDumpReturnsToDefaultSession(t *testing.T) {
	link := NewVirtual(VirtualImage(0x21000))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	image, err := Dump(ctx, link, 0, len(link.image), func(int, int, float64) { cancel() })
	if !errors.Is(err, context.Canceled) || image != nil || link.extended {
		t.Fatalf("cancelled dump returned %d bytes, %v, extended=%v", len(image), err, link.extended)
	}
}
