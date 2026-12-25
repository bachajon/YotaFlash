package ecu

import (
	"bytes"
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

type presenceLink struct {
	sent, replies []Frame
	sendError     error
	onSend        func()
}

func (l *presenceLink) Send(f Frame) error {
	l.sent = append(l.sent, f)
	if l.onSend != nil {
		l.onSend()
	}
	return l.sendError
}
func (l *presenceLink) Receive(time.Time) (Frame, error) {
	if len(l.replies) == 0 {
		return Frame{}, os.ErrDeadlineExceeded
	}
	f := l.replies[0]
	l.replies = l.replies[1:]
	return f, nil
}
func (*presenceLink) Close() error { return nil }

func TestTesterPresentFramesAndResponseCorrelation(t *testing.T) {
	ae := byte(0x5f)
	for _, tc := range []struct {
		name        string
		route       PresenceRoute
		subfunction bool
		request     []byte
		replies     []Frame
		want        []byte
	}{
		{"normal legacy", PresenceRoute{0x7d0, 0x7d8, nil}, false, []byte{1, 0x3e, 0, 0, 0, 0, 0, 0},
			[]Frame{{0x708, []byte{1, 0x7e}}, {0x7d8, []byte{2, 0x61, 0}}, {0x7d8, []byte{1, 0x7e}}}, []byte{0x7e}},
		{"normal P5", PresenceRoute{0x700, 0x708, nil}, true, []byte{2, 0x3e, 0, 0, 0, 0, 0, 0},
			[]Frame{{0x708, []byte{2, 0x7e, 0}}}, []byte{0x7e, 0}},
		{"extended", PresenceRoute{0x750, 0x758, &ae}, false, []byte{0x5f, 1, 0x3e, 0, 0, 0, 0, 0},
			[]Frame{{0x758, []byte{0xe9, 1, 0x7e}}, {0x758, []byte{0x5f, 1, 0x7e}}}, []byte{0x7e}},
		{"negative", PresenceRoute{0x700, 0x708, nil}, true, []byte{2, 0x3e, 0, 0, 0, 0, 0, 0},
			[]Frame{{0x708, []byte{3, 0x7f, 0x3e, 0x11}}}, []byte{0x7f, 0x3e, 0x11}},
		{"pending then positive", PresenceRoute{0x700, 0x708, nil}, true, []byte{2, 0x3e, 0, 0, 0, 0, 0, 0},
			[]Frame{{0x708, []byte{3, 0x7f, 0x3e, 0x78}}, {0x708, []byte{2, 0x7e, 0}}}, []byte{0x7e, 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := &presenceLink{replies: tc.replies}
			got, err := TesterPresent(context.Background(), l, tc.route, tc.subfunction)
			if err != nil || !bytes.Equal(got, tc.want) || len(l.sent) != 1 || l.sent[0].ID != tc.route.RequestID || !bytes.Equal(l.sent[0].Data, tc.request) {
				t.Fatalf("reply % X err %v sent %+v", got, err, l.sent)
			}
		})
	}
}

func TestTesterPresentTimeoutPendingAndCancellation(t *testing.T) {
	for _, pending := range []bool{false, true} {
		l := &presenceLink{}
		if pending {
			l.replies = []Frame{{0x708, []byte{3, 0x7f, 0x3e, 0x78}}}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Millisecond)
		got, err := TesterPresent(ctx, l, PresenceRoute{0x700, 0x708, nil}, true)
		cancel()
		if pending && (err != nil || !bytes.Equal(got, []byte{0x7f, 0x3e, 0x78})) || !pending && !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("pending %v reply % X err %v", pending, got, err)
		}
		if len(l.sent) != 1 {
			t.Fatal("probe retried")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	l := &presenceLink{onSend: cancel}
	_, err := TesterPresent(ctx, l, PresenceRoute{0x700, 0x708, nil}, true)
	if !errors.Is(err, context.Canceled) || len(l.sent) != 1 {
		t.Fatal(err)
	}
	_, err = TesterPresent(ctx, l, PresenceRoute{0x700, 0x708, nil}, true)
	if !errors.Is(err, context.Canceled) || len(l.sent) != 1 {
		t.Fatal("sent after cancellation")
	}
}

func TestTesterPresentRejectsMalformedFramesAndRoutes(t *testing.T) {
	for _, data := range [][]byte{{}, {0}, {8, 0x7e}, {2, 0x7e}, {0x10, 8, 0x7e}, {1, 0x7e, 0, 0, 0, 0, 0, 0, 0}} {
		l := &presenceLink{replies: []Frame{{0x708, data}}}
		if _, err := TesterPresent(context.Background(), l, PresenceRoute{0x700, 0x708, nil}, true); err == nil {
			t.Fatalf("accepted % X", data)
		}
	}
	l := &presenceLink{}
	if _, err := TesterPresent(context.Background(), l, PresenceRoute{0x7df, 0x7e8, nil}, true); err == nil || len(l.sent) != 0 {
		t.Fatal("functional route accepted")
	}
}

type presenceAdapter struct {
	presenceLink
	pdus int
}

func (*presenceAdapter) supportsPDU(tx, rx uint16) bool { return tx == 0x700 && rx == 0x708 }
func (a *presenceAdapter) sendPDU(_ context.Context, _, _ uint16, p []byte, _ time.Duration) error {
	a.pdus++
	if !bytes.Equal(p, []byte{0x3e, 0}) {
		return errors.New("wrong adapter request")
	}
	return a.sendError
}
func (*presenceAdapter) receivePDU(context.Context, uint16, uint16, time.Time) ([]byte, error) {
	return []byte{0x7e, 0}, nil
}

func TestTesterPresentAdapterOwnershipAndLogging(t *testing.T) {
	a := &presenceAdapter{}
	tap := &observingLink{Link: a}
	if _, err := TesterPresent(context.Background(), tap, PresenceRoute{0x700, 0x708, nil}, true); err != nil {
		t.Fatal(err)
	}
	if a.pdus != 1 || len(a.sent) != 0 || len(tap.messages) != 2 {
		t.Fatal("lost adapter ownership or observer messages")
	}
	a.sendError = errors.New("adapter failed")
	if _, err := TesterPresent(context.Background(), a, PresenceRoute{0x700, 0x708, nil}, true); !errors.Is(err, a.sendError) || len(a.sent) != 0 {
		t.Fatal("raw fallback after uncertain delivery")
	}
}

func TestTesterPresentAgainstVirtualECU(t *testing.T) {
	v := NewVirtual(VirtualImage(8192))
	r, err := TesterPresent(context.Background(), v, PresenceRoute{0x700, 0x708, nil}, true)
	if err != nil || !bytes.Equal(r, []byte{0x7e, 0}) {
		t.Fatalf("virtual reply % X: %v", r, err)
	}
}

func TestTesterPresentUnmodelledVirtualRouteIsSilent(t *testing.T) {
	v := NewVirtual(VirtualImage(8192))
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Millisecond)
	defer cancel()
	if _, err := TesterPresent(ctx, v, PresenceRoute{0x790, 0x798, nil}, false); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("unmodelled route must remain silent: %v", err)
	}
	if err := v.Send(Frame{0x800, []byte{1, 0x3e}}); err == nil {
		t.Fatal("invalid standard CAN identifier accepted")
	}
	if err := v.Send(Frame{0x790, make([]byte, 9)}); err == nil {
		t.Fatal("oversized classic CAN frame accepted")
	}
	if r, err := TesterPresent(context.Background(), v, PresenceRoute{0x700, 0x708, nil}, true); err != nil || !bytes.Equal(r, []byte{0x7e, 0}) {
		t.Fatal("unmodelled traffic changed the engine response")
	}
}

type blockingPresenceLink struct {
	presenceLink
	waiting chan struct{}
}

func (l *blockingPresenceLink) Receive(deadline time.Time) (Frame, error) {
	select {
	case l.waiting <- struct{}{}:
	default:
	}
	timer := time.NewTimer(max(0, time.Until(deadline)))
	defer timer.Stop()
	<-timer.C
	return Frame{}, os.ErrDeadlineExceeded
}

func TestTesterPresentCancelsWhileRawReceiveIsWaiting(t *testing.T) {
	l := &blockingPresenceLink{waiting: make(chan struct{}, 1)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := TesterPresent(ctx, l, PresenceRoute{0x700, 0x708, nil}, true); done <- err }()
	select {
	case <-l.waiting:
	case <-time.After(time.Second):
		t.Fatal("probe never entered receive")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) || len(l.sent) != 1 {
			t.Fatalf("cancel: %v, sends %d", err, len(l.sent))
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("cancel waited for the full probe interval")
	}
}
