package ecu

import (
	"bytes"
	"fmt"

	"github.com/bachajon/YotaFlash/internal/firmware"
)

// VirtualProgram models the bench loaders and checks each incoming write
// against a supplied target. It is a deterministic protocol fixture. It
// accepts both the PCMflash-derived write (05, header record, flash, 55
// finalizer) and Toyota's CUW update (flash, 17 verify pass, 65 for the TCM,
// 80 on 0x720). The engine core is always modeled; SetTransmission adds the
// transmission core's loader on 0x003/0x004.
type VirtualProgram struct {
	*Virtual
	programCore // the engine core
	// Gateway requires CUW's complete legacy authentication and mode change.
	Gateway        bool
	ignition       *virtualIgnition
	ignitionConfig *VirtualIgnitionConfig
	// NoWrite refuses the arm routine (7F 31 22), for a vehicle profile whose
	// write path does not play along.
	NoWrite bool
	// SecurityDelay is how many seed requests (27 01) each core refuses with
	// 7F 27 37 after a power cycle: the lockout a core keeps after power-up.
	SecurityDelay int
	// Restartable is an assumption, not an observation: a loader that lost
	// part of a request drops it at the next first or single frame, answers a
	// status poll (50) while idle, takes the erase (42) again at any stage
	// after its login and the verify (17) again once every record is written,
	// and, in a BIN write, the write mode (05) again from any of its stages, so
	// a write can start over without a power cycle. No real loader has been
	// seen doing (or refusing) this.
	Restartable bool
	// VerifyMismatches makes that many verify passes after a write end with
	// 02 (a record differs), as a loader that wrote a record wrongly would.
	VerifyMismatches int
	// BlankTakesTarget is an assumption for tests: a core left blank by an
	// interrupted write boots into a loader that expects the target's
	// password and names the target. Which password a real one expects
	// after a CUW erase is not known (tacoma loader-login-handler-RE.md).
	BlankTakesTarget bool
	gatewayOpen      bool
	gatewayState     virtualGateway
	armPulses        int
	tcm              *programCore // the transmission core, once it has a target
}

// programCore is one core's diagnostic programming state and native loader.
type programCore struct {
	v                                 *VirtualProgram
	name                              string
	diag, respond                     uint16 // diagnostic request and reply IDs
	tx, rx                            uint16 // native loader pair
	setup, kind                       []byte // login words before the password
	seed                              [4]byte
	lockouts                          int // seed requests refused since the power cycle
	target                            []byte
	memoryInfo                        []byte
	plan                              firmware.Plan
	header                            []byte
	pages                             [][]byte
	loader, blank, unlocked, loggedIn bool
	loginStep                         int
	stage, record, offset             int
	waitingCommit                     bool
	incoming, outgoing                []byte // the request being received; a reply awaiting flow control
	total                             int
	sequence                          byte
	password                          []byte   // the password the loader accepts
	busy                              byte     // reported once by the next status poll
	final                             byte     // the status ending the poll after busy (02: a verify-only pass found a difference)
	length                            int      // size of the CUW record being received
	current                           []byte   // CUW record being received
	written                           [][]byte // CUW records received in the write pass
	compared                          bool     // a 17 pass started since the login
	checkLast                         int      // last record of a verify-only pass (stage 20)
	mismatch                          bool     // a verify-only pass found a record unlike flash
}

// tcmMemory is the TCM loader's GetMemoryInfo, as the bench TCM reported it on
// November 25, 2026: end 0x13FFFF, transformed ZV.
var tcmMemory = []byte{0, 0, 0, 0x13, 0xff, 0xff, 4, 0x9e, 1}

