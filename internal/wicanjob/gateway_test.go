package wicanjob

import (
	"bytes"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/bachajon/YotaFlash/internal/ecu"
	"github.com/bachajon/YotaFlash/internal/firmware"
	"github.com/bachajon/YotaFlash/wican"
)

func gatewayFixture(t *testing.T) *ecu.VirtualProgram {
	t.Helper()
	img := make([]byte, 0x200000)
	copy(img[0x1000:], ecu.VirtualMetadata("89663-04B82-"))
	copy(img[len(img)-36:], img[0x1000:0x1024])
	p, err := firmware.Lookup(img)
	if err != nil {
		t.Fatal(err)
	}
	img, err = firmware.Fix(img, p)
	if err != nil {
		t.Fatal(err)
	}
	v, err := ecu.NewVirtualProgram(img, img)
	if err != nil {
		t.Fatal(err)
	}
	v.Gateway = true
	return v
}
func gatewaySource(tail string) []byte {
	s := string(wican.ToyotaGen2)
	i := strings.LastIndex(s, "return run()")
	if i < 0 {
		panic("missing script entry point")
	}
	return []byte(s[:i] + tail)
}

func TestScriptGatewayAESVectors(t *testing.T) {
	for _, v := range [][2]string{
		{"00000000000000000000000000000000", "46CFF98A13EE6DA50D190137023BFC08"},
		{"000102030405060708090A0B0C0D0E0F", "332EB7E6080AE28E0C65A0D58CCCCA0A"},
		{"FFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFF", "EB69688E3DE932E9D907A703A66C8FC7"},
		{"E69A9E00000000000000000000000000", "97744C359FB1F8F4C5BB6FAAF883E621"},
	} {
		res := runSim(t, &tap{Link: gatewayFixture(t)}, t.TempDir(), nil, simHooks{source: gatewaySource("var k=gateway_key(bytes('" + v[0] + "'))\nif k!=bytes('" + v[1] + "') fail('AES vector differs: '+hex(k)) end\nreturn true\n")})
		if !res.ok {
			t.Fatalf("%s: %s", v[0], res.text)
		}
	}
}

func TestScriptGatewayPreparationFailures(t *testing.T) {
	for _, mode := range []string{"present", "absent", "truncated seed", "wrong sequence", "bad key ACK", "mode refused", "negative seed", "pending then seed", "pending timeout", "P5"} {
		t.Run(mode, func(t *testing.T) {
			v := gatewayFixture(t)
			v.Gateway = mode != "absent"
			link := &tap{Link: v}
			pending := false
			var held *ecu.Frame
			res := runSim(t, link, t.TempDir(), nil, simHooks{
				source: gatewaySource("can_start()\nprepare_gateway()\nreturn true\n"),
				recv: func(f ecu.Frame) (ecu.Frame, bool) {
					if f.ID != 0x758 {
						return f, true
					}
					d := bytes.Clone(f.Data)
					f.Data = d
					switch mode {
					case "truncated seed":
						if d[1] == 0x21 {
							return f, false
						}
					case "wrong sequence":
						if d[1] == 0x21 {
							d[1] = 0x22
						}
					case "bad key ACK":
						if d[2] == 0x67 && d[3] == 0x52 {
							d[4] = 0
						}
					case "mode refused":
						if d[1] == 1 && d[2] == 0x50 {
							copy(d, []byte{0x5f, 3, 0x7f, 0x10, 0x22})
						}
					case "negative seed":
						if d[1] == 0x10 {
							copy(d, []byte{0x5f, 3, 0x7f, 0x27, 0x35})
						}
					case "pending then seed":
						if d[1] == 0x10 && !pending {
							pending = true
							fr := ecu.Frame{ID: f.ID, Data: bytes.Clone(d)}
							held = &fr
							copy(d, []byte{0x5f, 3, 0x7f, 0x27, 0x78})
						}
					case "pending timeout":
						if d[2] == 0x7e {
							copy(d, []byte{0x5f, 3, 0x7f, 0x3e, 0x78})
						}
					case "P5":
						if d[2] == 0x7e {
							copy(d, []byte{0x5f, 3, 0x7f, 0x3e, 0x13})
						} else if d[2] == 0x7f && d[3] == 0x3e {
							copy(d, []byte{0x5f, 2, 0x7e, 0})
						}
					}
					return f, true
				},
				schedule: func(now, deadline int64) (int64, ecu.Frame, bool) {
					if held != nil {
						f := *held
						held = nil
						return now, f, true
					}
					return 0, ecu.Frame{}, false
				},
			})
			want := mode == "present" || mode == "absent" || mode == "pending then seed"
			if res.ok != want {
				t.Fatalf("ok=%v: %s\n%s", res.ok, res.text, strings.Join(res.log, "\n"))
			}
			for _, s := range link.sent {
				if s.f.ID != 0x750 {
					t.Fatalf("gateway preparation sent ECU command %X", s.f.ID)
				}
			}
			if mode == "present" {
				expected := []string{"5f013eaaaaaaaaaa", "5f022751aaaaaaaa", "5f300100aaaaaaaa", "5f300100aaaaaaaa", "5f300100aaaaaaaa", "5f10122752332eb7", "5f21e6080ae28e0c", "5f2265a0d58cccca", "5f230aaaaaaaaaaa", "5f021060aaaaaaaa"}
				if len(link.sent) != len(expected) {
					t.Fatalf("sent %d frames", len(link.sent))
				}
				for i, s := range expected {
					want, _ := hex.DecodeString(s)
					if !bytes.Equal(want, link.sent[i].f.Data) {
						t.Fatalf("frame %d: %x", i, link.sent[i].f.Data)
					}
				}
			}
		})
	}
}
