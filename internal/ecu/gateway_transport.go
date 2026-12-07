package ecu

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"time"
)

// gatewayTransport uses ISO-TP extended addressing on the raw CAN channel.
// The normal-address adapter ISO-TP channels must not consume these frames.
// Address E9 or 5F precedes the PCI, leaving six bytes in a SF/CF and five in a FF.
type gatewayTransport struct {
	programmingBus
	address byte
}

var errGatewayExchange = errors.New("gateway exchange failed")

func gatewaySilent(err error) bool {
	return errors.Is(err, os.ErrDeadlineExceeded) && !errors.Is(err, errGatewayExchange)
}

func (g gatewayTransport) frameUntil(deadline time.Time) ([]byte, error) {
	for {
		f, err := g.frame(deadline)
		if err != nil {
			return nil, err
		}
		if f.ID != 0x758 || len(f.Data) == 0 || f.Data[0] != g.address {
			continue
		}
		if len(f.Data) < 2 {
			return nil, fmt.Errorf("gateway response missing ISO-TP PCI")
		}
		return f.Data[1:], nil
	}
}

func (g gatewayTransport) sendPayload(p []byte, deadline time.Time) error {
	if len(p) == 0 || len(p) > 4095 {
		return fmt.Errorf("gateway payload length %d", len(p))
	}
	if len(p) <= 6 {
		return g.send(0x750, []byte{g.address, byte(len(p))}, p)
	}
	if err := g.send(0x750, []byte{g.address, 0x10 | byte(len(p)>>8), byte(len(p))}, p[:5]); err != nil {
		return err
	}
	off, seq, block, sent := 5, byte(1), 0, 0
	gap := time.Duration(0)
	for off < len(p) {
		if off == 5 || block > 0 && sent == block {
			for {
				d, err := g.frameUntil(deadline)
				if err != nil {
					return err
				}
				if len(d) < 3 {
					return fmt.Errorf("short gateway flow control")
				}
				if d[0] == 0x31 {
					continue
				} // bounded by the original deadline
				if d[0] != 0x30 {
					return fmt.Errorf("gateway flow control refused: % X", d)
				}
				gap, err = separationTime(d[2])
				if err != nil {
					return err
				}
				block, sent = int(d[1]), 0
				break
			}
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("gateway transmit deadline exceeded")
		}
		if err := g.pause(g.frameInterval(gap)); err != nil {
			return err
		}
		end := min(off+6, len(p))
		if err := g.send(0x750, []byte{g.address, 0x20 | seq}, p[off:end]); err != nil {
			return err
		}
		off, seq, sent = end, (seq+1)&15, sent+1
	}
	return nil
}

func (g gatewayTransport) receivePayload(deadline time.Time) ([]byte, error) {
	d, err := g.frameUntil(deadline)
	if err != nil {
		return nil, err
	}
	switch d[0] >> 4 {
	case 0:
		n := int(d[0])
		if n == 0 || n > 6 || len(d) < n+1 {
			return nil, fmt.Errorf("invalid gateway single frame")
		}
		return bytes.Clone(d[1 : 1+n]), nil
	case 1:
		if len(d) != 7 {
			return nil, fmt.Errorf("short gateway first frame")
		}
		n := int(d[0]&15)<<8 | int(d[1])
		if n <= 6 {
			return nil, fmt.Errorf("invalid gateway first-frame length %d", n)
		}
		p := bytes.Clone(d[2:])
		// CUW requests block size one for its gateway security exchange.
		for seq := byte(1); len(p) < n; seq = (seq + 1) & 15 {
			if err := g.send(0x750, []byte{g.address, 0x30, 1, 0}, nil); err != nil {
				return nil, fmt.Errorf("%w: flow control: %w", errGatewayExchange, err)
			}
			cf, err := g.frameUntil(deadline)
			if err != nil {
				return nil, fmt.Errorf("%w: incomplete gateway response: %w", errGatewayExchange, err)
			}
			count := min(6, n-len(p))
			if len(cf) < count+1 || cf[0] != 0x20|seq {
				return nil, fmt.Errorf("out-of-sequence gateway frame: % X", cf)
			}
			p = append(p, cf[1:count+1]...)
		}
		return p, nil
	default:
		return nil, fmt.Errorf("unexpected gateway PCI: % X", d)
	}
}

func (g gatewayTransport) request(p []byte, timeout time.Duration) ([]byte, error) {
	return g.requestPending(p, timeout, 0)
}

// pendingWait is the receive interval after an explicit 7F <SID> 78, not a
// retry interval. CUW's E9 helper uses 5530 ms, bounded at 180 seconds from
// the first pending reply. Keep 5F's existing deadline policy when zero.
func (g gatewayTransport) requestPending(p []byte, timeout, pendingWait time.Duration) ([]byte, error) {
	deadline := time.Now().Add(timeout)
	var pendingLimit time.Time
	if err := g.sendPayload(p, deadline); err != nil {
		return nil, fmt.Errorf("%w: send: %w", errGatewayExchange, err)
	}
	seen := false
	for {
		r, err := g.receivePayload(deadline)
		if err != nil {
			if seen {
				return nil, fmt.Errorf("%w: gateway response did not complete: %w", errGatewayExchange, err)
			}
			return nil, err
		}
		seen = true
		if len(r) == 3 && r[0] == 0x7f && r[1] == p[0] {
			if r[2] == 0x78 {
				if pendingWait > 0 {
					now := time.Now()
					if pendingLimit.IsZero() {
						pendingLimit = now.Add(180 * time.Second)
					}
					if !now.Before(pendingLimit) {
						return nil, fmt.Errorf("%w: response pending exceeded 180 seconds", errGatewayExchange)
					}
					deadline = now.Add(pendingWait)
					if deadline.After(pendingLimit) {
						deadline = pendingLimit
					}
				}
				continue
			}
			return nil, &refusedError{bytes.Clone(p), r}
		}
		if r[0] != p[0]+0x40 {
			return nil, fmt.Errorf("unexpected gateway response: % X", r)
		}
		return r, nil
	}
}
