package wicanjob

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bachajon/YotaFlash/internal/ecu"
)

// readWiCAN serves a Virtual whose runs talk to link and returns it with a
// Client for it.
func readWiCAN(t *testing.T, link ecu.Link) (*Virtual, *Client) {
	t.Helper()
	v, err := NewVirtual(simPath(t), func() ecu.Link { return link })
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(v)
	t.Cleanup(func() {
		srv.Close()
		if err := v.Close(); err != nil {
			t.Error(err)
		}
	})
	return v, NewClient(srv.URL)
}

// sessionDrop sends 10 01 to the engine just before its at-th 23 request (a
// first frame: 23 15 01 takes eight bytes), so the ECU answers as one whose
// extended session timed out: 7F 23 7F.
type sessionDrop struct {
	*benchLink
	at, n int
}

func (s *sessionDrop) Send(f ecu.Frame) error {
	if d := f.Data; f.ID == 0x700 && len(d) >= 3 && d[0] == 0x10 && d[2] == 0x23 {
		if s.n++; s.n == s.at {
			if err := s.benchLink.Send(ecu.Frame{ID: 0x700, Data: []byte{2, 0x10, 1, 0, 0, 0, 0, 0}}); err != nil {
				return err
			}
		}
	}
	return s.benchLink.Send(f)
}

// The engine's whole flash comes back byte for byte, its size found by the
// script, with its calibration IDs; the copy stays on the card.
func TestVirtualReadEngine(t *testing.T) {
	b := newBenchLink(bench(t, update(t)))
	_, c := readWiCAN(t, b)
	var lines []string
	got, err := Read(context.Background(), c, "/sd/yotaflash/read", ecu.Engine, 0, func(l string) { lines = append(lines, l) }, nil)
	if err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(lines, "\n"))
	}
	want := b.v.Engine()
	if !bytes.Equal(got.Image, want) {
		t.Fatalf("the image differs (%d bytes, want %d)", len(got.Image), len(want))
	}
	if got.Path != "/sd/yotaflash/read/engine-read.bin" || len(got.IDs) < 4 || !bytes.HasPrefix(got.IDs, []byte{0x62, 0xf1, 0x81}) {
		t.Fatalf("path %s, IDs % X", got.Path, got.IDs)
	}
	if !strings.Contains(strings.Join(lines, "\n"), "engine read: flash size 0x200000") {
		t.Fatalf("no size line:\n%s", strings.Join(lines, "\n"))
	}
	s, err := c.Status(context.Background(), 0)
	if err != nil || s.Lock != "idle" || s.Commit != "" {
		t.Fatalf("after a read: %+v %v", s, err)
	}
}

// The TCM reads on 0x701 with the size it was given.
func TestVirtualReadTCM(t *testing.T) {
	b := newBenchLink(bench(t, update(t)))
	_, c := readWiCAN(t, b)
	got, err := Read(context.Background(), c, "/sd/yotaflash/read-tcm", ecu.Transmission, 0x140000, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Image, b.gearbox()) {
		t.Fatal("the TCM image differs")
	}
}

// An ECU that left its extended session mid-read (7F 23 7F) is put back in it
// and the read goes on.
func TestVirtualReadSessionDrop(t *testing.T) {
	b := newBenchLink(bench(t, update(t)))
	link := &sessionDrop{benchLink: b, at: 300}
	_, c := readWiCAN(t, link)
	var lines []string
	got, err := Read(context.Background(), c, "/sd/yotaflash/drop", ecu.Engine, 0x200000, func(l string) { lines = append(lines, l) }, nil)
	if err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(lines, "\n"))
	}
	if !bytes.Equal(got.Image, b.v.Engine()) {
		t.Fatal("the image differs")
	}
	log := strings.Join(lines, "\n")
	if !strings.Contains(log, "left its extended session at 0x") || !strings.Contains(log, "1 blocks asked again") {
		t.Fatalf("the drop is not in the log:\n%s", log)
	}
}

