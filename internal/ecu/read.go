// Package ecu reads Toyota Denso P5-CAN flash over classic CAN.
package ecu

import (
	"context"
	"fmt"
	"time"
)

type Frame struct {
	ID   uint16
	Data []byte
}

type Link interface {
	Send(Frame) error
	Receive(time.Time) (Frame, error)
	Close() error
}

const requestID = 0x700
const responseID = 0x708

// address is where a request goes, where flow control goes, and where the reply comes from.
type address struct{ tx, flow, rx uint16 }

var (
	toyota = address{requestID, requestID, responseID}
	// The transmission controller answers one diagnostic pair above the engine.
	gearbox = address{0x701, 0x701, 0x709}
	// OBD requests are functional; the engine ECM replies on 0x7E8 and takes
	// flow control on its physical ID 0x7E0.
	obd = address{0x7df, 0x7e0, 0x7e8}
)

// Targets are the modules RequestTo reaches.
var targets = map[string]address{"engine": toyota, "transmission": gearbox, "obd": obd}

// Request sends a short read-only diagnostic request to the engine ECM and
// reassembles its reply.
func Request(ctx context.Context, link Link, payload []byte) ([]byte, error) {
	return RequestTo(ctx, link, "engine", payload)
}

// RequestTo sends a short read-only request to a target: "engine" (0x700),
// "transmission" (0x701), or "obd" (functional 0x7DF). Engine and
// transmission take sessions 01/03, 19, 22, 23 and 3E; OBD takes the
// read-only modes 01, 02, 03, 06, 07, 09 and 0A.
func RequestTo(ctx context.Context, link Link, target string, payload []byte) ([]byte, error) {
	to, ok := targets[target]
	if !ok {
		return nil, fmt.Errorf("unknown target %q", target)
	}
	if len(payload) == 0 || len(payload) > 13 {
		return nil, fmt.Errorf("expected 1–13 diagnostic bytes")
	}
	if target == "obd" {
		switch payload[0] {
		case 0x01, 0x02, 0x03, 0x06, 0x07, 0x09, 0x0a:
		default:
			return nil, fmt.Errorf("OBD mode %02X is not allowed", payload[0])
		}
		return transact(ctx, link, to, payload)
	}
	switch payload[0] {
	case 0x10:
		if len(payload) != 2 || (payload[1] != 1 && payload[1] != 3) {
			return nil, fmt.Errorf("session not allowed")
		}
	case 0x19, 0x22, 0x23, 0x3e:
	default:
		return nil, fmt.Errorf("diagnostic service %02X is not allowed", payload[0])
	}
	return transact(ctx, link, to, payload)
}

// VehicleInfo reads OBD mode 09 vehicle information from the engine ECM
// (02 VIN, 04 calibration ID, 06 CVN) and returns the data after "49 <pid>".
func VehicleInfo(ctx context.Context, link Link, pid byte) ([]byte, error) {
	reply, err := transact(ctx, link, obd, []byte{0x09, pid})
	if err != nil {
		return nil, err
	}
	if len(reply) < 2 || reply[0] != 0x49 || reply[1] != pid {
		return nil, fmt.Errorf("mode 09 %02X refused: % X", pid, reply)
	}
	return reply[2:], nil
}

func transact(ctx context.Context, link Link, to address, payload []byte) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if a := adapterFor(link, to.tx, to.rx); a != nil && to.tx == to.flow {
		if err := a.sendPDU(ctx, to.tx, to.rx, payload, 2*time.Second); err != nil {
			return nil, err
		}
		deadline := time.Now().Add(2 * time.Second)
		for {
			reply, err := a.receivePDU(ctx, to.tx, to.rx, deadline)
			if err != nil {
				return nil, err
			}
			if len(reply) >= 3 && len(payload) > 0 && reply[0] == 0x7f && reply[1] == payload[0] {
				if reply[2] == 0x78 {
					continue
				}
				return reply, nil
			}
			if matches(payload, reply) {
				return reply, nil
			}
		}
	}
	if err := sendRequest(ctx, link, to, payload); err != nil {
		return nil, err
	}
	deadline := time.Now().Add(2 * time.Second)
	var assembled []byte
	var total int
	seq := byte(1)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("response timeout for % X", payload)
		}
		frame, err := link.Receive(deadline)
		if err != nil {
			return nil, err
		}
		d := frame.Data
		if frame.ID != to.rx || len(d) < 2 {
			continue
		}
		switch d[0] >> 4 {
		case 0:
			n := int(d[0] & 15)
			if n == 0 || n > len(d)-1 {
				continue
			}
			reply := d[1 : 1+n]
			if len(reply) >= 3 && reply[0] == 0x7f && reply[1] == payload[0] {
				if reply[2] == 0x78 {
					continue
				}
				return reply, nil
			}
			if matches(payload, reply) {
				return reply, nil
			}
		case 1:
			if len(d) < 3 || !matches(payload, d[2:]) {
				continue
			}
			if len(d) != 8 {
				return nil, fmt.Errorf("invalid ISO-TP first frame size: %d", len(d))
			}
			total = int(d[0]&15)<<8 | int(d[1])
			if total <= 7 {
				return nil, fmt.Errorf("invalid ISO-TP length %d", total)
			}
			assembled = append([]byte(nil), d[2:]...)
			seq = 1
			if err := link.Send(Frame{to.flow, []byte{0x30, 0, 0, 0, 0, 0, 0, 0}}); err != nil {
				return nil, err
			}
		case 2:
			if assembled == nil {
				continue
			}
			if d[0]&15 != seq {
				return nil, fmt.Errorf("ISO-TP sequence mismatch, want %X got %X", seq, d[0]&15)
			}
			if len(d)-1 < min(7, total-len(assembled)) {
				return nil, fmt.Errorf("truncated ISO-TP consecutive frame")
			}
			assembled = append(assembled, d[1:]...)
			if len(assembled) >= total {
				return assembled[:total], nil
			}
			seq = (seq + 1) & 15
		}
	}
}

