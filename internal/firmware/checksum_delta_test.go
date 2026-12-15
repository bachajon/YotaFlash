package firmware

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestCalculateDeltaMatchesFullRecalculation(t *testing.T) {
	const size = 0x200000
	original := make([]byte, size)
	for i := range original {
		original[i] = byte((i*37 + i/251) & 0xff)
	}
	copy(original[0x100c:0x101d], "89663-04B33-     ")
	profile := Profile{Size: size, UsesU16: true}
	original = mustFix(t, original, profile)
	stored, err := Stored(original)
	if err != nil {
		t.Fatal(err)
	}

	patches := []DeltaPatch{
		{Offset: 0x529c4, Old: []byte{0xff, 0xff, 0xff, 0xff}, New: []byte{0, 0, 0, 0}},
		{Offset: 0x40001, Old: []byte{original[0x40001]}, New: []byte{original[0x40001] + 7}},
		{Offset: 0x180002, Old: []byte{original[0x180002], original[0x180003]}, New: []byte{0x12, 0x34}},
	}
	// Make the first patch a real known read-lock field, then restore valid
	// original checksums so the delta calculation has a realistic starting point.
	copy(original[0x529c4:], patches[0].Old)
	original = mustFix(t, original, profile)
	stored, _ = Stored(original)

	edited := bytes.Clone(original)
	for _, patch := range patches {
		if !bytes.Equal(edited[patch.Offset:patch.Offset+len(patch.Old)], patch.Old) {
			t.Fatalf("test patch old bytes do not match at %#x", patch.Offset)
		}
		copy(edited[patch.Offset:], patch.New)
	}
	want := mustFix(t, edited, profile)
	got, err := CalculateDelta(size, profile, stored, patches)
	if err != nil {
		t.Fatal(err)
	}
	wantChecksums := Checksums{U16: binary.LittleEndian.Uint16(want[0x3080:]), U32: binary.LittleEndian.Uint32(want[0x3084:])}
	if got != wantChecksums {
		t.Fatalf("delta checksums = %+v, want %+v", got, wantChecksums)
	}
	binary.LittleEndian.PutUint16(edited[0x3080:], got.U16)
	binary.LittleEndian.PutUint32(edited[0x3084:], got.U32)
	if _, err := SelfCheck(edited); err != nil {
		t.Fatalf("delta-corrected image failed self-check: %v", err)
	}
}

func TestCalculateDeltaReadLockVector(t *testing.T) {
	got, err := CalculateDelta(0x200000, Profile{Size: 0x200000, UsesU16: true}, Checksums{
		U16: 0x8e11, U32: 0x81e10495,
	}, []DeltaPatch{{
		Offset: 0x529c4,
		Old:    []byte{0xff, 0xff, 0xff, 0xff},
		New:    []byte{0, 0, 0, 0},
	}})
	if err != nil {
		t.Fatal(err)
	}
	want := Checksums{U16: 0x676d, U32: 0xac7f0099}
	if got != want {
		t.Fatalf("read-lock delta = %+v, want %+v", got, want)
	}
}

func TestCalculateDeltaGearboxMatchesFullRecalculation(t *testing.T) {
	const size = 0x140000
	original := make([]byte, size)
	for i := range original {
		original[i] = byte((i*19 + 3) & 0xff)
	}
	profile := Profile{Size: size}
	original = mustFix(t, original, profile)
	stored, err := Stored(original)
	if err != nil {
		t.Fatal(err)
	}
	patches := []DeltaPatch{{
		Offset: 0x60001,
		Old:    []byte{original[0x60001], original[0x60002], original[0x60003]},
		New:    []byte{0x10, 0x20, 0x30},
	}}
	edited := bytes.Clone(original)
	copy(edited[patches[0].Offset:], patches[0].New)
	want := mustFix(t, edited, profile)
	got, err := CalculateDelta(size, profile, stored, patches)
	if err != nil {
		t.Fatal(err)
	}
	wantChecksums := Checksums{U32: binary.LittleEndian.Uint32(want[0x3084:])}
	if got != wantChecksums {
		t.Fatalf("gearbox delta checksums = %+v, want %+v", got, wantChecksums)
	}
}

func TestCalculateDeltaRejectsUnsafeInput(t *testing.T) {
	profile := Profile{Size: 0x200000, UsesU16: true}
	base := Checksums{U16: 0x1234, U32: 0x56789abc}
	tests := []struct {
		name    string
		patches []DeltaPatch
	}{
		{"empty", nil},
		{"mismatched", []DeltaPatch{{Offset: 0x4000, Old: []byte{1}, New: []byte{1, 2}}}},
		{"checksum field", []DeltaPatch{{Offset: 0x3084, Old: []byte{1}, New: []byte{2}}}},
		{"overlap", []DeltaPatch{{Offset: 0x4000, Old: []byte{1, 2}, New: []byte{3, 4}}, {Offset: 0x4001, Old: []byte{2}, New: []byte{5}}}},
		{"outside", []DeltaPatch{{Offset: 0x200000, Old: []byte{1}, New: []byte{2}}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := CalculateDelta(profile.Size, profile, base, tc.patches); err == nil {
				t.Fatal("unsafe delta was accepted")
			}
		})
	}
}

func mustFix(t *testing.T, image []byte, profile Profile) []byte {
	t.Helper()
	fixed, err := Fix(image, profile)
	if err != nil {
		t.Fatal(err)
	}
	return fixed
}
