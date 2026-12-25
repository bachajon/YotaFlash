package webui

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/bachajon/YotaFlash/internal/ecu"
)

const (
	maxLogBytes     = 64 << 20 // full-payload log kept for download
	maxTrafficLines = 1000     // kept for the console
	maxTrafficReply = 400      // sent per poll; older unsent lines are reported as skipped
	maxTrafficBytes = 32       // payload bytes shown per message
)

// trafficLine is one message on the console: a reassembled ISO-TP message, a
// frame that is not ISO-TP, or a note that a link opened or closed.
type trafficLine struct {
	Seq  int    `json:"seq"`
	Kind string `json:"kind"` // "tx", "rx" or "meta"
	ID   string `json:"id,omitempty"`
	Hex  string `json:"hex,omitempty"`  // payload, cut to maxTrafficBytes
	Size int    `json:"size,omitempty"` // full payload length
	Text string `json:"text,omitempty"`
}

type partial struct {
	size int
	data []byte
	next byte
}

// traffic records the CAN conversation of whatever link the backend has open.
// Received frames are kept only from reply IDs of what was sent, so other bus
// traffic (a WiCAN on the truck streams every broadcast) stays out, and ISO-TP
// flow control is dropped.
type traffic struct {
	mu    sync.Mutex
	seq   int
	lines []trafficLine
	open  map[uint16]*partial // multi-frame messages in progress by CAN ID
	peers map[uint16]bool     // IDs that answer the IDs sent on
	// log keeps every message with its full payload and time for download,
	// dropping the oldest lines past maxLogBytes.
	log      []string
	logBytes int
}

func (t *traffic) record(text string) {
	line := time.Now().Format("2006-01-02 15:04:05.000") + "  " + text + "\n"
	t.log = append(t.log, line)
	t.logBytes += len(line)
	for t.logBytes > maxLogBytes && len(t.log) > 1 {
		t.logBytes -= len(t.log[0])
		t.log = t.log[1:]
	}
}

// download is the log as text.
func (t *traffic) download() []byte {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]byte, 0, t.logBytes)
	for _, line := range t.log {
		out = append(out, line...)
	}
	return out
}

func (t *traffic) add(line trafficLine) {
	t.seq++
	line.Seq = t.seq
	t.lines = append(t.lines, line)
	if len(t.lines) >= 2*maxTrafficLines {
		t.lines = append([]trafficLine(nil), t.lines[len(t.lines)-maxTrafficLines:]...)
	}
}

func (t *traffic) note(text string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.add(trafficLine{Kind: "meta", Text: text})
	t.record("-- " + text)
	t.open, t.peers = nil, nil
}

func (t *traffic) message(tx bool, id uint16, data []byte) {
	line := trafficLine{Kind: "rx", ID: fmt.Sprintf("%03X", id), Size: len(data)}
	if tx {
		line.Kind = "tx"
	}
	line.Hex = hex.EncodeToString(data[:min(len(data), maxTrafficBytes)])
	t.add(line)
	t.record(fmt.Sprintf("%s %s  % X", strings.ToUpper(line.Kind), line.ID, data))
}

func (t *traffic) frame(tx bool, f ecu.Frame) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.peers == nil {
		t.peers = map[uint16]bool{}
	}
	if t.open == nil {
		t.open = map[uint16]*partial{}
	}
	if tx {
		t.peers[f.ID+8] = true // 0x700 -> 0x708, 0x7E0 -> 0x7E8, 0x750 -> 0x758
		switch f.ID {
		case 0x7df: // functional OBD request
			for id := uint16(0x7e8); id <= 0x7ef; id++ {
				t.peers[id] = true
			}
		case 1: // engine native loader
			t.peers[2] = true
		case 3: // transmission native loader
			t.peers[4] = true
		}
	} else if !t.peers[f.ID] {
		return
	}
	d := f.Data
	// Toyota body-module traffic carries an address byte before the ISO-TP
	// PCI. Preserve it in the raw log; treating (for example) address 0x30
	// as normal-address flow control would silently discard the message.
	if f.ID == 0x750 || f.ID == 0x758 {
		t.message(tx, f.ID, d)
		return
	}
	if len(d) > 0 {
		switch d[0] >> 4 {
		case 0:
			if n := int(d[0] & 15); n >= 1 && n < len(d) {
				t.message(tx, f.ID, d[1:1+n])
				return
			}
		case 1:
			if len(d) == 8 {
				if n := int(d[0]&15)<<8 | int(d[1]); n > 7 {
					t.open[f.ID] = &partial{size: n, data: bytes.Clone(d[2:]), next: 1}
					return
				}
			}
		case 2:
			if p := t.open[f.ID]; p != nil && d[0]&15 == p.next {
				p.data = append(p.data, d[1:]...)
				p.next = (p.next + 1) & 15
				if len(p.data) >= p.size {
					delete(t.open, f.ID)
					t.message(tx, f.ID, p.data[:p.size])
				}
				return
			}
			delete(t.open, f.ID)
		case 3:
			return
		}
	}
	t.message(tx, f.ID, d) // not ISO-TP: show the frame as sent
}

// since returns the lines after seq (all kept lines if the server restarted
// since), at most maxTrafficReply, and how many newer lines were dropped.
func (t *traffic) since(seq int) (lines []trafficLine, last, skipped int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if seq > t.seq || seq < 0 {
		seq = 0
	}
	kept := t.lines[max(0, len(t.lines)-maxTrafficLines):]
	for i, line := range kept {
		if line.Seq > seq {
			lines = append(lines, kept[i:]...)
			break
		}
	}
	if seq > 0 && len(kept) > 0 && kept[0].Seq > seq+1 {
		skipped = kept[0].Seq - seq - 1
	}
	if len(lines) > maxTrafficReply {
		skipped += len(lines) - maxTrafficReply
		lines = lines[len(lines)-maxTrafficReply:]
	}
	if lines == nil {
		lines = []trafficLine{}
	}
	return lines, t.seq, skipped
}

// tap records a link's traffic for the console under a label such as
// "read · serial:///dev/cu.usbmodem1".
func (t *traffic) tap(link ecu.Link, label string) ecu.Link {
	t.note(label + " opened")
	return &tapped{Link: link, t: t, label: label}
}

type tapped struct {
	ecu.Link
	t     *traffic
	label string
}

func (l *tapped) Send(f ecu.Frame) error {
	err := l.Link.Send(f)
	if err == nil {
		l.t.frame(true, f)
	}
	return err
}

func (l *tapped) Receive(deadline time.Time) (ecu.Frame, error) {
	f, err := l.Link.Receive(deadline)
	if err == nil {
		l.t.frame(false, f)
	}
	return f, err
}

func (l *tapped) Close() error {
	l.t.note(l.label + " closed")
	return l.Link.Close()
}

// Unwrap lets the writer recognize the in-process simulator behind the tap.
func (l *tapped) Unwrap() ecu.Link { return l.Link }

// ObservePDU records adapter-reassembled messages directly. Applying the raw
// ISO-TP parser here would incorrectly strip application payload bytes.
func (l *tapped) ObservePDU(tx bool, id uint16, payload []byte) {
	l.t.mu.Lock()
	defer l.t.mu.Unlock()
	l.t.message(tx, id, payload)
}
