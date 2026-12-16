package ecu

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/bachajon/YotaFlash/internal/firmware"
	"github.com/bachajon/YotaFlash/internal/stockcuw"
)

const engineSize = 0x200000 // original 2 MiB bench fixture; writer geometry comes from the target

func supportedEngineSize(size int) bool { return Engine.Sized(size) }

// validateMemory checks the inclusive native memory range. The trailer is kept
// byte-exact in the journal; bit 7 of its middle byte selects transformed ZV.
func validateMemory(info []byte, size int) error {
	if !supportedFlashSize(size) || len(info) != 9 ||
		info[0] != 0 || info[1] != 0 || info[2] != 0 ||
		int(info[3])<<16|int(info[4])<<8|int(info[5]) != size-1 {
		return fmt.Errorf("unsupported loader memory profile for %#x bytes: % X", size, info)
	}
	return nil
}

var errApplicationRunning = errors.New("running application detected")

var benchMemory = []byte{0, 0, 0, 0x1f, 0xff, 0xff, 4, 0x97, 1}

// ProgramOptions controls an optional full transport check before the first erase.
// Preverify permits a complete comparison's content mismatch, never a transfer error.
type ProgramOptions struct {
	Preverify bool
	// Detailed records one native 4 KiB comparison at a time. It is intended
	// for a standalone dry run's visual report; normal writes and their
	// preflight checks should leave this false because the extra round trips
	// are deliberately slower.
	Detailed bool
	// Session is populated by VerifyAll inside confirm, before the user's write
	// approval. A supplied session must be valid; an empty one never skips arm.
	// Recovery ignores Session and always follows its existing boot checks.
	Session *VerifySession
	// StockLookup overrides authenticated stock lookup when installed memory reads
	// are explicitly blocked. Nil uses stockcuw.Lookup.
	StockLookup stockcuw.Resolver
}

func preverifyEnabled(options []ProgramOptions) bool {
	return len(options) > 0 && options[0].Preverify
}

func verifySession(options []ProgramOptions) *VerifySession {
	if len(options) == 0 {
		return nil
	}
	return options[0].Session
}

func stockLookup(options []ProgramOptions) stockcuw.Resolver {
	if len(options) > 0 {
		return options[0].StockLookup
	}
	return nil
}

var errVerifyMismatch = errors.New("verify content mismatch (status 02)")

type programmingBus struct {
	stockLookup stockcuw.Resolver
	preverify   bool
	session     *VerifySession
	ctx         context.Context
	link        Link
	// module is the core being programmed; the zero value is the engine.
	module Module
	// Fast timing is only used with the in-process simulator.
	fast bool
	// programmed, if set, reports image bytes programmed as each flash page commits.
	programmed func(done, total int)
	// notify, if set, receives notes outside the journal phases, such as
	// "security_delay" while the arm waits out a core's power-up lockout.
	notify func(string)
	// frameGap, if set, replaces the link's spacing of consecutive frames
	// the receiver's flow control allows back to back.
	frameGap time.Duration
}

// defaultFrameGap spaces consecutive frames when the receiver's flow control
// (STmin 0) allows them back to back, as the native loaders' does, on a link
// without a measured spacing (for example TCP SLCAN). Each frame is due at a fixed
// time from the first, so timer overshoot does not add up.
const defaultFrameGap = time.Millisecond

// serialFrameGap is the spacing over WiCAN's USB SLCAN: Techstream's rate on
// the bus, 20% slower than the 250 µs a full 2 MiB verify pass streamed at
// without a lost frame (T-0022-20 engine, 04B33, 2026-11-26).
const serialFrameGap = 300 * time.Microsecond

// maxFrameLag is how far sending may fall behind schedule (a stalled
// adapter or process) before the schedule restarts instead of catching up
// with a burst. WiCAN's SLCAN drops a frame its 100-frame TX queue cannot take.
const maxFrameLag = 5 * time.Millisecond