func NewVirtualProgram(installed, target []byte) (*VirtualProgram, error) {
	if !supportedEngineSize(len(installed)) || len(target) != len(installed) {
		return nil, fmt.Errorf("virtual programmer requires same-size 1.5 or 2 MiB images")
	}
	v := &VirtualProgram{Virtual: NewVirtual(installed)}
	v.programCore = programCore{v: v, name: Engine.Name, diag: 0x700, respond: 0x708, tx: 1, rx: 2,
		setup: Engine.setup, kind: Engine.kind, seed: [4]byte{0x22, 0xbe, 0xb5, 0x6b}}
	if err := v.programCore.setTarget(target); err != nil {
		return nil, err
	}
	info := bytes.Clone(benchMemory)
	end := len(installed) - 1
	info[3], info[4], info[5] = byte(end>>16), byte(end>>8), byte(end)
	if err := v.SetMemoryInfo(info); err != nil {
		return nil, err
	}
	return v, nil
}

// SetTransmission gives the virtual vehicle a transmission core: its installed
// flash (which 0x701 then reads) and the target its loader checks a write
// against. Call it after SetIdentity, which would replace the installed flash.
func (v *VirtualProgram) SetTransmission(installed, target []byte) error {
	if len(installed) != tcmSize || len(target) != tcmSize {
		return fmt.Errorf("the virtual transmission core needs %#x-byte images", tcmSize)
	}
	v.id.TCM, v.id.Gearbox = true, bytes.Clone(installed)
	c := &programCore{v: v, name: Transmission.Name, diag: 0x701, respond: 0x709, tx: 3, rx: 4,
		setup: Transmission.setup, kind: Transmission.kind, seed: [4]byte{0x9a, 0xf7, 0x82, 0x15}}
	if err := c.setTarget(target); err != nil {
		return err
	}
	if err := c.setMemoryInfo(tcmMemory); err != nil {
		return err
	}
	v.tcm = c
	return nil
}

// Gearbox is the transmission core's current flash, or nil.
func (v *VirtualProgram) Gearbox() []byte { return v.id.Gearbox }

// Engine is the engine core's current flash.
func (v *VirtualProgram) Engine() []byte { return v.image }

func (c *programCore) flash() []byte {
	if c.name == Transmission.Name {
		return c.v.id.Gearbox
	}
	return c.v.image
}

// setTarget sets the image the loader expects. A target equal to the installed
// flash (a core that is not being written) needs no checksum profile.
func (c *programCore) setTarget(target []byte) error {
	plan, err := firmware.PlanWrite(target)
	if err != nil && !bytes.Equal(target, c.flash()) {
		return err
	}
	c.target, c.plan, c.password = bytes.Clone(target), plan, bytes.Clone(c.flash()[0x1004:0x1008])
	return nil
}

func (*VirtualProgram) simulatedBus() {}

func (v *VirtualProgram) cores() []*programCore {
	if v.tcm == nil {
		return []*programCore{&v.programCore}
	}
	return []*programCore{&v.programCore, v.tcm}
}

func (v *VirtualProgram) PowerCycle() {
	v.queue = nil
	for _, c := range v.cores() {
		if c.blank && v.BlankTakesTarget {
			c.password = bytes.Clone(c.target[0x1004:0x1008])
		}
	}
	v.Virtual.reply = nil
	v.Virtual.request = nil
	v.extended = false
	v.tcmExtended = false
	v.gatewayOpen = false
	v.gatewayState = virtualGateway{}
	if v.ignitionConfig != nil {
		v.ignition = &virtualIgnition{config: *v.ignitionConfig}
	}
	v.armPulses = 0
	for _, c := range v.cores() {
		c.loader = c.blank
		c.loggedIn = false
		c.compared = false
		c.unlocked = false
		c.loginStep = 0
		c.stage = 0
		c.waitingCommit = false
		c.incoming = nil
		c.outgoing = nil
		c.lockouts = 0
	}
	if !v.blank {
		v.broadcast(applicationFrames)
	}
}

// broadcast queues n of the engine application's 0x1C4 frames.
func (v *VirtualProgram) broadcast(n int) {
	for range n {
		v.queue = append(v.queue, Frame{ID: 0x1c4, Data: make([]byte, 8)})
	}
}

