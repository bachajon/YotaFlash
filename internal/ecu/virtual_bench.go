package ecu

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/bachajon/YotaFlash/internal/firmware"
)

// BenchConfig is the vehicle a VirtualBench presents.
type BenchConfig struct {
	EngineFreezeFrames, TransmissionFreezeFrames *VirtualFreezeFrames   // optional synthetic stored snapshots
	EngineDataList, TransmissionDataList         *VirtualDataList       // optional synthetic measurement fixtures
	Engine                                       []byte                 // engine flash, 1.5 or 2 MiB
	Identity                                     VirtualIdentity        // VIN, hardware and the transmission core (its flash in Identity.Gearbox)
	Gateway                                      bool                   // a central gateway answers on 0x750/0x758 with extended addressing (AE 5F)
	Ignition                                     *VirtualIgnitionConfig // optional E9 ignition-off cancellation responder
	Write                                        bool                   // the arm routine starts the native loader, so a write plays along in memory
	Faults                                       *VirtualFaults         // trouble codes, shared with whoever else reports them; nil starts from the bench capture
	// StartErased cold-boots one core after full code erase, before its first
	// data record. The source image supplies geometry and the retained header
	// password. This does not model a partly rewritten reset vector.
	StartErased string // empty, engine or transmission
}

// BenchMessage is one reassembled message on the virtual bus.
type BenchMessage struct {
	FromTool bool
	ID       uint16
	AE       int // extended address byte, or -1 for normal addressing
	Data     []byte
	Note     string // the bench's reading: native loader traffic, refusals, state
}

// BenchObserver receives what crosses the virtual bus. Ports number the tool
// connections from 1; events on port 0 belong to the bench itself. Calls are
// made with the bench locked, so an observer must not call back into it.
type BenchObserver interface {
	BenchFrame(port int, fromTool bool, f Frame)
	BenchMessage(port int, m BenchMessage)
	BenchEvent(port int, text string)
}

// VirtualBench is a whole virtual vehicle bus for tools that are not
// YotaFlash: the engine ECM on 0x700/0x708, the transmission core on
// 0x701/0x709, functional OBD on 0x7DF (replies on 0x7E8), the gateway
// handshake on 0x720, an optional central gateway on 0x750 with ISO-TP
// extended addressing, and each core's native loader (0x001/0x002 and
// 0x003/0x004) once armed. It does the ECU side of ISO-TP for raw CAN
// frames (BenchPort.Send and Receive) and also takes messages a J2534 ISO
// 15765 channel has already assembled (BenchPort.Request).
//
// The application layer is Virtual's: identification, reads, trouble codes
// and OBD. The bench adds what a flashing tool needs before and during a
// write, as observed on the bench 04B83 ECM and in PCMflash's captures:
// the programming session, SecurityAccess (key = seed XOR 00 60 60 00), the
// gateway unlock 27 51, three A0 27 handshakes, the arm routine 31 01 10 03,
// and the abort latch: an arm works only on a cold boot, and a programming
// session left unfinished makes every later arm warm-reboot the application
// until PowerCycle. With Write set the loader plays along with any write,
// PCMflash's (05, header record, flash, 55) or Toyota's (flash, 17 verify,
// 80 on 0x720): it decodes the records it receives and commits the image to
// memory only.
type VirtualBench struct {
	mu             sync.Mutex
	app            *Virtual
	gateway        bool
	write          bool
	cores          []*benchCore // the engine, then the transmission core when present
	gatewayOpen    bool
	gatewayState   virtualGateway
	ignition       *virtualIgnition
	ignitionConfig *VirtualIgnitionConfig
	pulses         int  // A0 27 handshakes since the last power cycle
	latch          bool // the programming-abort latch; only a power cycle clears it
	observer       BenchObserver
	onWrite        func(module string, image []byte)
	ports, open    int
	events         []string // events raised while a message is handled, logged after it
	after          []func() // callbacks to run once the bench is unlocked
}

type benchCore struct {
	name               string // "engine" or "transmission"
	tx, rx             uint16 // diagnostic pair
	loaderTx, loaderRx uint16 // native loader pair
	seed               [4]byte
	flash              []byte // nil for a transmission core without an image
	size               int
	password           []byte // what the native loader accepts
	blank              bool   // erased and not yet committed: the core boots into its loader
	session            byte
	seedIssued         bool
	unlocked           bool
	loader             *benchLoader // non-nil while the native loader runs
}

// Captured SecurityAccess seeds of the two cores (PCMflash, November 18, 2026).
var (
	engineSeed = [4]byte{0x9a, 0xf7, 0x82, 0x15}
	tcmSeed    = [4]byte{0x22, 0xbe, 0xb5, 0x6b}
)

// tcmSize is the transmission core's flash.
const tcmSize = 0x140000

