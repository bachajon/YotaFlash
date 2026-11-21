package ecu

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"os"
	"strings"
	"time"
)

// Virtual models the read-only Gen-2 diagnostic session at the CAN-frame boundary.
type Virtual struct {
	image       []byte
	extended    bool
	request     []byte
	requestSize int
	reply       []byte
	queue       []Frame
	rx          uint16 // reply ID of the request in progress
	// Faults are the trouble codes it reports; the web UI shares one store.
	Faults *VirtualFaults
}

// virtualIDs are the identification DIDs the real ECM answers; it rejects others.
var virtualIDs = map[uint16]string{
	// A synthetic, well-formed 2020 Tacoma VIN (Mexico, serial 000001).
	0xf190: "3TMCZ5AN6LM000001", 0xf181: "89663SIM0000",
	0x0105: "\x00\x00\x00\x00SIM01\x00\x00", // hardware, framed like the truck's "04L01"
}

// PartNumber is the calibration part number in the ROM metadata block at
// 0x1000 ("89663-04B31-     " at offset 12 becomes 89663-04B31), or "" if
// it is not printable.
func PartNumber(meta []byte) string {
	if len(meta) < 29 {
		return ""
	}
	part := strings.TrimRight(strings.TrimSpace(string(meta[12:29])), "-")
	for _, c := range part {
		if !(c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c == '-') {
			return ""
		}
	}
	return part
}

// calibrationID is the Toyota calibration ID of the virtual image, the part
// number without dashes plus "00" (89663-04B31 reports 8966304B3100).
func (v *Virtual) calibrationID() string {
	if len(v.image) >= 0x1024 {
		if part := PartNumber(v.image[0x1000:0x1024]); part != "" {
			return strings.ReplaceAll(part, "-", "") + "00"
		}
	}
	return virtualIDs[0xf181]
}

func NewVirtual(image []byte) *Virtual {
	return &Virtual{image: append([]byte(nil), image...), Faults: NewVirtualFaults()}
}

// VirtualImage uses the same deterministic fixture as the Python reader.
func VirtualImage(size int) []byte {
	image := make([]byte, size)
	seed := []byte("YotaFlash-virtual-ECU/\x00\x00\x00\x00")
	for offset, block := 0, uint32(0); offset < size; offset, block = offset+sha256.Size, block+1 {
		binary.BigEndian.PutUint32(seed[len(seed)-4:], block)
		digest := sha256.Sum256(seed)
		copy(image[offset:], digest[:])
	}
	copy(image, "YOTAFLASH VIRTUAL ECU  2GR-FKS (simulated)  -- not a real calibration")
	return image
}

func (v *Virtual) Send(f Frame) error {
	if f.ID != requestID && f.ID != gearbox.tx && f.ID != obd.tx && f.ID != obd.flow || len(f.Data) != 8 {
		return fmt.Errorf("virtual ECU: invalid CAN frame")
	}
	d := f.Data
	if d[0]>>4 < 2 { // a new request picks the reply ID
		switch f.ID {
		case requestID:
			v.rx = responseID
		case gearbox.tx:
			v.rx = gearbox.rx
		case obd.tx:
			v.rx = obd.rx
		default:
			return nil // like the bench ECM, no OBD on the physical address
		}
	}
	switch d[0] >> 4 {
	case 0:
		n := int(d[0] & 15)
		if n == 0 || n > 7 {
			return fmt.Errorf("virtual ECU: invalid request size")
		}
		v.answer(d[1 : 1+n])
	case 1:
		v.requestSize = int(d[0]&15)<<8 | int(d[1])
		if v.requestSize < 8 || v.requestSize > 13 {
			return fmt.Errorf("virtual ECU: invalid first frame")
		}
		v.request = append(v.request[:0], d[2:]...)
		v.queue = append(v.queue, Frame{v.rx, []byte{0x30, 0, 0, 0, 0, 0, 0, 0}})
	case 2:
		if len(v.request) != 6 || d[0] != 0x21 {
			return fmt.Errorf("virtual ECU: invalid consecutive frame")
		}
		v.request = append(v.request, d[1:]...)
		v.answer(v.request[:v.requestSize])
		v.request = nil
	case 3:
		if len(v.reply) <= 7 || d[0] != 0x30 || d[1] != 0 {
			return fmt.Errorf("virtual ECU: expected unrestricted flow control")
		}
		for off, seq := 6, byte(1); off < len(v.reply); off, seq = off+7, (seq+1)&15 {
			data := make([]byte, 8)
			data[0] = 0x20 | seq
			copy(data[1:], v.reply[off:min(off+7, len(v.reply))])
			v.queue = append(v.queue, Frame{v.rx, data})
		}
		v.reply = nil
	}
	return nil
}

func (v *Virtual) answer(req []byte) {
	reply := []byte{0x7f, req[0], 0x11}
	switch {
	case v.rx == gearbox.rx:
		reply = v.answerGearbox(req)
	case v.rx == obd.rx && req[0] != 0x09:
		reply = v.answerOBD(req)
	default:
		reply = v.answerEngine(req)
	}
	if reply == nil {
		return
	}
	data := make([]byte, 8)
	if len(reply) <= 7 {
		data[0] = byte(len(reply))
		copy(data[1:], reply)
	} else {
		data[0], data[1] = 0x10|byte(len(reply)>>8), byte(len(reply))
		copy(data[2:], reply)
		v.reply = reply
	}
	v.queue = append(v.queue, Frame{v.rx, data})
}

