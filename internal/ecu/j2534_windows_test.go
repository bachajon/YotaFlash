package ecu

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"golang.org/x/sys/windows"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"
)

func TestPassThruMessageLayout(t *testing.T) {
	var message passthruMessage
	if unsafe.Sizeof(message) != 4152 || unsafe.Offsetof(message.Data) != 24 {
		t.Fatal("invalid J2534 message layout")
	}
}

func TestPassThruNonblockingBatchAndTimeoutFrames(t *testing.T) {
	l := &j2534DLL{batch: make([]passthruMessage, 32)}
	l.readMessages = func(msgs []passthruMessage, timeout uint32) (uint32, uintptr) {
		if len(msgs) != 32 || timeout != 0 {
			t.Fatal("poll must drain a batch without waiting")
		}
		for i := 0; i < 3; i++ {
			msgs[i].Protocol = passthruCAN
			msgs[i].DataSize = 5
			copy(msgs[i].Data[:], []byte{0, 0, 7, 8, byte(i)})
		}
		return 3, 0x09
	}
	frames, err := l.poll()
	if err != nil || len(frames) != 3 {
		t.Fatalf("%v %v", frames, err)
	}
	for i, f := range frames {
		if f.ID != 0x708 || f.Data[0] != byte(i) {
			t.Fatal(frames)
		}
	}
}

func TestPassThruEmptyTimeoutDoesNotReplayStaleSlot(t *testing.T) {
	l := &j2534DLL{batch: make([]passthruMessage, 32)}
	l.batch[0] = passthruMessage{Protocol: passthruCAN, DataSize: 5}
	l.readMessages = func(msgs []passthruMessage, _ uint32) (uint32, uintptr) { return uint32(len(msgs)), 0x10 }
	frames, err := l.poll()
	if err != nil || len(frames) != 0 {
		t.Fatalf("stale frames %v: %v", frames, err)
	}
}

func TestPassThruDriverOverflowIsVisible(t *testing.T) {
	l := &j2534DLL{batch: make([]passthruMessage, 32)}
	l.readMessages = func([]passthruMessage, uint32) (uint32, uintptr) { return 0, 0x12 }
	if _, err := l.poll(); err == nil || !strings.Contains(err.Error(), "overflow") {
		t.Fatal(err)
	}
}

type testPassThruBackend struct {
	thread      uint32
	wrongThread bool
	polls       int
	closed      bool
	incoming    chan []Frame
}

func (b *testPassThruBackend) check() {
	if windows.GetCurrentThreadId() != b.thread {
		b.wrongThread = true
	}
}
func (b *testPassThruBackend) Send(Frame) error { b.check(); return nil }
func (b *testPassThruBackend) poll() ([]passthruRX, error) {
	b.check()
	b.polls++
	select {
	case f := <-b.incoming:
		var result []passthruRX
		for _, p := range f {
			result = append(result, passthruRX{Frame: p})
		}
		return result, nil
	default:
		return nil, nil
	}
}
func (b *testPassThruBackend) Close() error { b.check(); b.closed = true; return nil }

func TestPassThruWorkerOwnsThreadAndReceivesWhileCallerIdle(t *testing.T) {
	b := &testPassThruBackend{incoming: make(chan []Frame, 1)}
	w, err := startPassThruWorker(func() (passthruBackend, error) { b.thread = windows.GetCurrentThreadId(); return b, nil })
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	b.incoming <- []Frame{{ID: 4, Data: []byte{0x3c}}, {ID: 4, Data: []byte{0}}, {ID: 4, Data: []byte{0x3c}}}
	deadline := time.Now().Add(time.Second)
	for len(w.frames) != 3 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if len(w.frames) != 3 {
		t.Fatal("worker failed to drain while caller idle")
	}
	for _, want := range []byte{0x3c, 0, 0x3c} {
		f, e := w.Receive(deadline)
		if e != nil || f.Data[0] != want {
			t.Fatalf("%v %v", f, e)
		}
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if e := w.Send(Frame{ID: 3, Data: []byte{0x50}}); e != nil {
				t.Error(e)
			}
		}()
	}
	wg.Wait()
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	if b.wrongThread || !b.closed || b.polls == 0 {
		t.Fatalf("worker state %+v", b)
	}
	if err = w.Send(Frame{}); !errors.Is(err, os.ErrClosed) {
		t.Fatal(err)
	}
}

