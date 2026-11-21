package ecu

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"os"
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
}

var virtualIDs = map[uint16]string{
	0xf190: "SIMULATEDECU00001", 0xf187: "89661-SIM00", 0xf18c: "SIM00-000000-01",
	0xf194: "YF-SIM-1.00", 0xf195: "SIM-CAL", 0xf191: "RH850-SIM-A", 0xf181: "89663SIM0000",
}

func NewVirtual(image []byte) *Virtual {
	return &Virtual{image: append([]byte(nil), image...)}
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
	if f.ID != requestID || len(f.Data) != 8 {
		return fmt.Errorf("virtual ECU: invalid CAN frame")
	}
	d := f.Data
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
		v.queue = append(v.queue, Frame{responseID, []byte{0x30, 0, 0, 0, 0, 0, 0, 0}})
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
			v.queue = append(v.queue, Frame{responseID, data})
		}
		v.reply = nil
	}
	return nil
}

func (v *Virtual) answer(req []byte) {
	reply := []byte{0x7f, req[0], 0x11}
	switch req[0] {
	case 0x10:
		if len(req) == 2 && (req[1] == 1 || req[1] == 3) {
			v.extended = req[1] == 3
			reply = []byte{0x50, req[1], 0, 0x32, 1, 0xf4}
		}
	case 0x22:
		if len(req) == 3 {
			if id, ok := virtualIDs[binary.BigEndian.Uint16(req[1:])]; ok {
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
			return
		}
		if len(req) == 2 && req[1] == 0 {
			reply = []byte{0x7e, 0}
		}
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
	v.queue = append(v.queue, Frame{responseID, data})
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
