package ecu

import (
	"context"
	"fmt"
	"slices"
)

// DTC is a diagnostic trouble code read from the engine ECM.
type DTC struct {
	Code   string  `json:"code"`   // SAE J2012 code, e.g. P0171
	Bytes  [3]byte `json:"-"`      // UDS DTC: the J2012 code and its failure type byte
	FTB    byte    `json:"ftb"`    // failure type byte
	Status byte    `json:"status"` // UDS status: 01 failed, 04 pending, 08 confirmed, 80 warning lamp
	UDS    bool    `json:"uds"`    // reported by UDS 19 02
	// OBD lists the OBD modes that reported it: stored (03), pending (07), permanent (0A).
	OBD []string `json:"obd"`
}

// ID is the code with its failure type, as UDS clears it (P0171-00).
func (d DTC) ID() string { return fmt.Sprintf("%s-%02X", d.Code, d.FTB) }

// DTCCode turns the first two DTC bytes into a J2012 code (01 71 is P0171).
func DTCCode(hi, lo byte) string {
	return fmt.Sprintf("%c%d%X%X%X", "PCBU"[hi>>6], (hi>>4)&3, hi&15, lo>>4, lo&15)
}

// ParseDTCID reads "P0171-00" (or "P0171") into the 3-byte UDS DTC.
func ParseDTCID(id string) ([3]byte, error) {
	var letter rune
	var a, b, c, d, ftb int
	n, _ := fmt.Sscanf(id, "%c%1d%1x%1x%1x-%2x", &letter, &a, &b, &c, &d, &ftb)
	group := map[rune]int{'P': 0, 'C': 1, 'B': 2, 'U': 3}
	g, ok := group[letter]
	if (n != 5 && n != 6) || !ok || a > 3 {
		return [3]byte{}, fmt.Errorf("invalid DTC %q", id)
	}
	return [3]byte{byte(g<<6 | a<<4 | b), byte(c<<4 | d), byte(ftb)}, nil
}

// ReadDTCs reads the engine ECM's codes with UDS 19 02 (in the extended
// session) and adds what OBD modes 03, 07 and 0A report functionally. The
// ECM reports OBD codes in their own numbering (UDS P2120-14 is OBD P2122),
// so OBD codes are merged only where the code is identical.
func ReadDTCs(ctx context.Context, link Link) ([]DTC, error) {
	if _, err := Request(ctx, link, []byte{0x10, 3}); err != nil {
		return nil, err
	}
	// Failed, pending, confirmed, or failed since the last clear. FF would add
	// every monitor whose test has not completed (status 50 on the bench ECM).
	reply, err := Request(ctx, link, []byte{0x19, 2, 0x2d})
	Request(context.Background(), link, []byte{0x10, 1})
	if err != nil {
		return nil, err
	}
	if len(reply) < 3 || reply[0] != 0x59 || reply[1] != 2 {
		return nil, fmt.Errorf("DTC read refused: % X", reply)
	}
	var dtcs []DTC
	for body := reply[3:]; len(body) >= 4; body = body[4:] {
		dtcs = append(dtcs, DTC{Code: DTCCode(body[0], body[1]), Bytes: [3]byte{body[0], body[1], body[2]}, FTB: body[2], Status: body[3], UDS: true})
	}
	for _, mode := range []struct {
		request byte
		name    string
	}{{0x03, "stored"}, {0x07, "pending"}, {0x0a, "permanent"}} {
		reply, err := RequestTo(ctx, link, "obd", []byte{mode.request})
		if err != nil || len(reply) < 2 || reply[0] != mode.request+0x40 {
			continue // an ECM without the mode, or a negative reply
		}
		pairs := reply[1:]
		if len(pairs)%2 == 1 { // CAN replies lead with the code count
			pairs = pairs[1:]
		}
		for ; len(pairs) >= 2; pairs = pairs[2:] {
			if pairs[0] == 0 && pairs[1] == 0 {
				continue
			}
			code := DTCCode(pairs[0], pairs[1])
			// OBD has no failure-type byte. Reuse an existing OBD-only row,
			// or merge with a UDS row only when the base-code match is unique.
			// Otherwise choosing the first UDS row invents a correlation.
			i := slices.IndexFunc(dtcs, func(d DTC) bool { return d.Code == code && !d.UDS })
			if i < 0 {
				matches := 0
				for j, d := range dtcs {
					if d.Code == code {
						i = j
						matches++
					}
				}
				if matches != 1 {
					i = -1
				}
			}
			if i < 0 {
				dtcs = append(dtcs, DTC{Code: code, Bytes: [3]byte{pairs[0], pairs[1], 0}})
				i = len(dtcs) - 1
			}
			if !slices.Contains(dtcs[i].OBD, mode.name) {
				dtcs[i].OBD = append(dtcs[i].OBD, mode.name)
			}
		}
	}
	return dtcs, nil
}

