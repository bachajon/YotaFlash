package ecu

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"sync"
	"time"
)

// All vendor calls, including DLL loading and teardown, belong to one OS
// thread. The worker drains RX between sends even when the caller is busy.
// Reference: github.com/roffe/gocan/adapters/j2534 (MIT), reviewed 2026-12-04.
// Timestamps share the adapter's wrapping microsecond clock across channels.
// Keep them until delivery so raw frames preceding a consumed PDU cannot later
// masquerade as post-handoff traffic on the monitor channel.
type passthruRX struct {
	Frame
	timestamp uint32
}

type passthruBackend interface {
	Send(Frame) error
	poll() ([]passthruRX, error)
	Close() error
}

type passthruISOBackend interface {
	preparePDU(uint16, uint16) error
	writePDU(uint16, uint16, []byte, time.Duration) error
	pollPDUs() ([]passthruRX, error)
}

type passthruCall struct {
	native  bool
	tx, rx  uint16
	payload []byte // nil means prepare only
	timeout time.Duration
	frame   Frame
	reply   chan error
}

type passthruWorker struct {
	native      bool // published before ready
	pdus        chan passthruRX
	calls       chan passthruCall
	frames      chan passthruRX
	stop        chan struct{}
	done        chan struct{}
	once        sync.Once
	err         error // published by closing done
	rawBoundary uint32
	boundarySet bool
	rawPending  []passthruRX // operations consuming Link are sequential
}

func startPassThruWorker(open func() (passthruBackend, error)) (*passthruWorker, error) {
	w := &passthruWorker{pdus: make(chan passthruRX, 256), calls: make(chan passthruCall), frames: make(chan passthruRX, 8192), stop: make(chan struct{}), done: make(chan struct{})}
	ready := make(chan error, 1)
	go w.run(open, ready)
	if err := <-ready; err != nil {
		return nil, err
	}
	return w, nil
}

func (w *passthruWorker) run(open func() (passthruBackend, error), ready chan<- error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(w.done)
	backend, err := open()
	if err != nil {
		w.err = err
		ready <- err
		return
	}
	defer func() { w.err = errors.Join(w.err, backend.Close()) }()
	native, ok := backend.(passthruISOBackend)
	w.native = ok
	execute := func(call passthruCall) error {
		var err error
		if call.native {
			if !ok {
				err = fmt.Errorf("adapter ISO-TP unavailable")
			} else if call.payload == nil {
				err = native.preparePDU(call.tx, call.rx)
			} else {
				err = native.writePDU(call.tx, call.rx, call.payload, call.timeout)
			}
		} else {
			err = backend.Send(call.frame)
		}
		call.reply <- err
		return err
	}
	ready <- nil
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	active := time.Now()
	for {
		select {
		case <-w.stop:
			return
		default:
		}
		select {
		case call := <-w.calls:
			err := execute(call)
			if err != nil {
				w.err = err
				return
			}
			active = time.Now()
		default:
		}
		if ok {
			pdus, err := native.pollPDUs()
			if err != nil {
				w.err = err
				return
			}
			for _, p := range pdus {
				select {
				case w.pdus <- p:
				default:
					w.err = fmt.Errorf("J2534 ISO-TP receive queue overflow; payloads lost")
					return
				}
			}
			if len(pdus) > 0 {
				active = time.Now()
			}
		}
		frames, err := backend.poll()
		if err != nil {
			w.err = err
			return
		}
		for _, f := range frames {
			select {
			case w.frames <- f:
			default:
				w.err = fmt.Errorf("J2534 host receive queue overflow; frames lost")
				return
			}
		}
		if len(frames) > 0 {
			active = time.Now()
			continue
		}
		interval := 100 * time.Microsecond
		if time.Since(active) > 100*time.Millisecond {
			interval = 10 * time.Millisecond
		}
		timer.Reset(interval)
		select {
		case <-w.stop:
			return
		case call := <-w.calls:
			err := execute(call)
			if err != nil {
				w.err = err
				return
			}
			active = time.Now()
		case <-timer.C:
		}
	}
}

func (w *passthruWorker) terminalError() error {
	if w.err != nil {
		return w.err
	}
	return os.ErrClosed
}

