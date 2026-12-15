package ecu

import (
	"context"
	"net/url"
	"os"
	"testing"
	"time"
)

// pacingLink answers a first frame with flow control and times each frame.
type pacingLink struct {
	stmin byte
	sent  []time.Time
	queue []Frame
}

func (l *pacingLink) Send(f Frame) error {
	l.sent = append(l.sent, time.Now())
	if f.Data[0]>>4 == 1 {
		l.queue = append(l.queue, Frame{2, []byte{0x30, 0, l.stmin, 0, 0, 0, 0, 0}})
	}
	return nil
}

func (l *pacingLink) Receive(time.Time) (Frame, error) {
	if len(l.queue) == 0 {
		return Frame{}, os.ErrDeadlineExceeded
	}
	f := l.queue[0]
	l.queue = l.queue[1:]
	return f, nil
}

func (*pacingLink) Close() error { return nil }

// With STmin 0, frames may go out just ahead of schedule when less than a
// millisecond is left to wait. A receiver's STmin holds between every pair.
func TestConsecutiveFramePacing(t *testing.T) {
	piece := make([]byte, 1024) // a first frame and 146 consecutive frames
	l := &pacingLink{}
	b := programmingBus{ctx: context.Background(), link: l, frameGap: 300 * time.Microsecond}
	if err := b.sendPDU(1, 2, piece, time.Second); err != nil {
		t.Fatal(err)
	}
	if len(l.sent) != 147 {
		t.Fatalf("%d frames", len(l.sent))
	}
	// The schedule starts after the first frame gets flow control. The host
	// may wake a timer late, so only an early frame violates the schedule.
	for i, sent := range l.sent[1:] {
		elapsed := sent.Sub(l.sent[0])
		if due := time.Duration(i) * b.frameGap; elapsed < due-time.Millisecond {
			t.Fatalf("consecutive frame %d sent at %v, due at %v", i+1, elapsed, due)
		}
	}

	l = &pacingLink{stmin: 3}
	b.link = l
	if err := b.sendPDU(1, 2, make([]byte, 20), time.Second); err != nil {
		t.Fatal(err)
	}
	if len(l.sent) != 3 {
		t.Fatalf("STmin 3 ms: got %d frames, want 3", len(l.sent))
	}
	if gap := l.sent[2].Sub(l.sent[1]); gap < 3*time.Millisecond {
		t.Fatalf("STmin 3 ms: gap %v", gap)
	}
}

// USB SLCAN streams at serialFrameGap, other links at defaultFrameGap; a
// transport's ?gap= or the bus's own frameGap overrides either, and STmin
// is a floor.
func TestFrameSpacingByLink(t *testing.T) {
	cases := []struct {
		name string
		b    programmingBus
		want time.Duration
	}{
		{"usb slcan", programmingBus{link: &slcan{gap: serialFrameGap}}, serialFrameGap},
		{"wrapped", programmingBus{link: &countingLink{Link: &slcan{gap: serialFrameGap}}}, serialFrameGap},
		{"tcp slcan", programmingBus{link: &slcan{}}, defaultFrameGap},
		{"no spacing", programmingBus{link: &pacingLink{}}, defaultFrameGap},
		{"override", programmingBus{link: &slcan{gap: serialFrameGap}, frameGap: 250 * time.Microsecond}, 250 * time.Microsecond},
	}
	for _, c := range cases {
		if got := c.b.frameInterval(0); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	if got := cases[0].b.frameInterval(2 * time.Millisecond); got != 2*time.Millisecond {
		t.Errorf("STmin 2 ms gave %v", got)
	}
	for address, want := range map[string]time.Duration{
		"serial:///dev/cu.x":            serialFrameGap,
		"serial:///dev/cu.x?gap=1ms":    time.Millisecond,
		"tcp://10.0.0.1:3333?gap=400us": 400 * time.Microsecond,
	} {
		u, _ := url.Parse(address)
		if got, err := frameGapOption(u, serialFrameGap); err != nil || got != want {
			t.Errorf("%s: %v %v, want %v", address, got, err, want)
		}
	}
	for _, bad := range []string{"gap=50us", "gap=20ms", "gap=fast"} {
		u, _ := url.Parse("serial:///dev/cu.x?" + bad)
		if _, err := frameGapOption(u, serialFrameGap); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
}
