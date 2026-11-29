package ecu

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"testing"
	"time"
)

type exchange struct {
	tx []byte
	rx []Frame
}

type scripted struct {
	t     *testing.T
	txID  uint16
	steps []exchange
	queue []Frame
	sent  int
}

func (s *scripted) Send(f Frame) error {
	s.t.Helper()
	s.sent++
	if len(s.steps) == 0 {
		return fmt.Errorf("unexpected transmit: % X", f.Data)
	}
	step := s.steps[0]
	s.steps = s.steps[1:]
	id := s.txID
	if id == 0 {
		id = requestID
	}
	if f.ID != id || !bytes.Equal(f.Data, step.tx) {
		s.t.Fatalf("sent %03X % X, want %03X % X", f.ID, f.Data, id, step.tx)
	}
	s.queue = append(s.queue, step.rx...)
	return nil
}

func (s *scripted) Receive(time.Time) (Frame, error) {
	if len(s.queue) == 0 {
		return Frame{}, io.EOF
	}
	f := s.queue[0]
	s.queue = s.queue[1:]
	return f, nil
}

func (*scripted) Close() error { return nil }

func frame(data ...byte) Frame { return Frame{responseID, data} }

func padded(data ...byte) []byte {
	f := make([]byte, 8)
	copy(f, data)
	return f
}

func session(mode byte) exchange {
	return exchange{padded(2, 0x10, mode), []Frame{frame(2, 0x50, mode)}}
}

func readBlock(offset, size byte, replies ...Frame) []exchange {
	return []exchange{
		{padded(0x10, 8, 0x23, 0x15, 1, 0, 0, 0), []Frame{frame(0x30, 0, 0)}},
		{padded(0x21, offset, size), replies},
	}
}

func TestDumpRetriesShortReplyAndRestoresSession(t *testing.T) {
	steps := []exchange{session(3)}
	steps = append(steps, readBlock(1, 3, frame(2, 0x63, 0))...)
	steps = append(steps, readBlock(1, 3, frame(4, 0x63, 1, 2, 3))...)
	steps = append(steps, session(1))
	link := &scripted{t: t, steps: steps}
	progress := 0
	image, err := Dump(context.Background(), link, 1, 4, func(done, total int, _ float64) {
		if done != 3 || total != 3 {
			t.Fatalf("progress %d/%d", done, total)
		}
		progress++
	})
	if err != nil || !bytes.Equal(image, []byte{1, 2, 3}) || progress != 1 || len(link.steps) != 0 {
		t.Fatalf("image %v, error %v, progress %d, remaining steps %d", image, err, progress, len(link.steps))
	}
}

func TestDumpRefusalRestoresSessionWithoutRetry(t *testing.T) {
	steps := append([]exchange{session(3)}, readBlock(0, 1, frame(3, 0x7f, 0x23, 0x31))...)
	link := &scripted{t: t, steps: append(steps, session(1))}
	if image, err := Dump(context.Background(), link, 0, 1, nil); err == nil || image != nil || len(link.steps) != 0 {
		t.Fatalf("image %v, error %v, remaining steps %d", image, err, len(link.steps))
	}
}

func TestRequestReassemblesAndWrapsSequence(t *testing.T) {
	payload := make([]byte, 251)
	payload[0] = 0x63
	for i := 1; i < len(payload); i++ {
		payload[i] = byte(i)
	}
	segments := make([]Frame, 0, 35)
	for off, seq := 6, byte(1); off < len(payload); off, seq = off+7, (seq+1)&15 {
		segments = append(segments, frame(padded(append([]byte{0x20 | seq}, payload[off:min(off+7, len(payload))]...)...)...))
	}
	steps := readBlock(0, 250, Frame{0x123, []byte{1, 0x63}}, frame(3, 0x7f, 0x23, 0x78), frame(append([]byte{0x10, 251}, payload[:6]...)...))
	steps = append(steps, exchange{padded(0x30), segments})
	link := &scripted{t: t, steps: steps}
	got, err := Request(context.Background(), link, []byte{0x23, 0x15, 1, 0, 0, 0, 0, 250})
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("length %d, error %v", len(got), err)
	}
}

func TestRequestRejectsWrongSequence(t *testing.T) {
	steps := []exchange{
		{padded(3, 0x22, 0xf1, 0x81), []Frame{frame(0x10, 9, 0x62, 0xf1, 0x81, 1, 2, 3)}},
		{padded(0x30), []Frame{frame(0x22, 4, 5, 6)}},
	}
	if _, err := Request(context.Background(), &scripted{t: t, steps: steps}, []byte{0x22, 0xf1, 0x81}); err == nil {
		t.Fatal("accepted bad sequence")
	}
}

