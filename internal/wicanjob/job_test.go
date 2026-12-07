package wicanjob

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bachajon/YotaFlash/internal/ecu"
)

func TestRecordsRoundTrip(t *testing.T) {
	records := [][]byte{{0x5a, 0x56, 1}, bytes.Repeat([]byte{7}, 3000), {9}}
	file, sum, err := EncodeRecords(records, true)
	if err != nil {
		t.Fatal(err)
	}
	if string(file[:4]) != Magic || file[5] != 3 || file[7] != 1 {
		t.Fatalf("header % X", file[:16])
	}
	got, transformed, err := DecodeRecords(file)
	if err != nil || !transformed || len(got) != 3 || !bytes.Equal(got[1], records[1]) {
		t.Fatalf("decode: %v %v %d", err, transformed, len(got))
	}
	if sum == 0 {
		t.Fatal("no checksum")
	}
	file[len(file)-1] ^= 1
	if _, _, err := DecodeRecords(file); err == nil {
		t.Fatal("a changed byte decoded")
	}
	if _, _, err := EncodeRecords([][]byte{{}}, false); err == nil {
		t.Fatal("an empty record encoded")
	}
}

func TestStageParams(t *testing.T) {
	records := make([][]byte, 320)
	for i := range records {
		records[i] = []byte{0x5a, 0x56, byte(i)}
	}
	installed := bytes.Repeat([]byte{0x20}, 36)
	job := Job{Mode: ModeVerify, Dir: "/sd/yotaflash/x", GapUS: 300, Verify: "any", DetailBlocks: true, Parts: []Part{{
		Module: ecu.Transmission, Size: 0x140000, Records: records, Transformed: true, Installed: installed, Aux: []byte{0, 0}}}}
	files, params, err := job.Stage()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := files["/sd/yotaflash/x/transmission.yfr"]; !ok || len(files) != 2 {
		t.Fatalf("files %v", len(files))
	}
	for _, k := range []string{"mode", "parts", "gap_us", "transmission_records", "transmission_size",
		"transmission_installed", "transmission_aux", "transmission_verify", "detail_blocks"} {
		if _, ok := params[k]; !ok {
			t.Errorf("no param %s", k)
		}
	}
	// Upload reads the staged files back; the script checks no checksum
	for _, k := range []string{"transmission_sha256", "transmission_adler32"} {
		if _, ok := params[k]; ok {
			t.Errorf("param %s staged", k)
		}
	}
	if params["parts"] != "transmission" || params["transmission_installed"] != strings.Repeat("20", 36) {
		t.Fatalf("params %v", params)
	}
	if params["detail_blocks"] != 1 {
		t.Fatalf("detail blocks param: %v", params["detail_blocks"])
	}
	bad := job
	bad.Dir = "/data/x"
	if _, _, err := bad.Stage(); err == nil {
		t.Fatal("a folder outside /sd/ staged")
	}
	bad = job
	bad.Parts = []Part{job.Parts[0], job.Parts[0]}
	if _, _, err := bad.Stage(); err == nil {
		t.Fatal("two transmission parts staged")
	}
	bad = job
	bad.Parts = []Part{job.Parts[0]}
	bad.Parts[0].Records = records[:10]
	if _, _, err := bad.Stage(); err == nil {
		t.Fatal("too few records staged")
	}
	bad = job
	bad.Mode = ModeWrite
	if _, _, err := bad.Stage(); err == nil {
		t.Fatal("detail blocks allowed outside verify mode")
	}
}

func TestParseIdentity(t *testing.T) {
	h := strings.Repeat("AB", 36)
	id, ok := ParseIdentity("identity engine " + h + " 0000 mirrored")
	if !ok || id.Module != "engine" || !id.Mirrored || len(id.Header) != 36 {
		t.Fatalf("%+v %v", id, ok)
	}
	for _, line := range []string{"identity engine " + h + " 0000", "identity engine AB 0000 mirrored", "TCM runs 89665-04072-"} {
		if _, ok := ParseIdentity(line); ok {
			t.Fatalf("parsed %q", line)
		}
	}
}

