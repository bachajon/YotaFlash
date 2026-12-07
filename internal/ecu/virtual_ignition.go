package ecu

import "bytes"

// VirtualIgnitionConfig models only the observed E9 protocol, not a real
// ignition relay or engine-start interlock. Nil config means no E9 module.
type VirtualIgnitionConfig struct {
	Settings [2]byte `json:"settings"`         // DID 2001: capability byte A and setting byte B
	Legacy   bool    `json:"legacy,omitempty"` // 10 03 refuses with 12; 10 70 cancels auto-off
	// ObserveOnly exposes E9 without enforcing the synthetic E9-before-5F
	// ordering gate. Use for external-tool captures, where that dependency
	// has not been established on real hardware. Gateway authentication stays required.
	ObserveOnly bool `json:"observe_only,omitempty"`
}

type virtualIgnition struct {
	config             VirtualIgnitionConfig
	session, cancelled bool
}

// SetIgnition enables a synthetic E9 responder and ordering gate. Configure
// before using the fixture; callers must not mutate it during a transfer.
func (v *VirtualProgram) SetIgnition(cfg VirtualIgnitionConfig) {
	v.ignitionConfig = &cfg
	v.ignition = &virtualIgnition{config: cfg}
}

func (v *virtualIgnition) request(p []byte) []byte {
	switch {
	case bytes.Equal(p, []byte{0x10, 3}):
		if v.config.Legacy {
			return []byte{0x7f, 0x10, 0x12}
		}
		v.session = true
		return []byte{0x50, 3, 0, 0x32, 1, 0xf4}
	case bytes.Equal(p, []byte{0x10, 0x70}) && v.config.Legacy:
		v.cancelled = true
		return []byte{0x50}
	case bytes.Equal(p, []byte{0x22, 0x20, 1}) && v.session:
		return []byte{0x62, 0x20, 1, v.config.Settings[0], v.config.Settings[1]}
	case len(p) == 5 && bytes.Equal(p[:3], []byte{0x2e, 0x20, 1}) && v.session:
		if v.config.Settings[0]&0x40 == 0 || p[3] != v.config.Settings[0] || p[4] != v.config.Settings[1]|0x40 {
			return []byte{0x7f, 0x2e, 0x31}
		}
		v.config.Settings[1] = p[4]
		v.cancelled = true
		return []byte{0x6e, 0x20, 1}
	default:
		return []byte{0x7f, p[0], 0x11}
	}
}

func (v *virtualIgnition) frames(d []byte) []Frame {
	if len(d) != 8 || d[0] != 0xe9 || d[1] < 1 || d[1] > 6 {
		return nil
	}
	r := v.request(d[2 : 2+int(d[1])])
	data := make([]byte, 8)
	data[0], data[1] = 0xe9, byte(len(r))
	copy(data[2:], r)
	return []Frame{{0x758, data}}
}

// ready is an integration-test gate, not an assertion that real gateways
// refuse authentication before E9. It makes omission/order regressions visible.
func (v *virtualIgnition) ready() bool {
	return v.cancelled || !v.config.Legacy && v.session && v.config.Settings[0]&0x40 == 0
}

func (v *virtualIgnition) blocksGateway() bool {
	return v != nil && !v.config.ObserveOnly && !v.ready()
}
