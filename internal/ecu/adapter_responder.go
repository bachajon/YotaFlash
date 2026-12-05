package ecu

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"
)

// An isolated bench tool observes 16-frame windows with 1 ms separation.
// Network simulator clients keep their existing channel settings.
const adapterWindow = 16

func (p *BenchPort) receiveBlock(ch tpChannel) byte {
	if p.adapterPacing && ch.key.id == 1 {
		return adapterWindow
	}
	return ch.block
}

func (p *BenchPort) flowControl(ch tpChannel) []byte {
	var separation byte
	if p.adapterPacing && ch.key.id == 1 {
		separation = 1
	}
	return []byte{0x30, p.receiveBlock(ch), separation}
}

type adapterInput struct {
	source int
	frame  Frame
	at     time.Time
	err    error
}

// ServeAdapter presents a virtual bench on an isolated physical CAN bus.
// It takes ownership of both links. Only primary transmits. An optional
// second SLCAN view of the same bus can supply intact engine receive windows.
func ServeAdapter(ctx context.Context, primary, mirror Link, bench *VirtualBench) error {
	ctx, cancel := context.WithCancel(ctx)
	var readers sync.WaitGroup
	closed := make(chan struct{})
	context.AfterFunc(ctx, func() {
		primary.Close()
		if mirror != nil {
			mirror.Close()
		}
		close(closed)
	})
	defer func() { cancel(); <-closed; readers.Wait() }()
	port := bench.Connect()
	defer port.Close()
	port.adapterPacing = true
	input := make(chan adapterInput, 2048)
	for source, link := range []Link{primary, mirror} {
		if link == nil {
			continue
		}
		readers.Add(1)
		go func() {
			defer readers.Done()
			for ctx.Err() == nil {
				frame, err := link.Receive(time.Now().Add(250 * time.Millisecond))
				if errors.Is(err, os.ErrDeadlineExceeded) {
					continue
				}
				item := adapterInput{source, frame, time.Now(), err}
				select {
				case input <- item:
				case <-ctx.Done():
					return
				}
				if err != nil {
					return
				}
			}
		}()
	}
	windows := windowReceiver{window: adapterWindow}
	responder := adapterReplies{port: port, primary: primary, lastConsecutive: make(map[uint16]time.Time)}
	defer func() {
		port.Note(fmt.Sprintf("Engine flow control: %d replies, longest host delay %s", responder.grants, responder.peak.Round(time.Microsecond)))
		if mirror != nil {
			port.Note(fmt.Sprintf("Complete engine windows from primary/mirror %v; broken sequences %v", windows.used, windows.rejected))
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return nil
		case item := <-input:
			if ctx.Err() != nil {
				return nil
			}
			if item.err != nil {
				return fmt.Errorf("adapter input %d: %w", item.source, item.err)
			}
			switch item.frame.ID {
			case 1, 3, 0x700, 0x701, 0x720, 0x750, 0x7df, 0x7e0, 0x7e1:
			default:
				continue // Includes echoes of the virtual ECU's own responses.
			}
			frames := []Frame{item.frame}
			if mirror != nil {
				var err error
				frames, err = windows.accept(item.source, item.frame)
				if err != nil {
					return err
				}
			}
			for _, frame := range frames {
				if err := responder.reply(ctx, frame, item.at); err != nil {
					return err
				}
			}
		}
	}
}

type adapterReplies struct {
	port            *BenchPort
	primary         Link
	lastConsecutive map[uint16]time.Time
	lastNote        time.Time
	grants          int
	peak            time.Duration
}

func (r *adapterReplies) reply(ctx context.Context, frame Frame, received time.Time) error {
	pci := frame.Data
	if frame.ID == 0x750 && len(pci) > 0 {
		pci = pci[1:]
	}
	var spacing time.Duration
	if len(pci) >= 3 && pci[0] == 0x30 {
		var err error
		spacing, err = separationTime(pci[2])
		if err != nil {
			return err
		}
	}
	if err := r.port.Send(frame); err != nil {
		return err
	}
	for {
		reply, err := r.port.Receive(time.Time{})
		if errors.Is(err, os.ErrDeadlineExceeded) {
			return nil
		}
		if err != nil {
			return err
		}
		payload := reply.Data
		if reply.ID == 0x758 && len(payload) > 0 {
			payload = payload[1:]
		}
		consecutive := len(payload) > 0 && payload[0]>>4 == 2
		if consecutive && spacing > 0 {
			if left := time.Until(r.lastConsecutive[reply.ID].Add(spacing)); left > 0 {
				if err := (programmingBus{ctx: ctx}).pause(left); err != nil {
					return nil
				}
			}
		}
		if err := r.primary.Send(reply); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("sending virtual reply on %03X: %w", reply.ID, err)
		}
		if consecutive {
			r.lastConsecutive[reply.ID] = time.Now()
		}
		if reply.ID == 2 && len(reply.Data) > 0 && reply.Data[0] == 0x30 {
			r.grants++
			delay := time.Since(received)
			r.peak = max(delay, r.peak)
			if delay > 40*time.Millisecond && time.Since(r.lastNote) > time.Second {
				r.lastNote = time.Now()
				r.port.Note(fmt.Sprintf("Engine flow control took %s from frame receipt to adapter send", delay.Round(time.Microsecond)))
			}
		}
	}
}
