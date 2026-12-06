package ecu

import (
	"errors"
	"os"
)

// The browser demo uses an in-memory Virtual. Native serial ports, adapter
// leases and durable recovery journals require the desktop application.
func usbSerialPorts() []Device                   { return nil }
func openSerial(string, int) (serialPort, error) { return nil, errors.ErrUnsupported }
func lockAdapter(*os.File) error                 { return errors.ErrUnsupported }
func syncJournalDirectory(string) error          { return errors.ErrUnsupported }
