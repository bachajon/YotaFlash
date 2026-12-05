package ecu

import (
	"bytes"
	"regexp"
	"sort"
	"strings"
	"time"

	"go.bug.st/serial"
)

// Device is a local adapter found on this computer.
type Device struct {
	Transport string `json:"transport"` // address Open accepts
	Kind      string `json:"kind"`      // "usb" or "j2534"
	Name      string `json:"name"`
	Detail    string `json:"detail,omitempty"`
	// Probe is set by ProbeDevices for USB ports: "slcan" (answered the SLCAN
	// version command or sent SLCAN frames), "none", or "busy" (not checked).
	Probe string `json:"probe,omitempty"`
}

// Devices lists USB serial ports and, on Windows, the installed J2534 04.04
// PassThru drivers this executable can load. Listing opens no port, so it
// cannot tell a CAN adapter from any other serial device; ProbeDevices can.
func Devices() []Device {
	return append(usbSerialPorts(), j2534Drivers()...)
}

// serialDevices orders USB serial ports by name (COM9 before COM10).
func serialDevices(ports []Device) []Device {
	sort.SliceStable(ports, func(i, j int) bool {
		a, b := ports[i].Name, ports[j].Name
		return len(a) < len(b) || len(a) == len(b) && a < b
	})
	return ports
}

func serialDevice(port, detail string) Device {
	return Device{Transport: "serial://" + port, Kind: "usb", Name: strings.TrimPrefix(port, "/dev/"), Detail: detail}
}

// ProbeDevices lists devices and asks each USB serial port for an SLCAN
// version (V). Adapters that ignore commands and only stream received frames
// (WiCAN) are recognized by those frames, so they need bus traffic. Opening a
// port resets boards that use DTR for auto-reset, and the bytes reach whatever
// program has the port open, so this runs only when the user asks. A port another
// YotaFlash operation holds is reported busy and not touched.
func ProbeDevices() []Device {
	devices := Devices()
	for i, d := range devices {
		if d.Kind != "usb" {
			continue
		}
		var version string
		devices[i].Probe, version = probeSLCAN(strings.TrimPrefix(d.Transport, "serial://"))
		if devices[i].Probe != "slcan" {
			continue
		}
		devices[i].Detail = strings.TrimSpace("SLCAN " + version)
		if d.Detail != "" {
			devices[i].Detail += " · " + d.Detail
		}
	}
	return devices
}

// slcanVersion matches a reply to V at the start of a line, e.g. "V1013\r".
var slcanVersion = regexp.MustCompile(`(?:^|[\r\n\a])V([0-9A-Za-z.]{2,12})\r`)

// slcanReply reports whether serial output came from an SLCAN adapter: a
// version reply, or a complete received-frame line.
func slcanReply(reply []byte) (bool, string) {
	if m := slcanVersion.FindSubmatch(reply); m != nil {
		return true, string(m[1])
	}
	end := bytes.LastIndexAny(reply, "\r\n\a")
	if end < 0 {
		return false, ""
	}
	// The first line may be cut, but a cut frame never starts with t/T/r/R.
	for _, line := range bytes.FieldsFunc(reply[:end], func(r rune) bool { return r == '\r' || r == '\n' || r == '\a' }) {
		if slcanFrame(line) {
			return true, ""
		}
	}
	return false, ""
}

// slcanFrame matches tIIILDD.., TIIIIIIIILDD.., rIIIL or RIIIIIIIIL with an
// optional 4-digit timestamp.
func slcanFrame(line []byte) bool {
	if len(line) < 5 {
		return false
	}
	id := 3
	switch line[0] {
	case 't', 'r':
	case 'T', 'R':
		id = 8
	default:
		return false
	}
	if len(line) < id+2 || line[id+1] < '0' || line[id+1] > '8' {
		return false
	}
	size := id + 2
	if line[0] == 't' || line[0] == 'T' {
		size += int(line[id+1]-'0') * 2
	}
	if len(line) != size && len(line) != size+4 {
		return false
	}
	for _, c := range line[1:] {
		if !(c >= '0' && c <= '9' || c >= 'A' && c <= 'F' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func probeSLCAN(port string) (result, version string) {
	lease, err := acquireAdapter("serial:" + port)
	if err != nil {
		return "busy", ""
	}
	defer lease.Close()
	device, err := serial.Open(port, &serial.Mode{BaudRate: 2000000, InitialStatusBits: &serial.ModemOutputBits{}})
	if err != nil {
		return "busy", ""
	}
	defer device.Close()
	device.ResetInputBuffer()
	// Empty lines end any half-sent command; then ask for the version.
	if _, err := device.Write([]byte("\r\r\rV\r")); err != nil {
		return "none", ""
	}
	var reply []byte
	buffer := make([]byte, 256)
	deadline := time.Now().Add(400 * time.Millisecond)
	for left := time.Until(deadline); left > 0; left = time.Until(deadline) {
		if device.SetReadTimeout(left) != nil {
			break
		}
		n, err := device.Read(buffer)
		reply = append(reply, buffer[:n]...)
		if ok, version := slcanReply(reply); ok {
			return "slcan", version
		}
		if err != nil || n == 0 || len(reply) > 4096 {
			break
		}
	}
	return "none", ""
}
