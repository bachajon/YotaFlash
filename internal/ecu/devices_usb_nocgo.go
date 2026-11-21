//go:build darwin && !cgo

package ecu

import (
	"strings"

	"go.bug.st/serial"
)

// usbSerialPorts lists macOS USB serial ports by name; the detailed enumerator
// needs cgo (IOKit). USB serial devices appear as cu.usbmodem*, cu.usbserial*,
// cu.wchusbserial* or cu.SLAB_USBtoUART; Bluetooth ports are left out.
func usbSerialPorts() []Device {
	found, err := serial.GetPortsList()
	if err != nil {
		return nil
	}
	var ports []Device
	for _, port := range found {
		if strings.HasPrefix(port, "/dev/cu.") && strings.Contains(strings.ToLower(port), "usb") {
			ports = append(ports, serialDevice(port, ""))
		}
	}
	return serialDevices(ports)
}