// NewVirtualBench builds the bench. Its flash images are copies.
func NewVirtualBench(cfg BenchConfig) (*VirtualBench, error) {
	if !supportedEngineSize(len(cfg.Engine)) {
		return nil, fmt.Errorf("the virtual bench needs a 1.5 or 2 MiB engine image, not %#x bytes", len(cfg.Engine))
	}
	if cfg.Identity.Gearbox != nil && len(cfg.Identity.Gearbox) != tcmSize {
		return nil, fmt.Errorf("the transmission image must be %#x bytes, not %#x", tcmSize, len(cfg.Identity.Gearbox))
	}
	if cfg.StartErased != "" {
		if cfg.StartErased != "engine" && cfg.StartErased != "transmission" {
			return nil, fmt.Errorf("start_erased must be engine or transmission")
		}
		if !cfg.Write {
			return nil, fmt.Errorf("start_erased requires virtual writes enabled")
		}
		if cfg.StartErased == "transmission" && (!cfg.Identity.TCM || cfg.Identity.Gearbox == nil) {
			return nil, fmt.Errorf("start_erased transmission requires a TCM image")
		}
	}
	app := NewVirtual(cfg.Engine)
	app.SetIdentity(cfg.Identity)
	app.EngineDataList, app.TransmissionDataList = cfg.EngineDataList, cfg.TransmissionDataList
	app.EngineFreezeFrames, app.TransmissionFreezeFrames = cfg.EngineFreezeFrames, cfg.TransmissionFreezeFrames
	if cfg.Faults != nil {
		app.Faults = cfg.Faults
	}
	b := &VirtualBench{app: app, gateway: cfg.Gateway, write: cfg.Write}
	if cfg.Ignition != nil {
		c := *cfg.Ignition
		b.ignitionConfig = &c
		b.ignition = &virtualIgnition{config: c}
	}
	b.cores = append(b.cores, &benchCore{name: "engine", tx: 0x700, rx: 0x708, loaderTx: 1, loaderRx: 2,
		seed: engineSeed, flash: app.image, size: len(app.image), session: 1})
	if app.id.TCM {
		b.cores = append(b.cores, &benchCore{name: "transmission", tx: 0x701, rx: 0x709, loaderTx: 3, loaderRx: 4,
			seed: tcmSeed, flash: app.id.Gearbox, size: tcmSize, session: 1})
	}
	for _, c := range b.cores {
		if c.flash != nil {
			c.password = bytes.Clone(c.flash[0x1004:0x1008])
		}
		if c.name == cfg.StartErased {
			for i := range c.flash {
				c.flash[i] = 0xff
			}
			c.blank = true
			c.loader = &benchLoader{core: c}
		}
	}
	return b, nil
}

// SetObserver directs what crosses the bus to o (nil for nothing).
func (b *VirtualBench) SetObserver(o BenchObserver) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.observer = o
}

// OnWrite calls fn with a copy of each image a tool's write commits, after
// the loader accepted the finalizer (55) or the end of reprogramming (80).
// fn runs with the bench unlocked.
func (b *VirtualBench) OnWrite(fn func(module string, image []byte)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.onWrite = fn
}

// Image is a copy of a module's current flash ("engine" or "transmission"), or nil.
func (b *VirtualBench) Image(module string) []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, c := range b.cores {
		if c.name == module && c.flash != nil {
			return bytes.Clone(c.flash)
		}
	}
	return nil
}

// BenchCoreStatus is one core's state for a status display.
type BenchCoreStatus struct {
	Name     string `json:"name"`
	Session  string `json:"session"` // default, programming, extended or loader
	Unlocked bool   `json:"unlocked"`
	Loader   string `json:"loader,omitempty"` // running or written while the native loader runs
	Blank    bool   `json:"blank"`
}

// BenchStatus is the bench's state for a status display.
type BenchStatus struct {
	Connections int               `json:"connections"`
	Gateway     bool              `json:"gateway"`
	GatewayOpen bool              `json:"gatewayOpen"`
	Handshakes  int               `json:"handshakes"`
	Latch       bool              `json:"latch"`
	Cores       []BenchCoreStatus `json:"cores"`
}

func (b *VirtualBench) Status() BenchStatus {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := BenchStatus{Connections: b.open, Gateway: b.gateway, GatewayOpen: b.gatewayOpen, Handshakes: b.pulses, Latch: b.latch}
	for _, c := range b.cores {
		cs := BenchCoreStatus{Name: c.name, Session: map[byte]string{1: "default", 2: "programming", 3: "extended"}[c.session],
			Unlocked: c.unlocked, Blank: c.blank}
		if c.loader != nil {
			cs.Session, cs.Loader = "loader", "running"
			if c.loader.done {
				cs.Loader = "written"
			}
		}
		s.Cores = append(s.Cores, cs)
	}
	return s
}

// PowerCycle cold-boots the vehicle: sessions, security, the gateway unlock,
// the handshakes and the abort latch clear. A core whose flash was erased and
// not committed boots into its native loader, as the bench ECM does.
func (b *VirtualBench) PowerCycle() {
	b.mu.Lock()
	defer b.unlock()
	b.gatewayOpen, b.pulses, b.latch = false, 0, false
	b.gatewayState = virtualGateway{}
	if b.ignitionConfig != nil {
		b.ignition = &virtualIgnition{config: *b.ignitionConfig}
	}
	b.app.extended, b.app.tcmExtended, b.app.vinWritten = false, false, false
	b.event(0, "power cycle: cold boot, the abort latch and every unlock cleared")
	for _, c := range b.cores {
		c.reset()
		c.loader = nil
		if c.blank {
			c.loader = &benchLoader{core: c}
			b.event(0, fmt.Sprintf("the %s flash is blank, so it boots into its native loader on 0x%03X/0x%03X", c.name, c.loaderTx, c.loaderRx))
		} else if c.flash != nil {
			c.password = bytes.Clone(c.flash[0x1004:0x1008])
		}
	}
}

func (c *benchCore) reset() {
	c.session, c.seedIssued, c.unlocked = 1, false, false
}

// unlock releases the bench and runs the callbacks the locked work queued.
func (b *VirtualBench) unlock() {
	after := b.after
	b.after = nil
	b.mu.Unlock()
	for _, fn := range after {
		fn()
	}
}

func (b *VirtualBench) event(port int, text string) {
	if b.observer != nil {
		b.observer.BenchEvent(port, text)
	}
}

