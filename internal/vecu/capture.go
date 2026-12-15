package vecu

import (
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bachajon/YotaFlash/internal/ecu"
)

// Line is one capture line for the page.
type Line struct {
	Seq  int     `json:"seq"`
	T    float64 `json:"t"`    // seconds since the capture started
	Kind string  `json:"kind"` // note, event, tx, rx, req, ok or neg
	Text string  `json:"text"`
}

// MaxLines is how many lines the page can scroll back; the file keeps all.
const MaxLines = 5000

// Capture is the annotated record of a listener session: every CAN frame,
// each reassembled request and reply with its reading, and the bench's
// state changes. The newest MaxLines stay in memory for the page; all of
// them go to the session's file.
type Capture struct {
	mu    sync.Mutex
	start time.Time
	seq   int
	lines []Line
	path  string
	out   *captureSink
}

// NewCapture starts a capture, writing to path (no file when path is "").
func NewCapture(path, title string) (*Capture, error) {
	c := &Capture{start: time.Now(), path: path}
	if path != "" {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, err
		}
		file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			return nil, err
		}
		c.out = newCaptureSink(file, 32<<20)
	}
	c.add("note", title)
	c.add("note", "Started "+c.start.Format("2006-01-02 15:04:05 MST")+". (t) tx/rx ID#DATA is a CAN frame, « a request from the tool, » a reply from the virtual ECU, # a note or state change.")
	return c, nil
}

// SessionPath is a new capture file name in the state directory.
func SessionPath(stateDir string, at time.Time) string {
	return filepath.Join(stateDir, "logs", "capture-"+at.Format("20060102-150405.000000000")+".log")
}

// Path is the capture's file, or "".
func (c *Capture) Path() string { return c.path }

func (c *Capture) add(kind, text string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seq++
	line := Line{Seq: c.seq, T: time.Since(c.start).Seconds(), Kind: kind, Text: text}
	c.lines = append(c.lines, line)
	if len(c.lines) >= 2*MaxLines {
		c.lines = append([]Line(nil), c.lines[len(c.lines)-MaxLines:]...)
	}
	if c.out != nil {
		prefix := ""
		if kind == "event" || kind == "note" {
			prefix = "# "
		}
		c.out.append(fmt.Appendf(nil, "(%.3f) %s%s\n", line.T, prefix, text))
	}
}

// Note adds a line about the session itself.
func (c *Capture) Note(text string) { c.add("note", text) }

func connection(port int) string {
	if port == 0 {
		return ""
	}
	return fmt.Sprintf("[%d] ", port)
}

func (c *Capture) BenchFrame(port int, fromTool bool, f ecu.Frame) {
	kind := "rx"
	if fromTool {
		kind = "tx"
	}
	c.add(kind, fmt.Sprintf("%s%s %03X#%s", connection(port), kind, f.ID, strings.ToUpper(hex.EncodeToString(f.Data))))
}

func (c *Capture) BenchMessage(port int, m ecu.BenchMessage) {
	who, kind := "»", "ok"
	if m.FromTool {
		who, kind = "«", "req"
	} else if len(m.Data) > 0 && m.Data[0] == 0x7f {
		kind = "neg"
	}
	id := fmt.Sprintf("%03X", m.ID)
	if m.AE >= 0 {
		id += fmt.Sprintf("/%02X", m.AE)
	}
	data := strings.ToUpper(hex.EncodeToString(m.Data[:min(len(m.Data), 24)]))
	if len(m.Data) > 24 {
		data += fmt.Sprintf("… (%d bytes)", len(m.Data))
	}
	c.add(kind, fmt.Sprintf("%s  %s %s %s  %s", connection(port), who, id, data, m.Describe()))
}

func (c *Capture) BenchEvent(port int, text string) {
	c.add("event", connection(port)+text)
}

// Since returns up to max lines after seq, the last sequence number, and how
// many lines after seq it leaves out (dropped from memory, or past max).
func (c *Capture) Since(seq, max int) ([]Line, int, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	start := sort.Search(len(c.lines), func(i int) bool { return c.lines[i].Seq > seq })
	skipped := 0
	if start == 0 && len(c.lines) > 0 && c.lines[0].Seq > seq+1 {
		skipped = c.lines[0].Seq - seq - 1
	}
	if n := len(c.lines) - start; n > max {
		skipped += n - max
		start += n - max
	}
	return append([]Line(nil), c.lines[start:]...), c.seq, skipped
}

// Err is the first error writing the file, if any.
func (c *Capture) Err() error {
	if c.out == nil {
		return nil
	}
	return c.out.firstError()
}

// WriteTo exports a snapshot through the last flushed byte.
func (c *Capture) WriteTo(w io.Writer) (int64, error) {
	if c.out != nil {
		size, err := c.out.boundary()
		if err != nil {
			return 0, err
		}
		file, err := os.Open(c.path)
		if err != nil {
			return 0, err
		}
		defer file.Close()
		return io.CopyN(w, file, size)
	}
	c.mu.Lock()
	lines := append([]Line(nil), c.lines...)
	c.mu.Unlock()
	var n int64
	for _, l := range lines {
		m, err := fmt.Fprintf(w, "(%.3f) %s%s\n", l.T, map[string]string{"note": "# ", "event": "# "}[l.Kind], l.Text)
		n += int64(m)
		if err != nil {
			return n, err
		}
	}
	return n, nil
}

// Close flushes and closes the file.
func (c *Capture) Close() error {
	if c.out == nil {
		return nil
	}
	return c.out.close()
}
