package ecu

import (
	"bytes"
	"fmt"

	"github.com/bachajon/YotaFlash/internal/firmware"
)

// VirtualProgram models the bench loader and checks the incoming write against
// a supplied target. It is a deterministic protocol fixture.
type VirtualProgram struct {
	*Virtual
	target                            []byte
	plan                              firmware.Plan
	header                            []byte
	pages                             [][]byte
	loader, blank, unlocked, loggedIn bool
	loginStep, armPulses              int
	stage, record, offset             int
	waitingCommit                     bool
	request, reply                    []byte
	total                             int
	sequence                          byte
}

func NewVirtualProgram(installed, target []byte) (*VirtualProgram, error) {
	if len(installed) != engineSize || len(target) != engineSize {
		return nil, fmt.Errorf("virtual programmer requires 2 MiB images")
	}
	plan, err := firmware.PlanWrite(target)
	if err != nil {
		return nil, err
	}
	header, pages := firmware.NativeRecords(target, true)
	return &VirtualProgram{Virtual: NewVirtual(installed), target: bytes.Clone(target), plan: plan, header: header, pages: pages}, nil
}

func (v *VirtualProgram) PowerCycle() {
	v.queue = nil
	v.Virtual.reply = nil
	v.Virtual.request = nil
	v.extended = false
	v.loader = v.blank
	v.loggedIn = false
	v.unlocked = false
	v.armPulses = 0
	v.loginStep = 0
	v.stage = 0
	v.waitingCommit = false
	v.request = nil
	v.reply = nil
	if !v.blank {
		v.queue = append(v.queue, Frame{ID: 0x1c4, Data: make([]byte, 8)})
	}
}

func (v *VirtualProgram) emit(id uint16, p []byte) {
	var data [8]byte
	if len(p) <= 7 {
		data[0] = byte(len(p))
		copy(data[1:], p)
	} else {
		data[0], data[1] = 0x10|byte(len(p)>>8), byte(len(p))
		copy(data[2:], p)
		v.reply = p
	}
	v.queue = append(v.queue, Frame{id, data[:]})
}

func (v *VirtualProgram) Send(f Frame) error {
	if len(f.Data) != 8 {
		return fmt.Errorf("virtual programmer requires padded CAN frames")
	}
	d := f.Data
	switch f.ID {
	case 0x750, 0x701:
		return nil
	case 0x720:
		if bytes.Equal(d[:3], []byte{2, 0xa0, 0x27}) && v.unlocked {
			v.armPulses++
		}
		return nil
	case 0x700:
		if v.loader {
			return nil
		}
		switch {
		case bytes.Equal(d[:3], []byte{2, 0x10, 2}):
			v.emit(0x708, []byte{0x50, 2})
		case bytes.Equal(d[:3], []byte{2, 0x27, 1}):
			v.emit(0x708, []byte{0x67, 1, 0x22, 0xbe, 0xb5, 0x6b})
		case bytes.Equal(d[:7], []byte{6, 0x27, 2, 0x22, 0xde, 0xd5, 0x6b}):
			v.unlocked = true
			v.emit(0x708, []byte{0x67, 2})
		case bytes.Equal(d[:5], []byte{4, 0x31, 1, 0x10, 3}) && v.armPulses == 3:
			v.loader = true
		default:
			return v.Virtual.Send(f)
		}
		return nil
	case 1:
		if v.loader {
			return v.nativeFrame(d)
		}
	}
	return nil
}

