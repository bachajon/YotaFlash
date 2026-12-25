package ecu

import (
	"encoding/binary"
	"fmt"
	"strings"
)

var udsServices = map[byte]string{
	0x10: "DiagnosticSessionControl", 0x11: "ECUReset", 0x14: "ClearDiagnosticInformation",
	0x19: "ReadDTCInformation", 0x22: "ReadDataByIdentifier", 0x23: "ReadMemoryByAddress",
	0x27: "SecurityAccess", 0x28: "CommunicationControl", 0x2e: "WriteDataByIdentifier",
	0x31: "RoutineControl", 0x34: "RequestDownload", 0x36: "TransferData", 0x37: "RequestTransferExit",
	0x3e: "TesterPresent", 0x85: "ControlDTCSetting",
}

var obdModes = map[byte]string{
	0x01: "current data", 0x02: "freeze frame", 0x03: "stored codes", 0x04: "clear codes",
	0x06: "test results", 0x07: "pending codes", 0x09: "vehicle information", 0x0a: "permanent codes",
}

var sessions = map[byte]string{1: "default", 2: "programming", 3: "extended"}

var dids = map[uint16]string{0xf190: "VIN", 0xf181: "calibration IDs", 0x0105: "hardware"}

var vehicleInfo = map[byte]string{0: "supported PIDs", 2: "VIN", 4: "calibration ID", 6: "CVN"}

// Describe reads a message for the capture: the UDS service or OBD mode with
// its parameters, negative replies with their NRC, the gateway and native
// loader exchanges, and the bench's own note.
func (m BenchMessage) Describe() string {
	text := m.describe()
	if m.Note != "" {
		if text == "" {
			return m.Note
		}
		return text + " · " + m.Note
	}
	return text
}

func (m BenchMessage) describe() string {
	d := m.Data
	if len(d) == 0 {
		return "(empty)"
	}
	switch m.ID {
	case 1, 3: // native loader commands carry their reading in the note
		if m.Note != "" {
			return ""
		}
		return "native loader " + preview(d)
	case 2, 4:
		return describeLoaderReply(d)
	case 0x720:
		switch {
		case len(d) == 2 && d[0] == 0xa0 && d[1] == 0x27:
			return "gateway handshake A0 27"
		case len(d) == 1 && d[0] == 0x80:
			return "end of reprogramming (80)"
		}
		return preview(d)
	case 0x728:
		return "gateway handshake reply " + preview(d)
	case 0x7df, 0x7e0:
		return describeOBD(true, d)
	case 0x7e8, 0x7e9:
		return describeOBD(false, d)
	}
	prefix := ""
	if m.AE >= 0 {
		prefix = fmt.Sprintf("gateway (AE %02X) ", m.AE)
	}
	if m.FromTool {
		return prefix + describeUDSRequest(d)
	}
	return prefix + describeUDSReply(d)
}

func preview(d []byte) string {
	if len(d) > 12 {
		return fmt.Sprintf("% X … (%d bytes)", d[:12], len(d))
	}
	return fmt.Sprintf("% X", d)
}

func service(sid byte) string {
	if name, ok := udsServices[sid]; ok {
		return name
	}
	return fmt.Sprintf("service %02X", sid)
}

func describeUDSRequest(d []byte) string {
	name := service(d[0])
	switch d[0] {
	case 0x10:
		if len(d) == 2 {
			if s, ok := sessions[d[1]&0x7f]; ok {
				return fmt.Sprintf("%s %02X (%s session)", name, d[1], s)
			}
		}
	case 0x11:
		if len(d) == 2 {
			return fmt.Sprintf("%s %02X", name, d[1])
		}
	case 0x14:
		if len(d) == 4 {
			if d[1] == 0xff && d[2] == 0xff && d[3] == 0xff {
				return name + " (all codes)"
			}
			return fmt.Sprintf("%s %s-%02X", name, DTCCode(d[1], d[2]), d[3])
		}
	case 0x19:
		if len(d) == 3 && d[1] == 2 {
			return fmt.Sprintf("%s 02 (codes with status mask %02X)", name, d[2])
		}
	case 0x22:
		if len(d) == 3 {
			did := binary.BigEndian.Uint16(d[1:])
			if n, ok := dids[did]; ok {
				return fmt.Sprintf("%s %04X (%s)", name, did, n)
			}
			return fmt.Sprintf("%s %04X", name, did)
		}
	case 0x23:
		if len(d) == 8 && d[1] == 0x15 {
			return fmt.Sprintf("%s 0x%06X, %d bytes", name, binary.BigEndian.Uint32(d[3:7]), d[7])
		}
	case 0x27:
		switch {
		case len(d) == 2 && d[1] == 0x51:
			return name + " 51 (request gateway seed)"
		case len(d) == 2 && d[1]&1 == 1:
			return fmt.Sprintf("%s %02X (request seed)", name, d[1])
		case len(d) > 2 && d[1]&1 == 0:
			return fmt.Sprintf("%s %02X (send key %X)", name, d[1], d[2:])
		}
	case 0x31:
		if len(d) >= 4 {
			routine := fmt.Sprintf("%s %02X routine %04X", name, d[1], binary.BigEndian.Uint16(d[2:]))
			if d[1] == 1 && d[2] == 0x10 && d[3] == 3 {
				routine += " (arm the native loader)"
			}
			return routine
		}
	case 0x3e:
		if len(d) == 2 && d[1]&0x80 != 0 {
			return name + " (no reply wanted)"
		}
		return name
	case 0x36:
		if len(d) >= 2 {
			return fmt.Sprintf("%s block %02X, %d bytes", name, d[1], len(d)-2)
		}
	}
	if len(d) == 1 {
		return name
	}
	return name + " " + preview(d[1:])
}

