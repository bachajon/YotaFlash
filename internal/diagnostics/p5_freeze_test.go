package diagnostics

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// Captured from the native synthetic-ECU test. Techstream displayed 185 F,
// 3000 rpm, 45 MPH, 86 F, 12.34 gm/sec and 14.5 V. Our SI defaults retain
// the recorded 72 km/h rather than converting the rounded MPH display back.
const nativeFreezeReply = "5904017100AF01063F05017D3F0C022EE03F0D01483F0F01463F100204D23F420238A4"

func freezeHex(s string) []byte {
	b, e := hex.DecodeString(s)
	if e != nil {
		panic(e)
	}
	return b
}

func TestP5FreezeNativeSnapshot(t *testing.T) {
	parameters, err := freezeParameters()
	if err != nil {
		t.Fatal(err)
	}
	records, err := parseP5Freeze(freezeHex(nativeFreezeReply), [3]byte{1, 0x71, 0}, map[byte]bool{1: true}, parameters)
	if err != nil || len(records) != 1 {
		t.Fatalf("%+v %v", records, err)
	}
	r := records[0]
	if r.DTC != "P0171-00" || r.Status != 0xaf || r.Number != 1 {
		t.Fatalf("%+v", r)
	}
	want := []string{"85", "3000", "72", "30", "12.34", "14.5"}
	for i, v := range r.Values {
		if v.State != "decoded" || v.Value != want[i] {
			t.Fatalf("%+v", v)
		}
	}
	// An ordinary live DID must never accidentally use the snapshot decoder.
	raw := freezeHex("5904017100AF01031F050164ABCD02AABB3F05017D")
	records, err = parseP5Freeze(raw, [3]byte{1, 0x71, 0}, map[byte]bool{1: true}, parameters)
	if err != nil || records[0].Values[0].State != "raw" || records[0].Values[1].Raw != "aabb" || records[0].Values[2].Value != "85" {
		t.Fatalf("unknown field alignment: %+v %v", records, err)
	}
}

func TestP5FreezeRejectsMalformedRecords(t *testing.T) {
	parameters, _ := freezeParameters()
	for _, raw := range []string{
		"", "5904017200AF0100", // wrong DTC
		"5904017100AF01",                   // truncated header
		"5904017100AF0200",                 // record not advertised
		"5904017100AF01013F0500",           // zero length
		"5904017100AF01013F050201",         // truncated body
		"5904017100AF01023F05017D",         // bad count
		"5904017100AF01023F05017D3F050164", // duplicate DID
		"5904017100AF01000100",             // duplicate record
		"5904017100AF0100AA",               // trailing byte
	} {
		if _, err := parseP5Freeze(freezeHex(raw), [3]byte{1, 0x71, 0}, map[byte]bool{1: true}, parameters); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	if _, err := parseP5Freeze(freezeHex(nativeFreezeReply), [3]byte{1, 0x71, 0}, map[byte]bool{1: true, 2: true}, parameters); err == nil {
		t.Fatal("accepted missing advertised record")
	}
	r, err := parseP5Freeze(freezeHex("5904017100AF01013F05026464"), [3]byte{1, 0x71, 0}, map[byte]bool{1: true}, parameters)
	if err != nil || r[0].Values[0].State != "error" || r[0].Values[0].Value != "" {
		t.Fatal("decoded mismatched field length")
	}
}

func TestP5FreezeIdentification(t *testing.T) {
	keys, err := parseFreezeIdentification(freezeHex("5903017100010171000201710001"))
	if err != nil || len(keys) != 2 {
		t.Fatalf("%+v %v", keys, err)
	}
	for _, raw := range []string{"5903AA", "590301710000", "5903017100FF", "7F1912", "5903" + strings.Repeat("01710001", 65)} {
		if _, err := parseFreezeIdentification(freezeHex(raw)); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
}

func TestP5FreezeMultipleRecordsAndFaults(t *testing.T) {
	var reads []string
	report, err := ReadP5FreezeFrames(context.Background(), func(_ context.Context, q []byte) ([]byte, error) {
		key := fmt.Sprintf("%X", q)
		switch key {
		case "1001":
			return freezeHex("5001"), nil
		case "1003":
			return freezeHex("5003"), nil
		case "1903":
			return freezeHex("5903017100010171000200101301"), nil
		case "1905FF":
			return freezeHex("7F1911"), nil
		case "1904017100FF":
			reads = append(reads, key)
			return freezeHex("5904017100AF01013F05017D02013F050164"), nil
		case "1904001013FF":
			reads = append(reads, key)
			return freezeHex("5904001013AF01013F05015A"), nil
		default:
			t.Fatalf("unexpected request %s", key)
			return nil, nil
		}
	})
	if err != nil || len(reads) != 2 || len(report.Records) != 3 {
		t.Fatalf("%+v %v queries %v", report, err, reads)
	}
	for i, want := range []string{"85", "60", "50"} {
		if report.Records[i].Values[0].Value != want {
			t.Fatal(report)
		}
	}
	if report.Records[2].DTC != "P0010-13" {
		t.Fatal("snapshot associated with wrong fault")
	}
}

func TestP5FreezeRequestLifecycle(t *testing.T) {
	for _, mode := range []string{"known", "empty", "unsupported", "refused", "malformed", "cancel", "cleanup-failure", "session-failure"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var queries []string
			report, err := ReadP5FreezeFrames(ctx, func(c context.Context, q []byte) ([]byte, error) {
				if c.Err() != nil {
					t.Fatal("request with cancelled context")
				}
				if _, ok := c.Deadline(); !ok {
					t.Fatal("unbounded request")
				}
				key := fmt.Sprintf("%X", q)
				queries = append(queries, key)
				switch key {
				case "1001":
					if mode == "cleanup-failure" && len(queries) > 1 {
						return nil, errors.New("cleanup disconnected")
					}
					return []byte{0x50, 1}, nil
				case "1003":
					if mode == "session-failure" {
						return []byte{0x7f, 0x10, 0x22}, nil
					}
					return []byte{0x50, 3}, nil
				case "1903":
					switch mode {
					case "empty":
						return freezeHex("5903"), nil
					case "unsupported":
						return freezeHex("7F1912"), nil
					case "refused":
						return freezeHex("7F1922"), nil
					case "malformed":
						return freezeHex("59030171"), nil
					case "cancel":
						cancel()
					}
					return freezeHex("590301710001"), nil
				case "1905FF":
					return freezeHex("7F1911"), nil
				case "1904017100FF":
					return freezeHex(nativeFreezeReply), nil
				default:
					t.Fatalf("unexpected request %s", key)
					return nil, nil
				}
			})
			if queries[len(queries)-1] != "1001" {
				t.Fatal("default session not restored")
			}
			want := map[string]string{"known": "complete", "empty": "empty", "unsupported": "unsupported"}[mode]
			if want == "" {
				want = "error"
			}
			if report.State != want || (err != nil) != (want == "error") {
				t.Fatalf("%+v %v", report, err)
			}
			if mode == "known" && !reflect.DeepEqual(queries, []string{"1001", "1003", "1903", "1904017100FF", "1905FF", "1001"}) {
				t.Fatalf("%v", queries)
			}
			if mode == "cancel" && !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
		})
	}
}

