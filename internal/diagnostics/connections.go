package diagnostics

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
)

// ConnectionReference describes the database's discovery entry, not an
// executable command. Protocol defaults require a separately resolved route,
// initialization and reply semantics. BusID is a logical bus, not a CAN ID.
type ConnectionReference struct {
	FrameKey    int                `json:"frame_key"`
	SettingsKey int                `json:"settings_key"`
	BusID       int                `json:"bus_id"`
	Mode        string             `json:"mode"`
	Frame       ConnectionFrame    `json:"frame"`
	Settings    ConnectionSettings `json:"settings"`
}

type ConnectionFrame struct {
	SourceRow    int    `json:"source_row"`
	Request      string `json:"request"`
	ReceiveMask  string `json:"receive_mask"`
	ReceiveCheck string `json:"receive_check"`
	VariableIDs  []int  `json:"variable_ids"`
}

type ConnectionSettings struct {
	SourceRow         int    `json:"source_row"`
	SendTimeoutRaw    uint32 `json:"send_timeout_raw"`
	ReceiveTimeoutRaw uint32 `json:"receive_timeout_raw"`
	RetryCount        int    `json:"retry_count"`
	RawRecord         string `json:"raw_record"`
}

func (r ConnectionReference) validate() error {
	if r.FrameKey < 0 || r.FrameKey > 65535 || r.SettingsKey <= 0 || r.SettingsKey > 65535 || r.BusID <= 0 || r.BusID > 255 || len(r.Frame.VariableIDs) != 3 {
		return errors.New("invalid connection reference keys")
	}
	for _, id := range r.Frame.VariableIDs {
		if id < 0 || id > 65535 {
			return errors.New("invalid frame variable reference")
		}
	}
	request, err := hex.DecodeString(r.Frame.Request)
	if err != nil {
		return fmt.Errorf("invalid request encoding: %w", err)
	}
	switch r.Mode {
	case "protocol_default":
		if len(request) != 0 || r.Frame.ReceiveMask != "" || r.Frame.ReceiveCheck != "" {
			return errors.New("protocol default must not claim explicit frame semantics")
		}
	case "explicit_frame":
		if len(request) == 0 {
			return errors.New("explicit frame has no request")
		}
		if _, err := NewReplyPattern(r.Frame.ReceiveMask, r.Frame.ReceiveCheck); err != nil {
			return err
		}
	default:
		return errors.New("unknown connection check mode")
	}
	raw, err := hex.DecodeString(r.Settings.RawRecord)
	if err != nil || len(raw) != 16 || r.Settings.RetryCount < 0 || r.Settings.RetryCount > 255 {
		return errors.New("invalid communication settings")
	}
	if int(binary.LittleEndian.Uint16(raw[10:12])) != r.SettingsKey ||
		binary.LittleEndian.Uint32(raw[:4]) != r.Settings.SendTimeoutRaw ||
		binary.LittleEndian.Uint32(raw[4:8]) != r.Settings.ReceiveTimeoutRaw || int(raw[14]) != r.Settings.RetryCount {
		return errors.New("communication settings disagree with source record")
	}
	return nil
}

// ReplyPattern tests the masked prefix used by explicit discovery frames.
// It does not establish fitted equipment or capability support. The caller
// must separately validate transport, source, request and session context.
type ReplyPattern struct {
	mask, expected []byte
}

func NewReplyPattern(maskHex, expectedHex string) (ReplyPattern, error) {
	mask, maskErr := hex.DecodeString(maskHex)
	expected, expectedErr := hex.DecodeString(expectedHex)
	if maskErr != nil || expectedErr != nil || len(mask) == 0 || len(mask) != len(expected) {
		return ReplyPattern{}, errors.New("reply mask and check must be nonempty equal-length hex bytes")
	}
	for i, b := range expected {
		if b & ^mask[i] != 0 {
			return ReplyPattern{}, errors.New("reply check sets bits outside its mask")
		}
	}
	return ReplyPattern{mask: mask, expected: expected}, nil
}

func (p ReplyPattern) Matches(reply []byte) bool {
	if len(p.mask) == 0 || len(reply) < len(p.mask) {
		return false
	}
	for i, mask := range p.mask {
		if reply[i]&mask != p.expected[i] {
			return false
		}
	}
	return true
}
