package ecu

import (
	"bytes"
	"encoding/binary"
	"fmt"
)

const passthruCAN = 5
const ignoredRxStatus = 0x01 | 0x02 | 0x08 | 0x100

func packCAN(frame Frame) ([]byte, error) {
	if frame.ID > 0x7ff || len(frame.Data) > 8 {
		return nil, fmt.Errorf("invalid classic CAN frame")
	}
	return append(binary.BigEndian.AppendUint32(nil, uint32(frame.ID)), frame.Data...), nil
}

func unpackCAN(protocol, status uint32, data []byte) (Frame, bool) {
	if protocol != passthruCAN || status&ignoredRxStatus != 0 || len(data) < 4 || len(data) > 12 {
		return Frame{}, false
	}
	id := binary.BigEndian.Uint32(data)
	if id > 0x7ff {
		return Frame{}, false
	}
	// The Windows DLL reuses its receive batch. Callers can retain a reply
	// across subsequent reads, so each frame must own its payload.
	return Frame{ID: uint16(id), Data: bytes.Clone(data[4:])}, true
}