// raise records an event caused by the message being handled.
func (b *VirtualBench) raise(format string, args ...any) {
	b.events = append(b.events, fmt.Sprintf(format, args...))
}

// Connect opens a tool connection on the bus.
func (b *VirtualBench) Connect() *BenchPort {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ports++
	b.open++
	return &BenchPort{bench: b, id: b.ports, rx: map[benchKey]*tpRequest{}, tx: map[benchKey]*tpQueue{}}
}

// benchReply is a message the bench sends.
type benchReply struct {
	id   uint16
	ae   int
	data []byte
}

// handle answers one assembled message from a tool.
func (b *VirtualBench) handle(p *BenchPort, id uint16, ae int, req []byte) (string, []benchReply) {
	if len(req) == 0 {
		return "empty message", nil
	}
	switch id {
	case 0x750:
		return b.gatewayRequest(ae, req)
	case 0x720:
		return b.handshake(req)
	case 0x7df:
		return b.obdRequest(req)
	case 0x7e0:
		return "no reply: the ECM answers OBD only on the functional address 0x7DF", nil
	}
	for _, c := range b.cores {
		switch id {
		case c.tx:
			return b.diagnostic(p, c, req)
		case c.loaderTx:
			if c.loader == nil {
				return fmt.Sprintf("no reply: the %s's native loader is not running", c.name), nil
			}
			p.programming = true
			return c.loader.request(b, req)
		}
	}
	return "no module answers this ID", nil
}

func (c *benchCore) reply(data ...byte) []benchReply {
	return []benchReply{{c.rx, -1, data}}
}

func (b *VirtualBench) diagnostic(p *BenchPort, c *benchCore, req []byte) (string, []benchReply) {
	if c.loader != nil {
		return fmt.Sprintf("no reply: the %s application is halted while its native loader runs", c.name), nil
	}
	// The explicit P5 fixture supports the standard active-session DID used
	// by Techstream's live monitor. Report actual core state, not a fixed
	// success value. Default bench profiles retain their captured behavior.
	if bytes.Equal(req, []byte{0x22, 0xf1, 0x86}) &&
		((c.name == "engine" && b.app.EngineDataList != nil) ||
			(c.name == "transmission" && b.app.TransmissionDataList != nil)) {
		return "", c.reply(0x62, 0xf1, 0x86, c.session)
	}
	switch req[0] {
	case 0x10:
		if len(req) != 2 {
			break
		}
		switch req[1] & 0x7f {
		case 2:
			c.session, c.seedIssued, c.unlocked = 2, false, false
			p.programming = true
			b.extended(c, false)
			return "", c.reply(0x50, 2, 0, 0x32, 1, 0xf4)
		case 1, 3:
			if c.session == 2 {
				b.setLatch("the %s left the programming session without arming", c.name)
			}
			c.reset()
			c.session = req[1] & 0x7f
		}
	case 0x27:
		return b.security(c, req)
	case 0x31:
		if len(req) == 4 && req[1] == 1 && req[2] == 0x10 && req[3] == 3 {
			return b.arm(p, c)
		}
		if c.name == "engine" && len(req) >= 4 && req[2] == 0x11 && req[3] == 0xfe && c.session == 1 {
			return "", c.reply(b.app.answerEngine(req)...)
		}
		return "", c.reply(0x7f, 0x31, 0x31)
	case 0x11: // the bench ECM rejects ECUReset; only a power cycle restarts it
		return "", c.reply(0x7f, 0x11, 0x11)
	}
	var r []byte
	if c.name == "engine" {
		r = b.app.answerEngine(req)
	} else {
		r = b.app.answerGearbox(req)
	}
	if r == nil {
		return "", nil
	}
	return "", c.reply(r...)
}

func (b *VirtualBench) extended(c *benchCore, on bool) {
	if c.name == "engine" {
		b.app.extended = on
	} else {
		b.app.tcmExtended = on
	}
}

// security is SecurityAccess level 01/02: key = seed XOR 00 60 60 00.
func (b *VirtualBench) security(c *benchCore, req []byte) (string, []benchReply) {
	if c.session == 1 {
		return "", c.reply(0x7f, 0x27, 0x7f)
	}
	if len(req) < 2 {
		return "", c.reply(0x7f, 0x27, 0x13)
	}
	switch req[1] {
	case 1:
		if c.unlocked {
			return "already unlocked: zero seed", c.reply(0x67, 1, 0, 0, 0, 0)
		}
		c.seedIssued = true
		return "", c.reply(0x67, 1, c.seed[0], c.seed[1], c.seed[2], c.seed[3])
	case 2:
		if !c.seedIssued {
			return "", c.reply(0x7f, 0x27, 0x24)
		}
		c.seedIssued = false
		key := []byte{c.seed[0], c.seed[1] ^ 0x60, c.seed[2] ^ 0x60, c.seed[3]}
		if !bytes.Equal(req[2:], key) {
			return fmt.Sprintf("wrong key (seed %X expects %X)", c.seed, key), c.reply(0x7f, 0x27, 0x35)
		}
		c.unlocked = true
		b.raise("%s security unlocked", c.name)
		return "", c.reply(0x67, 2)
	}
	return "", c.reply(0x7f, 0x27, 0x12)
}