// framePollInterval bounds how long a real link may block while still giving
// the programming context a chance to cancel.  The in-process adapter test
// uses a pipe behind a simulated link; under the race detector a busy runner
// can legitimately take longer than the old 200 ms slice to schedule the
// responder.  The operation's own deadline remains authoritative.
const framePollInterval = time.Second

// frameInterval is the spacing of consecutive frames for a flow control's STmin.
func (b programmingBus) frameInterval(stmin time.Duration) time.Duration {
	gap := b.frameGap
	if gap <= 0 {
		gap = linkFrameGap(b.link)
	}
	if gap <= 0 {
		gap = defaultFrameGap
	}
	return max(gap, stmin)
}

// linkFrameGap is the frame spacing the innermost link chose, or 0.
func linkFrameGap(link Link) time.Duration {
	for {
		if spaced, ok := link.(interface{ frameSpacing() time.Duration }); ok {
			return spaced.frameSpacing()
		}
		wrapper, ok := link.(interface{ Unwrap() Link })
		if !ok {
			return 0
		}
		link = wrapper.Unwrap()
	}
}

// waitUntil sleeps until due when that is at least a millisecond away; nearer
// frames go out at once, so the average spacing holds below the timer's
// resolution.
func (b programmingBus) waitUntil(due time.Time) error {
	if b.fast {
		return b.ctx.Err()
	}
	if ahead := time.Until(due); ahead >= time.Millisecond {
		return b.pause(ahead)
	}
	return b.ctx.Err()
}

// armInterval is measured between the starts of successive core requests.
// Drivers without a measured interval use the normal post-reply delay.
func armInterval(link Link) time.Duration {
	for {
		if timed, ok := link.(interface{ coreArmInterval() time.Duration }); ok {
			return timed.coreArmInterval()
		}
		wrapper, ok := link.(interface{ Unwrap() Link })
		if !ok {
			return 0
		}
		link = wrapper.Unwrap()
	}
}

// securityRetries is how many times, a second apart, the arm asks again for a
// seed refused with 7F 27 37 (required time delay not expired): the lockout a
// core keeps for some seconds after power-up.
const securityRetries = 10

func (b programmingBus) pause(d time.Duration) error {
	if b.fast {
		return b.ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-b.ctx.Done():
		return b.ctx.Err()
	}
}

// core is the module being programmed.
func (b programmingBus) core() Module {
	if b.module.Name == "" {
		return Engine
	}
	return b.module
}

func (b programmingBus) send(id uint16, prefix, payload []byte) error {
	if err := b.ctx.Err(); err != nil {
		return err
	}
	data := [8]byte{0xaa, 0xaa, 0xaa, 0xaa, 0xaa, 0xaa, 0xaa, 0xaa}
	copy(data[:], prefix)
	copy(data[len(prefix):], payload)
	return b.link.Send(Frame{id, data[:]})
}

func (b programmingBus) frame(deadline time.Time) (Frame, error) {
	for {
		if err := b.ctx.Err(); err != nil {
			return Frame{}, err
		}
		if !time.Now().Before(deadline) {
			return Frame{}, os.ErrDeadlineExceeded
		}
		f, err := b.link.Receive(minDeadline(deadline, time.Now().Add(framePollInterval)))
		if err == nil {
			return f, nil
		}
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			return Frame{}, err
		}
		if b.fast {
			return Frame{}, err
		}
	}
}