func sendRequest(ctx context.Context, link Link, to address, payload []byte) error {
	data := make([]byte, 8)
	if len(payload) <= 7 {
		data[0] = byte(len(payload))
		copy(data[1:], payload)
		return link.Send(Frame{to.tx, data})
	}
	data[0], data[1] = 0x10, byte(len(payload))
	copy(data[2:], payload[:6])
	if err := link.Send(Frame{to.tx, data}); err != nil {
		return err
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return err
		}
		frame, err := link.Receive(deadline)
		if err != nil {
			return err
		}
		d := frame.Data
		if frame.ID != to.rx || len(d) < 3 || d[0]>>4 != 3 {
			continue
		}
		switch d[0] & 15 {
		case 0:
			switch sep := d[2]; {
			case sep <= 0x7f:
				time.Sleep(time.Duration(sep) * time.Millisecond)
			case sep >= 0xf1 && sep <= 0xf9:
				time.Sleep(time.Duration(sep-0xf0) * 100 * time.Microsecond)
			}
			next := make([]byte, 8)
			next[0] = 0x21
			copy(next[1:], payload[6:])
			return link.Send(Frame{to.tx, next})
		case 1:
			continue
		default:
			return fmt.Errorf("ECU refused ISO-TP flow control: % X", d)
		}
	}
	return fmt.Errorf("ISO-TP flow control timeout")
}

func matches(req, reply []byte) bool {
	if len(reply) == 0 || reply[0] != req[0]+0x40 {
		return false
	}
	switch req[0] {
	case 0x22:
		return len(req) >= 3 && len(reply) >= 3 && reply[1] == req[1] && reply[2] == req[2]
	case 0x01, 0x02, 0x06, 0x09, 0x10, 0x19, 0x3e: // the PID, sub-function or session is echoed
		return len(req) >= 2 && len(reply) >= 2 && reply[1] == req[1]&0x7f
	default:
		return true
	}
}

func Dump(ctx context.Context, link Link, start, end int, progress func(int, int, float64)) ([]byte, error) {
	return DumpBlocks(ctx, link, start, end, 250, progress)
}

func DumpBlocks(ctx context.Context, link Link, start, end, block int, progress func(int, int, float64)) ([]byte, error) {
	return DumpModule(ctx, link, Engine, start, end, block, progress)
}

// DumpModule reads a module's flash, the engine's on 0x700 or the
// transmission controller's on 0x701, with 23 15 01 in the extended session.
func DumpModule(ctx context.Context, link Link, m Module, start, end, block int, progress func(int, int, float64)) ([]byte, error) {
	if block < 1 || block > 250 {
		return nil, fmt.Errorf("read block size must be 1–250 bytes")
	}
	if start < 0 || end <= start || end > 0x200000 {
		return nil, fmt.Errorf("invalid flash range")
	}
	request := func(ctx context.Context, payload []byte) ([]byte, error) {
		return RequestTo(ctx, link, m.Name, payload)
	}
	reply, err := request(ctx, []byte{0x10, 3})
	if err != nil {
		return nil, fmt.Errorf("enter extended session: %w", err)
	}
	if !matches([]byte{0x10, 3}, reply) {
		return nil, fmt.Errorf("extended session refused: % X", reply)
	}
	defer request(context.Background(), []byte{0x10, 1})
	image := make([]byte, end-start)
	began := time.Now()
	for off := start; off < end; {
		size := min(block, end-off)
		req := []byte{0x23, 0x15, 1, byte(off >> 24), byte(off >> 16), byte(off >> 8), byte(off), byte(size)}
		var last error
		for attempt := 0; attempt < 6; attempt++ {
			reply, last = request(ctx, req)
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if last != nil {
				continue
			}
			if len(reply) >= 3 && reply[0] == 0x7f && reply[2] == 0x7f {
				// The ECU dropped back to its default session: its S3 timer
				// ran out while the link stalled. Enter the extended session
				// again and ask for the block once more.
				last = fmt.Errorf("the ECU left its extended session")
				if again, err := request(ctx, []byte{0x10, 3}); err != nil || !matches([]byte{0x10, 3}, again) {
					last = fmt.Errorf("the ECU left its extended session and did not enter it again: % X %v", again, err)
				}
				continue
			}
			if reply[0] == 0x7f {
				return nil, fmt.Errorf("read at 0x%06X refused: % X", off, reply)
			}
			if len(reply) != size+1 {
				last = fmt.Errorf("short or oversized reply: %d bytes", len(reply)-1)
				continue
			}
			copy(image[off-start:], reply[1:])
			break
		}
		if last != nil {
			return nil, fmt.Errorf("read at 0x%06X: %w", off, last)
		}
		off += size
		done := off - start
		if progress != nil { // after every block; callers throttle display
			progress(done, end-start, float64(done)/1024/time.Since(began).Seconds())
		}
	}
	return image, nil
}
