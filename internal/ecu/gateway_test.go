package ecu

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

func gatewayHex(s string) []byte {
	b, err := hex.DecodeString(s)
	if err != nil {
		panic(err)
	}
	return b
}

// Fixed frames from the independently generated AES test vector; not built by
// the production transport or key calculator.
func gatewaySequence() []Frame {
	var frames []Frame
	for _, s := range []string{
		"5f013eaaaaaaaaaa", "5f022751aaaaaaaa",
		"5f300100aaaaaaaa", "5f300100aaaaaaaa", "5f300100aaaaaaaa",
		"5f10122752332eb7", "5f21e6080ae28e0c", "5f2265a0d58cccca", "5f230aaaaaaaaaaa",
		"5f021060aaaaaaaa",
	} {
		frames = append(frames, Frame{0x750, gatewayHex(s)})
	}
	return frames
}

func TestGatewayKeyVectors(t *testing.T) {
	for _, v := range [][2]string{
		{"00000000000000000000000000000000", "46cff98a13ee6da50d190137023bfc08"},
		{"000102030405060708090a0b0c0d0e0f", "332eb7e6080ae28e0c65a0d58cccca0a"},
		{"ffffffffffffffffffffffffffffffff", "eb69688e3de932e9d907a703a66c8fc7"},
		{"e69a9e00000000000000000000000000", "97744c359fb1f8f4c5bb6faaf883e621"},
	} {
		got, err := gatewayKey(gatewayHex(v[0]))
		if err != nil || !bytes.Equal(got, gatewayHex(v[1])) {
			t.Fatalf("%s: %x %v", v[0], got, err)
		}
	}
	for _, n := range []int{0, 15, 17} {
		if _, err := gatewayKey(make([]byte, n)); err == nil {
			t.Fatalf("accepted seed length %d", n)
		}
	}
}

type gatewayTestLink struct {
	Link
	sent  []Frame
	alter func(Frame) (Frame, bool)
}

func (l *gatewayTestLink) Send(f Frame) error {
	l.sent = append(l.sent, Frame{f.ID, bytes.Clone(f.Data)})
	return l.Link.Send(f)
}
func (l *gatewayTestLink) Receive(d time.Time) (Frame, error) {
	for {
		f, err := l.Link.Receive(d)
		if err != nil {
			return f, err
		}
		if l.alter == nil {
			return f, nil
		}
		if f, ok := l.alter(f); ok {
			return f, nil
		}
	}
}

