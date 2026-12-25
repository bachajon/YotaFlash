package webui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/bachajon/YotaFlash/internal/ecu"
)

func lineText(l trafficLine) string {
	if l.Kind == "meta" {
		return "meta " + l.Text
	}
	return fmt.Sprintf("%s %s %s %d", l.Kind, l.ID, l.Hex, l.Size)
}

// The console shows reassembled messages of the open link and leaves out flow
// control and other bus traffic.
func TestTrafficReassemblesAndFilters(t *testing.T) {
	var tr traffic
	pad := func(d ...byte) []byte { return append(d, make([]byte, 8-len(d))...) }
	tr.note("identify · serial:///dev/cu.usbmodem1 opened")
	tr.frame(false, ecu.Frame{ID: 0x708, Data: pad(2, 0x50, 3)}) // nothing was sent to 0x700 yet
	tr.frame(true, ecu.Frame{ID: 0x700, Data: pad(3, 0x22, 0xf1, 0x90)})
	tr.frame(false, ecu.Frame{ID: 0x0ee, Data: []byte{0, 0, 0x5a, 0xa5}}) // truck broadcast
	tr.frame(false, ecu.Frame{ID: 0x708, Data: []byte{0x10, 0x14, 0x62, 0xf1, 0x90, '3', 'T', 'M'}})
	tr.frame(true, ecu.Frame{ID: 0x700, Data: pad(0x30)}) // flow control
	tr.frame(false, ecu.Frame{ID: 0x708, Data: []byte{0x21, 'C', 'Z', '5', 'A', 'N', '9', 'L'}})
	tr.frame(false, ecu.Frame{ID: 0x708, Data: []byte{0x22, 'M', '2', '9', '9', '8', '4', '1'}})
	tr.frame(true, ecu.Frame{ID: 0x750, Data: []byte{0x5f, 2, 0x27, 0x51, 0xaa, 0xaa, 0xaa, 0xaa}}) // extended addressing
	long := append([]byte{0x63}, make([]byte, 39)...)
	tr.frame(true, ecu.Frame{ID: 0x7df, Data: pad(2, 9, 6)})
	tr.frame(false, ecu.Frame{ID: 0x7e8, Data: append([]byte{0x10, byte(len(long))}, long[:6]...)})
	for i, seq := 6, byte(1); i < len(long); i, seq = i+7, (seq+1)&15 {
		tr.frame(false, ecu.Frame{ID: 0x7e8, Data: append([]byte{0x20 | seq}, long[i:min(i+7, len(long))]...)})
	}
	tr.frame(false, ecu.Frame{ID: 4, Data: pad(1, 0x3c)}) // nothing was sent to the TCM loader yet
	tr.frame(true, ecu.Frame{ID: 3, Data: pad(1, 0x76)})
	tr.frame(false, ecu.Frame{ID: 4, Data: pad(1, 0x3c)})
	lines, last, skipped := tr.since(0)
	var got []string
	for _, l := range lines {
		got = append(got, lineText(l))
	}
	want := []string{
		"meta identify · serial:///dev/cu.usbmodem1 opened",
		"tx 700 22f190 3",
		"rx 708 62f190" + fmt.Sprintf("%x", "3TMCZ5AN9LM299841") + " 20",
		"tx 750 5f022751aaaaaaaa 8",
		"tx 7DF 0906 2",
		"rx 7E8 63" + strings.Repeat("00", maxTrafficBytes-1) + " 40",
		"tx 003 76 1",
		"rx 004 3c 1",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") || skipped != 0 || last != lines[len(lines)-1].Seq {
		t.Fatalf("got\n%s\nwant\n%s\nskipped %d last %d", strings.Join(got, "\n"), strings.Join(want, "\n"), skipped, last)
	}

	// A poller that falls behind is told how many messages it missed.
	for i := 0; i < maxTrafficLines+5; i++ {
		tr.note("x")
	}
	lines, newest, skipped := tr.since(last)
	if len(lines) != maxTrafficReply || skipped != maxTrafficLines+5-maxTrafficReply || lines[len(lines)-1].Seq != newest {
		t.Fatalf("behind: %d lines, %d skipped, newest %d", len(lines), skipped, newest)
	}
	// After a server restart the page's sequence is ahead; it gets the kept lines again.
	if lines, _, _ := tr.since(newest + 50); len(lines) != maxTrafficReply {
		t.Fatalf("restart: %d lines", len(lines))
	}
}

