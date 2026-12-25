package diagnostics

import "fmt"

// P5BitCondition is a prerequisite read from a correlated diagnostic data body.
// Only the reviewed nonzero-bit predicate is supported here. Native value
// comparisons, recursive conditions and force-visible flags remain separate.
type P5BitCondition struct {
	DataID   uint16 `json:"data_id"`
	FirstBit uint16 `json:"first_bit"`
	LastBit  uint16 `json:"last_bit"`
}

type P5SupportRule struct {
	DataID    uint16          `json:"data_id"`
	Mode      uint8           `json:"mode"`
	FirstBit  uint16          `json:"first_bit"`
	LastBit   uint16          `json:"last_bit"`
	Condition *P5BitCondition `json:"condition,omitempty"`
}

type P5SupportState string

const (
	P5Supported   P5SupportState = "supported"
	P5Unsupported P5SupportState = "unsupported"
	P5Unknown     P5SupportState = "unknown"
)

// P5SupportSnapshot belongs to one ECU and one diagnostic connection. Missing
// advertisement entries or bodies mean unknown, not an all-zero response.
// Bodies must have been correlated and stripped of their 62/DID headers.
// A snapshot must not survive a reconnect or be shared between ECU routes.
type P5SupportSnapshot struct {
	Advertised map[uint16]bool
	Bodies     map[uint16][]byte
}

// EvaluateP5Support performs no I/O and never infers vehicle support from the
// catalog alone. Mode 1 uses the corresponding bit in the byte preceding the
// field's final byte; modes 0 and 2 require the field to fit the response.
// Conditional flags can be in a separate DID or the same response.
func EvaluateP5Support(rule P5SupportRule, snapshot P5SupportSnapshot) (P5SupportState, error) {
	if rule.DataID == 0 || rule.Mode > 2 || rule.LastBit < rule.FirstBit || rule.LastBit-rule.FirstBit >= 32 || rule.Mode == 1 && rule.LastBit < 8 {
		return P5Unknown, fmt.Errorf("unreviewed or invalid P5 support rule")
	}
	if c := rule.Condition; c != nil && (c.DataID == 0 || c.LastBit < c.FirstBit || c.LastBit-c.FirstBit >= 32) {
		return P5Unknown, fmt.Errorf("invalid P5 bit condition")
	}
	advertised, known := snapshot.Advertised[rule.DataID]
	if !known {
		return P5Unknown, nil
	}
	if !advertised {
		return P5Unsupported, nil
	}
	body, known := snapshot.Bodies[rule.DataID]
	if !known {
		return P5Unknown, nil
	}
	if int(rule.LastBit)/8 >= len(body) {
		return P5Unsupported, nil
	}
	if rule.Mode == 1 && body[int(rule.LastBit)/8-1]&(0x80>>(rule.LastBit%8)) == 0 {
		return P5Unsupported, nil
	}
	if c := rule.Condition; c != nil {
		value, known := snapshot.Bodies[c.DataID]
		if !known {
			return P5Unknown, nil
		}
		raw, err := ExtractMSBField(value, c.FirstBit, c.LastBit)
		if err != nil {
			// An incomplete prerequisite does not establish an absent feature.
			return P5Unknown, err
		}
		if raw == 0 {
			return P5Unsupported, nil
		}
	}
	return P5Supported, nil
}
