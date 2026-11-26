package ecu

import (
	"encoding/hex"
	"strings"
	"sync"
)

// Trouble-code replies captured from the bench 04B82 ECM (engine 0x700/0x708,
// gearbox core 0x701/0x709) on November 21, 2026, after an OBD mode 04 clear. The bench has no vehicle
// around it, so most sensors and modules read as faults. Status 50 is a
// monitor whose test has not completed; AF is failed, pending, confirmed and
// lighting the MIL; 2F and 27 are confirmed or pending without the MIL.
const (
	// 19 02 FF: every DTC with any status bit.
	capturedEngineAll = "2237135022371b5021951950219618502195245021962350014c0050014d0050015a0050" +
		"015b005000301350003012502240135022401b5021971950219818502197245021982350" +
		"014e0050014f0050015c0050015d0050005013500050125006601450219a0050219b0050" +
		"219c0050219d0050219e0050219f005021a0005021a1005011ea005011eb005011ec0050" +
		"11ed005011ee005011ef005011f0005011f10050161a875021201f50212014af21201250" +
		"21251f50212514af2125125021382baf2120995021201c50056014af05042b2fc15587af" +
		"042000500430005005716250057113501578005016070050c1048750c122875016308150" +
		"c100875016318150050a0050050b00500500315001151150011515af01152a5001250050" +
		"011b6250012800500128075003352a500335315003351f5003351150033515af03403150" +
		"03401150034015af03652a500365315003651150036515af0345315003451150034515af" +
		"0390315003901150039015af01201c502119775021117250211173502119045021190050" +
		"060a4750"
	// 19 02 2D: codes with a failed, pending or confirmed bit, some of
	// which the FF reply leaves out.
	capturedEngineFaults = "212014af212514af21382baf056014af05042b2fc15587af011515af033515af034015af" +
		"036515af034515af039015afa79a122f019015af107a15af045015af059714af012015af" +
		"21352baf011015af07051327010014af001013af001313af002013af002313af"
	// The gearbox core's 19 02 FF and 19 02 2D.
	capturedGearboxAll = "056014af05003150071514af0715125007153150062f4450074011500740152707407f50" +
		"074513af07457f500775135007757f500795135007957f502807135028077f5027131350" +
		"27137f502756135027567f50072014af0720125007203150277111502771155007101150" +
		"071015500710005027401150274015500705625007051327"
	capturedGearboxFaults = "056014af071514af07401527074513af072014af07051327"
	// OBD modes 03, 07 and 0A on 0x7DF: a count, then two bytes per code.
	capturedStored = "1704532122212701180113001000200013002321380123213505620193107d0598010203" +
		"380343036803480393c155"
	capturedPending = "1804532122212701180113001000200013002321380123213505620193107d0598010203" +
		"380343036803480393c1550705"
	capturedPermanent = "040087212221272138"
	// 01 01: MIL and monitor status.
	capturedMonitors  = "9727e5e5"
	capturedGearboxID = "896650410100"
)

// capturedPIDs are the bench ECM's OBD mode 01 replies after "41 <pid>":
// key on, engine off, no sensors (coolant 00 reads -40 °C, voltage 13.344 V).
var capturedPIDs = map[byte]string{
	0x00: "bf9fa893", 0x04: "00", 0x05: "00", 0x0c: "0000", 0x0d: "00", 0x0f: "00", 0x11: "fe",
	0x1f: "0000", 0x20: "9107b11f", 0x40: "fedcaf01", 0x42: "3420", 0x46: "00", 0x51: "01",
	// Monitor status this drive cycle, from the 2019 bench ECM (04B33) on November 25, 2026.
	0x41: "002540e5",
}

func unhex(s string) []byte {
	b, err := hex.DecodeString(strings.ReplaceAll(s, " ", ""))
	if err != nil {
		panic("virtual fault capture: " + err.Error())
	}
	return b
}

// VirtualFaults are the virtual ECM's trouble codes. The web UI keeps one
// store so a clear lasts across requests; each Virtual otherwise gets its own.
type VirtualFaults struct {
	mu                         sync.Mutex
	engine, gearbox            [][4]byte // UDS DTC (3 bytes) and status
	stored, pending, permanent []byte    // OBD code pairs
}

// NewVirtualFaults starts from the bench capture.
func NewVirtualFaults() *VirtualFaults {
	f := &VirtualFaults{
		gearbox:   merge(entries(unhex(capturedGearboxAll)), entries(unhex(capturedGearboxFaults))),
		stored:    unhex(capturedStored)[1:],
		pending:   unhex(capturedPending)[1:],
		permanent: unhex(capturedPermanent)[1:],
	}
	f.engine = merge(entries(unhex(capturedEngineAll)), entries(unhex(capturedEngineFaults)))
	return f
}

// NewVirtualFaultsFor reports the given UDS codes ("P0171-00") as confirmed
// with the MIL lit (status AF) on the engine and the transmission core, and
// their base codes (P0171) as stored and pending OBD codes. The ECM's own OBD
// numbering can differ (UDS P2120-14 is OBD P2122); a listed code is reported
// under its own number. No codes means a clean vehicle.
func NewVirtualFaultsFor(engine, transmission []string) (*VirtualFaults, error) {
	f := &VirtualFaults{}
	for _, list := range []struct {
		codes []string
		into  *[][4]byte
	}{{engine, &f.engine}, {transmission, &f.gearbox}} {
		for _, code := range list.codes {
			d, err := ParseDTCID(code)
			if err != nil {
				return nil, err
			}
			*list.into = append(*list.into, [4]byte{d[0], d[1], d[2], 0xaf})
			if !hasPair(f.stored, d[0], d[1]) {
				f.stored = append(f.stored, d[0], d[1])
			}
		}
	}
	f.pending = append([]byte(nil), f.stored...)
	return f, nil
}

func hasPair(pairs []byte, hi, lo byte) bool {
	for ; len(pairs) >= 2; pairs = pairs[2:] {
		if pairs[0] == hi && pairs[1] == lo {
			return true
		}
	}
	return false
}

// merge takes the faults' statuses and adds the faults the full list left out.
func merge(all, faults [][4]byte) [][4]byte {
	for _, fault := range faults {
		found := false
		for i := range all {
			if [3]byte(all[i][:3]) == [3]byte(fault[:3]) {
				all[i][3], found = fault[3], true
			}
		}
		if !found {
			all = append(all, fault)
		}
	}
	return all
}

func entries(body []byte) [][4]byte {
	var out [][4]byte
	for ; len(body) >= 4; body = body[4:] {
		out = append(out, [4]byte(body[:4]))
	}
	return out
}

// report answers 19 02 <mask> for a module's list.
func (f *VirtualFaults) report(list [][4]byte, mask byte) []byte {
	reply := []byte{0x59, 2, 0xff}
	for _, e := range list {
		if e[3]&mask != 0 {
			reply = append(reply, e[:]...)
		}
	}
	return reply
}

// obd answers OBD modes 03, 07 and 0A.
func (f *VirtualFaults) obd(mode byte) []byte {
	pairs := map[byte][]byte{3: f.stored, 7: f.pending, 0x0a: f.permanent}[mode]
	return append([]byte{mode + 0x40, byte(len(pairs) / 2)}, pairs...)
}

// clear is OBD mode 04: stored and pending codes go, every UDS status falls
// back to "not completed", and permanent codes stay until their monitor passes.
func (f *VirtualFaults) clear() {
	for _, list := range [][][4]byte{f.engine, f.gearbox} {
		for i := range list {
			list[i][3] = 0x50
		}
	}
	f.stored, f.pending = nil, nil
}