func (w *passthruWorker) Send(f Frame) error {
	call := passthruCall{frame: f, reply: make(chan error, 1)}
	select {
	case <-w.done:
		return w.terminalError()
	case <-w.stop:
		return os.ErrClosed
	case w.calls <- call:
	}
	select {
	case err := <-call.reply:
		return err
	case <-w.done:
		return w.terminalError()
	}
}

func (w *passthruWorker) obsolete(f passthruRX) bool {
	return w.boundarySet && int32(f.timestamp-w.rawBoundary) <= 0
}

func (w *passthruWorker) advanceRawBoundary(stamp uint32) {
	w.rawBoundary, w.boundarySet = stamp, true
	// Consume only traffic that preceded the native reply, as the raw ISO-TP
	// receiver used to do. Preserve any newer broadcasts for requireQuiet.
	kept := w.rawPending[:0]
	for _, f := range w.rawPending {
		if !w.obsolete(f) {
			kept = append(kept, f)
		}
	}
	w.rawPending = kept
	for {
		select {
		case f := <-w.frames:
			if !w.obsolete(f) {
				w.rawPending = append(w.rawPending, f)
				return
			}
		default:
			return
		}
	}
}

func (w *passthruWorker) Receive(deadline time.Time) (Frame, error) {
	select {
	case <-w.done:
		return Frame{}, w.terminalError()
	default:
	}
	if !time.Now().Before(deadline) {
		return Frame{}, os.ErrDeadlineExceeded
	}
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	for {
		if len(w.rawPending) > 0 {
			f := w.rawPending[0]
			w.rawPending = w.rawPending[1:]
			if !w.obsolete(f) {
				return f.Frame, nil
			}
			continue
		}
		select {
		case <-w.done:
			return Frame{}, w.terminalError()
		case <-timer.C:
			return Frame{}, os.ErrDeadlineExceeded
		case f := <-w.frames:
			if !w.obsolete(f) {
				return f.Frame, nil
			}
		}
	}
}

func (w *passthruWorker) Close() error {
	w.once.Do(func() { close(w.stop) })
	<-w.done
	return w.err
}

func (*passthruWorker) coreArmInterval() time.Duration { return 30 * time.Millisecond }

// Use the spacing exercised by the full 04014 verify over network-backed
// J2534. A dry-run can explicitly override it to measure other spacings.
func (*passthruWorker) frameSpacing() time.Duration { return 5 * time.Millisecond }

func (w *passthruWorker) supportsPDU(tx, rx uint16) bool { return w.native && nativePair(tx, rx) }

func (w *passthruWorker) nativeCall(ctx context.Context, call passthruCall) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	call.native, call.reply = true, make(chan error, 1)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-w.done:
		return w.terminalError()
	case <-w.stop:
		return os.ErrClosed
	case w.calls <- call:
	}
	// Once submitted, await the bounded DLL result. Never report cancellation
	// while a programming payload could still be running on the adapter.
	select {
	case err := <-call.reply:
		return err
	case <-w.done:
		return w.terminalError()
	}
}

func (w *passthruWorker) sendPDU(ctx context.Context, tx, rx uint16, p []byte, timeout time.Duration) error {
	if !w.supportsPDU(tx, rx) || len(p) == 0 || len(p) > 4095 {
		return fmt.Errorf("invalid adapter ISO-TP request")
	}
	return w.nativeCall(ctx, passthruCall{tx: tx, rx: rx, payload: bytes.Clone(p), timeout: timeout})
}

func (w *passthruWorker) receivePDU(ctx context.Context, tx, rx uint16, deadline time.Time) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !time.Now().Before(deadline) {
		return nil, os.ErrDeadlineExceeded
	}
	if err := w.nativeCall(ctx, passthruCall{tx: tx, rx: rx}); err != nil {
		return nil, err
	}
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-w.done:
			return nil, w.terminalError()
		case <-timer.C:
			return nil, os.ErrDeadlineExceeded
		case p := <-w.pdus:
			if p.ID == rx {
				w.advanceRawBoundary(p.timestamp)
				return p.Data, nil
			}
		}
	}
}