// Cancelling a read stops its run: nothing was committed, so it ends at once.
func TestVirtualReadCancel(t *testing.T) {
	b := newBenchLink(bench(t, update(t)))
	_, c := readWiCAN(t, b)
	ctx, cancel := context.WithCancel(context.Background())
	_, err := Read(ctx, c, "/sd/yotaflash/cancel", ecu.Engine, 0x200000, nil, func(s Status) {
		if s.Progress.Done > 100000 {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("read: %v", err)
	}
	s := waitStatus(t, c, func(s Status) bool { return !s.Running })
	if s.Result == nil || s.Result.OK || s.Lock != "idle" {
		t.Fatalf("after the cancel: %+v", s)
	}
}

// A size that is not the module's is refused before anything is staged.
func TestReadStageRefusesSize(t *testing.T) {
	job := Job{Mode: ModeRead, Parts: []Part{{Module: ecu.Transmission, Size: 0x200000}}, Dir: "/sd/yotaflash/x"}
	if _, _, err := job.Stage(); err == nil {
		t.Fatal("a 2 MiB TCM read was staged")
	}
	job.Parts[0].Size = 0
	_, params, err := job.Stage()
	if err != nil || params["read_path"] != "/sd/yotaflash/x/transmission-read.bin" || params["transmission_size"] != nil || params["mode"] != ModeRead {
		t.Fatalf("%v %v", params, err)
	}
}

func TestParseRead(t *testing.T) {
	r, ok := ParseRead("read engine 2097152 0a1b2c3d4e5f6071")
	if !ok || r.Module != "engine" || r.Size != 0x200000 || r.Sums != 0x0a1b2c3d4e5f6071 {
		t.Fatalf("%+v %v", r, ok)
	}
	for _, bad := range []string{"read engine 2097152", "read engine x 0a1b2c3d4e5f6071", "read engine 0 0a1b2c3d4e5f6071",
		"read engine 2097152 0a1b2c3d", "engine read: 2097152 bytes"} {
		if _, ok := ParseRead(bad); ok {
			t.Errorf("%q parsed", bad)
		}
	}
	m, reply, ok := ParseIDs("ids transmission 62F181013839")
	if !ok || m != "transmission" || !bytes.Equal(reply, []byte{0x62, 0xf1, 0x81, 1, 0x38, 0x39}) {
		t.Fatalf("%s % X %v", m, reply, ok)
	}
}

// WordSum is Fletcher's two sums over little-endian 32-bit words, a short
// tail padded with zeros, both wrapping at 2^32.
func TestWordSum(t *testing.T) {
	data := []byte{1, 0, 0, 0, 2, 0, 0, 0, 3}
	// words 1, 2, 3: s1 = 1, 3, 6; s2 = 1, 4, 10
	if got := WordSum(data); got != 10<<32|6 {
		t.Fatalf("%x", got)
	}
	ff := bytes.Repeat([]byte{0xff}, 8) // two words of 2^32-1
	if got := WordSum(ff); got != uint64(0xfffffffd)<<32|0xfffffffe {
		t.Fatalf("wrap: %x", got)
	}
}

// A read holds one 16 KB piece at a time, not the image: its Berry heap stays
// small however large the flash (174 KB for 2 MiB, 101 KB of it the script
// itself, as an identify run peaks).
func TestScriptReadHeap(t *testing.T) {
	sd := t.TempDir()
	v := bench(t, update(t))
	res := runSim(t, &tap{Link: v}, sd, map[string]any{"mode": ModeRead, "parts": "engine", "read_path": "/sd/engine-read.bin"}, simHooks{})
	if !res.ok {
		t.Fatalf("%s\n%s", res.text, strings.Join(res.log, "\n"))
	}
	if res.heapPeak == 0 || res.heapPeak > 250000 {
		t.Fatalf("Berry heap peak %d bytes", res.heapPeak)
	}
	t.Logf("Berry heap peak %d bytes", res.heapPeak)
}

// A read another program started is taken over from its run number: from
// the start of the WiCAN's log, past an earlier read's lines, while it runs.
func TestVirtualReadTakeOver(t *testing.T) {
	b := newBenchLink(bench(t, update(t)))
	_, c := readWiCAN(t, b)
	ctx := context.Background()
	if _, err := Read(ctx, c, "/sd/yotaflash/first", ecu.Transmission, 0, nil, nil); err != nil {
		t.Fatal(err)
	}
	// the second run stands still at its first 23 (the size probe)
	held, free := b.holdAt(func(f ecu.Frame) bool {
		return f.ID == 0x700 && len(f.Data) >= 3 && f.Data[0] == 0x10 && f.Data[2] == 0x23
	})
	job := Job{Mode: ModeRead, Parts: []Part{{Module: ecu.Engine}}, Dir: "/sd/yotaflash/second"}
	files, params, err := job.Stage()
	if err != nil {
		t.Fatal(err)
	}
	if err := Upload(ctx, c, job.Dir, files, nil); err != nil {
		t.Fatal(err)
	}
	run, err := c.Run(ctx, job.ScriptPath(), params)
	if err != nil {
		t.Fatal(err)
	}
	<-held
	st, err := c.Status(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	m, ok := ReadingModule(st)
	if !ok || m.Name != "engine" || st.Run != run {
		t.Fatalf("a running engine read reads as %v %v (phase %q, run %d)", m.Name, ok, st.Phase, st.Run)
	}
	free()
	got, err := FollowRead(ctx, c, st.Run, 0, m, 0, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Path != "/sd/yotaflash/second/engine-read.bin" || !bytes.Equal(got.Image, b.v.Engine()) {
		t.Fatalf("took over %s, %d bytes", got.Path, len(got.Image))
	}
	if len(got.Log) == 0 || !strings.HasPrefix(got.Log[0], "reading engine into ") {
		t.Fatalf("the take-over's log starts with an earlier run's lines: %q", got.Log)
	}
	if _, ok := ReadingModule(Status{Running: true, Phase: "TCM: verify"}); ok {
		t.Fatal("a verify reads as a read")
	}
}

// corruptStore stands for a WiCAN that keeps a different copy of an upload.
type corruptStore struct{ http.Handler }

func (c corruptStore) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/fs/upload" {
		body, _ := io.ReadAll(r.Body)
		if len(body) > 0 {
			body[len(body)-1] ^= 1
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		r.ContentLength = int64(len(body))
	}
	c.Handler.ServeHTTP(w, r)
}

// Upload reads each staged file back, so a WiCAN that stored something else
// stops the job before the script runs (the script itself checks no checksum).
func TestUploadReadsBack(t *testing.T) {
	b := newBenchLink(bench(t, update(t)))
	v, err := NewVirtual(simPath(t), func() ecu.Link { return b })
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(corruptStore{v})
	t.Cleanup(func() { srv.Close(); v.Close() })
	c := NewClient(srv.URL)
	err = Upload(context.Background(), c, "/sd/yotaflash/x", map[string][]byte{"/sd/yotaflash/x/a.bin": []byte("records")}, nil)
	if err == nil || !strings.Contains(err.Error(), "differs from what was sent") {
		t.Fatalf("upload to a WiCAN that stores another copy: %v", err)
	}
}
