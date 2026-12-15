//go:build !js && (!darwin || cgo)

package ecu

import (
	"strings"

	"go.bug.st/serial/enumerator"
)

// usbSerialPorts lists serial ports backed by a USB device.
func usbSerialPorts() []Device {
	found, err := enumerator.GetDetailedPortsList()
	if err != nil {
		return nil
	}
	var ports []Device
	for _, p := range found {
		// macOS lists each port twice; the tty.* side blocks on carrier detect.
		if !p.IsUSB || strings.HasPrefix(p.Name, "/dev/tty.") {
			continue
		}
		detail := strings.TrimSpace(p.Product)
		if p.VID != "" {
			detail = strings.TrimSpace(detail + " USB " + strings.ToUpper(p.VID) + ":" + strings.ToUpper(p.PID))
		}
		ports = append(ports, serialDevice(p.Name, detail))
	}
	return serialDevices(ports)
}