// ClearDTCs clears the given 3-byte DTCs with UDS 14, or every code when dtcs
// is nil. It returns how the codes were cleared.
//
// Clearing all codes does what Techstream does (captured on the 2019 bench
// ECM, November 25, 2026): the default session (10 01) on the engine, then the
// functional OBD clear (04), and the same again for the transmission when it
// answers. Techstream never sends UDS 14; the bench ECMs refuse it (NRC 11)
// in both sessions, so individual codes cannot be cleared. Permanent codes
// stay until their monitor passes.
func ClearDTCs(ctx context.Context, link Link, dtcs [][3]byte) (string, error) {
	if dtcs == nil {
		return clearAll(ctx, link)
	}
	for _, d := range dtcs {
		reply, err := transact(ctx, link, toyota, []byte{0x14, d[0], d[1], d[2]})
		if err != nil {
			return "", err
		}
		if len(reply) >= 1 && reply[0] == 0x54 {
			continue
		}
		if len(reply) < 3 || reply[0] != 0x7f {
			return "", fmt.Errorf("unexpected reply clearing %s: % X", groupName(d), reply)
		}
		if reply[2] == 0x11 || reply[2] == 0x7f {
			return "", fmt.Errorf("this ECM cannot clear individual codes (UDS 14: %s); clear all codes instead", NRCText(reply[2]))
		}
		return "", fmt.Errorf("the ECM refused to clear %s: %s", groupName(d), NRCText(reply[2]))
	}
	return "UDS 14", nil
}

// obdTransmission is the transmission's reply to a functional OBD request.
var obdTransmission = address{0x7df, 0x7e1, 0x7e9}

func clearAll(ctx context.Context, link Link) (string, error) {
	if _, err := routine(ctx, link, toyota, []byte{0x10, 1}); err != nil {
		return "", fmt.Errorf("clear codes, engine default session: %w", err)
	}
	if err := clearOBD(ctx, link, obd, "engine"); err != nil {
		return "", err
	}
	// A vehicle without a TCM leaves 0x701 silent.
	if _, err := routine(ctx, link, gearbox, []byte{0x10, 1}); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "OBD 04", nil
	}
	if err := clearOBD(ctx, link, obdTransmission, "transmission"); err != nil {
		return "", err
	}
	return "OBD 04, engine and transmission", nil
}

func clearOBD(ctx context.Context, link Link, from address, module string) error {
	reply, err := transact(ctx, link, from, []byte{0x04})
	if err != nil {
		return fmt.Errorf("clear codes, %s: %w", module, err)
	}
	if len(reply) < 1 || reply[0] != 0x44 {
		if len(reply) >= 3 && reply[0] == 0x7f {
			return fmt.Errorf("the %s refused OBD mode 04: %s", module, NRCText(reply[2]))
		}
		return fmt.Errorf("unexpected reply to OBD mode 04 from the %s: % X", module, reply)
	}
	return nil
}

func groupName(d [3]byte) string {
	if d == [3]byte{0xff, 0xff, 0xff} {
		return "all codes"
	}
	return fmt.Sprintf("%s-%02X", DTCCode(d[0], d[1]), d[2])
}

// NRCText names a UDS negative response code.
func NRCText(code byte) string {
	if text, ok := map[byte]string{
		0x10: "general reject", 0x11: "service not supported", 0x12: "sub-function not supported",
		0x13: "incorrect message length", 0x22: "conditions not correct", 0x31: "request out of range",
		0x33: "security access denied", 0x72: "general programming failure",
		0x7e: "sub-function not supported in this session", 0x7f: "service not supported in this session",
	}[code]; ok {
		return fmt.Sprintf("%s (NRC %02X)", text, code)
	}
	return fmt.Sprintf("NRC %02X", code)
}
