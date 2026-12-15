package ecu

import "bytes"

func gatewayPresenceProbe(req []byte) bool {
	return bytes.Equal(req, []byte{0x3e}) || bytes.Equal(req, []byte{0x3e, 0})
}

// virtualGateway models the legacy CUW gateway, not a physical-gateway
// validation. Its fixed synthetic seed and independently generated key vector
// prevent the simulator from accepting a seed request as authentication.
type virtualGateway struct {
	challenged, authenticated, open bool
	incoming, outgoing              []byte
	total                           int
	sequence                        byte
}

var virtualGatewaySeed = []byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15}

// OpenSSL AES-128-ECB vector, generated independently of gatewayKey.
var virtualGatewayKey = []byte{0x33, 0x2e, 0xb7, 0xe6, 0x08, 0x0a, 0xe2, 0x8e, 0x0c, 0x65, 0xa0, 0xd5, 0x8c, 0xcc, 0xca, 0x0a}

func (g *virtualGateway) request(req []byte) []byte {
	switch {
	case bytes.Equal(req, []byte{0x3e}):
		return []byte{0x7e}
	case bytes.Equal(req, []byte{0x27, 0x51}):
		g.challenged = true
		g.authenticated, g.open = false, false
		return append([]byte{0x67, 0x51}, virtualGatewaySeed...)
	case len(req) >= 2 && req[0] == 0x27 && req[1] == 0x52:
		if !g.challenged {
			return []byte{0x7f, 0x27, 0x24}
		}
		g.challenged = false
		if !bytes.Equal(req[2:], virtualGatewayKey) {
			return []byte{0x7f, 0x27, 0x35}
		}
		g.authenticated = true
		return []byte{0x67, 0x52, 0x34}
	case bytes.Equal(req, []byte{0x10, 0x60}):
		if !g.authenticated {
			return []byte{0x7f, 0x10, 0x33}
		}
		g.open = true
		return []byte{0x50}
	default:
		return []byte{0x7f, req[0], 0x11}
	}
}

// frames is the lightweight VirtualProgram CAN boundary. The full VirtualBench
// uses its own general ISO-TP implementation around the same gateway state.
func (g *virtualGateway) frames(d []byte) []Frame {
	if len(d) != 8 || d[0] != 0x5f {
		return nil
	}
	emit := func(p []byte) Frame {
		data := make([]byte, 8)
		data[0] = 0x5f
		copy(data[1:], p)
		return Frame{0x758, data}
	}
	answer := func(req []byte) []Frame {
		p := g.request(req)
		if len(p) <= 6 {
			return []Frame{emit(append([]byte{byte(len(p))}, p...))}
		}
		g.outgoing = bytes.Clone(p[5:])
		g.sequence = 1
		return []Frame{emit(append([]byte{0x10 | byte(len(p)>>8), byte(len(p))}, p[:5]...))}
	}
	switch d[1] >> 4 {
	case 0:
		n := int(d[1])
		if n < 1 || n > 6 {
			return nil
		}
		return answer(d[2 : 2+n])
	case 1:
		g.total = int(d[1]&15)<<8 | int(d[2])
		if g.total <= 6 {
			return nil
		}
		g.incoming = bytes.Clone(d[3:])
		g.sequence = 1
		return []Frame{emit([]byte{0x30, 1, 0})}
	case 2:
		if g.incoming == nil || d[1] != 0x20|g.sequence {
			g.incoming = nil
			return nil
		}
		g.sequence = (g.sequence + 1) & 15
		g.incoming = append(g.incoming, d[2:]...)
		if len(g.incoming) >= g.total {
			p := g.incoming[:g.total]
			g.incoming = nil
			return answer(p)
		}
		return []Frame{emit([]byte{0x30, 1, 0})}
	case 3:
		if d[1] != 0x30 {
			return nil
		}
		var out []Frame
		for count := 0; len(g.outgoing) > 0 && (d[2] == 0 || count < int(d[2])); count++ {
			n := min(6, len(g.outgoing))
			out = append(out, emit(append([]byte{0x20 | g.sequence}, g.outgoing[:n]...)))
			g.outgoing = g.outgoing[n:]
			g.sequence = (g.sequence + 1) & 15
		}
		return out
	}
	return nil
}