func TestParseBlockDetail(t *testing.T) {
	module, total, ok := ParseBlockTotal("blocktotal engine 512")
	if !ok || module != "engine" || total != 512 {
		t.Fatalf("block total: %q %d %v", module, total, ok)
	}
	module, first, statuses, ok := ParseBlockDiff("blockdiff engine 24 MDM")
	if !ok || module != "engine" || first != 24 || statuses != "MDM" {
		t.Fatalf("block diff: %q %d %q %v", module, first, statuses, ok)
	}
	for _, line := range []string{
		"blocktotal engine 0", "blocktotal nope 4", "blockdiff engine -1 M", "blockdiff engine 0 MX",
		"blockdiff engine 0", "blockdiff engine x M",
	} {
		if _, _, ok := ParseBlockTotal(line); ok {
			t.Errorf("parsed invalid total %q", line)
		}
		if _, _, _, ok := ParseBlockDiff(line); ok {
			t.Errorf("parsed invalid diff %q", line)
		}
	}
}

// Follow reads each log line once, answers a prompt once and returns the run's result.
func TestFollow(t *testing.T) {
	step := 0
	answered := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/scripts/answer":
			var body struct{ Value string }
			json.NewDecoder(r.Body).Decode(&body)
			answered = body.Value
			w.Write([]byte(`{"ok":true}`))
			return
		case "/api/scripts/status":
		default:
			http.NotFound(w, r)
			return
		}
		step++
		since := r.URL.Query().Get("since")
		switch {
		case step == 1:
			w.Write([]byte(`{"lock":"idle","running":true,"run":7,"log":[{"n":1,"msg":"a"}],"next":2}`))
		case step == 2 && since == "1":
			w.Write([]byte(`{"lock":"committed","running":true,"run":7,"prompt":{"text":"q?","choices":"x,y"},"log":[{"n":2,"msg":"b"}],"next":3}`))
		case step == 3 && since == "2":
			w.Write([]byte(`{"lock":"idle","running":false,"run":7,"ecu_state":"untouched","result":{"run":7,"ok":true,"error":""},"log":[],"next":3}`))
		default:
			t.Errorf("step %d since %s", step, since)
			w.WriteHeader(500)
		}
	}))
	defer srv.Close()
	c := NewClient(srv.URL)
	var lines []string
	res, err := c.Follow(context.Background(), 7, 0, time.Millisecond, func(l string) { lines = append(lines, l) }, nil,
		func(text, choices string) (string, error) { return "y", nil })
	if err != nil || !res.OK || res.Lock != "idle" || strings.Join(lines, ",") != "a,b" || answered != "y" {
		t.Fatalf("%v %+v %v %q", err, res, lines, answered)
	}
}

// The filesystem routes get the SD path with '/' literal: the WiCAN does not
// decode the query (httpd_query_key_value).
func TestPathQuery(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.URL.Path+"?"+r.URL.RawQuery)
		w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	c := NewClient(srv.URL)
	if err := c.Mkdir(context.Background(), "/sd/yotaflash/x"); err != nil {
		t.Fatal(err)
	}
	if err := c.Upload(context.Background(), "/sd/yotaflash/x/engine.yfr", []byte{1}); err != nil {
		t.Fatal(err)
	}
	want := []string{"/api/fs/mkdir?path=/sd/yotaflash/x", "/api/fs/upload?path=/sd/yotaflash/x/engine.yfr"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("%v", got)
	}
}

// A run the runner has not taken over yet is waited for, not reported gone.
func TestFollowWaitsForStart(t *testing.T) {
	step := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		step++
		if step == 1 {
			w.Write([]byte(`{"lock":"idle","running":false,"run":3,"result":{"run":3,"ok":true},"log":[],"next":5}`))
			return
		}
		w.Write([]byte(`{"lock":"idle","running":false,"run":4,"result":{"run":4,"ok":true},"log":[],"next":5}`))
	}))
	defer srv.Close()
	res, err := NewClient(srv.URL).Follow(context.Background(), 4, 5, time.Millisecond, func(string) {}, nil, nil)
	if err != nil || !res.OK {
		t.Fatalf("%v %+v", err, res)
	}
}