func TestNumberedFreezeNativeLayoutAndIsolation(t *testing.T) {
	parameters, _ := freezeParameters()
	raw := freezeHex("590501017100AF063F05017D3F0C022EE03F0D01483F0F01463F100204D23F420238A4")
	records, err := parseNumberedFreeze(raw, 255, parameters)
	if err != nil || len(records) != 1 {
		t.Fatalf("%+v %v", records, err)
	}
	r := records[0]
	if r.Source != "record-number" || r.DTC != "P0171-00" || r.Number != 1 || r.Status != 0xaf || r.Values[0].Value != "85" {
		t.Fatal(r)
	}
	for _, bad := range []string{"", "5905AA", "590500017100AF00", "59050F017100AF00", "590501017100AF013F0500", "590501017100AF013F050201", "590501017100AF0001017100AF00"} {
		if _, e := parseNumberedFreeze(freezeHex(bad), 255, parameters); e == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
	if _, e := parseNumberedFreeze(raw, 2, parameters); e == nil {
		t.Fatal("accepted wrong numbered record")
	}
	if _, e := parseNumberedFreeze(freezeHex("5905"), 1, parameters); e == nil {
		t.Fatal("accepted missing requested record")
	}
	// Same numeric number in 19 04 and 19 05 must remain separate records.
	report, err := ReadP5FreezeFrames(context.Background(), func(_ context.Context, q []byte) ([]byte, error) {
		switch fmt.Sprintf("%X", q) {
		case "1001":
			return freezeHex("5001"), nil
		case "1003":
			return freezeHex("5003"), nil
		case "1903":
			return freezeHex("590301710001"), nil
		case "1904017100FF":
			return freezeHex(nativeFreezeReply), nil
		case "1905FF":
			return raw, nil
		default:
			t.Fatalf("unexpected %X", q)
			return nil, nil
		}
	})
	if err != nil || len(report.Records) != 2 || report.Records[0].Source == report.Records[1].Source {
		t.Fatalf("%+v %v", report, err)
	}
}

func TestLinkedFreezeFallbackBoundaries(t *testing.T) {
	parameters, _ := freezeParameters()
	for _, mode := range []string{"fallback", "refused", "timeout", "bad-echo", "cancel", "second-fails"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var queries []string
			result, err := readLinkedFreeze(ctx, func(c context.Context, q []byte) ([]byte, error) {
				if e := c.Err(); e != nil {
					return nil, e
				}
				key := fmt.Sprintf("%X", q)
				queries = append(queries, key)
				switch key {
				case "1903":
					return freezeHex("59030171000101710002"), nil
				case "1904017100FF":
					switch mode {
					case "timeout":
						return nil, context.DeadlineExceeded
					case "refused":
						return freezeHex("7F1922"), nil
					case "bad-echo":
						return freezeHex("5904017200AF0100"), nil
					case "cancel":
						cancel()
					}
					return freezeHex("7F1931"), nil
				case "190401710001":
					return freezeHex(nativeFreezeReply), nil
				case "190401710002":
					if mode == "second-fails" {
						return freezeHex("7F1931"), nil
					}
					return freezeHex("5904017100AF02013F050164"), nil
				default:
					t.Fatalf("unexpected %s", key)
					return nil, nil
				}
			}, parameters)
			if mode == "fallback" {
				if err != nil || len(result.records) != 2 || result.records[1].Values[0].Value != "60" {
					t.Fatalf("%+v %v", result, err)
				}
			} else if err == nil {
				t.Fatal("expected error")
			}
			if mode == "second-fails" && len(result.records) != 1 {
				t.Fatal("lost earlier complete snapshot")
			}
			if mode != "fallback" && mode != "second-fails" && len(queries) != 2 {
				t.Fatalf("retried failure: %v", queries)
			}
		})
	}
}