func (c *programCore) emit(id uint16, p []byte) {
	var data [8]byte
	if len(p) <= 7 {
		data[0] = byte(len(p))
		copy(data[1:], p)
	} else {
		data[0], data[1] = 0x10|byte(len(p)>>8), byte(len(p))
		copy(data[2:], p)
		c.outgoing = p
	}
	c.v.queue = append(c.v.queue, Frame{id, data[:]})
}

func (v *VirtualProgram) Send(f Frame) error {
	if len(f.Data) != 8 {
		return fmt.Errorf("virtual programmer requires padded CAN frames")
	}
	d := f.Data
	switch f.ID {
	case 0x750:
		if d[0] == 0xe9 && v.ignition != nil {
			v.queue = append(v.queue, v.ignition.frames(d)...)
			return nil
		}
		probe := d[0] == 0x5f && d[1] > 0 && d[1] <= 6 && gatewayPresenceProbe(d[2:2+int(d[1])])
		if v.ignition.blocksGateway() && !probe {
			return nil
		}
		if v.Gateway {
			v.queue = append(v.queue, v.gatewayState.frames(d)...)
			v.gatewayOpen = v.gatewayState.open
		}
		return nil
	case 0x720:
		if bytes.Equal(d[:3], []byte{2, 0xa0, 0x27}) && (v.unlocked || v.tcm != nil && v.tcm.unlocked) {
			v.armPulses++
		}
		if bytes.Equal(d[:2], []byte{1, 0x80}) {
			for _, c := range v.cores() {
				if c.loader && c.stage == 13 && !c.waitingCommit {
					c.commit(14) // Toyota's end of reprogramming
				}
			}
		}
		return nil
	case 0x700:
		return v.diagnostic(&v.programCore, f)
	case 0x701:
		if v.tcm == nil {
			// Without a target the TCM keeps to its application: it reads,
			// and stays out of the programming session.
			if v.id.TCM && !programmingRequest(d) {
				return v.Virtual.Send(f)
			}
			return nil
		}
		return v.diagnostic(v.tcm, f)
	}
	for _, c := range v.cores() {
		if f.ID == c.tx && c.loader {
			return c.nativeFrame(d)
		}
	}
	return nil
}

// programmingRequest reports a single-frame 10 02, 27 or 31 request.
func programmingRequest(d []byte) bool {
	return d[0] >= 1 && d[0] <= 7 && (d[1] == 0x10 && d[2] == 2 || d[1] == 0x27 || d[1] == 0x31)
}

// diagnostic answers a core's programming session, SecurityAccess and arm
// routine, and passes anything else to its application.
func (v *VirtualProgram) diagnostic(c *programCore, f Frame) error {
	if c.loader {
		return nil
	}
	d := f.Data
	key := []byte{6, 0x27, 2, c.seed[0], c.seed[1] ^ 0x60, c.seed[2] ^ 0x60, c.seed[3]}
	switch {
	case bytes.Equal(d[:3], []byte{2, 0x10, 2}):
		c.emit(c.respond, []byte{0x50, 2})
	case bytes.Equal(d[:3], []byte{2, 0x27, 1}) && c.lockouts < v.SecurityDelay:
		c.lockouts++
		c.emit(c.respond, []byte{0x7f, 0x27, 0x37})
	case bytes.Equal(d[:3], []byte{2, 0x27, 1}):
		c.emit(c.respond, append([]byte{0x67, 1}, c.seed[:]...))
	case bytes.Equal(d[:7], key):
		c.unlocked = true
		c.emit(c.respond, []byte{0x67, 2})
	case bytes.Equal(d[:5], []byte{4, 0x31, 1, 0x10, 3}) && v.NoWrite:
		c.emit(c.respond, []byte{0x7f, 0x31, 0x22})
	case bytes.Equal(d[:5], []byte{4, 0x31, 1, 0x10, 3}) && c.unlocked && v.armPulses == 3 && (!v.Gateway || v.gatewayOpen):
		// The 2017 bench ECM's cores accept the arm (71 01 10 03), and the
		// engine application lets one more 0x1C4 out as it halts.
		c.loader = true
		c.emit(c.respond, []byte{0x71, 1, 0x10, 3})
		if c == &v.programCore {
			v.broadcast(1)
		}
	default:
		return v.Virtual.Send(f)
	}
	return nil
}

