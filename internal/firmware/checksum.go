// Package firmware prepares and verifies plaintext Gen-2 firmware images.
package firmware

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/adler32"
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

var profiles = map[string]Profile{
	"89663-04A61-":  {0x200000, true},
	"89663-04A71-":  {0x200000, true},
	"89663-04A72-":  {0x200000, true},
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

func Calibration(image []byte) string {
	if len(image) < 0x101d {
		return ""
	}
	return string(bytes.TrimRight(image[0x100c:0x101d], " "))
}

func Lookup(image []byte) (Profile, error) {
	id := Calibration(image)
	profile, ok := profiles[id]
	if !ok || profile.Size != len(image) {
		return Profile{}, fmt.Errorf("unknown ROM checksum profile for %q (%#x bytes)", id, len(image))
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