func TestNumberedFreezeBoundedFallback(t *testing.T) {
	parameters, _ := freezeParameters()
	for _, mode := range []string{"known", "empty", "unsupported", "mixed", "timeout", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var requested []byte
			result, err := readNumberedFreeze(ctx, func(c context.Context, q []byte) ([]byte, error) {
				if e := c.Err(); e != nil {
					return nil, e
				}
				if len(q) != 3 || q[0] != 0x19 || q[1] != 5 {
					t.Fatalf("unexpected %X", q)
				}
				n := q[2]
				requested = append(requested, n)
				if n == 255 {
					return freezeHex("7F1912"), nil
				}
				if mode == "timeout" {
					return nil, context.DeadlineExceeded
				}
				if mode == "cancel" {
					cancel()
					return freezeHex("7F1931"), nil
				}
				if mode == "unsupported" || (mode == "mixed" && n == 2) {
					return freezeHex("7F1912"), nil
				}
				if (mode == "known" || mode == "mixed") && n == 1 {
					return freezeHex("590501017100AF013F05017D"), nil
				}
				return freezeHex("7F1931"), nil
			}, parameters)
			switch mode {
			case "known":
				if err != nil || len(result.records) != 1 || result.path.State != "complete" {
					t.Fatalf("%+v %v", result, err)
				}
			case "empty":
				if err != nil || result.path.State != "empty" {
					t.Fatalf("%+v %v", result, err)
				}
			case "unsupported":
				if err != nil || result.path.State != "unsupported" {
					t.Fatalf("%+v %v", result, err)
				}
			default:
				if err == nil {
					t.Fatal("expected error")
				}
			}
			if mode == "timeout" || mode == "cancel" {
				if len(requested) != 2 {
					t.Fatalf("did not stop: %v", requested)
				}
			} else {
				if len(requested) != 15 || requested[0] != 255 || requested[14] != 14 {
					t.Fatalf("unbounded or incomplete probe: %v", requested)
				}
			}
		})
	}
}

func TestNumberedFreezeContinuesAfterUnsupportedIdentification(t *testing.T) {
	report, err := ReadP5FreezeFrames(context.Background(), func(_ context.Context, q []byte) ([]byte, error) {
		switch fmt.Sprintf("%X", q) {
		case "1001":
			return freezeHex("5001"), nil
		case "1003":
			return freezeHex("5003"), nil
		case "1903":
			return freezeHex("7F1912"), nil
		case "1905FF":
			return freezeHex("590501017100AF013F05017D"), nil
		default:
			t.Fatalf("unexpected %X", q)
			return nil, nil
		}
	})
	if err != nil || report.State != "complete" || len(report.Records) != 1 || len(report.Paths) != 2 || report.Paths[0].State != "unsupported" || report.Paths[1].State != "complete" {
		t.Fatalf("%+v %v", report, err)
	}
}

func TestNumberedFreezeCancellationRestoresSession(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var queries []string
	report, err := ReadP5FreezeFrames(ctx, func(c context.Context, q []byte) ([]byte, error) {
		if c.Err() != nil {
			t.Fatal("cleanup reused cancelled context")
		}
		key := fmt.Sprintf("%X", q)
		queries = append(queries, key)
		switch key {
		case "1001":
			return freezeHex("5001"), nil
		case "1003":
			return freezeHex("5003"), nil
		case "1903":
			return freezeHex("5903"), nil
		case "1905FF":
			return freezeHex("7F1931"), nil
		case "190501":
			cancel()
			return freezeHex("7F1931"), nil
		default:
			t.Fatalf("continued after cancellation: %s", key)
			return nil, nil
		}
	})
	if !errors.Is(err, context.Canceled) || report.State != "error" || queries[len(queries)-1] != "1001" {
		t.Fatalf("%+v %v %v", report, err, queries)
	}
}
