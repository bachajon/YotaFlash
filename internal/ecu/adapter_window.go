package ecu

import (
	"bytes"
	"fmt"
)

// Both inputs observe the same CAN controller. The primary is the sole source of
// session/control requests and the only transmitter. For long data requests
// a complete, numbered window from either receiver may be delivered once.
type adapterObservation struct {
	epoch  int
	header []byte
	total  int
	valid  bool
	frames []Frame
}

type windowReceiver struct {
	input     [2]adapterObservation
	epoch     int
	header    []byte
	delivered []Frame
	window    int
	used      [2]int
	rejected  [2]int
}

func equalFrame(a, b Frame) bool { return a.ID == b.ID && bytes.Equal(a.Data, b.Data) }

func (w *windowReceiver) accept(source int, f Frame) ([]Frame, error) {
	if f.ID != 1 || len(f.Data) == 0 || (f.Data[0]>>4 != 1 && f.Data[0]>>4 != 2) {
		if source == 0 {
			return []Frame{f}, nil
		}
		return nil, nil
	}
	q := &w.input[source]
	if f.Data[0]>>4 == 1 {
		if len(f.Data) != 8 {
			return nil, fmt.Errorf("invalid ISO-TP first frame length %d", len(f.Data))
		}
		size := int(f.Data[0]&15)*256 + int(f.Data[1])
		if size <= 7 {
			return nil, fmt.Errorf("invalid ISO-TP payload length %d", size)
		}
		// The first frame holds 6 bytes. ceil((size-6)/7) equals size/7 with integer division.
		*q = adapterObservation{epoch: q.epoch + 1, header: bytes.Clone(f.Data), total: size / 7, valid: true}
		if source != 0 {
			return nil, nil
		}
		w.epoch = q.epoch
		w.header = bytes.Clone(q.header)
		w.delivered = nil
		return []Frame{f}, nil
	}
	if !q.valid {
		return nil, nil
	}
	index := len(q.frames)
	need := int(q.header[0]&15)*256 + int(q.header[1]) - 6 - index*7
	if index >= q.total || int(f.Data[0]&15) != (index+1)%16 || len(f.Data)-1 < min(7, need) {
		q.valid = false
		w.rejected[source]++
		return nil, nil
	}
	q.frames = append(q.frames, f)
	if q.epoch != w.epoch || !bytes.Equal(q.header, w.header) {
		return nil, nil
	}
	if index < len(w.delivered) {
		if !equalFrame(f, w.delivered[index]) {
			return nil, fmt.Errorf("conflicting receiver observations in request %d frame %d", q.epoch, index+1)
		}
		return nil, nil
	}
	end := min(q.total, len(w.delivered)+w.window)
	if end == len(w.delivered) || len(q.frames) < end {
		return nil, nil
	}
	other := &w.input[1-source]
	if other.epoch == q.epoch && bytes.Equal(other.header, q.header) {
		for i := len(w.delivered); i < min(len(other.frames), end); i++ {
			if !equalFrame(q.frames[i], other.frames[i]) {
				return nil, fmt.Errorf("receivers disagree in request %d frame %d", q.epoch, i+1)
			}
		}
	}
	// Forward the bytes actually observed on a single stream for the entire window.
	out := q.frames[len(w.delivered):end]
	w.delivered = append(w.delivered, out...)
	w.used[source]++
	return out, nil
}