func TestConsoleShowsTrafficAndIsReadOnlyDuringWrite(t *testing.T) {
	h := writeBackend(t)
	feed := func() (out struct {
		Lines     []trafficLine
		Seq       int
		Operation string
	}) {
		t.Helper()
		json.Unmarshal(call(t, h, "GET", "/api/traffic?since=0&token="+h.token, "", "", 200).Body.Bytes(), &out)
		return out
	}
	call(t, h, "GET", "/api/traffic?since=0&token=wrong", "", "", 403)
	call(t, h, "POST", "/api/send", `{"transport":"sim://","hex":"3E 00"}`, h.token, 200)
	var got []string
	for _, l := range feed().Lines {
		got = append(got, lineText(l))
	}
	if want := "meta send · sim:// opened\ntx 700 3e00 2\nrx 708 7e00 2\nmeta send · sim:// closed"; strings.Join(got, "\n") != want {
		t.Fatalf("console traffic:\n%s", strings.Join(got, "\n"))
	}

	job := startRun(t, h, "/api/write?transport=sim%3A%2F%2F&verify=0", programFixture(t))
	waitEvent(t, job, "confirm")
	if op := feed().Operation; op != "write" {
		t.Fatalf("operation during a write = %q", op)
	}
	rec := call(t, h, "POST", "/api/send", `{"transport":"sim://","hex":"3E 00"}`, h.token, 409)
	if !strings.Contains(rec.Body.String(), "read-only while a write runs") {
		t.Fatalf("send during a write: %s", rec.Body.String())
	}
	if lines := feed().Lines; lineText(lines[len(lines)-1]) == "meta write · sim:// closed" || !strings.Contains(fmt.Sprint(lines), "write · sim:// opened") {
		t.Fatalf("write traffic: %v", lines[max(0, len(lines)-5):])
	}
	call(t, h, "POST", "/api/write/abort?job="+job.id, "", h.token, 200)
	waitEvent(t, job, "error")
	if op := feed().Operation; op != "" {
		t.Fatalf("operation after the write = %q", op)
	}
}

func TestTrafficAdapterPDUIsNotParsedAsRawPCI(t *testing.T) {
	tr := &traffic{}
	l := &tapped{t: tr}
	payload := bytes.Repeat([]byte{0x21}, 1024)
	l.ObservePDU(true, 3, payload)
	l.ObservePDU(false, 4, []byte{0x3c})
	lines, _, _ := tr.since(0)
	if len(lines) != 2 || lines[0].Size != 1024 || lines[0].Kind != "tx" || lines[0].ID != "003" || lines[1].Hex != "3c" {
		t.Fatalf("native PDU corrupted: %+v", lines)
	}
	if !bytes.Contains(tr.download(), []byte("TX 003  21 21 21")) {
		t.Fatal("missing native payload in downloadable log")
	}
}

func TestTrafficPreservesExtendedAddressesThatResemblePCI(t *testing.T) {
	tr := &traffic{}
	for _, ae := range []byte{0x10, 0x21, 0x30, 0x5f, 0xe9} {
		tr.frame(true, ecu.Frame{ID: 0x750, Data: []byte{ae, 1, 0x3e, 0, 0, 0, 0, 0}})
		tr.frame(false, ecu.Frame{ID: 0x758, Data: []byte{ae, 1, 0x7e, 0, 0, 0, 0, 0}})
	}
	lines, _, _ := tr.since(0)
	if len(lines) != 10 {
		t.Fatalf("extended frames lost: %+v", lines)
	}
	if lines[4].Hex != "30013e0000000000" || lines[5].Hex != "30017e0000000000" {
		t.Fatal("extended address parsed as flow control")
	}
}
