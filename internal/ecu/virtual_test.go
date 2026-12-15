package ecu

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"testing"

	"github.com/bachajon/YotaFlash/internal/firmware"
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
	if err != nil || !bytes.Equal(reply, unhex("62F1810138393636333034423331303000000000")) {
		t.Fatalf("F181 = % X, %v", reply, err)
	}
}

// A read-locked application can still expose its CVN through OBD while
// refusing 0x23. The offline delta repair changes only the known lock field
// and checksum fields; once the virtual lock is removed, the repaired image is
// readable end-to-end. This deliberately models the application path only—no
// selective native-loader write is implied by the test.
func TestVirtualReadLockDeltaRepairThenDump(t *testing.T) {
	image := engineFixture(t, "89663-04B33-", false)
	profile, err := firmware.Lookup(image)
	if err != nil {
		t.Fatal(err)
	}
	copy(image[0x529c4:], []byte{0xff, 0xff, 0xff, 0xff})
	image = mustFixImage(t, image, profile)
	original, err := firmware.Stored(image)
	if err != nil {
		t.Fatal(err)
	}
	patch := firmware.DeltaPatch{Offset: 0x529c4, Old: []byte{0xff, 0xff, 0xff, 0xff}, New: []byte{0, 0, 0, 0}}
	checksums, err := firmware.CalculateDelta(len(image), profile, original, []firmware.DeltaPatch{patch})
	if err != nil {
		t.Fatal(err)
	}
	repaired := bytes.Clone(image)
	copy(repaired[patch.Offset:], patch.New)
	putChecksums(repaired, checksums)
	if _, err := firmware.SelfCheck(repaired); err != nil {
		t.Fatalf("repaired image failed checksum self-check: %v", err)
	}

	locked := NewVirtual(image)
	locked.SetIdentity(VirtualIdentity{MemoryReadNRC: 0x31})
	if cvn, err := VehicleInfo(context.Background(), locked, 0x06); err != nil || len(cvn) != 5 {
		t.Fatalf("locked ECU did not expose CVN: %X, %v", cvn, err)
	}
	if _, err := Dump(context.Background(), locked, 0, len(image), nil); err == nil {
		t.Fatal("read-locked ECU allowed a memory dump")
	}

	open := NewVirtual(repaired)
	got, err := Dump(context.Background(), open, 0, len(repaired), nil)
	if err != nil || !bytes.Equal(got, repaired) {
		t.Fatalf("repaired ECU dump len=%d err=%v", len(got), err)
	}
}

func mustFixImage(t *testing.T, image []byte, profile firmware.Profile) []byte {
	t.Helper()
	fixed, err := firmware.Fix(image, profile)
	if err != nil {
		t.Fatal(err)
	}
	return fixed
}

func putChecksums(image []byte, checksums firmware.Checksums) {
	image[0x3080] = byte(checksums.U16)
	image[0x3081] = byte(checksums.U16 >> 8)
	image[0x3084] = byte(checksums.U32)
	image[0x3085] = byte(checksums.U32 >> 8)
	image[0x3086] = byte(checksums.U32 >> 16)
	image[0x3087] = byte(checksums.U32 >> 24)
}
