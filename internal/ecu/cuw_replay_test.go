package ecu

import (
	"bytes"
	"context"
	"encoding/hex"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/bachajon/YotaFlash/internal/firmware"
)

// recordingLink keeps the loader messages the writer sends: ISO-TP payloads
// on ID 1 and single frames on 0x720.
type recordingLink struct {
	*VirtualProgram
	sent    [][]byte
	pending []byte
	size    int
}

func (r *recordingLink) Unwrap() Link { return r.VirtualProgram }

func (r *recordingLink) Send(f Frame) error {
	d := f.Data
	switch {
	case f.ID == 0x720 && d[0] >= 1 && d[0] <= 7:
		r.sent = append(r.sent, append([]byte{0x07, 0x20}, d[1:1+d[0]]...))
	case f.ID == 1 && d[0]>>4 == 0:
		r.sent = append(r.sent, bytes.Clone(d[1:1+d[0]]))
	case f.ID == 1 && d[0]>>4 == 1:
		r.size, r.pending = int(d[0]&15)<<8|int(d[1]), bytes.Clone(d[2:])
	case f.ID == 1 && d[0]>>4 == 2:
		r.pending = append(r.pending, d[1:]...)
		if len(r.pending) >= r.size {
			r.sent = append(r.sent, r.pending[:r.size])
		}
	}
	return r.VirtualProgram.Send(f)
}

// TestCUWReplayMatchesToyotaCapture compares what ProgramCUW sends with the
// J2534 log of Toyota's tool updating the bench ECM from 04B81 to 04B82. The
// capture and CUWs stay outside the repository; set YOTAFLASH_CUW_REPLAY to a
// directory holding windows-j2534.log, 04B81.cuw and 04B82.cuw.
func TestCUWReplayMatchesToyotaCapture(t *testing.T) {
	dir := os.Getenv("YOTAFLASH_CUW_REPLAY")
	if dir == "" {
		t.Skip("set YOTAFLASH_CUW_REPLAY to replay the November 19 capture")
	}
	read := func(name string) []byte {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	update, err := CheckCUW(read("04B82.cuw"))
	if err == nil {
		update, err = update.Select("engine") // the November 19 capture's engine loader
	}
	if err != nil {
		t.Fatal(err)
	}
	engine := update.Parts[0]
	sourceImages, err := firmware.LoadImages(filepath.Join(dir, "04B81.cuw"))
	if err != nil {
		t.Fatal(err)
	}
	source, err := firmware.SelectImage(sourceImages, "engine", "")
	if err != nil {
		t.Fatal(err)
	}

	// Toyota's messages from the login to the end of reprogramming, without status polls.
	line := regexp.MustCompile(`PassThruWriteMsgs:.*size (\d+) \[([0-9A-F ]+)\]`)
	var toyota [][]byte
	for _, l := range strings.Split(string(read("windows-j2534.log")), "\n") {
		if !strings.HasPrefix(l, "20:1") {
			continue // the successful run started at 20:12
		}
		m := line.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		b, _ := hex.DecodeString(strings.ReplaceAll(m[2], " ", ""))
		id, payload := uint32(b[0])<<24|uint32(b[1])<<16|uint32(b[2])<<8|uint32(b[3]), b[4:]
		switch {
		case id == 1 && len(toyota) == 0 && !bytes.Equal(payload, []byte{0}):
		case id == 1:
			toyota = append(toyota, payload)
		case id == 0x720 && len(toyota) > 0:
			toyota = append(toyota, append([]byte{0x07, 0x20}, payload...))
		}
	}

	v, err := NewVirtualProgram(source.Data, engine.Image.Data)
	if err != nil {
		t.Fatal(err)
	}
	link := &recordingLink{VirtualProgram: v}
	if err := ProgramCUW(context.Background(), link, "virtual", filepath.Join(t.TempDir(), "j.json"), update,
		func([]Change) error { return nil }, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	var ours [][]byte
	for _, p := range link.sent {
		if len(ours) > 0 || bytes.Equal(p, []byte{0}) {
			ours = append(ours, p)
		}
	}
	strip := func(in [][]byte) (out [][]byte) {
		for _, p := range in {
			if !bytes.Equal(p, []byte{0x50}) {
				out = append(out, p)
			}
		}
		return out
	}
	a, b := strip(ours), strip(toyota)
	for i := range min(len(a), len(b)) {
		if !bytes.Equal(a[i], b[i]) {
			t.Fatalf("message %d differs: ours % X…, Toyota % X…", i, a[i][:min(16, len(a[i]))], b[i][:min(16, len(b[i]))])
		}
	}
	if len(a) != len(b) {
		t.Fatalf("ours sent %d messages, Toyota %d", len(a), len(b))
	}
	t.Logf("%d messages match Toyota's from login to 80 (status polls excluded)", len(a))
}

// TestRealDowngradeThenCUWUpdate rehearses the bench plan with the real images
// on the simulated loader: the BIN writer downgrades 04B82 to 04B81, then the
// 04B82 CUW updates it back. Uses the same YOTAFLASH_CUW_REPLAY directory.
func TestRealDowngradeThenCUWUpdate(t *testing.T) {
	dir := os.Getenv("YOTAFLASH_CUW_REPLAY")
	if dir == "" {
		t.Skip("set YOTAFLASH_CUW_REPLAY to rehearse with the real CUWs")
	}
	data, err := os.ReadFile(filepath.Join(dir, "04B82.cuw"))
	if err != nil {
		t.Fatal(err)
	}
	update, err := CheckCUW(data)
	if err == nil {
		update, err = update.Select("engine")
	}
	if err != nil {
		t.Fatal(err)
	}
	engine := update.Parts[0]
	images, err := firmware.LoadImages(filepath.Join(dir, "04B81.cuw"))
	if err != nil {
		t.Fatal(err)
	}
	older, err := firmware.SelectImage(images, "engine", "")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	v, err := NewVirtualProgram(engine.Image.Data, older.Data)
	if err != nil {
		t.Fatal(err)
	}
	var from string
	if err := ProgramBIN(ctx, v, "virtual", filepath.Join(t.TempDir(), "a.json"), older.Data, false,
		func(_ firmware.Plan, installed string) error { from = installed; return nil }, nil, nil); err != nil {
		t.Fatal(err)
	}
	if from != "89663-04B82-" || !IsDowngrade(from, older.Calibration) || !bytes.Equal(v.image, older.Data) {
		t.Fatalf("downgrade from %q did not leave 04B81 installed", from)
	}
	v.PowerCycle()
	u, err := NewVirtualProgram(v.image, engine.Image.Data)
	if err != nil {
		t.Fatal(err)
	}
	if err := ProgramCUW(ctx, u, "virtual", filepath.Join(t.TempDir(), "b.json"), update,
		func(changes []Change) error { from = changes[0].Installed; return nil }, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if from != "89663-04B81-" || !bytes.Equal(u.image, engine.Image.Data) {
		t.Fatalf("CUW update from %q did not leave 04B82 installed", from)
	}
}