func (c *programCore) nativeFrame(d []byte) error {
	if c.v.Restartable && d[0]>>4 <= 1 && c.incoming != nil {
		c.incoming = nil // the rest of a cut request never came
	}
	switch d[0] >> 4 {
	case 0:
		n := int(d[0] & 15)
		if n == 0 || n > 7 {
			return fmt.Errorf("invalid loader single frame")
		}
		return c.nativeRequest(d[1 : 1+n])
	case 1:
		c.total = int(d[0]&15)<<8 | int(d[1])
		if c.total <= 7 || c.total > 1024 {
			return fmt.Errorf("invalid loader PDU length")
		}
		c.incoming = append(c.incoming[:0], d[2:]...)
		c.sequence = 1
		c.v.queue = append(c.v.queue, Frame{c.rx, []byte{0x30, 8, 0, 0, 0, 0, 0, 0}})
	case 2:
		if len(c.incoming) < 6 || d[0] != 0x20|c.sequence {
			return fmt.Errorf("out-of-sequence loader frame")
		}
		c.incoming = append(c.incoming, d[1:]...)
		if len(c.incoming) >= c.total {
			err := c.nativeRequest(c.incoming[:c.total])
			c.incoming = nil
			return err
		}
		if ((len(c.incoming)-6)/7)%8 == 0 {
			c.v.queue = append(c.v.queue, Frame{c.rx, []byte{0x30, 8, 0, 0, 0, 0, 0, 0}})
		}
		c.sequence = (c.sequence + 1) & 15
	case 3:
		if c.outgoing == nil || d[0] != 0x30 || d[1] != 0 {
			return fmt.Errorf("unexpected loader flow control")
		}
		queued := c.v.queue
		c.v.queue = nil
		for i, seq := 6, byte(1); i < len(c.outgoing); i, seq = i+7, (seq+1)&15 {
			data := make([]byte, 8)
			data[0] = 0x20 | seq
			copy(data[1:], c.outgoing[i:min(i+7, len(c.outgoing))])
			c.v.queue = append(c.v.queue, Frame{c.rx, data})
		}
		c.v.queue = append(c.v.queue, queued...)
		c.outgoing = nil
	default:
		return fmt.Errorf("invalid loader PCI")
	}
	return nil
}

// erase blanks the core's flash; a blank core boots into its loader.
func (c *programCore) erase() {
	c.blank = true
	flash := c.flash()
	for i := range flash {
		flash[i] = 0xff
	}
}

func (c *programCore) eraseRecord(page int) {
	flash := c.flash()
	start := page * firmware.PageSize
	end := start + firmware.PageSize
	if start < 0 || end > len(flash) {
		return
	}
	for i := start; i < end; i++ {
		flash[i] = 0xff
	}
}

// commit installs the target and moves the loader to stage.
func (c *programCore) commit(stage int) {
	copy(c.flash(), c.target)
	c.password = bytes.Clone(c.target[0x1004:0x1008])
	c.blank = false
	c.stage = stage
}

