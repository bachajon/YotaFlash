package webui

import (
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bachajon/YotaFlash/internal/ecu"
)

// The bus monitor listens on the adapter without transmitting, for the CAN
// Console's sniffer view and a candump log. It holds the adapter while it
// runs and stops on its own when no page has polled it for monitorIdle, so a
// closed tab cannot block reads and writes.
const (
	monitorIdle     = 15 * time.Second
	maxMonitorLog   = 200_000 // frames kept for the candump download
	maxMonitorReply = 300     // frames sent per poll
)

type idStat struct {
	ID     string  `json:"id"`
	Count  int     `json:"count"`
	Data   string  `json:"data"`
	Period float64 `json:"period"` // milliseconds between its last two frames
	last   time.Time
	key    uint16
}

type monFrame struct {
	Seq  int     `json:"seq"`
	T    float64 `json:"t"` // seconds since the monitor started
	ID   string  `json:"id"`
	Data string  `json:"data"`
	at   time.Time
}

type monitor struct {
	mu        sync.Mutex
	running   bool
	transport string
	started   time.Time
	polled    time.Time
	seq       int
	ids       map[uint16]*idStat
	frames    []monFrame
	err       string
	stop      chan struct{}
	done      chan struct{}
}

// startMonitor takes the adapter and listens until stopped.
func (b *backend) startMonitor(transport string) error {
	if transport == "" {
		return errors.New("transport required")
	}
	if !b.adapter.TryLock() {
		return b.busyError()
	}
	link, err := b.open(transport)
	if err != nil {
		b.adapter.Unlock()
		return err
	}
	if transport == "sim://" {
		link = &simBus{Link: link}
	}
	m := &b.bus
	m.mu.Lock()
	m.running, m.transport, m.err = true, transport, ""
	m.started, m.polled = time.Now(), time.Now()
	m.seq, m.ids, m.frames = 0, map[uint16]*idStat{}, nil
	m.stop, m.done = make(chan struct{}), make(chan struct{})
	stop, done := m.stop, m.done
	m.mu.Unlock()
	b.traffic.note("bus monitor · " + transport + " opened (receive only)")
	go func() {
		defer close(done)
		defer b.adapter.Unlock()
		defer link.Close()
		reason := m.listen(link, stop)
		m.mu.Lock()
		m.running, m.err = false, reason
		m.mu.Unlock()
		b.traffic.note("bus monitor · " + transport + " closed")
	}()
	return nil
}

func (m *monitor) listen(link ecu.Link, stop chan struct{}) string {
	for {
		select {
		case <-stop:
			return ""
		default:
		}
		m.mu.Lock()
		idle := time.Since(m.polled) > monitorIdle
		m.mu.Unlock()
		if idle {
			return "stopped: no page was watching"
		}
		f, err := link.Receive(time.Now().Add(200 * time.Millisecond))
		if err != nil {
			var timeout net.Error
			if errors.Is(err, os.ErrDeadlineExceeded) || errors.As(err, &timeout) && timeout.Timeout() {
				continue
			}
			return err.Error()
		}
		m.record(f)
	}
}

func (m *monitor) record(f ecu.Frame) {
	now := time.Now()
	data := hex.EncodeToString(f.Data)
	m.mu.Lock()
	defer m.mu.Unlock()
	stat := m.ids[f.ID]
	if stat == nil {
		stat = &idStat{ID: fmt.Sprintf("%03X", f.ID), key: f.ID}
		m.ids[f.ID] = stat
	}
	if !stat.last.IsZero() {
		stat.Period = float64(now.Sub(stat.last).Microseconds()) / 1000
	}
	stat.Count++
	stat.Data, stat.last = data, now
	m.seq++
	m.frames = append(m.frames, monFrame{Seq: m.seq, T: now.Sub(m.started).Seconds(), ID: stat.ID, Data: data, at: now})
	if len(m.frames) >= 2*maxMonitorLog {
		m.frames = append([]monFrame(nil), m.frames[len(m.frames)-maxMonitorLog:]...)
	}
}

func (b *backend) stopMonitor() {
	m := &b.bus
	m.mu.Lock()
	stop, done, running := m.stop, m.done, m.running
	m.mu.Unlock()
	if running {
		select {
		case <-stop:
		default:
			close(stop)
		}
		<-done
	}
}

// poll reports the monitor's state, every ID seen, and the frames after since.
func (m *monitor) poll(since int) event {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.polled = time.Now()
	ids := make([]idStat, 0, len(m.ids))
	for _, s := range m.ids {
		ids = append(ids, *s)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i].key < ids[j].key })
	if since > m.seq || since < 0 {
		since = 0
	}
	start := len(m.frames)
	for start > 0 && m.frames[start-1].Seq > since {
		start--
	}
	frames := m.frames[start:]
	skipped := 0
	if len(frames) > maxMonitorReply {
		skipped = len(frames) - maxMonitorReply
		frames = frames[skipped:]
	}
	elapsed := 0.0
	if !m.started.IsZero() {
		elapsed = time.Since(m.started).Seconds()
	}
	return event{"running": m.running, "transport": m.transport, "error": m.err, "total": m.seq,
		"seconds": elapsed, "ids": ids, "frames": append([]monFrame{}, frames...), "seq": m.seq, "skipped": skipped}
}

// candump is the captured frames in can-utils' log format, which SavvyCAN
// and other tools import: (seconds.micros) can0 ID#DATA.
func (m *monitor) candump() []byte {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out strings.Builder
	for _, f := range m.frames[max(0, len(m.frames)-maxMonitorLog):] {
		fmt.Fprintf(&out, "(%d.%06d) can0 %s#%s\n", f.at.Unix(), f.at.Nanosecond()/1000, f.ID, strings.ToUpper(f.Data))
	}
	return []byte(out.String())
}

// simBus adds periodic broadcast traffic to the virtual ECU for the monitor,
// with IDs seen on the bench ECM's bus and rolling counters.
type simBus struct {
	ecu.Link
	next time.Time
	n    int
}

var simBroadcast = []struct {
	id   uint16
	data []byte
}{
	{0x0ee, []byte{0x00, 0x20, 0xa5, 0x5a}},
	{0x1c4, []byte{0x07, 0x20, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00}},
	{0x2c1, []byte{0x00, 0x02, 0x09, 0x00, 0x00, 0xd0, 0x00, 0xa6}},
	{0x38a, []byte{0x00, 0x00, 0x00, 0xa9, 0x00}},
	{0x3bb, []byte{0x00, 0x04, 0x20, 0x00, 0x08, 0x08, 0x00, 0x00}},
}

func (s *simBus) Receive(deadline time.Time) (ecu.Frame, error) {
	if f, err := s.Link.Receive(time.Now()); err == nil {
		return f, nil
	}
	if wait := time.Until(s.next); wait > 0 {
		if wait > time.Until(deadline) {
			time.Sleep(time.Until(deadline))
			return ecu.Frame{}, os.ErrDeadlineExceeded
		}
		time.Sleep(wait)
	}
	s.next = time.Now().Add(4 * time.Millisecond)
	s.n++
	b := simBroadcast[s.n%len(simBroadcast)]
	data := append([]byte(nil), b.data...)
	data[len(data)-1] ^= byte(s.n / len(simBroadcast)) // a rolling counter
	return ecu.Frame{ID: b.id, Data: data}, nil
}
