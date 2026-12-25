package diagnostics

import "fmt"

// SupportGroups is a decoded P5 group bitmap, not proof of signal availability.
// Groups outside CoveredGroups are unknown. The caller must first correlate
// the positive response with its request, ECU and session and remove its header.
type SupportGroups struct {
	CoveredGroups int
	Groups        []uint16
}

// DecodeP5SupportGroups decodes up to 32 bytes of MSB-first group flags. Group
// bit n denotes base n*256. It neither schedules requests nor applies the native
// caller's special handling of group F300.
func DecodeP5SupportGroups(bitmap []byte) (SupportGroups, error) {
	if len(bitmap) == 0 || len(bitmap) > 32 {
		return SupportGroups{}, fmt.Errorf("P5 support bitmap must contain 1–32 bytes")
	}
	out := SupportGroups{CoveredGroups: len(bitmap) * 8, Groups: []uint16{}}
	for n := 0; n < out.CoveredGroups; n++ {
		if bitmap[n/8]&(0x80>>uint(n%8)) != 0 {
			out.Groups = append(out.Groups, uint16(n)<<8)
		}
	}
	return out, nil
}

// SupportPage covers IDs Base+1 through Base+CoveredIDs. A short page leaves
// later IDs unknown. The final bit of a full 32-byte page does not name an ID.
// An advertised ID still needs length, condition and scaling validation before
// its associated signals can be offered as live measurements.
type SupportPage struct {
	Base       uint16
	CoveredIDs int
	Supported  []uint16
}

func DecodeP5SupportPage(base uint16, bitmap []byte) (SupportPage, error) {
	if base&0xff != 0 || len(bitmap) == 0 || len(bitmap) > 32 {
		return SupportPage{}, fmt.Errorf("P5 support page requires an aligned base and 1–32 bytes")
	}
	count := len(bitmap) * 8
	if count == 256 {
		count = 255
	}
	out := SupportPage{Base: base, CoveredIDs: count, Supported: []uint16{}}
	for n := 0; n < count; n++ {
		if bitmap[n/8]&(0x80>>uint(n%8)) != 0 {
			out.Supported = append(out.Supported, base+uint16(n)+1)
		}
	}
	return out, nil
}
