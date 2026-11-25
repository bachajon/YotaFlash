package ecu

import (
	"bytes"
	"fmt"

	"github.com/bachajon/YotaFlash/internal/firmware"
)

// VirtualProgram models the bench loader and checks the incoming write against
// a supplied target. It is a deterministic protocol fixture. It accepts both
// the PCMflash-derived write (05, header record, flash, 55 finalizer) and
// Toyota's CUW update (flash, 17 verify pass, 80 on 0x720).
type VirtualProgram struct {
	*Virtual
	// Gateway puts a central gateway on 0x750: SecurityAccess 27 51 over
	// extended addressing (AE 5F) answers on 0x758 and must precede the arm.
	Gateway bool
	// NoWrite refuses the arm routine (7F 31 22), for a vehicle profile whose
	// write path does not play along.
	NoWrite                           bool
	gatewayOpen                       bool
	target                            []byte
	memoryInfo                        []byte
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
	password                          []byte   // the password the loader accepts
	busy                              byte     // reported once by the next status poll
	length                            int      // size of the CUW record being received
	current                           []byte   // CUW record being received
	written                           [][]byte // CUW records received in the write pass
}

func NewVirtualProgram(installed, target []byte) (*VirtualProgram, error) {
	if !supportedEngineSize(len(installed)) || len(target) != len(installed) {
		return nil, fmt.Errorf("virtual programmer requires same-size 1.5 or 2 MiB images")
	}
	plan, err := firmware.PlanWrite(target)
	if err != nil {
		return nil, err
	}
	v := &VirtualProgram{Virtual: NewVirtual(installed), target: bytes.Clone(target), plan: plan,
		password: bytes.Clone(installed[0x1004:0x1008])}
	info := bytes.Clone(benchMemory)
	end := len(installed) - 1
	info[3], info[4], info[5] = byte(end>>16), byte(end>>8), byte(end)
	if err := v.SetMemoryInfo(info); err != nil {
		return nil, err
	}
	return v, nil
}

func (*VirtualProgram) simulatedBus() {}

func (v *VirtualProgram) PowerCycle() {
	v.queue = nil
	v.Virtual.reply = nil
	v.Virtual.request = nil
	v.extended = false
	v.gatewayOpen = false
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
	case 0x750:
		if v.Gateway && !v.loader && bytes.Equal(d[:4], []byte{0x5f, 2, 0x27, 0x51}) {
			v.gatewayOpen = true
			v.queue = append(v.queue, Frame{0x758, []byte{0x5f, 2, 0x67, 0x51, 0, 0, 0, 0}})
		}
		return nil
	case 0x701:
		return nil
	case 0x720:
		if bytes.Equal(d[:3], []byte{2, 0xa0, 0x27}) && v.unlocked {
			v.armPulses++
		}
		if v.loader && v.stage == 13 && !v.waitingCommit && bytes.Equal(d[:2], []byte{1, 0x80}) {
			copy(v.image, v.target) // Toyota's end of reprogramming
			v.password = bytes.Clone(v.target[0x1004:0x1008])
			v.blank = false
			v.stage = 14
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
		case bytes.Equal(d[:5], []byte{4, 0x31, 1, 0x10, 3}) && v.NoWrite:
			v.emit(0x708, []byte{0x7f, 0x31, 0x22})
		case bytes.Equal(d[:5], []byte{4, 0x31, 1, 0x10, 3}) && v.armPulses == 3 && (!v.Gateway || v.gatewayOpen):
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
		// The installed calibration's password logs in. Writing the header record
		// stores the destination's, which a blank loader then expects.
		setup := [][]byte{{0}, {0}, {0x20, 7, 1, 0, 2, 0}, {7, 0}, v.password}
		if v.loginStep == len(setup)-1 && !bytes.Equal(p, v.password) {
			v.loginStep = 0 // a wrong password gets no acknowledgment
			return nil
		}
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
		v.emit(2, ack)
		if v.busy != 0 {
			v.emit(2, []byte{v.busy})
			v.busy = 0
		} else {
			v.waitingCommit = false
			v.emit(2, []byte{0})
		}
		v.emit(2, ack)
		return nil
	}
	switch {
	case v.stage == 0 && len(p) == 1 && (p[0] == 0x3c || p[0] == 5 || p[0] == 0x75):
	case v.stage == 0 && bytes.Equal(p, []byte{0x76}):
		v.emit(2, ack)
		v.emit(2, v.memoryInfo)
		v.emit(2, ack)
		v.stage = 1
		return nil
	case v.stage == 1 && bytes.Equal(p, []byte{5}):
		v.stage = 2
	case v.stage == 2 && bytes.Equal(p, v.headerErase()):
		v.stage, v.offset = 3, 0
	case v.stage == 4 && bytes.Equal(p, v.rangeCommand(0x42)):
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
				v.password = bytes.Clone(v.target[0x1004:0x1008])
			} else {
				v.record++
				if v.record == len(v.pages) {
					v.stage = 6
				}
			}
		}
	case v.stage == 1 && bytes.Equal(p, v.rangeCommand(0x42)): // Toyota: no 05 or header record
		v.stage, v.record, v.offset, v.written = 10, 0, 0, nil
		v.blank = true
		for i := range v.image {
			v.image[i] = 0xff
		}
	case v.stage == 10 || v.stage == 12:
		if err := v.updatePiece(p); err != nil {
			return err
		}
	case v.stage == 11 && bytes.Equal(p, v.rangeCommand(0x17)):
		v.stage, v.record, v.offset = 12, 0, 0
	case v.stage == 6 && bytes.Equal(p, v.plan.Finalizer[:]):
		copy(v.image, v.target)
		v.password = bytes.Clone(v.target[0x1004:0x1008])
		v.blank = false
		v.stage = 7
	default:
		return fmt.Errorf("unexpected loader command % X in stage %d", p[:min(8, len(p))], v.stage)
	}
	v.emit(2, ack)
	return nil
}