func TestRequestGatesProgrammingAndCancellation(t *testing.T) {
	link := &scripted{t: t}
	for _, req := range [][]byte{{0x10, 2}, {0x27, 1}, {0x31, 1}, {0x34}, {0x3d}} {
		if _, err := Request(context.Background(), link, req); err == nil || errors.Is(err, io.EOF) {
			t.Fatalf("accepted %x", req)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Request(ctx, link, []byte{0x22, 0xf1, 0x81}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if link.sent != 0 {
		t.Fatalf("blocked or cancelled requests transmitted %d frames", link.sent)
	}
}

func TestParseFrame(t *testing.T) {
	for _, tc := range []struct {
		line  string
		valid bool
	}{
		{"t7083025003", true}, {"t7083025003ABCD", true}, {"t0010", true},
		{"z", false}, {"t800102", false}, {"t7089", false}, {"t7081ZZ", false}, {"t7082AA", false}, {"T000007081AA", false},
	} {
		t.Run(tc.line, func(t *testing.T) {
			f, ok := parseFrame([]byte(tc.line))
			if ok != tc.valid {
				t.Fatalf("parsed %+v, accepted %v", f, ok)
			}
		})
	}
}

func TestRequestFlowControlWaitAndRefusal(t *testing.T) {
	req := []byte{0x23, 0x15, 1, 0, 0, 0, 0, 1}
	first := padded(0x10, 8, 0x23, 0x15, 1, 0, 0, 0)

	t.Run("wait then continue", func(t *testing.T) {
		link := &scripted{t: t, steps: []exchange{
			{first, []Frame{frame(0x31, 0, 0), frame(0x30, 1, 0)}},
			{padded(0x21, 0, 1), []Frame{frame(2, 0x63, 0x42)}},
		}}
		got, err := Request(context.Background(), link, req)
		if err != nil || !bytes.Equal(got, []byte{0x63, 0x42}) {
			t.Fatalf("got % X: %v", got, err)
		}
	})

	t.Run("receiver overflow", func(t *testing.T) {
		link := &scripted{t: t, steps: []exchange{{first, []Frame{frame(0x32, 0, 0)}}}}
		if _, err := Request(context.Background(), link, req); err == nil || link.sent != 1 {
			t.Fatalf("flow-control refusal gave %v with %d frames", err, link.sent)
		}
	})
}

// An ECU whose extended session timed out while the link stalled (7F 23 7F)
// is put back in it, and the block asked for again.
func TestDumpReentersLostSession(t *testing.T) {
	steps := append([]exchange{session(3)}, readBlock(0, 1, frame(3, 0x7f, 0x23, 0x7f))...)
	steps = append(steps, session(3))
	steps = append(steps, readBlock(0, 1, frame(2, 0x63, 9))...)
	link := &scripted{t: t, steps: append(steps, session(1))}
	image, err := Dump(context.Background(), link, 0, 1, nil)
	if err != nil || !bytes.Equal(image, []byte{9}) || len(link.steps) != 0 {
		t.Fatalf("image %v, error %v, remaining steps %d", image, err, len(link.steps))
	}
}

func TestDumpRejectsInvalidRangesBeforeEnteringSession(t *testing.T) {
	for _, bounds := range [][2]int{{-1, 1}, {0, 0}, {12, 1}, {0, 0x200001}} {
		link := &scripted{t: t}
		if data, err := Dump(context.Background(), link, bounds[0], bounds[1], nil); err == nil || data != nil || link.sent != 0 {
			t.Errorf("range %v returned % X, %v after %d frames", bounds, data, err, link.sent)
		}
	}
}

func TestDumpExhaustsRetriesAndRestoresSession(t *testing.T) {
	steps := []exchange{session(3)}
	for range 6 {
		steps = append(steps, readBlock(0, 1)...)
	}
	link := &scripted{t: t, steps: append(steps, session(1))}
	data, err := Dump(context.Background(), link, 0, 1, nil)
	if !errors.Is(err, io.EOF) || data != nil || len(link.steps) != 0 {
		t.Fatalf("retry result %v, %v, remaining exchanges %d", data, err, len(link.steps))
	}
}

func TestRequestRejectsTruncatedISOFrames(t *testing.T) {
	req := []byte{0x22, 0xf1, 0x81}
	for _, tc := range []struct {
		name  string
		first Frame
		tail  []Frame
	}{
		{"truncated first frame", frame(0x10, 9, 0x62, 0xf1, 0x81), nil},
		{"truncated consecutive frame", frame(0x10, 9, 0x62, 0xf1, 0x81, 1, 2, 3), []Frame{
			frame(0x21, 4, 5), frame(0x22, 6),
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			steps := []exchange{{padded(3, 0x22, 0xf1, 0x81), []Frame{tc.first}}}
			if tc.tail != nil {
				steps = append(steps, exchange{padded(0x30), tc.tail})
			}
			link := &scripted{t: t, steps: steps}
			data, err := Request(context.Background(), link, req)
			if err == nil || data != nil || len(link.steps) != 0 {
				t.Fatalf("truncated frame accepted with payload % X, error %v, remaining exchanges %d", data, err, len(link.steps))
			}
		})
	}
}
