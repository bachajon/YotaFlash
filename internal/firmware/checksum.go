// Package firmware prepares and verifies plaintext Gen-2 firmware images.
package firmware

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/adler32"
)

type Profile struct {
	Size    int
	C16     uint16
	UsesU16 bool
}

var profiles = map[string]Profile{
	"89663-04A61-":  {0x200000, 0x44CA, true},
	"89663-04A71-":  {0x200000, 0x3D2C, true},
	"89663-04A72-":  {0x200000, 0x3D2C, true},
	"89663-04B04-":  {0x180000, 0x3183, true},
	"89663-04B14-":  {0x180000, 0x2A30, true},
	"89663-04B31-":  {0x200000, 0x45BA, true},
	"89663-04B33-":  {0x200000, 0x45BA, true},
	"89663-04B42-":  {0x200000, 0x3E3A, true},
	"89663-04B81-":  {0x200000, 0x486C, true},
	"89663-04B82-":  {0x200000, 0x486C, true},
	"89663-04B83-":  {0x200000, 0x486C, true},
	"89663-04B91-":  {0x200000, 0x3F0C, true},
	"89663-04C21-":  {0x200000, 0x483F, true},
	"89665-04014-":  {0x140000, 0, false},
	"89665-04041-":  {0x140000, 0, false},
	"89665-04070-A": {0x140000, 0, false},
	"89665-04072-":  {0x140000, 0, false},
	"89665-04101-":  {0x140000, 0, false},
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

func Calculate(image []byte, profile Profile) (Checksums, error) {
	if len(image) < 0x3088 || len(image) != profile.Size {
		return Checksums{}, fmt.Errorf("ROM size does not match checksum profile")
	}
	sum := adler32.New()
	sum.Write(image[:0x3080])
	sum.Write(make([]byte, 8))
	sum.Write(image[0x3088:])
	adler := sum.Sum32()
	result := Checksums{U32: adler}
	if profile.UsesU16 {
		var odd uint16
		for i := 1; i < len(image); i += 2 {
			if i < 0x3080 || i >= 0x3088 {
				odd += uint16(image[i])
			}
		}
		result.U16 = profile.C16 - 2*uint16(adler) - uint16(adler>>16) - 255*odd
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
