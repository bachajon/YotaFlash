package ecu

import (
	"bytes"
	"context"
	"crypto/aes"
	"errors"
	"fmt"
	"time"
)

// gatewayKey is the legacy 27 51 algorithm in CUW's CentralGWModeChanger:
// AES-128, ECB, one block, no padding. It is not the engine's XOR key.
func gatewayKey(seed []byte) ([]byte, error) {
	if len(seed) != aes.BlockSize {
		return nil, fmt.Errorf("gateway seed must contain 16 bytes")
	}
	cipher, err := aes.NewCipher([]byte{0x83, 0xfa, 0x98, 0x41, 0x9c, 0xdf, 0xd3, 0xc2, 0x02, 0x13, 0x95, 0xb2, 0x72, 0x59, 0xe5, 0x07})
	if err != nil {
		return nil, err
	}
	key := make([]byte, aes.BlockSize)
	cipher.Encrypt(key, seed)
	return key, nil
}

// GatewayKind describes a live detection result, not a programming authorization.
type GatewayKind string

const (
	GatewayUnknown     GatewayKind = ""
	GatewayNotDetected GatewayKind = "not-detected"
	GatewayLegacy      GatewayKind = "legacy"
	GatewayP5          GatewayKind = "p5"
)

// DetectGateway sends only CUW's TesterPresent probes. It does not request
// security access, change ignition settings or enter programming mode. Silence
// means not detected on this connection; a failed exchange remains unknown.
func DetectGateway(ctx context.Context, link Link) (GatewayKind, error) {
	return (programmingBus{ctx: ctx, link: link, fast: simulated(link)}).detectGateway()
}

func (b programmingBus) detectGateway() (GatewayKind, error) {
	g := gatewayTransport{programmingBus: b, address: 0x5f}
	r, err := g.request([]byte{0x3e}, time.Second)
	var refused *refusedError
	if gatewaySilent(err) || errors.As(err, &refused) && refused.reply[2] != 0x78 {
		present := refused != nil
		r, err = g.request([]byte{0x3e, 0}, time.Second)
		if gatewaySilent(err) && !present {
			return GatewayNotDetected, nil
		} // neither probe answered
		if err != nil {
			return GatewayUnknown, fmt.Errorf("gateway detection: %w", err)
		}
		if bytes.Equal(r, []byte{0x7e, 0}) {
			return GatewayP5, nil
		}
		return GatewayUnknown, fmt.Errorf("unexpected gateway detection response: % X", r)
	}
	if err != nil {
		return GatewayUnknown, fmt.Errorf("gateway detection: %w", err)
	}
	if !bytes.Equal(r, []byte{0x7e}) {
		return GatewayUnknown, fmt.Errorf("unexpected legacy gateway response: % X", r)
	}
	return GatewayLegacy, nil
}

// prepareGateway keeps authentication separate from read-only detection. A
// detected but unsupported or failing gateway must never be treated as absent.
func (b programmingBus) prepareGateway() error {
	kind, err := b.detectGateway()
	if err != nil {
		return err
	}
	if kind == GatewayNotDetected {
		return nil
	}
	if kind == GatewayP5 {
		return fmt.Errorf("P5 gateway authentication is not supported; stopped before arming the ECM")
	}
	g := gatewayTransport{programmingBus: b, address: 0x5f}
	if b.notify != nil {
		b.notify("gateway: authenticating the central gateway")
	}
	r, err := g.request([]byte{0x27, 0x51}, 5*time.Second)
	if err != nil {
		return fmt.Errorf("gateway seed: %w", err)
	}
	if len(r) != 18 || r[1] != 0x51 {
		return fmt.Errorf("unexpected gateway seed response: % X", r)
	}
	key, err := gatewayKey(r[2:])
	if err != nil {
		return err
	}
	if err := b.pause(100 * time.Millisecond); err != nil {
		return err
	}
	r, err = g.request(append([]byte{0x27, 0x52}, key...), 5*time.Second)
	if err != nil {
		return fmt.Errorf("gateway key: %w", err)
	}
	if !bytes.Equal(r, []byte{0x67, 0x52, 0x34}) {
		return fmt.Errorf("unexpected gateway key acknowledgment: % X", r)
	}
	if err := b.pause(100 * time.Millisecond); err != nil {
		return err
	}
	r, err = g.request([]byte{0x10, 0x60}, 5*time.Second)
	if err != nil {
		return fmt.Errorf("gateway programming mode: %w", err)
	}
	// CUW matches a one-byte 50 response for this legacy gateway service.
	if !bytes.Equal(r, []byte{0x50}) {
		return fmt.Errorf("unexpected gateway mode acknowledgment: % X", r)
	}
	return b.pause(1500 * time.Millisecond)
}