// rangeCommand is Toyota's erase (42) or verify (17) over every flash record.
func (v *VirtualProgram) rangeCommand(cmd byte) []byte {
	last := len(v.pages) - 1
	return []byte{cmd, 0, 0, byte(last >> 8), byte(last), 0xff}
}

// recordLength is the size of the ZV record starting at p, or 0.
func recordLength(p []byte) int {
	if len(p) < 7 || p[0] != 0x5a || p[1] != 0x56 {
		return 0
	}
	size := int(p[3])<<8 | int(p[4])
	switch p[2] {
	case 0:
		return 5 + size
	case 1:
		return 7 + size
	}
	return 0
}

// updatePiece takes one piece of a CUW record. The write pass may use any
// valid encoding of the target (Toyota's compression differs from ours), so
// it is checked by decoding; the verify pass must repeat it exactly.
func (v *VirtualProgram) updatePiece(p []byte) error {
	if v.stage == 10 {
		if v.offset == 0 {
			if v.length = recordLength(p); v.length == 0 {
				return fmt.Errorf("loader rejected record %d header", v.record)
			}
			v.current = nil
			if v.record == 0 {
				v.busy = 0x40
			}
		}
		if len(p) != min(1024, v.length-v.offset) {
			return fmt.Errorf("loader rejected record %d piece at %d", v.record, v.offset)
		}
		v.current = append(v.current, p...)
		v.offset += len(p)
		if v.offset == v.length {
			v.written = append(v.written, v.current)
			v.record, v.offset = v.record+1, 0
			if v.record == len(v.pages) {
				image, err := firmware.DecodeNativeImage(bytes.Join(v.written, nil))
				if err != nil || !bytes.Equal(image, v.target) {
					return fmt.Errorf("loader: written records do not decode to the target")
				}
				v.stage = 11
			}
		}
	} else {
		record := v.written[v.record]
		end := min(v.offset+1024, len(record))
		if !bytes.Equal(p, record[v.offset:end]) {
			return fmt.Errorf("loader verify mismatch in record %d at %d", v.record, v.offset)
		}
		v.offset = end
		if end == len(record) {
			v.record, v.offset = v.record+1, 0
			if v.record == len(v.written) {
				v.stage = 13
				v.busy = 0x20
			}
		}
	}
	v.waitingCommit = true
	return nil
}

func (v *VirtualProgram) headerErase() []byte {
	last := len(v.pages) - 1
	return []byte{0x42, byte(last >> 8), byte(last), byte(last >> 8), byte(last), 0xff}
}

// SetMemoryInfo selects a simulated loader's range and ZV encoding before use.
// These are protocol fixtures, not evidence of a physical controller's trailer.
func (v *VirtualProgram) SetMemoryInfo(info []byte) error {
	if v.loader {
		return fmt.Errorf("cannot change memory profile while loader is active")
	}
	if err := validateMemory(info, len(v.image)); err != nil {
		return err
	}
	v.memoryInfo = bytes.Clone(info)
	v.header, v.pages = firmware.NativeRecords(v.target, info[7]&0x80 != 0)
	return nil
}