func minDeadline(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func separationTime(value byte) (time.Duration, error) {
	switch {
	case value <= 0x7f:
		return time.Duration(value) * time.Millisecond, nil
	case value >= 0xf1 && value <= 0xf9:
		return time.Duration(value-0xf0) * 100 * time.Microsecond, nil
	default:
		return 0, fmt.Errorf("invalid STmin %02X", value)
	}
}

func (b programmingBus) sendPDU(tx, rx uint16, p []byte, timeout time.Duration) error {
	if a := adapterFor(b.link, tx, rx); a != nil {
		return a.sendPDU(b.ctx, tx, rx, p, timeout)
	}
	if len(p) <= 7 {
		return b.send(tx, []byte{byte(len(p))}, p)
	}
	if len(p) > 4095 {
		return fmt.Errorf("oversized ISO-TP request")
	}
	if err := b.send(tx, []byte{0x10 | byte(len(p)>>8), byte(len(p))}, p[:6]); err != nil {
		return err
	}
	for offset, seq := 6, byte(1); offset < len(p); {
		deadline := time.Now().Add(timeout)
		var block int
		var gap time.Duration
		for {
			frame, err := b.frame(deadline)
			if err != nil {
				return fmt.Errorf("ISO-TP flow control: %w", err)
			}
			d := frame.Data
			if frame.ID != rx || len(d) < 3 || d[0]>>4 != 3 {
				continue
			}
			if d[0] == 0x31 {
				continue
			}
			if d[0] != 0x30 {
				return fmt.Errorf("flow control refused: % X", d)
			}
			block = int(d[1])
			gap, err = separationTime(d[2])
			if err != nil {
				return err
			}
			break
		}
		interval := b.frameInterval(gap)
		due := time.Now()
		for sent := 0; offset < len(p) && (block == 0 || sent < block); sent++ {
			switch {
			case sent == 0:
			case gap > 0: // a receiver that sets STmin gets it between every two frames
				if err := b.pause(interval); err != nil {
					return err
				}
			default:
				due = due.Add(interval)
				if time.Since(due) > maxFrameLag {
					due = time.Now()
				}
				if err := b.waitUntil(due); err != nil {
					return err
				}
			}
			end := min(offset+7, len(p))
			if err := b.send(tx, []byte{0x20 | seq}, p[offset:end]); err != nil {
				return err
			}
			offset, seq = end, (seq+1)&15
		}
	}
	return nil
}

func (b programmingBus) receivePDU(tx, rx uint16, deadline time.Time) ([]byte, error) {
	if a := adapterFor(b.link, tx, rx); a != nil {
		return a.receivePDU(b.ctx, tx, rx, deadline)
	}
	for {
		f, err := b.frame(deadline)
		if err != nil {
			return nil, err
		}
		d := f.Data
		if f.ID != rx || len(d) < 2 {
			continue
		}
		switch d[0] >> 4 {
		case 0:
			n := int(d[0] & 15)
			if n >= 1 && n <= min(7, len(d)-1) {
				return d[1 : 1+n], nil
			}
		case 1:
			n := int(d[0]&15)<<8 | int(d[1])
			if len(d) != 8 || n <= 7 {
				return nil, fmt.Errorf("invalid ISO-TP first frame")
			}
			p := bytes.Clone(d[2:])
			if err := b.send(tx, []byte{0x30, 0, 0}, nil); err != nil {
				return nil, err
			}
			for seq := byte(1); len(p) < n; {
				cf, err := b.frame(deadline)
				if err != nil {
					return nil, err
				}
				if cf.ID != rx {
					continue
				}
				if len(cf.Data) < 1+min(7, n-len(p)) || cf.Data[0] != 0x20|seq {
					return nil, fmt.Errorf("invalid ISO-TP consecutive frame")
				}
				p = append(p, cf.Data[1:]...)
				seq = (seq + 1) & 15
			}
			return p[:n], nil
		}
	}
}

func (b programmingBus) diagnostic(tx uint16, p []byte, timeout time.Duration) ([]byte, error) {
	if err := b.sendPDU(tx, tx+8, p, timeout); err != nil {
		return nil, err
	}
	deadline := time.Now().Add(timeout)
	for {
		r, err := b.receivePDU(tx, tx+8, deadline)
		if err != nil {
			return nil, err
		}
		if matches(p, r) && (p[0] != 0x27 || len(r) >= 2 && r[1] == p[1]) {
			return r, nil
		}
		if len(r) >= 3 && r[0] == 0x7f && r[1] == p[0] && r[2] != 0x78 {
			return nil, &refusedError{bytes.Clone(p), bytes.Clone(r)}
		}
	}
}

// refusedError is a negative diagnostic reply: the core runs and said no.
type refusedError struct{ request, reply []byte }

func (e *refusedError) Error() string {
	return fmt.Sprintf("diagnostic % X refused: % X", e.request, e.reply)
}

func (b programmingBus) arm() error {
	return b.prepareLoaders(false)
}

// prepareLoaders also handles recovery with one or both applications dead.
// PCMFlash recovery authenticates the gateway, unlocks/arms responding cores,
// and enters an already-running target loader directly. Only session silence
// is optional in recovery; explicit refusals and transport failures still stop.
func (b programmingBus) prepareLoaders(recover bool) error {
	if err := b.prepareIgnition(); err != nil {
		return err
	}
	if err := b.prepareGateway(); err != nil {
		return err
	}
	// A normal write requires the engine and target application. Recovery can
	// start with either already in its native loader, but prepares healthy peers.
	var active []uint16
	for _, id := range []uint16{0x701, 0x700} {
		if _, err := b.diagnostic(id, []byte{0x10, 2}, 1500*time.Millisecond); err == nil {
			active = append(active, id)
		} else if !errors.Is(err, os.ErrDeadlineExceeded) || !recover && (id == 0x700 || id == b.core().diag.tx) {
			return fmt.Errorf("0x%03X programming session: %w", id, err)
		}
	}
	for _, id := range active {
		seed, err := b.seed(id, active)
		if err != nil {
			return err
		}
		if len(seed) != 6 {
			return fmt.Errorf("unexpected security seed length")
		}
		if err = b.pause(480 * time.Millisecond); err != nil {
			return err
		}
		if _, err = b.diagnostic(id, []byte{0x27, 2, seed[2], seed[3] ^ 0x60, seed[4] ^ 0x60, seed[5]}, 1500*time.Millisecond); err != nil {
			return err
		}
	}
	for i := 0; i < 3; i++ {
		if err := b.send(0x720, []byte{2}, []byte{0xa0, 0x27}); err != nil {
			return err
		}
		delay := 210 * time.Millisecond
		if i == 2 {
			delay = 240 * time.Millisecond
		}
		if err := b.pause(delay); err != nil {
			return err
		}
	}
	interval := armInterval(b.link)
	for i, id := range active {
		started := time.Now()
		// The application can halt before issuing a positive reply.
		if _, err := b.diagnostic(id, []byte{0x31, 1, 0x10, 3}, 300*time.Millisecond); err != nil && !errors.Is(err, os.ErrDeadlineExceeded) {
			return err
		}
		delay := 40 * time.Millisecond
		if i+1 < len(active) && interval > 0 {
			delay = max(0, interval-time.Since(started))
		}
		if err := b.pause(delay); err != nil {
			return err
		}
	}
	return b.requireQuiet(1200 * time.Millisecond)
}

// seed requests core id's SecurityAccess seed. A core still in its power-up
// lockout answers 7F 27 37; it is asked again every second, up to
// securityRetries times, with every active core's programming session renewed
// (10 02) so none times out meanwhile. A seed request is not a key attempt.
func (b programmingBus) seed(id uint16, active []uint16) ([]byte, error) {
	for attempt := 0; ; attempt++ {
		seed, err := b.diagnostic(id, []byte{0x27, 1}, 1500*time.Millisecond)
		var refused *refusedError
		if !errors.As(err, &refused) || len(refused.reply) < 3 || refused.reply[2] != 0x37 || attempt == securityRetries {
			return seed, err
		}
		if attempt == 0 && b.notify != nil {
			b.notify("security_delay")
		}
		if err := b.pause(time.Second); err != nil {
			return nil, err
		}
		for _, core := range active {
			if _, err := b.diagnostic(core, []byte{0x10, 2}, 1500*time.Millisecond); err != nil {
				return nil, err
			}
		}
	}
}

// applicationFrames is how many 0x1C4 frames mean the engine application
// runs. It broadcasts one every 24 ms; a successful arm can still let one more
// out (Techstream's T-0034-18 capture: one frame 3 ms after the arm's reply,
// then silence for the whole flash), so a single frame proves nothing.
const applicationFrames = 3

// requireQuiet watches the bus through window and reports errApplicationRunning
// once the engine application's 0x1C4 broadcast keeps coming.
func (b programmingBus) requireQuiet(window time.Duration) error {
	deadline := time.Now().Add(window)
	seen := 0
	for {
		f, err := b.frame(deadline)
		if errors.Is(err, os.ErrDeadlineExceeded) {
			return b.ctx.Err()
		}
		if err != nil {
			return err
		}
		if f.ID == 0x1c4 {
			if seen++; seen == applicationFrames {
				return errApplicationRunning
			}
		}
	}
}

func (b programmingBus) native(timeout time.Duration) ([]byte, error) {
	return b.receivePDU(b.core().tx, b.core().rx, time.Now().Add(timeout))
}

// nativeSend sends a loader request to the core being programmed.
func (b programmingBus) nativeSend(p []byte, timeout time.Duration) error {
	return b.sendPDU(b.core().tx, b.core().rx, p, timeout)
}

func (b programmingBus) ack(timeout time.Duration) error {
	p, err := b.native(timeout)
	if err != nil {
		return err
	}
	if !bytes.Equal(p, []byte{0x3c}) {
		return fmt.Errorf("expected loader ACK, got % X", p)
	}
	return nil
}

func (b programmingBus) command(p []byte, timeout time.Duration) error {
	if err := b.nativeSend(p, timeout); err != nil {
		return err
	}
	return b.ack(timeout)
}

// loginWith tries each password in turn; a loader that does not acknowledge
// one gets the next.
func (b programmingBus) loginWith(passwords [][]byte, allowed []string) error {
	var err error
	for _, password := range passwords {
		if err = b.login(password, allowed); err == nil || !errors.Is(err, os.ErrDeadlineExceeded) {
			return err
		}
	}
	return err
}

// login sends the native login with a calibration password and requires one of
// the allowed loader identities ("" accepts a blank loader's).
func (b programmingBus) login(password []byte, allowed []string) error {
	for _, p := range [][]byte{{0}, {0}, b.core().setup, b.core().kind, password} {
		if err := b.nativeSend(p, time.Second); err != nil {
			return err
		}
		if err := b.pause(12 * time.Millisecond); err != nil {
			return err
		}
	}
	if err := b.ack(time.Second); err != nil {
		return fmt.Errorf("loader login: %w", err)
	}
	deadline := time.Now().Add(time.Second)
	for {
		id, err := b.receivePDU(b.core().tx, b.core().rx, deadline)
		if err != nil {
			return fmt.Errorf("loader identity: %w", err)
		}
		if bytes.Equal(id, []byte{0x3c}) {
			continue
		}
		stripped := string(bytes.Trim(id, " \x00"))
		if slices.Contains(allowed, stripped) && (stripped != "" || len(id) == 16) {
			return nil
		}
		return fmt.Errorf("unexpected loader identity %q", id)
	}
}

func (b programmingBus) memory(size int) ([]byte, error) {
	for _, cmd := range []byte{0x3c, 5, 0x75} {
		if err := b.nativeSend([]byte{cmd}, time.Second); err != nil {
			return nil, err
		}
		if _, err := b.native(400 * time.Millisecond); err != nil && !errors.Is(err, os.ErrDeadlineExceeded) {
			return nil, err
		}
		if err := b.pause(10 * time.Millisecond); err != nil {
			return nil, err
		}
	}
	return b.memoryInfo(size)
}

// report gives programmed the image bytes done after each committed piece:
// whole pages before record i, plus its share of the piece just sent.
func (b programmingBus) report(record, sent, size, records int) {
	if b.programmed != nil {
		b.programmed(record*firmware.PageSize+firmware.PageSize*sent/size, records*firmware.PageSize)
	}
}

// memoryInfo checks the target geometry before any erase and returns the format trailer.
func (b programmingBus) memoryInfo(size int) ([]byte, error) {
	return b.rawMemoryInfo(func(info []byte) error { return validateMemory(info, size) })
}

// rawMemoryInfo is GetMemoryInfo (76): 3C, the 9-byte map, 3C. check, if set,
// judges the map before the closing acknowledgment is read.
func (b programmingBus) rawMemoryInfo(check func([]byte) error) ([]byte, error) {
	if err := b.command([]byte{0x76}, time.Second); err != nil {
		return nil, err
	}
	info, err := b.native(time.Second)
	if err != nil {
		return nil, err
	}
	if check != nil {
		if err := check(info); err != nil {
			return nil, err
		}
	}
	if err := b.ack(time.Second); err != nil {
		return nil, err
	}
	return bytes.Clone(info), nil
}

func (b programmingBus) commit() error {
	return b.status(0x40)
}

// status polls the loader (50) until it reports done (00). busy is the code it
// returns while still working: 40 after a write, 20 during a verify pass.
func (b programmingBus) status(busy byte) error {
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if err := b.command([]byte{0x50}, 2*time.Second); err != nil {
			return err
		}
		status, err := b.native(2 * time.Second)
		if err != nil {
			return err
		}
		mismatch := len(status) == 1 && busy == 0x20 && status[0] == 0x02
		if len(status) != 1 || status[0] != 0 && status[0] != busy && !mismatch {
			return fmt.Errorf("invalid %s status: % X", map[byte]string{0x40: "commit", 0x20: "verify"}[busy], status)
		}
		if err := b.ack(2 * time.Second); err != nil {
			return err
		}
		if mismatch {
			return errVerifyMismatch
		}
		if status[0] == 0 {
			return nil
		}
		if err := b.pause(20 * time.Millisecond); err != nil {
			return err
		}
	}
	return fmt.Errorf("loader %s stayed busy", map[byte]string{0x40: "commit", 0x20: "verify"}[busy])
}

