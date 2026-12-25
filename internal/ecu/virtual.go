package ecu

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/bachajon/YotaFlash/internal/firmware"
	"github.com/bachajon/YotaFlash/internal/vehicle"
)

// Virtual models the Gen-2 engine diagnostics at the CAN-frame boundary.
type Virtual struct {
	Gateway      bool // read-only identification can discover the profile's gateway
	gatewayState virtualGateway
	image        []byte
	extended     bool
	request      []byte
	requestSize  int
	vinWritten   bool
	reply        []byte
	queue        []Frame
	rx           uint16 // reply ID of the request in progress
	id           VirtualIdentity
	tcmExtended  bool // the transmission core's extended session, for its reads
	// The learned-value resets: the engine's routine 0x1183 has run; the
	// TCM's 0x1187 has started and answers "running" this many more times.
	engineReset, tcmReset bool
	tcmResetPolls         int
	// Faults are the trouble codes it reports; the web UI shares one store.
	Faults *VirtualFaults
	// Explicit synthetic measurements; nil does not advertise a data list.
	EngineDataList, TransmissionDataList         *VirtualDataList
	EngineFreezeFrames, TransmissionFreezeFrames *VirtualFreezeFrames
}

// VirtualIdentity is what a virtual ECM reports besides its engine flash: the
// vehicle profile's VIN and hardware ID, and the transmission core.
type VirtualIdentity struct {
	// MemoryReadNRC, when nonzero, refuses service 23 on both cores with
	// 7F 23 <NRC>. Identification and native loader access remain available.
	MemoryReadNRC byte
	VIN           string // DID F190 and OBD 09 02; "" reports an unprogrammed (blank) VIN
	// ProgrammedVIN shares an in-memory VIN override across ports of one virtual vehicle.
	ProgrammedVIN *atomic.Pointer[string]
	Hardware      string // DID 0105, framed like the truck's "04L01"
	TCM           bool   // a transmission core answers on 0x701/0x709
	// Gearbox is the transmission core's flash. Its calibration answers F181
	// and 23 reads it in the extended session. Nil keeps the bench capture's
	// ID (896650410100) and refuses reads, as the synthetic demo does.
	Gearbox []byte
}

// DemoIdentity is the synthetic demo's: a well-formed 2020 Tacoma VIN
// (Mexico, serial 000001), hardware "SIM01" and the bench transmission core.
var DemoIdentity = VirtualIdentity{VIN: "3TMCZ5AN6LM000001", Hardware: "SIM01", TCM: true}

// SetIdentity replaces what the ECM reports besides its engine flash.
func (v *Virtual) SetIdentity(id VirtualIdentity) {
	if id.Gearbox != nil {
		id.Gearbox = append([]byte(nil), id.Gearbox...)
	}
	v.id = id
}

// vin is the VIN the ECM reports; an unprogrammed spare reports 17 zero bytes.
func (v *Virtual) vin() string {
	if v.id.ProgrammedVIN != nil {
		if current := v.id.ProgrammedVIN.Load(); current != nil {
			return *current
		}
	}
	if v.id.VIN == "" {
		return strings.Repeat("\x00", 17)
	}
	return v.id.VIN
}

// did answers the identification DIDs the real ECM answers besides F181.
func (v *Virtual) did(id uint16) (string, bool) {
	switch id {
	case 0xf190:
		return v.vin(), true
	case 0x0105:
		return "\x00\x00\x00\x00" + v.id.Hardware + "\x00\x00", true
	}
	return "", false
}

// gearboxID is the transmission core's F181 calibration ID.
func (v *Virtual) gearboxID() string {
	if cal := firmware.Calibration(v.id.Gearbox); len(cal) >= 11 {
		return strings.ReplaceAll(cal[:11], "-", "") + "00"
	}
	return capturedGearboxID
}

// calibrationIDReply matches the captured F181 response on both cores:
// one ID in a fixed 16-byte, zero-padded slot. CUW expects the full slot.
func calibrationIDReply(id string) []byte {
	reply := make([]byte, 4+16)
	copy(reply, []byte{0x62, 0xf1, 0x81, 1})
	copy(reply[4:], id)
	return reply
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
	return "89663SIM0000"
}