func (c *programCore) nativeRequest(p []byte) error {
	ack := []byte{0x3c}
	if !c.loggedIn {
		for _, other := range c.v.cores() {
			if other != c && other.compared && other.stage != 14 {
				// A comparison holds the opposite core's login interlock until
				// native 65. Both cores re-enter after their own 65 and the
				// opposite comparison/65 on the same powered bench boot
				// (2026-12-04 verify65-reentry-221050; no erase).
				return nil
			}
		}
	}
	if !c.loggedIn {
		// The installed calibration's password logs in. Writing the header record
		// stores the destination's, which a blank loader then expects.
		setup := [][]byte{{0}, {0}, c.setup, c.kind, c.password}
		if c.loginStep == len(setup)-1 && !bytes.Equal(p, c.password) {
			c.loginStep = 0 // a wrong password gets no acknowledgment
			return nil
		}
		if !bytes.Equal(p, setup[c.loginStep]) {
			return fmt.Errorf("unexpected %s loader login step %d", c.name, c.loginStep)
		}
		c.loginStep++
		if c.loginStep == len(setup) {
			c.loggedIn = true
			id := make([]byte, 16)
			if !c.blank {
				copy(id, firmware.Calibration(c.flash()))
			} else if c.v.BlankTakesTarget {
				copy(id, firmware.Calibration(c.target))
			}
			c.emit(c.rx, ack)
			c.emit(c.rx, id)
		}
		return nil
	}
	if c.v.Restartable && c.stage >= 1 && !c.waitingCommit {
		switch {
		case bytes.Equal(p, []byte{0x50}): // idle: done
			c.emit(c.rx, ack)
			c.emit(c.rx, []byte{0})
			c.emit(c.rx, ack)
			return nil
		case c.stage >= 10 && bytes.Equal(p, c.rangeCommand(0x42)): // a CUW update starts over
			c.stage, c.record, c.offset, c.written, c.current = 10, 0, 0, nil, nil
			c.erase()
			c.emit(c.rx, ack)
			return nil
		case c.stage >= 11 && c.stage <= 13 && bytes.Equal(p, c.rangeCommand(0x17)): // verify again
			c.stage, c.record, c.offset, c.mismatch = 12, 0, 0, false
			c.emit(c.rx, ack)
			return nil
		case c.stage >= 2 && c.stage <= 7 && bytes.Equal(p, []byte{5}): // a BIN write starts over
			c.stage, c.record, c.offset = 2, 0, 0
			c.emit(c.rx, ack)
			return nil
		}
	}
	if c.waitingCommit {
		if !bytes.Equal(p, []byte{0x50}) {
			return fmt.Errorf("loader expected commit")
		}
		c.emit(c.rx, ack)
		if c.busy != 0 {
			c.emit(c.rx, []byte{c.busy})
			c.busy = 0
		} else {
			c.waitingCommit = false
			c.emit(c.rx, []byte{c.final})
			c.final = 0
		}
		c.emit(c.rx, ack)
		return nil
	}
	switch {
	case c.stage == 0 && bytes.Equal(p, []byte{0x75}):
		c.emit(c.rx, []byte{0xff}) // captured optional-probe refusal; 76 remains available
		return nil
	case c.stage == 0 && len(p) == 1 && (p[0] == 0x3c || p[0] == 5):
	case c.stage == 0 && bytes.Equal(p, []byte{0x76}):
		c.emit(c.rx, ack)
		c.emit(c.rx, c.memoryInfo)
		c.emit(c.rx, ack)
		c.stage = 1
		return nil
	// Model the verify-to-write transition for integration tests; hardware
	// captures prove repeat verify after status 02, not this transition yet.
	case (c.stage == 1 || c.stage == 21) && bytes.Equal(p, []byte{5}):
		c.stage = 2
	case c.stage == 2 && bytes.Equal(p, c.headerErase()):
		c.stage, c.offset = 3, 0
	case c.stage == 4 && bytes.Equal(p, c.rangeCommand(0x42)):
		c.stage, c.record, c.offset = 5, 0, 0
		c.erase()
	case c.stage == 3 || c.stage == 5:
		record := c.header
		if c.stage == 5 {
			record = c.pages[c.record]
		}
		end := min(c.offset+1024, len(record))
		if !bytes.Equal(p, record[c.offset:end]) {
			return fmt.Errorf("loader rejected page %d offset %d", c.record, c.offset)
		}
		c.offset = end
		c.waitingCommit = true
		if end == len(record) {
			c.offset = 0
			if c.stage == 3 {
				c.stage = 4
				c.password = bytes.Clone(c.target[0x1004:0x1008])
			} else {
				c.record++
				if c.record == len(c.pages) {
					c.stage = 6
				}
			}
		}
	case (c.stage == 21 || c.stage == 23) && len(p) == 6 && p[0] == 0x42 && p[5] == 0xff && p[1] == p[3] && p[2] == p[4]:
		// Experimental native-record patching: a completed 17 comparison leaves
		// the loader in stage 21. Only the selected 4 KiB record is erased.
		page := int(p[1])<<8 | int(p[2])
		if page >= len(c.pages) {
			return fmt.Errorf("patch record %d outside %d records", page, len(c.pages))
		}
		c.eraseRecord(page)
		c.stage, c.record, c.offset = 22, page, 0
	case c.stage == 22:
		record := c.pages[c.record]
		end := min(c.offset+1024, len(record))
		if !bytes.Equal(p, record[c.offset:end]) {
			return fmt.Errorf("loader rejected patch record %d offset %d", c.record, c.offset)
		}
		c.offset = end
		c.waitingCommit = true
		if end == len(record) {
			page, err := firmware.DecodeNativeRecord(record, c.record, len(c.pages), c.memoryInfo[7]&0x80 != 0)
			if err != nil {
				return fmt.Errorf("loader rejected patch record %d: %w", c.record, err)
			}
			copy(c.flash()[c.record*firmware.PageSize:], page)
			c.offset = 0
			c.stage = 23
		}
	case c.stage == 23 && len(p) == 6 && p[0] == 0x17 && p[5] == 0xff:
		first, last := int(p[1])<<8|int(p[2]), int(p[3])<<8|int(p[4])
		if first != last || first >= len(c.pages) {
			return fmt.Errorf("patch verify range %d-%d is not one native record", first, last)
		}
		c.record, c.stage, c.checkLast, c.offset, c.current = first, 20, last, 0, nil
	case (c.stage == 1 || c.stage == 21) && bytes.Equal(p, c.rangeCommand(0x42)): // Toyota: no 05 or header record
		c.stage, c.record, c.offset, c.written = 10, 0, 0, nil
		c.erase()
	case c.stage == 10 || c.stage == 12:
		if err := c.updatePiece(p); err != nil {
			return err
		}
	case c.stage == 11 && bytes.Equal(p, c.rangeCommand(0x17)):
		c.stage, c.record, c.offset = 12, 0, 0
	case (c.stage == 1 || c.stage == 21) && len(p) == 6 && p[0] == 0x17 && p[5] == 0xff:
		// A verify pass with nothing erased compares records with flash.
		first, last := int(p[1])<<8|int(p[2]), int(p[3])<<8|int(p[4])
		if first > last || last >= len(c.pages) {
			return fmt.Errorf("verify range %d-%d outside %d records", first, last, len(c.pages))
		}
		c.stage, c.record, c.offset, c.checkLast, c.current = 20, first, 0, last, nil
		c.compared = true
	case c.stage == 20:
		if err := c.checkPiece(p); err != nil {
			return err
		}
	case c.stage == 21 && bytes.Equal(p, []byte{0x65}):
		// Closing a completed dry comparison never commits the target. It
		// releases the interlock and permits a fresh login and memory query.
		c.stage, c.loginStep, c.record, c.offset = 0, 0, 0, 0
		c.loggedIn, c.compared, c.mismatch = false, false, false
		c.current, c.written = nil, nil
	case c.stage == 13 && c.name == Transmission.Name && bytes.Equal(p, []byte{0x65}):
		c.commit(14) // Toyota closes the TCM's update with 65
	case c.stage == 6 && bytes.Equal(p, c.plan.Finalizer[:]):
		c.commit(7)
	default:
		return fmt.Errorf("unexpected %s loader command % X in stage %d", c.name, p[:min(8, len(p))], c.stage)
	}
	c.emit(c.rx, ack)
	return nil
}