// arm is RoutineControl 31 01 10 03. The ECM answers 71 01 10 03 and halts
// its application for the native loader, but only on a cold boot that has
// seen the gateway unlock (when there is a gateway) and three handshakes;
// otherwise the application warm-reboots and the abort latch is set.
func (b *VirtualBench) arm(p *BenchPort, c *benchCore) (string, []benchReply) {
	p.programming = true
	switch {
	case !b.write:
		return "refused: this vehicle profile's write path does not play along", c.reply(0x7f, 0x31, 0x22)
	case c.session != 2:
		return "refused: the arm needs the programming session (10 02)", c.reply(0x7f, 0x31, 0x22)
	case !c.unlocked:
		return "", c.reply(0x7f, 0x31, 0x33)
	}
	ok := c.reply(0x71, 1, 0x10, 3)
	switch {
	case b.latch:
		b.raise("the %s arm was accepted, but the abort latch is set: the application warm-reboots instead of starting the loader. Power-cycle the virtual ECM to clear it.", c.name)
		c.reset()
	case b.gateway && !b.gatewayOpen:
		b.failArm(c, "without gateway authentication and programming mode (27 51/52, 10 60)")
	case b.pulses < 3:
		b.failArm(c, fmt.Sprintf("after %d of the 3 gateway handshakes (A0 27 on 0x720)", b.pulses))
	default:
		c.reset()
		c.loader = &benchLoader{core: c}
		b.raise("%s native loader running on 0x%03X/0x%03X; its application halted", c.name, c.loaderTx, c.loaderRx)
	}
	return "", ok
}

func (b *VirtualBench) failArm(c *benchCore, why string) {
	c.reset()
	b.latch = true
	b.raise("the %s arm was accepted %s: the application warm-reboots and the abort latch is set until a power cycle", c.name, why)
}

func (b *VirtualBench) setLatch(format string, args ...any) {
	if !b.latch {
		b.latch = true
		b.raise("abort latch set: "+format+". Arming now warm-reboots the application until a power cycle.", args...)
	}
}

// gatewayRequest requires a complete legacy CUW authentication and mode change.
func (b *VirtualBench) gatewayRequest(ae int, req []byte) (string, []benchReply) {
	if ae == 0xe9 && b.ignition != nil {
		return "E9 ignition control", []benchReply{{0x758, 0xe9, b.ignition.request(req)}}
	}
	if !b.gateway {
		return "no reply: this vehicle has no central gateway (the bench ECM has none)", nil
	}
	if ae != 0x5f {
		return fmt.Sprintf("no module at extended address %02X", ae), nil
	}
	if b.ignition.blocksGateway() && !gatewayPresenceProbe(req) {
		return "test ordering gate: E9 preparation is incomplete", nil
	}
	r := b.gatewayState.request(req)
	if b.gatewayState.open && !b.gatewayOpen {
		b.raise("gateway authenticated and in programming mode")
	}
	b.gatewayOpen = b.gatewayState.open
	return "", []benchReply{{0x758, 0x5f, r}}
}

// handshake takes the gateway handshake A0 27 and Toyota's end of
// reprogramming 80 on 0x720.
func (b *VirtualBench) handshake(req []byte) (string, []benchReply) {
	switch {
	case bytes.Equal(req, []byte{0xa0, 0x27}):
		b.pulses++
		note := fmt.Sprintf("gateway handshake %d", b.pulses)
		if b.gateway {
			return note, []benchReply{{0x728, -1, []byte{0xe0, 0x27}}}
		}
		return note + " (no gateway answers on the bench)", nil
	case bytes.Equal(req, []byte{0x80}):
		var notes []string
		for _, c := range b.cores {
			if l := c.loader; l != nil && l.loggedIn && !l.done {
				notes = append(notes, l.end(b, "end of reprogramming (80)"))
			}
		}
		if len(notes) == 0 {
			return "end of reprogramming, but no loader has an update to end", nil
		}
		return strings.Join(notes, "; "), nil
	}
	return "nothing answers this on 0x720", nil
}

func (b *VirtualBench) obdRequest(req []byte) (string, []benchReply) {
	engine := b.cores[0]
	if engine.loader != nil {
		return "no reply: the engine application is halted while its native loader runs", nil
	}
	var r []byte
	if req[0] == 0x09 {
		r = b.app.answerEngine(req)
	} else {
		r = b.app.answerOBD(req)
	}
	out := []benchReply{{0x7e8, -1, r}}
	// Both cores acknowledge a functional clear; the transmission's codes clear too.
	if len(req) == 1 && req[0] == 4 && len(b.cores) > 1 && b.cores[1].loader == nil {
		out = append(out, benchReply{0x7e9, -1, []byte{0x44}})
	}
	return "", out
}

// disconnect ends a tool connection. A connection that opened a programming
// session or used a loader and leaves it unfinished sets the abort latch;
// sessions fall back to default once no tool is connected.
func (b *VirtualBench) disconnect(p *BenchPort) {
	b.open--
	if p.programming {
		for _, c := range b.cores {
			if c.session == 2 {
				b.setLatch("the tool disconnected with the %s in the programming session", c.name)
			}
			if c.loader != nil && !c.loader.done && c.loader.erased {
				b.setLatch("the tool disconnected mid-write; the %s flash stays blank", c.name)
			}
		}
	}
	if b.open == 0 {
		for _, c := range b.cores {
			if c.loader == nil {
				c.reset()
			}
		}
		b.app.extended, b.app.tcmExtended, b.app.vinWritten = false, false, false
	}
}

// benchLoader plays along with the native loader protocol of one core.
type benchLoader struct {
	core           *benchCore
	loggedIn       bool
	mode           string // "", "header", "flash" or "verify"
	erased         bool
	record         []byte // record being received
	length         int    // its size from the ZV header
	poll           bool   // a piece arrived: the next 50 is its status poll, not record data
	written        [][]byte
	partial        bool // the current write is a selected native-record patch
	writeFirst     int
	writeLast      int
	patchPages     map[int]bool
	verifyExpected [][]byte // installed records when 17 is used before a write
	verifyFirst    int
	verifyCount    int
	mismatch       bool
	verified       int
	done           bool // a write was committed
}

