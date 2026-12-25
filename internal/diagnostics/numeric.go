package diagnostics

import "fmt"

// IntegerConversion describes the ordinary fixed-point numeric conversion.
// Decimal formatting, enumerations, special encodings and ECU-specific scaling
// overrides are separate. A database reference alone cannot select this path.
type IntegerConversion struct {
	SignMode   uint8  `json:"sign_mode"` // 0 unsigned, 1 two's complement, 3 sign magnitude
	Width      uint8  `json:"width"`
	Multiplier int32  `json:"multiplier"`
	Divisor    uint32 `json:"divisor"`
	Offset     int32  `json:"offset"`
}

// IntegerValue retains native 32-bit wrapping for oracle comparison, while
// exposing overflow so a future UI cannot silently display it as a valid value.
// Value is a fixed-point integer, not necessarily a value in the displayed unit.
type IntegerValue struct {
	Value    int32 `json:"value"`
	Overflow bool  `json:"overflow"`
}

func (c IntegerConversion) Convert(raw uint32) (IntegerValue, error) {
	if c.Width < 1 || c.Width > 32 || (c.SignMode != 0 && c.SignMode != 1 && c.SignMode != 3) || c.Divisor == 0 || c.Divisor > 0x7fffffff {
		return IntegerValue{}, fmt.Errorf("unsupported integer conversion")
	}
	if c.Width < 32 && raw >= uint32(1)<<c.Width {
		return IntegerValue{}, fmt.Errorf("raw value exceeds field width")
	}
	v := int64(raw)
	sign := uint32(1) << (c.Width - 1)
	if raw&sign != 0 {
		switch c.SignMode {
		case 1:
			v -= int64(1) << c.Width
		case 3:
			v = -int64(raw & (sign - 1))
		}
	}
	// uint32 input and int32 coefficients fit this intermediate in int64.
	// Division truncates toward zero before the offset is added.
	v = v*int64(c.Multiplier)/int64(c.Divisor) + int64(c.Offset)
	result := int32(v)
	return IntegerValue{Value: result, Overflow: int64(result) != v}, nil
}

// ExtractMSBField reads an inclusive bit range, numbering the high bit of the
// first payload byte as zero. It accepts at most 32 bits and rejects short
// payloads. The caller must supply only the correlated data body, not a PDU
// header, and must resolve any runtime packet-layout changes first.
func ExtractMSBField(payload []byte, first, last uint16) (uint32, error) {
	if last < first || uint32(last)-uint32(first)+1 > 32 || int(last)/8 >= len(payload) {
		return 0, fmt.Errorf("invalid or truncated numeric field")
	}
	var result uint32
	for bit := uint32(first); bit <= uint32(last); bit++ {
		result = result<<1 | uint32((payload[bit/8]>>(7-bit%8))&1)
	}
	return result, nil
}
