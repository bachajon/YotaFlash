package ecu

import (
	"fmt"
	"slices"
)

// VirtualFreezeValue is one length-delimited P5 snapshot value, not live data.
type VirtualFreezeValue struct {
	ID   uint16
	Data []byte
}

type VirtualFreezeRecord struct {
	DTC    [3]byte
	Status byte
	Number byte
	Values []VirtualFreezeValue
}

// VirtualFreezeFrames is an immutable, opt-in synthetic snapshot fixture.
// A nil fixture preserves the original unsupported-subfunction response.
type VirtualFreezeFrames struct {
	records         []VirtualFreezeRecord
	numbered        []VirtualFreezeRecord
	numberedEnabled bool
	allRecordsNRC   byte
}

// VirtualFreezeOptions selects explicit oracle scenarios. Nil NumberedRecords
// keeps 19 05 unsupported; an empty non-nil slice exposes an empty path.
type VirtualFreezeOptions struct {
	NumberedRecords []VirtualFreezeRecord
	AllRecordsNRC   byte
}

func NewVirtualFreezeFrames(records []VirtualFreezeRecord) (*VirtualFreezeFrames, error) {
	return NewVirtualFreezeFramesWithOptions(records, VirtualFreezeOptions{})
}

func NewVirtualFreezeFramesWithOptions(records []VirtualFreezeRecord, options VirtualFreezeOptions) (*VirtualFreezeFrames, error) {
	if options.AllRecordsNRC != 0 && options.AllRecordsNRC != 0x31 && options.AllRecordsNRC != 0x12 {
		return nil, fmt.Errorf("unsupported synthetic all-record refusal")
	}
	v, err := copyVirtualFreezeRecords(records)
	if err != nil {
		return nil, err
	}
	if options.NumberedRecords != nil {
		n, err := copyVirtualFreezeRecords(options.NumberedRecords)
		if err != nil {
			return nil, err
		}
		seen := map[byte]bool{}
		for _, r := range n.records {
			if r.Number > 14 || seen[r.Number] {
				return nil, fmt.Errorf("invalid numbered synthetic snapshot")
			}
			seen[r.Number] = true
		}
		v.numbered, v.numberedEnabled = n.records, true
	}
	v.allRecordsNRC = options.AllRecordsNRC
	return v, nil
}

func copyVirtualFreezeRecords(records []VirtualFreezeRecord) (*VirtualFreezeFrames, error) {
	v := &VirtualFreezeFrames{}
	seen := map[[4]byte]bool{}
	statuses := map[[3]byte]byte{}
	if len(records) > 255 {
		return nil, fmt.Errorf("too many synthetic snapshots")
	}
	for _, r := range records {
		key := [4]byte{r.DTC[0], r.DTC[1], r.DTC[2], r.Number}
		if r.Number == 0 || r.Number == 255 || seen[key] || len(r.Values) > 255 {
			return nil, fmt.Errorf("invalid synthetic snapshot")
		}
		if status, ok := statuses[r.DTC]; ok && status != r.Status {
			return nil, fmt.Errorf("inconsistent snapshot DTC status")
		}
		statuses[r.DTC], seen[key] = r.Status, true
		copyRecord := r
		copyRecord.Values = nil
		dids := map[uint16]bool{}
		for _, value := range r.Values {
			if len(value.Data) == 0 || len(value.Data) > 255 || dids[value.ID] {
				return nil, fmt.Errorf("invalid synthetic snapshot value")
			}
			dids[value.ID] = true
			copyRecord.Values = append(copyRecord.Values, VirtualFreezeValue{value.ID, slices.Clone(value.Data)})
		}
		v.records = append(v.records, copyRecord)
	}
	return v, nil
}

func (v *VirtualFreezeFrames) read(req []byte) []byte {
	if v == nil || len(req) < 2 || req[0] != 0x19 || (req[1] != 3 && req[1] != 4 && req[1] != 5) {
		return nil
	}
	if req[1] == 5 {
		if !v.numberedEnabled {
			return nil
		}
		if len(req) != 3 {
			return []byte{0x7f, 0x19, 0x13}
		}
		if req[2] == 255 && v.allRecordsNRC != 0 {
			return []byte{0x7f, 0x19, v.allRecordsNRC}
		}
		reply := []byte{0x59, 5}
		for _, r := range v.numbered {
			if req[2] != 255 && req[2] != r.Number {
				continue
			}
			reply = append(reply, r.Number, r.DTC[0], r.DTC[1], r.DTC[2], r.Status, byte(len(r.Values)))
			reply = appendFreezeValues(reply, r.Values)
		}
		if len(reply) == 2 && req[2] != 255 {
			return []byte{0x7f, 0x19, 0x31}
		}
		return reply
	}
	if req[1] == 3 {
		if len(req) != 2 {
			return []byte{0x7f, 0x19, 0x13}
		}
		reply := []byte{0x59, 3}
		for _, r := range v.records {
			reply = append(reply, r.DTC[0], r.DTC[1], r.DTC[2], r.Number)
		}
		return reply
	}
	if len(req) != 6 {
		return []byte{0x7f, 0x19, 0x13}
	}
	if req[5] == 255 && v.allRecordsNRC != 0 {
		return []byte{0x7f, 0x19, v.allRecordsNRC}
	}
	var reply []byte
	for _, r := range v.records {
		if r.DTC != [3]byte{req[2], req[3], req[4]} || (req[5] != 255 && req[5] != r.Number) {
			continue
		}
		if reply == nil {
			reply = []byte{0x59, 4, r.DTC[0], r.DTC[1], r.DTC[2], r.Status}
		}
		reply = append(reply, r.Number, byte(len(r.Values)))
		reply = appendFreezeValues(reply, r.Values)
	}
	if reply == nil {
		return []byte{0x7f, 0x19, 0x31}
	}
	return reply
}

func appendFreezeValues(reply []byte, values []VirtualFreezeValue) []byte {
	for _, value := range values {
		reply = append(reply, byte(value.ID>>8), byte(value.ID), byte(len(value.Data)))
		reply = append(reply, value.Data...)
	}
	return reply
}