func describeUDSReply(d []byte) string {
	if d[0] == 0x7f && len(d) >= 3 {
		if d[2] == 0x78 {
			return fmt.Sprintf("%s: response pending (NRC 78)", service(d[1]))
		}
		return fmt.Sprintf("NEG %s: %s", service(d[1]), NRCText(d[2]))
	}
	name := service(d[0] - 0x40)
	switch d[0] {
	case 0x50:
		if len(d) >= 2 {
			return fmt.Sprintf("%s %02X positive (%s session)", name, d[1], sessions[d[1]&0x7f])
		}
	case 0x59:
		if len(d) >= 3 && d[1] == 2 && (len(d)-3)%4 == 0 {
			return fmt.Sprintf("%s: %d codes", name, (len(d)-3)/4)
		}
		if len(d) >= 2 && d[1] == 3 && (len(d)-2)%4 == 0 {
			return fmt.Sprintf("%s: %d snapshot references", name, (len(d)-2)/4)
		}
		if len(d) >= 6 && d[1] == 4 {
			return fmt.Sprintf("%s: snapshot data for DTC %02X%02X%02X, status %02X", name, d[2], d[3], d[4], d[5])
		}
	case 0x62:
		if len(d) >= 3 {
			did := binary.BigEndian.Uint16(d[1:])
			value := strings.TrimSpace(strings.Map(func(r rune) rune {
				if r >= 32 && r < 127 {
					return r
				}
				return -1
			}, string(d[3:])))
			return fmt.Sprintf("%s %04X = %q", name, did, value)
		}
	case 0x63:
		return fmt.Sprintf("%s: %d bytes", name, len(d)-1)
	case 0x67:
		switch {
		case len(d) == 2 && d[1] == 0x51:
			return name + " 51 positive (missing gateway seed)"
		case len(d) > 2 && d[1]&1 == 1:
			return fmt.Sprintf("%s seed %X", name, d[2:])
		case len(d) == 2:
			return fmt.Sprintf("%s %02X: access granted", name, d[1])
		}
	case 0x71:
		if len(d) >= 4 {
			return fmt.Sprintf("%s routine %04X accepted", name, binary.BigEndian.Uint16(d[2:]))
		}
	case 0x7e:
		return name + " positive"
	}
	return name + " positive " + preview(d[1:])
}

func describeOBD(request bool, d []byte) string {
	if d[0] == 0x7f && len(d) >= 3 {
		return fmt.Sprintf("NEG OBD mode %02X: %s", d[1], NRCText(d[2]))
	}
	mode := d[0]
	if !request {
		mode -= 0x40
	}
	text := fmt.Sprintf("OBD mode %02X", mode)
	if name, ok := obdModes[mode]; ok {
		text += " (" + name + ")"
	}
	switch {
	case mode == 9 && len(d) >= 2:
		text += fmt.Sprintf(" PID %02X", d[1])
		if name, ok := vehicleInfo[d[1]]; ok {
			text += " " + name
		}
		if !request && len(d) > 3 {
			switch d[1] {
			case 2, 4:
				text += fmt.Sprintf(" = %q", strings.TrimRight(string(d[3:]), "\x00"))
			case 6:
				text += fmt.Sprintf(" = %X", d[3:])
			}
		}
	case (mode == 1 || mode == 2) && len(d) >= 2:
		text += fmt.Sprintf(" PID %02X", d[1])
	case !request && (mode == 3 || mode == 7 || mode == 0x0a) && len(d) >= 2:
		text += fmt.Sprintf(": %d codes", d[1])
	case !request && mode == 4:
		text += ": cleared"
	}
	if !request && len(d) > 2 && mode != 9 && mode != 3 && mode != 7 && mode != 0x0a {
		text += " " + preview(d[2:])
	}
	return text
}

func describeLoaderReply(d []byte) string {
	switch {
	case len(d) == 1 && d[0] == 0x3c:
		return "loader ACK 3C"
	case len(d) == 1:
		switch d[0] {
		case 0:
			return "loader status 00 (done)"
		case 0x40:
			return "loader status 40 (writing)"
		case 0x20:
			return "loader status 20 (verifying)"
		}
		return fmt.Sprintf("loader status %02X", d[0])
	case len(d) == 16:
		id := strings.TrimRight(string(d), " \x00")
		if id == "" {
			return "loader identity (blank)"
		}
		return fmt.Sprintf("loader identity %q", id)
	case len(d) == 9 && d[0] == 0 && d[1] == 0 && d[2] == 0:
		end := int(d[3])<<16 | int(d[4])<<8 | int(d[5])
		format := "plaintext"
		if d[7]&0x80 != 0 {
			format = "transformed"
		}
		return fmt.Sprintf("memory info: flash 0x000000-0x%06X, format %02X %02X %02X (%s ZV)", end, d[6], d[7], d[8], format)
	}
	return "loader " + preview(d)
}