func TestPassThruWorkerCloseWakesReceiver(t *testing.T) {
	b := &testPassThruBackend{incoming: make(chan []Frame)}
	w, err := startPassThruWorker(func() (passthruBackend, error) { b.thread = windows.GetCurrentThreadId(); return b, nil })
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() { _, e := w.Receive(time.Now().Add(time.Hour)); result <- e }()
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err = <-result:
		if !errors.Is(err, os.ErrClosed) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("receiver stuck after close")
	}
}

func TestPassThruHostOverflowEndsSession(t *testing.T) {
	b := &testPassThruBackend{incoming: make(chan []Frame, 1)}
	b.incoming <- make([]Frame, 8193)
	w, err := startPassThruWorker(func() (passthruBackend, error) { b.thread = windows.GetCurrentThreadId(); return b, nil })
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-w.done:
	case <-time.After(time.Second):
		t.Fatal("overflow not detected")
	}
	if err = w.Close(); err == nil || !strings.Contains(err.Error(), "overflow") {
		t.Fatal(err)
	}
}

func TestPassThruProgrammingUsesVerifiedSpacing(t *testing.T) {
	// The programming bus must retain the transport policy through logging /
	// counting wrappers, respect a slower ECU STmin, and allow an explicit
	// measurement override without changing normal programming defaults.
	link := &countingLink{Link: &passthruWorker{}}
	bus := programmingBus{link: link}
	if got := bus.frameInterval(0); got != 5*time.Millisecond {
		t.Fatalf("normal programming spacing = %v", got)
	}
	if got := bus.frameInterval(10 * time.Millisecond); got != 10*time.Millisecond {
		t.Fatalf("ECU STmin was not honored: %v", got)
	}
	bus.frameGap = time.Millisecond
	if got := bus.frameInterval(0); got != time.Millisecond {
		t.Fatalf("explicit measurement spacing = %v", got)
	}
}

// Native replies must survive reused DLL buffers and must not expose START
// or TX indications as application ACKs.
func TestPassThruISOReplyDecoding(t *testing.T) {
	msgs := []passthruMessage{isoMessage(4, []byte{0x3c}), isoMessage(4, []byte{0}), isoMessage(4, []byte{0x3c})}
	extra := isoMessage(4, []byte{0xaa})
	extra.RxStatus = 2
	msgs = append(msgs, extra)
	extra.RxStatus = 9
	msgs = append(msgs, extra)
	frames, err := decodeISOMessages(msgs, uint32(len(msgs)), 9)
	if err != nil || len(frames) != 3 {
		t.Fatalf("%v %v", frames, err)
	}
	msgs[0].Data[4] = 0xff
	if frames[0].Data[0] != 0x3c || frames[1].Data[0] != 0 || frames[2].Data[0] != 0x3c {
		t.Fatal("reply aliasing/order")
	}
	for _, tc := range []struct {
		status   uintptr
		rx, size uint32
	}{{0x12, 0, 5}, {0, 0x10, 5}, {0, 0, 4100}, {0, 0, 4}} {
		msg := isoMessage(4, []byte{0x3c})
		msg.RxStatus = tc.rx
		msg.DataSize = tc.size
		if _, err := decodeISOMessages([]passthruMessage{msg}, 1, tc.status); err == nil {
			t.Fatalf("accepted corrupt reply %+v", tc)
		}
	}
}

func TestPassThruISOMessageLayout(t *testing.T) {
	payload := bytes.Repeat([]byte{0x5a}, 1024)
	m := isoMessage(3, payload)
	if m.Protocol != 6 || m.TxFlags != 0x40 || m.DataSize != 1028 || binary.BigEndian.Uint32(m.Data[:4]) != 3 || !bytes.Equal(m.Data[4:1028], payload) {
		t.Fatal("not a complete ISO15765 payload")
	}
}