func (b programmingBus) write(plan firmware.Plan, header []byte, records [][]byte, phase func(string) error) error {
	if err := b.command([]byte{5}, 5*time.Second); err != nil {
		return err
	}
	last := len(records) - 1
	for _, region := range []struct {
		name    string
		first   []byte
		records [][]byte
	}{{"header", []byte{byte(last >> 8), byte(last)}, [][]byte{header}}, {"flash", []byte{0, 0}, records}} {
		if err := phase(region.name + "_started"); err != nil {
			return err
		}
		erase := []byte{0x42, region.first[0], region.first[1], byte(last >> 8), byte(last), 0xff}
		if err := b.command(erase, 15*time.Second); err != nil {
			return fmt.Errorf("%s erase: %w", region.name, err)
		}
		for i, record := range region.records {
			for start := 0; start < len(record); start += 1024 {
				end := min(start+1024, len(record))
				if err := b.command(record[start:end], 5*time.Second); err != nil {
					return fmt.Errorf("%s page %d transfer: %w", region.name, i, err)
				}
				if err := b.commit(); err != nil {
					return fmt.Errorf("%s page %d commit: %w", region.name, i, err)
				}
				if region.name == "flash" {
					b.report(i, end, len(record), len(records))
				}
			}
		}
		if err := phase(region.name + "_committed"); err != nil {
			return err
		}
	}
	if err := phase("finalizing"); err != nil {
		return err
	}
	return b.command(plan.Finalizer[:], 15*time.Second)
}
