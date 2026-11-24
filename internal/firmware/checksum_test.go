package firmware

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"testing"
)

func TestChecksumReferenceVectors(t *testing.T) {
	image := make([]byte, 0x200000)
	profile := Profile{len(image), true}
	for _, tc := range []struct {
		oddHeavy bool
		want     Checksums
	}{
		{false, Checksums{0xa874, 0x01e00001}},
		{true, Checksums{0x1076, 0xaae1ec01}},
	} {
		if tc.oddHeavy {
			for i := 0; i < len(image); i += 2 {
				image[i], image[i+1] = 1, 255
			}
		}
		got, err := Calculate(image, profile)
		if err != nil || got != tc.want {
			t.Fatalf("%+v: got %+v, %v", tc, got, err)
		}
	}
}

func TestPlanAndRecoveryRejectDifferentValidImage(t *testing.T) {
	image := make([]byte, 0x200000)
	copy(image[0x100c:0x101d], "89663-04B82-     ")
	image[0x3082], image[0x3083] = 0x12, 0x34
	profile, err := Lookup(image)
	if err != nil {
		t.Fatal(err)
	}
	fixed, err := Fix(image, profile)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(image[0x3082:0x3084], fixed[0x3082:0x3084]) || !bytes.Equal(image[:0x3080], fixed[:0x3080]) || !bytes.Equal(image[0x3088:], fixed[0x3088:]) {
		t.Fatal("fix touched unrelated bytes")
	}
	plan, err := PlanWrite(fixed)
	if err != nil {
		t.Fatal(err)
	}
	if err := plan.ValidateRecoveryImage(fixed); err != nil {
		t.Fatal(err)
	}
	fixed[0x40001] ^= 0xff
	if _, err := PlanWrite(fixed); err == nil {
		t.Fatal("accepted image with stale checksums")
	}
	edited, err := Fix(fixed, profile)
	if err != nil {
		t.Fatal(err)
	}
	if err := plan.ValidateRecoveryImage(edited); err == nil {
		t.Fatal("accepted a different checksum-valid recovery image")
	}
	if len(plan.SHA256) != 64 || plan.Finalizer[0] != 0x55 || binary.BigEndian.Uint32(plan.Finalizer[1:]) == 0 {
		t.Fatal(plan)
	}
	if _, err := Lookup(image[:0x180000]); err == nil {
		t.Fatal("accepted different geometry")
	}
	if _, err := Stored(image[:4]); err == nil {
		t.Fatal("accepted short image")
	}
}

func TestChecksumProfilesAndFinalizers(t *testing.T) {
	// These vectors use an independent Adler-32 calculation, a sum of unpacked
	// little-endian 16-bit words balanced to 0xAA55 (engine only) and a sum of
	// unpacked 32-bit words. Each covers the entire synthetic image.
	for _, tc := range []struct {
		cal       string
		size      int
		checksums Checksums
		finalizer [5]byte
		sha       string
	}{
		{"89663-04B82-", 0x200000, Checksums{0x1194, 0x2932ecbb}, [5]byte{0x55, 0x79, 0xaa, 0x4d, 0x2d}, "e4d8bfdb5cf13d8c09b2267295b1867d79cce620a75d460bafe67a8deffb47b0"},
		{"89663-04B04-", 0x180000, Checksums{0x160d, 0x6881b0f1}, [5]byte{0x55, 0xb9, 0xff, 0x0d, 0xdc}, "7a2e7f89786fbc0bec7d980e2d2dd483ef1b9dd19a3d4fb71039230b8293eeea"},
		{"89665-04070-A", 0x140000, Checksums{0, 0x34f29323}, [5]byte{0x55, 0x06, 0xed, 0xe1, 0x12}, "91e11ecfa419cd72c625d84b53033c343b81c3551130afbe28cd34ca22a26bd1"},
	} {
		t.Run(tc.cal, func(t *testing.T) {
			image := make([]byte, tc.size)
			for i := range image {
				image[i] = byte(i)
			}
			copy(image[0x100c:0x101d], fmt.Sprintf("%-17s", tc.cal))
			binary.LittleEndian.PutUint16(image[0x3082:], 0xbeef)
			original := sha256.Sum256(image)
			profile, err := Lookup(image)
			if err != nil {
				t.Fatal(err)
			}
			corrected, err := Fix(image, profile)
			if err != nil {
				t.Fatal(err)
			}
			if sha256.Sum256(image) != original {
				t.Fatal("checksum correction mutated its input")
			}
			if got, err := Stored(corrected); err != nil || got != tc.checksums {
				t.Fatalf("stored %+v, %v; want %+v", got, err, tc.checksums)
			}
			plan, err := PlanWrite(corrected)
			if err != nil {
				t.Fatal(err)
			}
			if plan.Finalizer != tc.finalizer || plan.SHA256 != tc.sha || plan.Bytes != tc.size || plan.Calibration != tc.cal {
				t.Fatalf("unexpected plan %+v", plan)
			}
			again, err := Fix(corrected, profile)
			if err != nil || !bytes.Equal(again, corrected) {
				t.Fatalf("correction was not idempotent: %v", err)
			}
		})
	}
}
