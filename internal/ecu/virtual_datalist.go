package ecu

import "fmt"

// VirtualDataList is an immutable, opt-in P5 measurement fixture. It advertises
// only the supplied DIDs. It is not a vehicle capability database.
type VirtualDataList struct {
	values map[uint16][]byte
}

// NewVirtualDataList copies data bodies, excluding the 62/DID response header.
// Identity and support-query DIDs cannot be replaced by measurements.
func NewVirtualDataList(values map[uint16][]byte) (*VirtualDataList, error) {
	d := &VirtualDataList{values: make(map[uint16][]byte, len(values))}
	for id, body := range values {
		if id&0xff == 0 || id == 0x0101 || id == 0x0105 || id >= 0xf000 {
			return nil, fmt.Errorf("data-list fixture DID %04X is reserved", id)
		}
		if len(body) == 0 || len(body) > 4092 {
			return nil, fmt.Errorf("data-list fixture DID %04X needs 1–4092 body bytes", id)
		}
		d.values[id] = append([]byte(nil), body...)
	}
	return d, nil
}

// read returns a complete response, or nil when this fixture has no answer.
// The nil/default fixture preserves the virtual ECU's previous behavior.
func (d *VirtualDataList) read(id uint16) []byte {
	if d == nil {
		return nil
	}
	var body []byte
	switch {
	case id == 0x0101:
		body = make([]byte, 32)
		for value := range d.values {
			n := int(value >> 8)
			body[n/8] |= 0x80 >> uint(n%8)
		}
	case id&0xff == 0:
		for value := range d.values {
			if value&0xff00 == id {
				if body == nil {
					body = make([]byte, 32)
				}
				n := int(value&0xff) - 1
				body[n/8] |= 0x80 >> uint(n%8)
			}
		}
	default:
		body = d.values[id]
	}
	if body == nil {
		return nil
	}
	return append([]byte{0x62, byte(id >> 8), byte(id)}, body...)
}
