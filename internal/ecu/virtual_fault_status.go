package ecu

import "fmt"

// VirtualFaultStatus supplies explicit test statuses without deriving them from
// real firmware or manufacturing fault-state transitions.
type VirtualFaultStatus struct {
	Code   string
	Status byte
}

// NewVirtualFaultsWithStatuses creates isolated synthetic UDS lists. OBD lists
// contain only the input confirmed/pending base codes, not an asserted mapping
// between Toyota's UDS failure types and its separate emissions numbering.
func NewVirtualFaultsWithStatuses(engine, transmission []VirtualFaultStatus) (*VirtualFaults, error) {
	f := &VirtualFaults{}
	for _, input := range []struct {
		entries []VirtualFaultStatus
		into    *[][4]byte
	}{{engine, &f.engine}, {transmission, &f.gearbox}} {
		seen := map[[3]byte]bool{}
		for _, entry := range input.entries {
			d, err := ParseDTCID(entry.Code)
			if err != nil {
				return nil, err
			}
			if seen[d] {
				return nil, fmt.Errorf("duplicate synthetic DTC %s", entry.Code)
			}
			seen[d] = true
			*input.into = append(*input.into, [4]byte{d[0], d[1], d[2], entry.Status})
			if entry.Status&8 != 0 && !hasPair(f.stored, d[0], d[1]) {
				f.stored = append(f.stored, d[0], d[1])
			}
			if entry.Status&4 != 0 && !hasPair(f.pending, d[0], d[1]) {
				f.pending = append(f.pending, d[0], d[1])
			}
		}
	}
	return f, nil
}
