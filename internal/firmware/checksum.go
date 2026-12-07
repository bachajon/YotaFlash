// Package firmware prepares and verifies plaintext Gen-2 firmware images.
package firmware

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/adler32"
	"strings"
)

// EngineWordSum is the 16-bit little-endian word sum, modulo 65536, of every
// finished engine image. The u16 at 0x3080 is the word that balances the sum.
// Gearbox images do not use it. See docs/checksum-findings.md.
const EngineWordSum = 0xAA55

type Profile struct {
	Size int
	// UsesU16 marks engine images, whose u16 at 0x3080 balances the image's
	// word sum to EngineWordSum. Gearbox images keep that u16 at zero.
	UsesU16 bool
}

// profiles are the calibrations whose rule was confirmed on stock images (13
// Tacoma engine and 5 TCM). They are not a gate: SelfCheck accepts any image
// that satisfies its module's rule, and the list marks the verified ones.
var profiles = map[string]Profile{
	"89663-04A61-":  {0x200000, true},
	"89663-04A71-":  {0x200000, true},
	"89663-04A72-":  {0x200000, true},
	"89663-04B00-B": {0x180000, true},
	"89663-04B04-":  {0x180000, true},
	"89663-04B14-":  {0x180000, true},
	"89663-04B31-":  {0x200000, true},
	"89663-04B33-":  {0x200000, true},
	"89663-04B42-":  {0x200000, true},
	"89663-04B81-":  {0x200000, true},
	"89663-04B82-":  {0x200000, true},
	"89663-04B83-":  {0x200000, true},
	"89663-04B91-":  {0x200000, true},
	"89663-04C21-":  {0x200000, true},
	"89665-04014-":  {0x140000, false},
	"89665-04041-":  {0x140000, false},
	"89665-04070-A": {0x140000, false},
	"89665-04072-":  {0x140000, false},
	"89665-04101-":  {0x140000, false},
}

type Checksums struct {
	U16 uint16
	U32 uint32
}

// DeltaPatch describes a known byte-for-byte edit to an image. Old and New
// must have the same non-zero length. The checksum fields themselves are not
// valid patch targets; they are the values CalculateDelta returns.
//
// This type exists for the narrow case where the image cannot be read but the
// exact bytes being changed and the original checksum fields are known (for
// example, a known read-lock field). It does not prove that the rest of the
// image is intact and it does not perform a flash operation.
type DeltaPatch struct {
	Offset int
	Old    []byte
	New    []byte
}

const adlerModulus int64 = 65521

