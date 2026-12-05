package ecu

import (
	"context"
	"fmt"
)

// Readiness is the engine ECM's OBD monitor status, as Techstream's Monitor
// screen reads it: PID 01 since the codes were last cleared, and PID 41 for
// the current drive cycle.
type Readiness struct {
	MIL    bool `json:"mil"`    // the check-engine lamp is commanded on
	Codes  int  `json:"codes"`  // emission codes stored
	Diesel bool `json:"diesel"` // compression-ignition monitor names
	// ThisCycle is false when the ECM does not answer PID 41.
	ThisCycle bool      `json:"thisCycle"`
	Monitors  []Monitor `json:"monitors"`
}

// Monitor is one OBD readiness monitor the ECM supports.
type Monitor struct {
	Name       string `json:"name"`
	Continuous bool   `json:"continuous"` // misfire, fuel system and components run all the time
	Complete   bool   `json:"complete"`   // since the codes were cleared
	// This drive cycle, from PID 41: enabled, or disabled for the rest of
	// the cycle, and complete.
	Enabled       bool `json:"enabled"`
	CycleComplete bool `json:"cycleComplete"`
}

// The non-continuous monitors by bit of PID 01 bytes C and D.
var (
	sparkMonitors = [8]string{"Catalyst", "Heated catalyst", "Evaporative system", "Secondary air system",
		"A/C refrigerant", "Oxygen sensor", "Oxygen sensor heater", "EGR/VVT system"}
	dieselMonitors = [8]string{"NMHC catalyst", "NOx/SCR aftertreatment", "", "Boost pressure",
		"", "Exhaust gas sensor", "PM filter", "EGR/VVT system"}
	continuousMonitors = [3]string{"Misfire", "Fuel system", "Comprehensive components"}
)

// ReadReadiness reads OBD mode 01 PIDs 01 and 41 from the engine ECM on the
// functional address.
func ReadReadiness(ctx context.Context, link Link) (Readiness, error) {
	since, err := transact(ctx, link, obd, []byte{0x01, 0x01})
	if err != nil {
		return Readiness{}, err
	}
	if len(since) < 6 || since[0] != 0x41 || since[1] != 0x01 {
		return Readiness{}, fmt.Errorf("monitor status refused: % X", since)
	}
	var cycle []byte
	if reply, err := transact(ctx, link, obd, []byte{0x01, 0x41}); err == nil && len(reply) >= 6 && reply[0] == 0x41 && reply[1] == 0x41 {
		cycle = reply[2:6]
	} else if ctx.Err() != nil {
		return Readiness{}, ctx.Err()
	}
	return DecodeReadiness(since[2:6], cycle), nil
}

// DecodeReadiness decodes the four bytes after "41 01" and, if the ECM gave
// them, the four after "41 41". In PID 01 a set bit in B 0–2 or C is a
// supported monitor and the matching bit in B 4–6 or D is incomplete; in PID
// 41 the low bits are enabled this cycle and the high ones incomplete.
func DecodeReadiness(since, cycle []byte) Readiness {
	r := Readiness{MIL: since[0]&0x80 != 0, Codes: int(since[0] & 0x7f), Diesel: since[1]&0x08 != 0, ThisCycle: cycle != nil}
	add := func(name string, continuous bool, supported, incomplete func([]byte) bool) {
		if !supported(since) {
			return
		}
		m := Monitor{Name: name, Continuous: continuous, Complete: !incomplete(since)}
		if cycle != nil {
			m.Enabled, m.CycleComplete = supported(cycle), !incomplete(cycle)
		}
		r.Monitors = append(r.Monitors, m)
	}
	for bit, name := range continuousMonitors {
		add(name, true, func(b []byte) bool { return b[1]>>bit&1 != 0 }, func(b []byte) bool { return b[1]>>(bit+4)&1 != 0 })
	}
	names := sparkMonitors
	if r.Diesel {
		names = dieselMonitors
	}
	for bit, name := range names {
		if name == "" {
			continue
		}
		add(name, false, func(b []byte) bool { return b[2]>>bit&1 != 0 }, func(b []byte) bool { return b[3]>>bit&1 != 0 })
	}
	return r
}