func (l *benchLoader) reply(msgs ...[]byte) []benchReply {
	out := make([]benchReply, len(msgs))
	for i, m := range msgs {
		out[i] = benchReply{l.core.loaderRx, -1, m}
	}
	return out
}

// memoryInfo is GetMemoryInfo: the inclusive end address of the core's
// flash and its captured format trailer. The low bits differ by core/size;
// all three captured variants use transformed ZV (bit 7 set).
func (c *benchCore) memoryInfo() []byte {
	end := c.size - 1
	format := byte(0x97)
	if c.name == "transmission" {
		format = 0x9e
	} else if c.size == 0x180000 {
		format = 0x9c
	}
	return []byte{0, 0, 0, byte(end >> 16), byte(end >> 8), byte(end), 4, format, 1}
}

func (c *benchCore) identity() []byte {
	id := make([]byte, 16)
	if c.flash != nil && !c.blank {
		copy(id, c.flash[0x100c:0x101c])
	}
	return id
}

var loaderAck = []byte{0x3c}

func (l *benchLoader) request(b *VirtualBench, req []byte) (string, []benchReply) {
	c := l.core
	if !l.loggedIn {
		if len(req) != 4 {
			return "login setup " + spaced(req) + " (no reply until the password)", nil
		}
		if c.password == nil || !bytes.Equal(req, c.password) {
			return fmt.Sprintf("login password %X refused (the loader expects %X); no reply", req, c.password), nil
		}
		l.loggedIn = true
		b.raise("%s loader login accepted (password %X)", c.name, req)
		return fmt.Sprintf("login password %X", req), l.reply(loaderAck, c.identity())
	}
	// Every piece is followed by status polls (50) until the loader reports done.
	if l.poll && len(req) == 1 && req[0] == 0x50 {
		l.poll = false
		status := byte(0)
		if l.mode == "verify" && l.mismatch && l.verified >= l.verifyCount {
			status = 0x02
		}
		return fmt.Sprintf("status poll: done (%02X)", status), l.reply(loaderAck, []byte{status}, loaderAck)
	}
	if l.record != nil {
		return l.piece(b, req), l.reply(loaderAck)
	}
	switch {
	case len(req) >= 2 && req[0] == 0x5a && req[1] == 0x56:
		if l.length = recordLength(req); l.length == 0 {
			return "invalid ZV record header (acknowledged)", l.reply(loaderAck)
		}
		l.record = []byte{}
		return l.piece(b, req), l.reply(loaderAck)
	case len(req) == 1 && req[0] == 0x3c:
		return "acknowledge the loader identity (no reply)", nil
	case len(req) == 1 && req[0] == 5:
		return fmt.Sprintf("probe %02X", req[0]), l.reply(loaderAck)
	case len(req) == 1 && req[0] == 0x75:
		// Captured 04B33 loaders refuse this optional probe with FF. An ACK
		// makes the diagnostic client wait for data instead of proceeding to 76.
		return "optional probe 75 unsupported (FF); use GetMemoryInfo 76", l.reply([]byte{0xff})
	case len(req) == 1 && req[0] == 0x76:
		return "GetMemoryInfo", l.reply(loaderAck, c.memoryInfo(), loaderAck)
	case len(req) == 1 && req[0] == 0x50:
		return "status poll: done (00)", l.reply(loaderAck, []byte{0}, loaderAck)
	case len(req) == 6 && req[0] == 0x42:
		return l.erase(b, req), l.reply(loaderAck)
	case len(req) == 6 && req[0] == 0x17:
		first, last := int(req[1])<<8|int(req[2]), int(req[3])<<8|int(req[4])
		l.mode, l.verified, l.mismatch = "verify", 0, false
		l.verifyFirst, l.verifyCount = first, last-first+1
		if l.partial || len(l.written) == 0 {
			_, l.verifyExpected = firmware.NativeRecords(c.flash, true)
		} else {
			l.verifyExpected = l.written
		}
		return fmt.Sprintf("verify pass over records 0x%03X-0x%03X (17)", first, last), l.reply(loaderAck)
	case len(req) == 5 && req[0] == 0x55:
		return l.finalize(b, req), l.reply(loaderAck)
	case len(req) == 1 && req[0] == 0x65 && c.name == "transmission":
		return l.end(b, "end of TCM programming (65)"), l.reply(loaderAck)
	}
	return "unknown loader command " + spaced(req[:min(8, len(req))]) + " (acknowledged)", l.reply(loaderAck)
}

func (l *benchLoader) erase(b *VirtualBench, req []byte) string {
	c := l.core
	first, last, final := int(req[1])<<8|int(req[2]), int(req[3])<<8|int(req[4]), c.size/firmware.PageSize-1
	if first == final && last == final {
		l.mode = "header"
		return fmt.Sprintf("erase the header page 0x%03X (PCMflash-style write)", final)
	}
	l.mode, l.written, l.verified, l.done, l.erased = "flash", nil, 0, false, true
	l.writeFirst, l.writeLast = first, last
	l.partial = first != 0 || last != final
	if l.partial && l.patchPages == nil {
		l.patchPages = make(map[int]bool)
	}
	if c.flash == nil {
		c.flash = make([]byte, c.size)
		b.app.id.Gearbox = c.flash
	}
	if l.partial {
		for i := first * firmware.PageSize; i < (last+1)*firmware.PageSize; i++ {
			c.flash[i] = 0xff
		}
	} else {
		for i := range c.flash {
			c.flash[i] = 0xff
		}
		c.blank = true
	}
	b.raise("%s code flash erased (in memory)", c.name)
	return fmt.Sprintf("erase code flash pages 0x%03X-0x%03X", first, last)
}