// CalculateDelta updates checksum fields from known edits without needing the
// rest of the image. imageSize is the complete logical image length. The
// original Adler-32 must be the value calculated over the image with
// 0x3080..0x3087 zeroed. For engine images, original.U16 must also be the
// balancing word at 0x3080.
//
// Patches are interpreted against the original image and may be sparse. They
// must not overlap one another or the checksum field. This deliberately
// refuses ambiguous input: a wrong old byte or an omitted edit would produce a
// plausible-looking checksum with no way for this function to detect it.
func CalculateDelta(imageSize int, profile Profile, original Checksums, patches []DeltaPatch) (Checksums, error) {
	if imageSize <= 0 || imageSize != profile.Size || profile.Size < 0x3088 {
		return Checksums{}, fmt.Errorf("invalid ROM size %#x for delta checksum", imageSize)
	}
	if profile.UsesU16 && imageSize%2 != 0 {
		return Checksums{}, fmt.Errorf("engine ROM size %#x is not an even number of bytes", imageSize)
	}
	if !profile.UsesU16 && original.U16 != 0 {
		return Checksums{}, fmt.Errorf("non-engine delta checksum requires u16 0000, got %04X", original.U16)
	}
	if len(patches) == 0 {
		return Checksums{}, fmt.Errorf("at least one byte patch is required")
	}

	var deltaA, deltaB int64
	var deltaWords int64
	for i, patch := range patches {
		if len(patch.Old) == 0 || len(patch.Old) != len(patch.New) {
			return Checksums{}, fmt.Errorf("patch %d has mismatched or empty old/new bytes", i)
		}
		end := patch.Offset + len(patch.Old)
		if patch.Offset < 0 || end < patch.Offset || end > imageSize {
			return Checksums{}, fmt.Errorf("patch %d range %#x..%#x is outside %#x-byte image", i, patch.Offset, end, imageSize)
		}
		if patch.Offset < 0x3088 && end > 0x3080 {
			return Checksums{}, fmt.Errorf("patch %d overlaps checksum fields 0x3080..0x3087", i)
		}
		for j := 0; j < i; j++ {
			otherEnd := patches[j].Offset + len(patches[j].Old)
			if patch.Offset < otherEnd && patches[j].Offset < end {
				return Checksums{}, fmt.Errorf("patches %d and %d overlap", j, i)
			}
		}

		for j, oldByte := range patch.Old {
			delta := int64(patch.New[j]) - int64(oldByte)
			deltaA += delta
			// Adler's B weights byte i by (imageSize-i), using a
			// zero-based byte offset.
			deltaB += int64(imageSize-patch.Offset-j) * delta
			if profile.UsesU16 {
				if (patch.Offset+j)%2 == 0 {
					deltaWords += delta
				} else {
					deltaWords += delta << 8
				}
			}
		}
	}

	a := mod(int64(original.U32&0xffff)+deltaA, adlerModulus)
	b := mod(int64(original.U32>>16)+deltaB, adlerModulus)
	result := Checksums{U32: uint32(b)<<16 | uint32(a)}
	if profile.UsesU16 {
		// The engine's balancing word covers the two 16-bit words that
		// store the new Adler-32 as well as the edited image words.
		oldAdlerWords := int64(uint16(original.U32)) + int64(uint16(original.U32>>16))
		newAdlerWords := int64(uint16(result.U32)) + int64(uint16(result.U32>>16))
		result.U16 = uint16(int64(original.U16) - deltaWords - (newAdlerWords - oldAdlerWords))
	}
	return result, nil
}

func mod(value, modulus int64) int64 {
	value %= modulus
	if value < 0 {
		value += modulus
	}
	return value
}

// CalibrationHeaderSize is the prefix needed to identify a Gen-2 calibration.
const CalibrationHeaderSize = 0x101d

func Calibration(image []byte) string {
	if len(image) < CalibrationHeaderSize {
		return ""
	}
	return string(bytes.TrimRight(image[0x100c:CalibrationHeaderSize], " "))
}

// CVN returns the calibration verification number stored in the image. The
// ECU exposes the same four bytes through OBD mode 09 PID 06, most-significant
// byte first; the BIN stores them little-endian at 0x3084.
func CVN(image []byte) (string, bool) {
	if len(image) < 0x3088 {
		return "", false
	}
	return fmt.Sprintf("%02X%02X%02X%02X", image[0x3087], image[0x3086], image[0x3085], image[0x3084]), true
}

// Lookup is the verified profile of an image's calibration.
func Lookup(image []byte) (Profile, error) {
	id := Calibration(image)
	profile, ok := profiles[id]
	if !ok || profile.Size != len(image) {
		return Profile{}, fmt.Errorf("unknown ROM checksum profile for %q (%#x bytes)", id, len(image))
	}
	return profile, nil
}

// Verified reports a calibration in the verified profile list.
func Verified(image []byte) bool {
	_, err := Lookup(image)
	return err == nil
}

// Rule is the checksum rule of an image's module, from its calibration's part
// number and its size: an engine image (89663-, 1.5 or 2 MiB) balances its
// word sum to EngineWordSum; a TCM image (89665-, 1.25 MiB) keeps the u16 at
// zero. A verified calibration's profile takes precedence.
func Rule(image []byte) (Profile, error) {
	if profile, err := Lookup(image); err == nil {
		return profile, nil
	}
	cal := Calibration(image)
	switch {
	case strings.HasPrefix(cal, "89663-") && (len(image) == 0x180000 || len(image) == 0x200000):
		return Profile{Size: len(image), UsesU16: true}, nil
	case strings.HasPrefix(cal, "89665-") && len(image) == 0x140000:
		return Profile{Size: len(image)}, nil
	}
	return Profile{}, fmt.Errorf("no ROM checksum rule for %q (%#x bytes)", cal, len(image))
}