// NewVirtual is a virtual ECM with the synthetic demo's identity.
func NewVirtual(image []byte) *Virtual {
	return &Virtual{image: append([]byte(nil), image...), Faults: NewVirtualFaults(), id: DemoIdentity}
}

// VirtualImage generates the deterministic reader fixture.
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
	if f.ID > 0x7ff || len(f.Data) > 8 {
		return fmt.Errorf("virtual ECU: invalid CAN frame")
	}
	if f.ID != requestID && f.ID != gearbox.tx && f.ID != obd.tx && f.ID != obd.flow && f.ID != 0x750 {
		// A valid frame for an unmodelled module is bus traffic, not a
		// transport failure. Leave it unanswered and preserve ECU state.
		return nil
	}
	if f.ID == 0x750 && len(f.Data) == 8 {
		if v.Gateway {
			v.queue = append(v.queue, v.gatewayState.frames(f.Data)...)
		}
		return nil
	}
	if len(f.Data) != 8 {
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
		if v.requestSize < 8 || v.requestSize > 21 {
			return fmt.Errorf("virtual ECU: invalid first frame")
		}
		v.request = append(v.request[:0], d[2:]...)
		v.queue = append(v.queue, Frame{v.rx, []byte{0x30, 0, 0, 0, 0, 0, 0, 0}})
	case 2:
		if len(v.request) < 6 || d[0] != 0x21+byte((len(v.request)-6)/7) {
			return fmt.Errorf("virtual ECU: invalid consecutive frame")
		}
		v.request = append(v.request, d[1:]...)
		if len(v.request) >= v.requestSize {
			v.answer(v.request[:v.requestSize])
			v.request = nil
		}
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
	if v.rx == obd.rx && len(req) == 1 && req[0] == 4 && v.id.TCM { // the transmission acknowledges a functional clear too
		v.queue = append(v.queue, Frame{obdTransmission.rx, []byte{1, 0x44, 0, 0, 0, 0, 0, 0}})
	}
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
		// The MIL and the stored-code count lead the captured readiness bytes
		// (97: lamp on, 0x17 codes); a clear leaves neither.
		monitors := unhex(capturedMonitors)
		monitors[0] = 0
		if n := len(f.stored) / 2; n > 0 {
			monitors[0] = 0x80 | byte(min(n, 0x7f))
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

// answerGearbox answers the transmission core, or nothing when the vehicle has none.
func (v *Virtual) answerGearbox(req []byte) []byte {
	if !v.id.TCM {
		return nil
	}
	if reply := v.TransmissionFreezeFrames.read(req); reply != nil {
		return reply
	}
	if len(req) == 3 && req[0] == 0x22 {
		if reply := v.TransmissionDataList.read(uint16(req[1])<<8 | uint16(req[2])); reply != nil {
			return reply
		}
	}
	if reply := v.dtcRequest(req, func(f *VirtualFaults) [][4]byte { return f.gearbox }); reply != nil {
		return reply
	}
	switch {
	case len(req) == 2 && req[0] == 0x10 && (req[1] == 1 || req[1] == 3):
		v.tcmExtended = req[1] == 3
		return []byte{0x50, req[1], 0, 0x32, 1, 0xf4}
	case len(req) == 3 && req[0] == 0x22 && req[1] == 0xf1 && req[2] == 0x81:
		return calibrationIDReply(v.gearboxID())
	case len(req) == 2 && req[0] == 0x3e && req[1] == 0:
		return []byte{0x7e, 0}
	case req[0] == 0x23 && v.id.MemoryReadNRC != 0:
		return []byte{0x7f, 0x23, v.id.MemoryReadNRC}
	case req[0] == 0x23 && v.id.Gearbox != nil:
		return readMemory(req, v.id.Gearbox, v.tcmExtended)
	case len(req) == 4 && req[0] == 0x31 && req[2] == 0x11 && req[3] == 0x87:
		return v.resetTransmissionLearning(req)
	}
	return []byte{0x7f, req[0], 0x11}
}

// resetEngineLearning answers Techstream's engine reset: routine 0x1183
// started with option 5A, then its result, 02.
func (v *Virtual) resetEngineLearning(req []byte) []byte {
	switch {
	case len(req) == 5 && req[1] == 1 && req[4] == 0x5a:
		v.engineReset = true
		return []byte{0x71, 1, 0x11, 0x83}
	case len(req) == 4 && req[1] == 3 && v.engineReset:
		return []byte{0x71, 3, 0x11, 0x83, 2}
	}
	return []byte{0x7f, 0x31, 0x24}
}

// resetTransmissionLearning answers the TCM's Reset Memory: routine 0x1187,
// only in the extended session, whose result reads 01 a few times, then 00.
// Stopping it afterwards is refused (7F 31 31), as on the bench.
func (v *Virtual) resetTransmissionLearning(req []byte) []byte {
	switch req[1] {
	case 1:
		if !v.tcmExtended {
			return []byte{0x7f, 0x31, 0x7f}
		}
		v.tcmReset, v.tcmResetPolls = true, 3
		return []byte{0x71, 1, 0x11, 0x87}
	case 3:
		if !v.tcmReset {
			return []byte{0x7f, 0x31, 0x24}
		}
		if v.tcmResetPolls > 0 {
			v.tcmResetPolls--
			return []byte{0x71, 3, 0x11, 0x87, 1}
		}
		return []byte{0x71, 3, 0x11, 0x87, 0}
	}
	return []byte{0x7f, 0x31, 0x31}
}

// readMemory answers 23 15 01 <address> <size> from a flash image; the ECM
// reads only in the extended session.
func readMemory(req, image []byte, extended bool) []byte {
	if !extended {
		return []byte{0x7f, 0x23, 0x7f}
	}
	if len(req) == 8 && req[1] == 0x15 && req[2] == 1 {
		off, size := uint64(binary.BigEndian.Uint32(req[3:7])), uint64(req[7])
		if size > 0 && off+size <= uint64(len(image)) {
			return append([]byte{0x63}, image[off:off+size]...)
		}
	}
	return []byte{0x7f, 0x23, 0x31}
}

func (v *Virtual) answerEngine(req []byte) []byte {
	if len(req) == 3 && req[0] == 0x22 {
		if reply := v.EngineDataList.read(uint16(req[1])<<8 | uint16(req[2])); reply != nil {
			return reply
		}
	}
	if reply := v.EngineFreezeFrames.read(req); reply != nil {
		return reply
	}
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
				reply = append([]byte{0x49, 2, 1}, v.vin()...)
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
	case 0x31:
		if len(req) >= 4 && req[2] == 0x11 && req[3] == 0x83 {
			return v.resetEngineLearning(req)
		}
		if len(req) < 4 || req[2] != 0x11 || req[3] != 0xfe {
			return []byte{0x7f, 0x31, 0x31}
		}
		switch req[1] {
		case 1:
			vin := string(req[4:])
			if !vehicle.WellFormedVIN(vin) {
				return []byte{0x7f, 0x31, 0x13}
			}
			if v.id.ProgrammedVIN != nil {
				v.id.ProgrammedVIN.Store(&vin)
			} else {
				v.id.VIN = vin
			}
			v.vinWritten = true
			return []byte{0x71, 1, 0x11, 0xfe}
		case 3:
			if len(req) == 4 && v.vinWritten {
				return []byte{0x71, 3, 0x11, 0xfe, 2}
			}
		}
		return []byte{0x7f, 0x31, 0x24}
	case 0x22:
		if len(req) == 3 {
			did := binary.BigEndian.Uint16(req[1:])
			if did == 0xf181 {
				reply = calibrationIDReply(v.calibrationID())
			} else if id, ok := v.did(did); ok {
				reply = append([]byte{0x62, req[1], req[2]}, []byte(id)...)
			} else {
				reply[2] = 0x31
			}
		}
	case 0x23:
		if v.id.MemoryReadNRC != 0 {
			return []byte{0x7f, 0x23, v.id.MemoryReadNRC}
		}
		reply = readMemory(req, v.image, v.extended)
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

func (*Virtual) Close() error  { return nil }
func (*Virtual) simulatedBus() {}

// VirtualFlashImage includes mirrored metadata for exercising Auto size over a real Link.
func VirtualFlashImage(size int) []byte {
	image := VirtualImage(size)
	copy(image[0x100c:], "89663-SIM00-")
	copy(image[len(image)-signatureSize:], image[0x1000:0x1000+signatureSize])
	return image
}