// checkPiece takes one piece of a verify-only pass and compares each whole
// record with the page in flash. A mismatch is reported by the last status
// poll of the pass instead of 00.
func (c *programCore) checkPiece(p []byte) error {
	if c.offset == 0 {
		if c.length = recordLength(p); c.length == 0 {
			return fmt.Errorf("loader rejected record %d header", c.record)
		}
		c.current = nil
	}
	if len(p) != min(1024, c.length-c.offset) {
		return fmt.Errorf("loader rejected record %d piece at %d", c.record, c.offset)
	}
	c.current = append(c.current, p...)
	c.offset += len(p)
	c.waitingCommit = true
	if c.offset < c.length {
		return nil
	}
	page, err := firmware.DecodeNativeRecord(c.current, c.record, len(c.pages), c.memoryInfo[7]&0x80 != 0)
	at := c.record * firmware.PageSize
	if err != nil || !bytes.Equal(page, c.flash()[at:at+firmware.PageSize]) {
		c.mismatch = true
	}
	c.record, c.offset = c.record+1, 0
	if c.record > c.checkLast {
		// the bench twin's loader, November 27, 2026: 20 while comparing,
		// then 02 instead of 00 when a record differed; it stays usable
		c.stage, c.busy = 21, 0x20
		if c.mismatch {
			c.final, c.mismatch = 0x02, false
		}
	}
	return nil
}