// piece takes one piece (up to 1024 bytes) of the record being received.
func (l *benchLoader) piece(b *VirtualBench, p []byte) string {
	l.poll = true
	extra := ""
	if left := l.length - len(l.record); len(p) > left {
		p, extra = p[:left], fmt.Sprintf("; %d bytes past the record end dropped", len(p)-left)
	}
	l.record = append(l.record, p...)
	index := len(l.written)
	if l.partial {
		index = l.writeFirst + len(l.written)
	}
	if l.mode == "verify" {
		index = l.verifyFirst + l.verified
	}
	if len(l.record) < l.length {
		return fmt.Sprintf("%s record %d: %d of %d bytes%s", l.kind(), index, len(l.record), l.length, extra)
	}
	record := l.record
	l.record = nil
	c := l.core
	switch l.mode {
	case "header":
		page, err := firmware.DecodeNativeImage(record)
		if err != nil || len(page) != firmware.PageSize {
			return fmt.Sprintf("header record complete but undecodable: %v%s", err, extra)
		}
		c.password = bytes.Clone(page[0xfe0:0xfe4])
		return fmt.Sprintf("header record complete (%d bytes); a blank loader now expects password %X%s", len(record), c.password, extra)
	case "verify":
		l.verified++
		same := index < len(l.verifyExpected) && bytes.Equal(record, l.verifyExpected[index])
		l.mismatch = l.mismatch || !same
		note := fmt.Sprintf("verify record %d matches the written one", index)
		if !same {
			note = fmt.Sprintf("verify record %d DIFFERS from the written one", index)
		}
		if l.verified == l.verifyCount {
			note += "; verify pass complete"
		}
		return note + extra
	}
	if l.partial {
		page, err := firmware.DecodeNativeRecord(record, index, c.size/firmware.PageSize, true)
		if err != nil {
			return fmt.Sprintf("patch record %d undecodable: %v%s", index, err, extra)
		}
		copy(c.flash[index*firmware.PageSize:], page)
		l.patchPages[index] = true
	}
	l.written = append(l.written, record)
	total := c.size / firmware.PageSize
	if l.partial {
		total = l.writeLast - l.writeFirst + 1
	}
	note := fmt.Sprintf("flash record %d complete (%d of %d)", index, len(l.written), total)
	if !l.partial && len(l.written) == c.size/firmware.PageSize {
		b.raise("%s: all %d flash records received", c.name, len(l.written))
	}
	return note + extra
}

func (l *benchLoader) kind() string {
	if l.mode == "" {
		return "flash"
	}
	return l.mode
}

// decode turns the received flash records into the image they encode.
func (l *benchLoader) decode() ([]byte, error) {
	if pages := l.core.size / firmware.PageSize; len(l.written) != pages {
		return nil, fmt.Errorf("%d of %d flash records written", len(l.written), pages)
	}
	image, err := firmware.DecodeNativeImage(bytes.Join(l.written, nil))
	if err == nil && len(image) != l.core.size {
		err = fmt.Errorf("records decode to %#x bytes, not %#x", len(image), l.core.size)
	}
	return image, err
}

// finalizer is the native write's 55 checksum over an image.
func finalizer(image []byte) uint32 {
	total := uint32(0x3d38e359)
	for offset := 0; offset+4 <= len(image); offset += 4 {
		total += binary.LittleEndian.Uint32(image[offset:])
	}
	return total
}

func (l *benchLoader) finalize(b *VirtualBench, req []byte) string {
	image, err := l.decode()
	if err != nil {
		return fmt.Sprintf("finalizer %X, but %v: nothing committed", req[1:], err)
	}
	sum, got := finalizer(image), binary.BigEndian.Uint32(req[1:])
	verdict := "matches"
	if sum != got {
		verdict = fmt.Sprintf("differs from the written image's %08X", sum)
	}
	l.commit(b, image)
	return fmt.Sprintf("finalizer 55 %08X %s; %s committed in memory", got, verdict, printableCal(image))
}

// end is Toyota's end of an update after the verify pass: 65 to the TCM's
// loader, or 80 on 0x720 for any core still open.
func (l *benchLoader) end(b *VirtualBench, what string) string {
	if l.partial {
		if l.mode != "verify" || l.verified != l.verifyCount || l.mismatch || len(l.patchPages) == 0 {
			return what + " before a complete patch verify pass: nothing committed"
		}
		c := l.core
		c.blank, l.done, l.erased = false, true, false
		if len(c.flash) >= 0x1008 {
			c.password = bytes.Clone(c.flash[0x1004:0x1008])
		}
		b.raise("%s selected records committed in memory; power-cycle the virtual ECM to run it.", c.name)
		return fmt.Sprintf("%s; %s selected records committed in memory", what, c.name)
	}
	if l.mode != "verify" || l.verified != len(l.written) || len(l.written) == 0 {
		return what + " before a complete verify pass: nothing committed"
	}
	image, err := l.decode()
	if err != nil {
		return fmt.Sprintf("%s, but %v: nothing committed", what, err)
	}
	l.commit(b, image)
	return fmt.Sprintf("%s; %s committed in memory", what, printableCal(image))
}

