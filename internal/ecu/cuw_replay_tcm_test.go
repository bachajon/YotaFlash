package ecu

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// loaderRecorder keeps what the writer sends to either loader (ISO-TP
// payloads on 0x001 and 0x003) and its single frames on 0x720, each tagged
// with its CAN ID.
type loaderRecorder struct {
	*VirtualProgram
	sent    []string
	pending map[uint16][]byte
	size    map[uint16]int
}

func (r *loaderRecorder) Unwrap() Link { return r.VirtualProgram }

func (r *loaderRecorder) keep(id uint16, p []byte) {
	r.sent = append(r.sent, fmt.Sprintf("%03X %X", id, p))
}

func (r *loaderRecorder) Send(f Frame) error {
	d := f.Data
	if r.pending == nil {
		r.pending, r.size = map[uint16][]byte{}, map[uint16]int{}
	}
	switch {
	case f.ID == 0x720 && d[0] >= 1 && d[0] <= 7:
		r.keep(f.ID, d[1:1+d[0]])
	case (f.ID == 1 || f.ID == 3) && d[0]>>4 == 0:
		r.keep(f.ID, d[1:1+d[0]])
	case (f.ID == 1 || f.ID == 3) && d[0]>>4 == 1:
		r.size[f.ID], r.pending[f.ID] = int(d[0]&15)<<8|int(d[1]), bytes.Clone(d[2:])
	case (f.ID == 1 || f.ID == 3) && d[0]>>4 == 2:
		r.pending[f.ID] = append(r.pending[f.ID], d[1:]...)
		if len(r.pending[f.ID]) >= r.size[f.ID] {
			r.keep(f.ID, r.pending[f.ID][:r.size[f.ID]])
		}
	}
	return r.VirtualProgram.Send(f)
}

// TestCUWReplayMatchesTechstreamWithTCM compares what ProgramCUW sends to both
// loaders with the J2534 log of Techstream applying T-0034-18 to the 2017
// bench ECM on November 25, 2026: TCM 04013 to 04014, then engine 04B03 to
// 04B04. Set YOTAFLASH_TCM_REPLAY to a directory holding the driver log (the
// files wican_j2534-part1.log and wican_j2534-part2.log, in order), the
// package as T-0034-18.cuw and the bench's 04B03 read as 04B03.bin. The
// bench TCM's 04013 image is not held; its identity block (calibration and
// the password Techstream sent) is put on the 04014 destination.
func TestCUWReplayMatchesTechstreamWithTCM(t *testing.T) {
	dir := os.Getenv("YOTAFLASH_TCM_REPLAY")
	if dir == "" {
		t.Skip("set YOTAFLASH_TCM_REPLAY to replay the November 25 Techstream capture")
	}
	read := func(name string) []byte {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	update, err := CheckCUW(read("T-0034-18.cuw"))
	if err != nil {
		t.Fatal(err)
	}
	engine, _ := update.Part("engine")
	gearbox, _ := update.Part("transmission")
	v, err := NewVirtualProgram(read("04B03.bin"), engine.Image.Data)
	if err != nil {
		t.Fatal(err)
	}
	installed := bytes.Clone(gearbox.Image.Data)
	for _, off := range []int{0x1000, tcmSize - 36} {
		copy(installed[off+4:], []byte{0x2f, 0x36, 0x5f, 0x75})
		copy(installed[off+12:], "89665-04013-")
	}
	if err := v.SetTransmission(installed, gearbox.Image.Data); err != nil {
		t.Fatal(err)
	}

	// Techstream's loader and 0x720 messages from the first login on, without status polls.
	line := regexp.MustCompile(`PassThruWriteMsgs:.*size (\d+) \[([0-9A-F ]+)\]`)
	var techstream []string
	for _, name := range []string{"wican_j2534-part1.log", "wican_j2534-part2.log"} {
		for _, l := range strings.Split(string(read(name)), "\n") {
			m := line.FindStringSubmatch(l)
			if m == nil {
				continue
			}
			b, _ := hex.DecodeString(strings.ReplaceAll(m[2], " ", ""))
			id, payload := uint16(b[2])<<8|uint16(b[3]), b[4:]
			switch {
			case (id == 1 || id == 3) && len(techstream) == 0 && !bytes.Equal(payload, []byte{0}):
			case id == 1 || id == 3 || id == 0x720 && len(techstream) > 0:
				techstream = append(techstream, fmt.Sprintf("%03X %X", id, payload))
			}
		}
	}

	link := &loaderRecorder{VirtualProgram: v}
	if err := ProgramCUW(context.Background(), link, "virtual", filepath.Join(t.TempDir(), "j.json"), update,
		approveChanges, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	var ours []string
	for _, p := range link.sent {
		if len(ours) > 0 || p == "003 00" || p == "001 00" {
			ours = append(ours, p)
		}
	}
	strip := func(in []string) (out []string) {
		for _, p := range in {
			if !strings.HasSuffix(p, " 50") {
				out = append(out, p)
			}
		}
		return out
	}
	a, b := strip(ours), strip(techstream)
	for i := range min(len(a), len(b)) {
		if a[i] != b[i] {
			t.Fatalf("message %d differs: ours %.40s…, Techstream %.40s…", i, a[i], b[i])
		}
	}
	if len(a) != len(b) {
		t.Fatalf("ours sent %d messages, Techstream %d", len(a), len(b))
	}
	if !bytes.Equal(v.Gearbox(), gearbox.Image.Data) || !bytes.Equal(v.image, engine.Image.Data) {
		t.Fatal("the replayed update did not leave 04014 and 04B04 installed")
	}
	t.Logf("%d messages to the TCM and engine loaders match Techstream's (status polls excluded)", len(a))
}