// SelfCheck confirms an image's rule from its own stored checksums: they must
// be exactly what its module's rule computes, with the uncharacterized field
// at 0x3082 (and a TCM's u16) at zero. Every unedited read, decoded CUW and
// finalized tune passes, whatever the model or year; a damaged image, or one
// whose calibration uses another rule, does not.
func SelfCheck(image []byte) (Profile, error) {
	profile, err := Rule(image)
	if err != nil {
		return Profile{}, err
	}
	stored, err := Stored(image)
	if err != nil {
		return Profile{}, err
	}
	actual, err := Calculate(image, profile)
	if err != nil {
		return Profile{}, err
	}
	cal := Calibration(image)
	switch {
	case actual == stored && Verified(image):
		return profile, nil
	case actual.U32 != stored.U32:
		return Profile{}, fmt.Errorf("%s: the stored Adler-32 %08X is not the image's %08X; correct the checksums (Tune's Save BIN) first", cal, stored.U32, actual.U32)
	case image[0x3082] != 0 || image[0x3083] != 0 || !profile.UsesU16 && stored.U16 != 0:
		return Profile{}, fmt.Errorf("%s uses an uncharacterized nonzero checksum field", cal)
	case actual.U16 != stored.U16:
		return Profile{}, fmt.Errorf("%s: the word sum is %#06x, not %#06x; correct the checksums (Tune's Save BIN) first", cal, WordSum(image), EngineWordSum)
	}
	return profile, nil
}

func Stored(image []byte) (Checksums, error) {
	if len(image) < 0x3088 {
		return Checksums{}, fmt.Errorf("short ROM image")
	}
	return Checksums{binary.LittleEndian.Uint16(image[0x3080:]), binary.LittleEndian.Uint32(image[0x3084:])}, nil
}

// WordSum adds the image's little-endian 16-bit words modulo 65536, ignoring
// a trailing odd byte.
func WordSum(image []byte) uint16 {
	var sum uint16
	for i := 0; i+1 < len(image); i += 2 {
		sum += binary.LittleEndian.Uint16(image[i:])
	}
	return sum
}

// Calculate returns the checksum fields that a finished copy of image stores.
// The u32 is Adler-32 over the image with 0x3080..0x3087 zeroed. For an engine
// profile, the u16 balances the word sum of the finished image, including the
// new Adler-32 and the stored word at 0x3082, to EngineWordSum.
func Calculate(image []byte, profile Profile) (Checksums, error) {
	if len(image) < 0x3088 || len(image) != profile.Size || profile.UsesU16 && len(image)%2 != 0 {
		return Checksums{}, fmt.Errorf("ROM size does not match checksum profile")
	}
	sum := adler32.New()
	sum.Write(image[:0x3080])
	sum.Write(make([]byte, 8))
	sum.Write(image[0x3088:])
	adler := sum.Sum32()
	result := Checksums{U32: adler}
	if profile.UsesU16 {
		others := WordSum(image) - binary.LittleEndian.Uint16(image[0x3080:]) -
			binary.LittleEndian.Uint16(image[0x3084:]) - binary.LittleEndian.Uint16(image[0x3086:])
		result.U16 = EngineWordSum - others - uint16(adler) - uint16(adler>>16)
	}
	return result, nil
}

func Fix(image []byte, profile Profile) ([]byte, error) {
	sum, err := Calculate(image, profile)
	if err != nil {
		return nil, err
	}
	result := bytes.Clone(image)
	binary.LittleEndian.PutUint16(result[0x3080:], sum.U16)
	binary.LittleEndian.PutUint32(result[0x3084:], sum.U32)
	return result, nil
}