func (l *benchLoader) commit(b *VirtualBench, image []byte) {
	c := l.core
	if c.flash == nil || len(c.flash) != len(image) {
		c.flash = make([]byte, len(image))
	}
	copy(c.flash, image)
	if c.name == "transmission" {
		b.app.id.Gearbox = c.flash
	}
	c.blank, l.done, l.erased = false, true, false
	c.password = bytes.Clone(image[0x1004:0x1008])
	b.raise("%s write committed in memory: %s, SHA-256 %x. Power-cycle the virtual ECM to run it.", c.name, printableCal(image), sha256.Sum256(image))
	if fn := b.onWrite; fn != nil {
		module, data := c.name, bytes.Clone(image)
		b.after = append(b.after, func() { fn(module, data) })
	}
}

func printableCal(image []byte) string {
	cal := firmware.Calibration(image)
	for _, r := range cal {
		if r < 0x20 || r > 0x7e {
			return "an image with no readable calibration ID"
		}
	}
	if cal == "" {
		return "an image with no calibration ID"
	}
	return cal
}

func spaced(data []byte) string { return fmt.Sprintf("% X", data) }

// BenchPort is one tool's connection to the bus. It implements Link: Send
// takes raw CAN frames, and Receive returns the bench's frames without
// waiting, as Virtual does. It is safe for concurrent use with other ports.
type BenchPort struct {
	adapterPacing bool // bounded engine receive windows on a physical SLCAN carrier
	bench         *VirtualBench
	id            int
	queue         []Frame
	rx            map[benchKey]*tpRequest
	tx            map[benchKey]*tpQueue
	programming   bool // the tool opened a programming session or used a loader
	closed        bool
}

// ID numbers the connection on the bench (from 1).
func (p *BenchPort) ID() int { return p.id }

func (*BenchPort) simulatedBus() {}

type benchKey struct {
	id uint16
	ae int
}

// tpChannel is an ISO-TP request ID, where flow control for its replies
// arrives, where it replies, and the block size it grants a tool.
type tpChannel struct {
	key   benchKey
	fc    uint16
	resp  uint16
	block byte
}

type tpRequest struct {
	size  int
	data  []byte
	next  byte
	count int
}

type tpQueue struct {
	ch      tpChannel
	pending [][]byte
	active  *tpSend
}

type tpSend struct {
	data  []byte
	off   int
	seq   byte
	block byte
	sent  int
}

// channel is the live node listening on a request ID, if any.
func (b *VirtualBench) channel(id uint16, ae int) (tpChannel, bool) {
	running := func(i int) bool { return i < len(b.cores) && b.cores[i].loader == nil }
	loader := func(i int) bool { return i < len(b.cores) && b.cores[i].loader != nil }
	switch {
	case id == 0x700 && running(0):
		return tpChannel{benchKey{0x700, -1}, 0x700, 0x708, 0}, true
	case id == 0x701 && running(1):
		return tpChannel{benchKey{0x701, -1}, 0x701, 0x709, 0}, true
	case id == 0x7df && running(0):
		return tpChannel{benchKey{0x7df, -1}, 0x7e0, 0x7e8, 0}, true
	case id == 0x720:
		return tpChannel{benchKey{0x720, -1}, 0x720, 0x728, 0}, true
	case id == 1 && loader(0):
		return tpChannel{benchKey{1, -1}, 1, 2, 8}, true
	case id == 3 && loader(1):
		return tpChannel{benchKey{3, -1}, 3, 4, 8}, true
	case id == 0x750 && (b.gateway && ae == 0x5f || b.ignition != nil && ae == 0xe9):
		return tpChannel{benchKey{0x750, ae}, 0x750, 0x758, 0}, true
	}
	return tpChannel{}, false
}

// Send takes one CAN frame from the tool. Frames no node would accept are
// recorded and dropped, as the bus does.
func (p *BenchPort) Send(f Frame) error {
	b := p.bench
	b.mu.Lock()
	defer b.unlock()
	if p.closed {
		return os.ErrClosed
	}
	if b.observer != nil {
		b.observer.BenchFrame(p.id, true, Frame{f.ID, bytes.Clone(f.Data)})
	}
	p.feed(f)
	return nil
}

func (p *BenchPort) feed(f Frame) {
	b := p.bench
	d, ae := f.Data, -1
	if f.ID == 0x750 { // extended addressing: the target address leads the frame
		if len(d) < 2 {
			return
		}
		ae, d = int(d[0]), d[1:]
	}
	if len(d) == 0 {
		return
	}
	id := f.ID
	if id == 0x7e0 && d[0]>>4 == 3 { // flow control for OBD replies arrives on the physical ID
		id = 0x7df
	}
	room := 7 // payload bytes in a single frame
	if ae >= 0 {
		room = 6
	}
	switch d[0] >> 4 {
	case 0:
		n := int(d[0] & 15)
		if n == 0 || n > min(room, len(d)-1) {
			return
		}
		ch, ok := b.channel(id, ae)
		if !ok {
			ch = tpChannel{key: benchKey{id, ae}}
		}
		p.message(ch, d[1:1+n])
	case 1:
		ch, ok := b.channel(id, ae)
		if !ok || len(d) < 2 {
			return
		}
		size := int(d[0]&15)<<8 | int(d[1])
		if size <= room {
			return
		}
		p.rx[ch.key] = &tpRequest{size: size, data: bytes.Clone(d[2:]), next: 1}
		p.emit(ch, ch.resp, p.flowControl(ch))
	case 2:
		ch, ok := b.channel(id, ae)
		r := p.rx[benchKey{id, ae}]
		if !ok || r == nil {
			return
		}
		if d[0]&15 != r.next {
			delete(p.rx, ch.key)
			b.event(p.id, fmt.Sprintf("out-of-sequence consecutive frame on 0x%03X: request dropped", id))
			return
		}
		r.data = append(r.data, d[1:]...)
		r.next, r.count = (r.next+1)&15, r.count+1
		if len(r.data) >= r.size {
			delete(p.rx, ch.key)
			p.message(ch, r.data[:r.size])
		} else if block := p.receiveBlock(ch); block > 0 && r.count%int(block) == 0 {
			p.emit(ch, ch.resp, p.flowControl(ch))
		}
	case 3:
		q := p.tx[benchKey{id, ae}]
		if q == nil || q.active == nil {
			return
		}
		switch d[0] {
		case 0x30: // continue: send up to the block size (0 is no limit)
			q.active.block, q.active.sent = 0, 0
			if len(d) >= 2 {
				q.active.block = d[1]
			}
			p.pump(q)
		case 0x32: // overflow: the tool abandons the reply
			q.active = nil
			p.start(q)
		}
	}
}