type testISOBackend struct {
	testPassThruBackend
	payload []byte
	pdus    []passthruRX
	failure error
}

func (b *testISOBackend) preparePDU(uint16, uint16) error { b.check(); return nil }
func (b *testISOBackend) writePDU(tx, rx uint16, p []byte, timeout time.Duration) error {
	b.check()
	b.payload = bytes.Clone(p)
	if b.failure != nil {
		return b.failure
	}
	b.pdus = append(b.pdus, passthruRX{Frame: Frame{rx, []byte{0x3c}}}, passthruRX{Frame: Frame{rx, bytes.Clone(p)}})
	return nil
}
func (b *testISOBackend) pollPDUs() ([]passthruRX, error) {
	b.check()
	p := b.pdus
	b.pdus = nil
	return p, nil
}

func TestPassThruISONativeWorker(t *testing.T) {
	b := &testISOBackend{}
	w, err := startPassThruWorker(func() (passthruBackend, error) { b.thread = windows.GetCurrentThreadId(); return b, nil })
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	ctx := context.Background()
	payload := bytes.Repeat([]byte{0x56}, 1024)
	if err = w.sendPDU(ctx, 3, 4, payload, time.Second); err != nil {
		t.Fatal(err)
	}
	for _, want := range [][]byte{{0x3c}, payload} {
		got, err := w.receivePDU(ctx, 3, 4, time.Now().Add(time.Second))
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("%x %v", got, err)
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err = w.receivePDU(cancelled, 3, 4, time.Now().Add(time.Second)); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err = w.receivePDU(ctx, 3, 4, time.Now().Add(10*time.Millisecond)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal(err)
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	if b.wrongThread || !bytes.Equal(b.payload, payload) {
		t.Fatal("DLL thread ownership or payload corruption")
	}
}

func TestPassThruISOSendFailureStopsWorker(t *testing.T) {
	want := errors.New("delivery uncertain")
	b := &testISOBackend{failure: want}
	w, err := startPassThruWorker(func() (passthruBackend, error) { b.thread = windows.GetCurrentThreadId(); return b, nil })
	if err != nil {
		t.Fatal(err)
	}
	if err = w.sendPDU(context.Background(), 1, 2, []byte{0}, time.Second); !errors.Is(err, want) {
		t.Fatal(err)
	}
	if err = w.Close(); !errors.Is(err, want) {
		t.Fatal(err)
	}
	if !b.closed || b.wrongThread {
		t.Fatal("backend not closed on its thread")
	}
}

func TestPassThruISOBoundaryPreservesFreshGuardFrames(t *testing.T) {
	for _, stamp := range []uint32{1000, 0xfffffff0} {
		w := &passthruWorker{frames: make(chan passthruRX, 16), done: make(chan struct{})}
		for _, delta := range []int32{-30, -20, -10, 10, 20, 30} {
			w.frames <- passthruRX{Frame: Frame{0x1c4, []byte{1}}, timestamp: stamp + uint32(delta)}
		}
		w.advanceRawBoundary(stamp)
		// The real guard must still reject the three broadcasts AFTER the reply.
		b := programmingBus{ctx: context.Background(), link: w, fast: true}
		err := b.requireQuiet(100 * time.Millisecond)
		if err == nil || !strings.Contains(err.Error(), "running application") {
			t.Fatalf("fresh broadcasts hidden at %x: %v", stamp, err)
		}
	}
}

func TestPassThruISOIgnoresOldRawFramesDeliveredLate(t *testing.T) {
	w := &passthruWorker{frames: make(chan passthruRX, 16), done: make(chan struct{})}
	w.advanceRawBoundary(100)
	for i := uint32(1); i < 5; i++ {
		w.frames <- passthruRX{Frame: Frame{0x1c4, []byte{1}}, timestamp: i}
	}
	w.frames <- passthruRX{Frame: Frame{0x2c7, []byte{2}}, timestamp: 101}
	got, err := w.Receive(time.Now().Add(time.Second))
	if err != nil || got.ID != 0x2c7 {
		t.Fatalf("stale broadcast delivered: %v %v", got, err)
	}
}