func (v *VirtualProgram) nativeFrame(d []byte) error {
	switch d[0] >> 4 {
	case 0:
		n := int(d[0] & 15)
		if n == 0 || n > 7 {
			return fmt.Errorf("invalid loader single frame")
		}
		return v.nativeRequest(d[1 : 1+n])
	case 1:
		v.total = int(d[0]&15)<<8 | int(d[1])
		if v.total <= 7 || v.total > 1024 {
			return fmt.Errorf("invalid loader PDU length")
		}
		v.request = append(v.request[:0], d[2:]...)
		v.sequence = 1
		v.queue = append(v.queue, Frame{2, []byte{0x30, 8, 0, 0, 0, 0, 0, 0}})
	case 2:
		if len(v.request) < 6 || d[0] != 0x20|v.sequence {
			return fmt.Errorf("out-of-sequence loader frame")
		}
		v.request = append(v.request, d[1:]...)
		if len(v.request) >= v.total {
			err := v.nativeRequest(v.request[:v.total])
			v.request = nil
			return err
		}
		if ((len(v.request)-6)/7)%8 == 0 {
			v.queue = append(v.queue, Frame{2, []byte{0x30, 8, 0, 0, 0, 0, 0, 0}})
		}
		v.sequence = (v.sequence + 1) & 15
	case 3:
		if v.reply == nil || d[0] != 0x30 || d[1] != 0 {
			return fmt.Errorf("unexpected loader flow control")
		}
		queued := v.queue
		v.queue = nil
		for i, seq := 6, byte(1); i < len(v.reply); i, seq = i+7, (seq+1)&15 {
			data := make([]byte, 8)
			data[0] = 0x20 | seq
			copy(data[1:], v.reply[i:min(i+7, len(v.reply))])
			v.queue = append(v.queue, Frame{2, data})
		}
		v.queue = append(v.queue, queued...)
		v.reply = nil
	default:
		return fmt.Errorf("invalid loader PCI")
	}
	return nil
}

func (v *VirtualProgram) nativeRequest(p []byte) error {
	ack := []byte{0x3c}
	if !v.loggedIn {
		setup := [][]byte{{0}, {0}, {0x20, 7, 1, 0, 2, 0}, {7, 0}, v.target[0x1004:0x1008]}
		if !bytes.Equal(p, setup[v.loginStep]) {
			return fmt.Errorf("unexpected loader login step %d", v.loginStep)
		}
		v.loginStep++
		if v.loginStep == len(setup) {
			v.loggedIn = true
			id := make([]byte, 16)
			if !v.blank {
				copy(id, firmware.Calibration(v.image))
			}
			v.emit(2, ack)
			v.emit(2, id)
		}
		return nil
	}
	if v.waitingCommit {
		if !bytes.Equal(p, []byte{0x50}) {
			return fmt.Errorf("loader expected commit")
		}
		v.waitingCommit = false
		v.emit(2, ack)
		v.emit(2, []byte{0})
		v.emit(2, ack)
		return nil
	}
	switch {
	case v.stage == 0 && len(p) == 1 && (p[0] == 0x3c || p[0] == 5 || p[0] == 0x75):
	case v.stage == 0 && bytes.Equal(p, []byte{0x76}):
		v.emit(2, ack)
		v.emit(2, benchMemory)
		v.emit(2, ack)
		v.stage = 1
		return nil
	case v.stage == 1 && bytes.Equal(p, []byte{5}):
		v.stage = 2
	case v.stage == 2 && bytes.Equal(p, []byte{0x42, 1, 0xff, 1, 0xff, 0xff}):
		v.stage, v.offset = 3, 0
	case v.stage == 4 && bytes.Equal(p, []byte{0x42, 0, 0, 1, 0xff, 0xff}):
		v.stage, v.record, v.offset = 5, 0, 0
		v.blank = true
		for i := range v.image {
			v.image[i] = 0xff
		}
	case v.stage == 3 || v.stage == 5:
		record := v.header
		if v.stage == 5 {
			record = v.pages[v.record]
		}
		end := min(v.offset+1024, len(record))
		if !bytes.Equal(p, record[v.offset:end]) {
			return fmt.Errorf("loader rejected page %d offset %d", v.record, v.offset)
		}
		v.offset = end
		v.waitingCommit = true
		if end == len(record) {
			v.offset = 0
			if v.stage == 3 {
				v.stage = 4
			} else {
				v.record++
				if v.record == len(v.pages) {
					v.stage = 6
				}
			}
		}
	case v.stage == 6 && bytes.Equal(p, v.plan.Finalizer[:]):
		copy(v.image, v.target)
		v.blank = false
		v.stage = 7
	default:
		return fmt.Errorf("unexpected loader command % X in stage %d", p[:min(8, len(p))], v.stage)
	}
	v.emit(2, ack)
	return nil
}
