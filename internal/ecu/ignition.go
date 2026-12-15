package ecu

import (
	"bytes"
	"errors"
	"fmt"
	"time"
)

// prepareIgnition follows Cuw.exe 8.35.0.1:0056646C (the selected P5-CAN
// writer), not the differently ordered TCUWUnifiedUtils.dll helper. E9 is
// independent of the central gateway at 5F. A silent first probe is normal
// on a bare bench; silence after a response is never an absent module.
func (b programmingBus) prepareIgnition() error {
	g := gatewayTransport{programmingBus: b, address: 0xe9}
	request := func(p []byte) ([]byte, error) {
		return g.requestPending(p, time.Second, 5530*time.Millisecond)
	}
	r, err := request([]byte{0x10, 3})
	if gatewaySilent(err) {
		return nil
	}
	var refused *refusedError
	if errors.As(err, &refused) && bytes.Equal(refused.reply, []byte{0x7f, 0x10, 0x12}) {
		r, err = g.requestPending([]byte{0x10, 0x70}, time.Second, 5*time.Second)
		if errors.As(err, &refused) && len(refused.reply) == 3 &&
			refused.reply[2] >= 0x11 && refused.reply[2] <= 0x13 {
			return nil // CUW explicitly tolerates unsupported 10 70.
		}
		if err != nil {
			return fmt.Errorf("E9 ignition-off cancellation fallback: %w", err)
		}
		if !bytes.Equal(r, []byte{0x50}) {
			return fmt.Errorf("E9 ignition fallback acknowledgment: % X", r)
		}
	} else {
		if err != nil {
			return fmt.Errorf("E9 ignition session: %w", err)
		}
		if len(r) < 6 || !bytes.Equal(r[:2], []byte{0x50, 3}) {
			return fmt.Errorf("E9 ignition session acknowledgment: % X", r)
		}
		r, err = request([]byte{0x22, 0x20, 1})
		if err != nil {
			return fmt.Errorf("E9 ignition settings: %w", err)
		}
		if len(r) < 5 || !bytes.Equal(r[:3], []byte{0x62, 0x20, 1}) {
			return fmt.Errorf("E9 ignition settings response: % X", r)
		}
		if r[3]&0x40 == 0 {
			return nil // Capability bit is in A, not B.
		}
		r, err = request([]byte{0x2e, 0x20, 1, r[3], r[4] | 0x40})
		if err != nil {
			return fmt.Errorf("E9 ignition-off cancellation: %w", err)
		}
		if !bytes.Equal(r, []byte{0x6e, 0x20, 1}) {
			return fmt.Errorf("E9 ignition write acknowledgment: % X", r)
		}
	}
	if b.notify != nil {
		b.notify("E9: automatic ignition-off cancellation acknowledged")
	}
	return nil
}