// A stopped run's question is left unanswered (the WiCAN abandons it), and
// following goes on to the run's end.
func TestFollowLeavesAnAbandonedQuestion(t *testing.T) {
	step := 0
	answered := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/scripts/answer" {
			answered = true
			w.Write([]byte(`{"ok":true}`))
			return
		}
		step++
		if step == 1 {
			w.Write([]byte(`{"lock":"failed","running":true,"run":2,"prompt":{"text":"powered?","choices":"a,b"},"log":[],"next":4}`))
			return
		}
		w.Write([]byte(`{"lock":"failed","running":false,"run":2,"result":{"run":2,"ok":false,"error":"killed: script stopped by request"},"log":[],"next":4}`))
	}))
	defer srv.Close()
	res, err := NewClient(srv.URL).Follow(context.Background(), 2, 4, time.Millisecond, func(string) {}, nil,
		func(text, choices string) (string, error) { return "", ErrNoAnswer })
	if err != nil || res.OK || answered || !strings.Contains(res.Error, "killed") {
		t.Fatalf("%v %+v answered %v", err, res, answered)
	}
}

func TestDryRunStage(t *testing.T) {
	u := syntheticPreverifyUpdate(t)
	var parts []Part
	for _, p := range u.Parts {
		parts = append(parts, Part{Module: p.Module, Size: len(p.Image.Data), Records: p.Image.Records,
			Transformed: true, Installed: p.Image.Data[0x1000:0x1024], Aux: p.Image.Data[0x3082:0x3084]})
	}
	j := Job{Mode: ModeWrite, Parts: parts, Dir: "/sd/test", DryRunFirst: true}
	_, p, err := j.Stage()
	if err != nil || p["dry_run_first"] != 1 || p["parts"] != "transmission,engine" {
		t.Fatalf("stage: %v %v", p, err)
	}
	j.Mode = ModeVerify
	if _, _, err := j.Stage(); err == nil {
		t.Fatal("DryRunFirst allowed outside write mode")
	}
	j.DryRunFirst = false
	_, p, err = j.Stage()
	if err != nil || p["dry_run_first"] != nil || p["verify_power_cycle"] != nil {
		t.Fatalf("two-core verify staging: %v %v", p, err)
	}
}

func TestFollowDryRunAuthorizationStaysWithRun(t *testing.T) {
	for _, replaced := range []bool{false, true} {
		t.Run(map[bool]string{false: "stopped", true: "replaced"}[replaced], func(t *testing.T) {
			reads, answers := 0, 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/scripts/answer" {
					answers++
					w.Write([]byte(`{"ok":true}`))
					return
				}
				reads++
				if reads == 1 {
					w.Write([]byte(`{"lock":"idle","running":true,"run":7,"prompt":{"text":"dry-run-ready","choices":"write,cancel"},"next":2}`))
				} else if replaced {
					w.Write([]byte(`{"lock":"idle","running":true,"run":8,"prompt":{"text":"dry-run-ready","choices":"write,cancel"},"next":3}`))
				} else {
					w.Write([]byte(`{"lock":"idle","running":false,"run":7,"result":{"run":7,"ok":false,"error":"stopped"},"next":2}`))
				}
			}))
			defer srv.Close()
			_, err := NewClient(srv.URL).Follow(context.Background(), 7, 0, time.Millisecond, func(string) {}, nil,
				func(text, choices string) (string, error) { return "write", nil })
			if answers != 0 || replaced && err == nil || !replaced && err != nil {
				t.Fatalf("stale authorization: answers=%d error=%v", answers, err)
			}
		})
	}
}