// message hands an assembled request to the bench and queues its replies.
func (p *BenchPort) message(ch tpChannel, req []byte) {
	for _, r := range p.exchange(ch.key.id, ch.key.ae, req) {
		key := ch.key
		if r.id != ch.resp { // another module's reply (0x7E9): always a single frame
			key = benchKey{r.id, r.ae}
		}
		q := p.tx[key]
		if q == nil {
			q = &tpQueue{ch: ch}
			q.ch.resp, q.ch.key = r.id, key
			p.tx[key] = q
		}
		q.pending = append(q.pending, r.data)
		p.start(q)
	}
}

// exchange runs one request through the bench and records it and its replies.
func (p *BenchPort) exchange(id uint16, ae int, req []byte) []benchReply {
	b := p.bench
	b.events = nil
	note, replies := b.handle(p, id, ae, req)
	if b.observer != nil {
		b.observer.BenchMessage(p.id, BenchMessage{FromTool: true, ID: id, AE: ae, Data: bytes.Clone(req), Note: note})
		for _, e := range b.events {
			b.observer.BenchEvent(p.id, e)
		}
		for _, r := range replies {
			b.observer.BenchMessage(p.id, BenchMessage{ID: r.id, AE: r.ae, Data: bytes.Clone(r.data)})
		}
	}
	b.events = nil
	return replies
}

// start sends queued replies until one needs the tool's flow control.
func (p *BenchPort) start(q *tpQueue) {
	ch, room := q.ch, 7
	if ch.key.ae >= 0 {
		room = 6
	}
	for q.active == nil && len(q.pending) > 0 {
		data := q.pending[0]
		q.pending = q.pending[1:]
		if len(data) <= room {
			p.emit(ch, ch.resp, append([]byte{byte(len(data))}, data...))
			continue
		}
		p.emit(ch, ch.resp, append([]byte{0x10 | byte(len(data)>>8), byte(len(data))}, data[:room-1]...))
		q.active = &tpSend{data: data, off: room - 1, seq: 1}
	}
}

// pump sends consecutive frames up to the tool's block size.
func (p *BenchPort) pump(q *tpQueue) {
	ch, room := q.ch, 7
	if ch.key.ae >= 0 {
		room = 6
	}
	t := q.active
	for t.off < len(t.data) && (t.block == 0 || t.sent < int(t.block)) {
		end := min(t.off+room, len(t.data))
		p.emit(ch, ch.resp, append([]byte{0x20 | t.seq}, t.data[t.off:end]...))
		t.off, t.seq, t.sent = end, (t.seq+1)&15, t.sent+1
	}
	if t.off >= len(t.data) {
		q.active = nil
		p.start(q)
	}
}

// emit queues one frame, with the extended address and zero padding.
func (p *BenchPort) emit(ch tpChannel, id uint16, pci []byte) {
	data := make([]byte, 0, 8)
	if ch.key.ae >= 0 {
		data = append(data, byte(ch.key.ae))
	}
	data = append(data, pci...)
	data = append(data, make([]byte, 8-len(data))...)
	f := Frame{id, data}
	if b := p.bench; b.observer != nil {
		b.observer.BenchFrame(p.id, false, f)
	}
	p.queue = append(p.queue, f)
}

// Receive returns the next frame the bench sent this tool, without waiting.
func (p *BenchPort) Receive(time.Time) (Frame, error) {
	b := p.bench
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(p.queue) == 0 {
		return Frame{}, os.ErrDeadlineExceeded
	}
	f := p.queue[0]
	p.queue = p.queue[1:]
	return f, nil
}

// Request takes a message a J2534 ISO 15765 channel assembled (with its
// extended address byte removed, ae -1 for normal addressing) and returns the
// bench's replies, also assembled.
func (p *BenchPort) Request(id uint16, ae int, req []byte) []BenchMessage {
	b := p.bench
	b.mu.Lock()
	defer b.unlock()
	if p.closed {
		return nil
	}
	var out []BenchMessage
	for _, r := range p.exchange(id, ae, req) {
		out = append(out, BenchMessage{ID: r.id, AE: r.ae, Data: r.data})
	}
	return out
}

// Note records a line about this connection (adapter setup, for example).
func (p *BenchPort) Note(text string) {
	b := p.bench
	b.mu.Lock()
	defer b.mu.Unlock()
	b.event(p.id, text)
}

// Close disconnects the tool.
func (p *BenchPort) Close() error {
	b := p.bench
	b.mu.Lock()
	defer b.unlock()
	if p.closed {
		return nil
	}
	p.closed = true
	b.events = nil
	b.disconnect(p)
	for _, e := range b.events {
		b.event(p.id, e)
	}
	b.events = nil
	return nil
}