// rangeCommand is Toyota's erase (42) or verify (17) over every flash record.
func (c *programCore) rangeCommand(cmd byte) []byte {
	last := len(c.pages) - 1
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
func (c *programCore) updatePiece(p []byte) error {
	if c.stage == 10 {
		if c.offset == 0 {
			if c.length = recordLength(p); c.length == 0 {
				return fmt.Errorf("loader rejected record %d header", c.record)
			}
			c.current = nil
			if c.record == 0 {
				c.busy = 0x40
			}
		}
		if len(p) != min(1024, c.length-c.offset) {
			return fmt.Errorf("loader rejected record %d piece at %d", c.record, c.offset)
		}
		c.current = append(c.current, p...)
		c.offset += len(p)
		if c.offset == c.length {
			c.written = append(c.written, c.current)
			c.record, c.offset = c.record+1, 0
			if c.record == len(c.pages) {
				image, err := firmware.DecodeNativeImage(bytes.Join(c.written, nil))
				if err != nil || !bytes.Equal(image, c.target) {
					return fmt.Errorf("loader: written records do not decode to the target")
				}
				c.stage = 11
			}
		}
	} else {
		// a piece unlike the written record is a difference the pass reports
		// at its end (20, then 02), as the bench loader reports one
		record := c.written[c.record]
		end := min(c.offset+len(p), len(record))
		if !bytes.Equal(p, record[c.offset:end]) {
			c.mismatch = true
		}
		c.offset = end
		if end == len(record) {
			c.record, c.offset = c.record+1, 0
			if c.record == len(c.written) {
				c.stage, c.busy = 13, 0x20
				if c.v.VerifyMismatches > 0 {
					c.v.VerifyMismatches--
					c.mismatch = true
				}
				if c.mismatch {
					// a differing pass leaves nothing to end: write again
					c.stage, c.final, c.mismatch = 11, 0x02, false
				}
			}
		}
	}
	c.waitingCommit = true
	return nil
}

func (c *programCore) headerErase() []byte {
	last := len(c.pages) - 1
	return []byte{0x42, byte(last >> 8), byte(last), byte(last >> 8), byte(last), 0xff}
}

// SetMemoryInfo selects the simulated engine loader's range and ZV encoding
// before use. These are protocol fixtures, not evidence of a physical
// controller's trailer.
func (v *VirtualProgram) SetMemoryInfo(info []byte) error {
	return v.programCore.setMemoryInfo(info)
}

func (c *programCore) setMemoryInfo(info []byte) error {
	if c.loader {
		return fmt.Errorf("cannot change memory profile while loader is active")
	}
	if err := validateMemory(info, len(c.flash())); err != nil {
		return err
	}
	c.memoryInfo = bytes.Clone(info)
	c.header, c.pages = firmware.NativeRecords(c.target, info[7]&0x80 != 0)
	return nil
}
