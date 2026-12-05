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
		t.Fatalf("fixture differs from the recorded simulator digest: %s", digest)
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
	if err != nil || string(id[3:]) != "3TMCZ5AN6LM000001" {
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

// Mode 09 goes out functionally on 0x7DF; the multi-frame VIN reply needs flow
// control on 0x7E0. The calibration ID follows the image, as on the truck.
func TestVirtualVehicleInfoAndCalibrationID(t *testing.T) {
	image := VirtualFlashImage(0x200000)
	copy(image[0x100c:], "89663-04B31-     ")
	copy(image[0x3084:], []byte{0xca, 0xe6, 0x3c, 0x10}) // CVN 103CE6CA, stored little-endian
	v := NewVirtual(image)
	ctx := context.Background()
	if vin, err := VehicleInfo(ctx, v, 0x02); err != nil || string(vin[1:]) != "3TMCZ5AN6LM000001" {
		t.Fatalf("VIN = %q, %v", vin, err)
	}
	if cvn, err := VehicleInfo(ctx, v, 0x06); err != nil || fmt.Sprintf("%X", cvn[1:]) != "103CE6CA" {
		t.Fatalf("CVN = % X, %v", cvn, err)
	}
	if calid, err := VehicleInfo(ctx, v, 0x04); err != nil || string(bytes.TrimRight(calid[1:], "\x00")) != "89663-04B31" {
		t.Fatalf("CALID = %q, %v", calid, err)
	}
	if _, err := VehicleInfo(ctx, v, 0x0a); err == nil {
		t.Fatal("unsupported mode 09 PID accepted")
	}
	reply, err := Request(ctx, v, []byte{0x22, 0xf1, 0x81})
	if err != nil || !bytes.Equal(reply, append(append([]byte{0x62, 0xf1, 0x81, 1}, "8966304B3100"...), 0)) {
		t.Fatalf("F181 = % X, %v", reply, err)
	}
}
