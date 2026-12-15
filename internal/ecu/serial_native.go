//go:build !js

package ecu

import "go.bug.st/serial"

func openSerial(port string, baud int) (serialPort, error) {
	return serial.Open(port, &serial.Mode{BaudRate: baud, InitialStatusBits: &serial.ModemOutputBits{}})
}