// answerOBD answers the functional OBD modes the bench ECM supports, from its capture.
func (v *Virtual) answerOBD(req []byte) []byte {
	f := v.Faults
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case len(req) == 2 && req[0] == 1 && capturedPIDs[req[1]] != "":
		return append([]byte{0x41, req[1]}, unhex(capturedPIDs[req[1]])...)
	case len(req) == 2 && req[0] == 1 && req[1] == 1:
		monitors := unhex(capturedMonitors)
		if len(f.stored) == 0 {
			monitors[0] = 0 // no MIL and no codes after a clear
		}
		return append([]byte{0x41, 1}, monitors...)
	case len(req) == 1 && (req[0] == 3 || req[0] == 7 || req[0] == 0x0a):
		return f.obd(req[0])
	case len(req) == 1 && req[0] == 4:
		f.clear()
		return []byte{0x44}
	}
	return []byte{0x7f, req[0], 0x12}
}

// dtcRequest answers 19 and 14 for a module's list.
func (v *Virtual) dtcRequest(req []byte, list func(*VirtualFaults) [][4]byte) []byte {
	switch req[0] {
	case 0x19:
		if len(req) == 3 && req[1] == 2 {
			v.Faults.mu.Lock()
			defer v.Faults.mu.Unlock()
			return v.Faults.report(list(v.Faults), req[2])
		}
		return []byte{0x7f, 0x19, 0x12}
	case 0x14: // the bench ECM does not support ClearDiagnosticInformation
		return []byte{0x7f, 0x14, 0x11}
	}
	return nil
}

func (v *Virtual) answerGearbox(req []byte) []byte {
	if reply := v.dtcRequest(req, func(f *VirtualFaults) [][4]byte { return f.gearbox }); reply != nil {
		return reply
	}
	switch {
	case len(req) == 2 && req[0] == 0x10 && (req[1] == 1 || req[1] == 3):
		return []byte{0x50, req[1], 0, 0x32, 1, 0xf4}
	case len(req) == 3 && req[0] == 0x22 && req[1] == 0xf1 && req[2] == 0x81:
		return append(append([]byte{0x62, 0xf1, 0x81, 1}, capturedGearboxID...), 0, 0, 0, 0)
	case len(req) == 2 && req[0] == 0x3e && req[1] == 0:
		return []byte{0x7e, 0}
	}
	return []byte{0x7f, req[0], 0x11}
}

func (v *Virtual) answerEngine(req []byte) []byte {
	if reply := v.dtcRequest(req, func(f *VirtualFaults) [][4]byte { return f.engine }); reply != nil {
		return reply
	}
	reply := []byte{0x7f, req[0], 0x11}
	switch req[0] {
	case 0x10:
		if len(req) == 2 && (req[1] == 1 || req[1] == 3) {
			v.extended = req[1] == 3
			reply = []byte{0x50, req[1], 0, 0x32, 1, 0xf4}
		}
	case 0x09:
		reply = []byte{0x7f, 0x09, 0x12}
		if len(req) == 2 {
			switch req[1] {
			case 0x00: // PIDs 02, 04 and 06 supported
				reply = []byte{0x49, 0, 0x54, 0, 0, 0}
			case 0x02:
				reply = append([]byte{0x49, 2, 1}, virtualIDs[0xf190]...)
			case 0x04:
				calid := make([]byte, 16)
				copy(calid, PartNumber(v.image[min(0x1000, len(v.image)):min(0x1024, len(v.image))]))
				reply = append([]byte{0x49, 4, 1}, calid...)
			case 0x06: // the CVN is the little-endian u32 at 0x3084, sent big-endian
				if len(v.image) >= 0x3088 {
					c := v.image[0x3084:0x3088]
					reply = []byte{0x49, 6, 1, c[3], c[2], c[1], c[0]}
				}
			}
		}
	case 0x22:
		if len(req) == 3 {
			did := binary.BigEndian.Uint16(req[1:])
			if did == 0xf181 { // count, ID, terminator, as the truck's ECM sends it
				reply = append(append([]byte{0x62, 0xf1, 0x81, 1}, v.calibrationID()...), 0)
			} else if id, ok := virtualIDs[did]; ok {
				reply = append([]byte{0x62, req[1], req[2]}, []byte(id)...)
			} else {
				reply[2] = 0x31
			}
		}
	case 0x23:
		reply[2] = 0x31
		if !v.extended {
			reply[2] = 0x7f
			break
		}
		if len(req) == 8 && req[1] == 0x15 && req[2] == 1 {
			off, size := uint64(binary.BigEndian.Uint32(req[3:7])), uint64(req[7])
			if size > 0 && off+size <= uint64(len(v.image)) {
				reply = append([]byte{0x63}, v.image[off:off+size]...)
			}
		}
	case 0x3e:
		if len(req) == 2 && req[1] == 0x80 {
			return nil
		}
		if len(req) == 2 && req[1] == 0 {
			reply = []byte{0x7e, 0}
		}
	}
	return reply
}

func (v *Virtual) Receive(time.Time) (Frame, error) {
	if len(v.queue) == 0 {
		return Frame{}, os.ErrDeadlineExceeded
	}
	frame := v.queue[0]
	v.queue = v.queue[1:]
	return frame, nil
}

func (*Virtual) Close() error { return nil }

// VirtualFlashImage includes mirrored metadata for exercising Auto size over a real Link.
func VirtualFlashImage(size int) []byte {
	image := VirtualImage(size)
	copy(image[0x100c:], "89663-SIM00-")
	copy(image[len(image)-signatureSize:], image[0x1000:0x1000+signatureSize])
	return image
}