func TestGatewayPreparationAndFailures(t *testing.T) {
	for _, mode := range []string{"present", "absent", "truncated seed", "sequence", "bad key ACK", "mode refused", "negative seed", "wrong address", "pending then seed", "cancelled"} {
		t.Run(mode, func(t *testing.T) {
			img := writeFixture(t, false)
			v, err := NewVirtualProgram(img, img)
			if err != nil {
				t.Fatal(err)
			}
			v.Gateway = mode != "absent"
			l := &gatewayTestLink{Link: v}
			pending := false
			l.alter = func(f Frame) (Frame, bool) {
				d := f.Data
				if f.ID != 0x758 {
					return f, true
				}
				d = bytes.Clone(d)
				f.Data = d
				switch mode {
				case "truncated seed":
					if d[1] == 0x21 {
						return f, false
					}
				case "sequence":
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
				case "wrong address":
					d[0] = 0xe9
				case "pending then seed":
					if d[1] == 0x10 && !pending {
						pending = true
						v.queue = append([]Frame{{f.ID, bytes.Clone(d)}}, v.queue...)
						copy(d, []byte{0x5f, 3, 0x7f, 0x27, 0x78})
					}
				}
				return f, true
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if mode == "cancelled" {
				cancel()
			}
			b := programmingBus{ctx: ctx, link: l, fast: true}
			err = b.prepareGateway()
			success := mode == "present" || mode == "absent" || mode == "wrong address" || mode == "pending then seed"
			if (err == nil) != success {
				t.Fatalf("error %v", err)
			}
			if mode == "present" || mode == "pending then seed" {
				if !v.gatewayOpen {
					t.Fatal("gateway not in programming mode")
				}
			}
			if mode == "present" {
				expected := gatewaySequence()
				if len(l.sent) != len(expected) {
					t.Fatalf("%d frames: %+v", len(l.sent), l.sent)
				}
				for i, f := range expected {
					if l.sent[i].ID != f.ID || !bytes.Equal(l.sent[i].Data, f.Data) {
						t.Fatalf("frame %d: %x want %x", i, l.sent[i].Data, f.Data)
					}
				}
			}
			for _, f := range l.sent {
				if f.ID != 0x750 {
					t.Fatal("preparation sent ECU command")
				}
			}
			if v.blank || v.loader {
				t.Fatal("gateway failure changed ECM flash/loader")
			}
		})
	}
}

func TestIntegrationGatewayArmOrdering(t *testing.T) {
	img := writeFixture(t, false)
	v, err := NewVirtualProgram(img, img)
	if err != nil {
		t.Fatal(err)
	}
	v.Gateway = true
	l := &gatewayTestLink{Link: v}
	b := programmingBus{ctx: context.Background(), link: l, fast: true}
	if err = b.arm(); err != nil {
		t.Fatal(err)
	}
	if !v.loader || !v.gatewayOpen || v.blank {
		t.Fatalf("arm state loader=%v gateway=%v erased=%v", v.loader, v.gatewayOpen, v.blank)
	}
	// Existing integration playthroughs exercise complete BIN/CUW transfers with
	// VirtualBench. This assertion keeps authentication before any core session.
	firstCore := -1
	lastGateway := -1
	for i, f := range l.sent {
		if f.ID == 0x750 {
			lastGateway = i
		}
		if f.ID == 0x700 || f.ID == 0x701 {
			if firstCore < 0 {
				firstCore = i
			}
		}
	}
	if lastGateway >= firstCore {
		t.Fatal("core session preceded gateway preparation")
	}
}

func TestVirtualGatewayRejectsSeedOnlyAndBadKey(t *testing.T) {
	var g virtualGateway
	if got := g.request([]byte{0x10, 0x60}); !bytes.Equal(got, []byte{0x7f, 0x10, 0x33}) {
		t.Fatalf("mode without auth: %x", got)
	}
	g.request([]byte{0x27, 0x51})
	if g.open || g.authenticated {
		t.Fatal("seed alone unlocked gateway")
	}
	got := g.request(append([]byte{0x27, 0x52}, make([]byte, 16)...))
	if !bytes.Equal(got, []byte{0x7f, 0x27, 0x35}) {
		t.Fatalf("bad key: %x", got)
	}
}

type gatewayQueue struct {
	queue []Frame
	sent  []Frame
}

func (l *gatewayQueue) Send(f Frame) error { l.sent = append(l.sent, f); return nil }
func (l *gatewayQueue) Receive(time.Time) (Frame, error) {
	if len(l.queue) == 0 {
		return Frame{}, os.ErrDeadlineExceeded
	}
	f := l.queue[0]
	l.queue = l.queue[1:]
	return f, nil
}
func (l *gatewayQueue) Close() error { return nil }

func TestGatewayKeyTransmitFlowControl(t *testing.T) {
	for _, tc := range []struct {
		name     string
		controls []string
		ok       bool
	}{
		{"unlimited", []string{"5f30000000000000"}, true},
		{"two per block", []string{"5f30020000000000", "5f30000000000000"}, true},
		{"wait then continue", []string{"5f31000000000000", "5f30000000000000"}, true},
		{"overflow", []string{"5f32000000000000"}, false},
		{"invalid STmin", []string{"5f30008000000000"}, false},
		{"wait then timeout", []string{"5f31000000000000"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := &gatewayQueue{}
			for _, raw := range tc.controls {
				l.queue = append(l.queue, Frame{0x758, gatewayHex(raw)})
			}
			if tc.ok {
				l.queue = append(l.queue, Frame{0x758, gatewayHex("5f03675234000000")})
			}
			g := gatewayTransport{programmingBus: programmingBus{ctx: context.Background(), link: l, fast: true}, address: 0x5f}
			r, err := g.request(gatewayHex("2752332eb7e6080ae28e0c65a0d58cccca0a"), time.Second)
			if (err == nil) != tc.ok {
				t.Fatalf("response=%x error=%v", r, err)
			}
			if !tc.ok {
				if len(l.sent) != 1 || gatewaySilent(err) {
					t.Fatalf("flow-control failure sent %d frames, silence=%v", len(l.sent), gatewaySilent(err))
				}
				return
			}
			want := gatewaySequence()[5:9]
			if !bytes.Equal(r, []byte{0x67, 0x52, 0x34}) || len(l.sent) != len(want) {
				t.Fatalf("response=%x frames=%v", r, l.sent)
			}
			for i := range want {
				if !bytes.Equal(l.sent[i].Data, want[i].Data) {
					t.Fatalf("frame %d: %x, want %x", i, l.sent[i].Data, want[i].Data)
				}
			}
		})
	}
}

func TestGatewayNeverTreatsIncompleteReplyAsAbsent(t *testing.T) {
	for _, raw := range []string{"5f037f3e78000000", "5f10127e00000000", "5f037f3e13000000", "5f007e0000000000"} {
		l := &gatewayQueue{queue: []Frame{{0x758, gatewayHex(raw)}}}
		b := programmingBus{ctx: context.Background(), link: l, fast: true}
		if err := b.prepareGateway(); err == nil {
			t.Fatalf("accepted incomplete/refused %s", raw)
		}
	}
	l := &gatewayQueue{queue: []Frame{{0x758, gatewayHex("5f037f3e13000000")}, {0x758, gatewayHex("5f027e0000000000")}}}
	b := programmingBus{ctx: context.Background(), link: l, fast: true}
	if err := b.prepareGateway(); err == nil || !strings.Contains(err.Error(), "P5") {
		t.Fatalf("P5: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	b.ctx = ctx
	if err := b.prepareGateway(); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestIntegrationGatewayFullDryRunBothCores(t *testing.T) {
	for _, adapter := range []bool{false, true} {
		v, targets := sessionBench(t, 0x200000)
		v.Gateway = true
		v.SetIgnition(VirtualIgnitionConfig{Settings: [2]byte{0xd3, 0xa5}})
		engine, tcm := bytes.Clone(v.Engine()), bytes.Clone(v.Gearbox())
		var link Link = v
		if adapter {
			link = &virtualISOAdapter{Link: v}
		}
		var proof VerifySession
		reports, err := VerifyAll(context.Background(), link, targets, &proof, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(reports) != 2 || proof.state == nil || v.erases != 0 || !v.gatewayOpen {
			t.Fatalf("reports=%d erases=%d gateway=%v", len(reports), v.erases, v.gatewayOpen)
		}
		if !bytes.Equal(engine, v.Engine()) || !bytes.Equal(tcm, v.Gearbox()) {
			t.Fatal("dry run modified flash")
		}
	}
}
