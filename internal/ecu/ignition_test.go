package ecu

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"
)

type ignitionCase struct {
	Name     string
	Replies  [][]string
	Requests []string
	OK       bool
}

// Literal payloads from the CUW branch analysis, independent of the virtual
// ignition model and the production sequence/bit-manipulation code.
func TestIgnitionBranches(t *testing.T) {
	data, err := os.ReadFile("testdata/ignition.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []ignitionCase
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			l := &ignitionScriptLink{t: t, tc: tc}
			b := programmingBus{ctx: context.Background(), link: l, fast: true}
			err := b.prepareIgnition()
			if (err == nil) != tc.OK {
				t.Fatalf("error %v; success=%v", err, tc.OK)
			}
			if l.step != len(tc.Requests) {
				t.Fatalf("sent %d of %d requests", l.step, len(tc.Requests))
			}
		})
	}
}

type ignitionScriptLink struct {
	gatewayQueue
	t    *testing.T
	tc   ignitionCase
	step int
}

func (l *ignitionScriptLink) Send(f Frame) error {
	l.t.Helper()
	if l.step >= len(l.tc.Requests) {
		l.t.Fatalf("unexpected extra command %x: %x", f.ID, f.Data)
	}
	p := gatewayHex(l.tc.Requests[l.step])
	want := bytes.Repeat([]byte{0xaa}, 8)
	want[0], want[1] = 0xe9, byte(len(p))
	copy(want[2:], p)
	if f.ID != 0x750 || !bytes.Equal(f.Data, want) {
		l.t.Fatalf("request %d: %x %x, want 750 %x", l.step, f.ID, f.Data, want)
	}
	for _, s := range l.tc.Replies[l.step] {
		r := gatewayHex(s)
		d := make([]byte, 8)
		d[0], d[1] = 0xe9, byte(len(r))
		copy(d[2:], r)
		l.queue = append(l.queue, Frame{0x758, d})
	}
	l.step++
	return nil
}

func TestIgnitionOrderingAndPowerCycle(t *testing.T) {
	img := writeFixture(t, false)
	for _, legacy := range []bool{false, true} {
		v, err := NewVirtualProgram(img, img)
		if err != nil {
			t.Fatal(err)
		}
		v.Gateway = true
		v.SetIgnition(VirtualIgnitionConfig{Settings: [2]byte{0xd3, 0xa5}, Legacy: legacy})
		l := &gatewayTestLink{Link: v}
		b := programmingBus{ctx: context.Background(), link: l, fast: true}
		if err := b.arm(); err != nil {
			t.Fatal(err)
		}
		if !v.loader || !v.ignition.cancelled || !v.gatewayOpen || v.blank {
			t.Fatal("incomplete preparation or unintended erase")
		}
		if l.sent[0].ID != 0x750 || l.sent[0].Data[0] != 0xe9 {
			t.Fatal("E9 was not first")
		}
		v.PowerCycle()
		if v.ignition.cancelled || v.ignition.session || v.gatewayOpen {
			t.Fatal("power cycle retained preparation")
		}
	}
}

func TestIgnitionFailureStopsBeforeArm(t *testing.T) {
	img := writeFixture(t, false)
	v, err := NewVirtualProgram(img, img)
	if err != nil {
		t.Fatal(err)
	}
	v.SetIgnition(VirtualIgnitionConfig{Settings: [2]byte{0xd3, 0xa5}})
	l := &gatewayTestLink{Link: v, alter: func(f Frame) (Frame, bool) {
		if f.ID == 0x758 && f.Data[0] == 0xe9 && f.Data[2] == 0x6e {
			f.Data = []byte{0xe9, 3, 0x7f, 0x2e, 0x22, 0, 0, 0}
		}
		return f, true
	}}
	if err := (programmingBus{ctx: context.Background(), link: l, fast: true}).arm(); err == nil {
		t.Fatal("ignored refusal")
	}
	for _, f := range l.sent {
		if f.ID != 0x750 || f.Data[0] != 0xe9 {
			t.Fatalf("sent %x before E9 completion", f)
		}
	}
	if v.blank || v.loader {
		t.Fatal("changed ECM")
	}
}

func TestIgnitionMalformedAndCancelled(t *testing.T) {
	for _, raw := range []string{"e900000000000000", "e910095003003201", "e9037f1078000000"} {
		q := &gatewayQueue{queue: []Frame{{0x758, gatewayHex(raw)}}}
		err := (programmingBus{ctx: context.Background(), link: q, fast: true}).prepareIgnition()
		if err == nil {
			t.Fatalf("accepted incomplete response %s", raw)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	q := &gatewayQueue{}
	if err := (programmingBus{ctx: ctx, link: q}).prepareIgnition(); err == nil {
		t.Fatal("ignored cancellation")
	}
}

type pendingDelayLink struct {
	gatewayQueue
	ready   time.Time
	pending bool
}

func (l *pendingDelayLink) Receive(d time.Time) (Frame, error) {
	if !l.pending {
		l.pending = true
		l.ready = time.Now().Add(1200 * time.Millisecond)
		return Frame{0x758, gatewayHex("e9037f1078000000")}, nil
	}
	if time.Now().Before(l.ready) {
		time.Sleep(time.Until(minDeadline(d, l.ready)))
		if time.Now().Before(l.ready) {
			return Frame{}, os.ErrDeadlineExceeded
		}
	}
	return l.gatewayQueue.Receive(d)
}
func TestIgnitionPendingExtendsReceiveWithoutResending(t *testing.T) {
	l := &pendingDelayLink{gatewayQueue: gatewayQueue{queue: []Frame{
		{0x758, gatewayHex("e9065003003201f4")},
		{0x758, gatewayHex("e905622001000000")},
	}}}
	err := (programmingBus{ctx: context.Background(), link: l}).prepareIgnition()
	if err != nil {
		t.Fatal(err)
	}
	if len(l.sent) != 2 {
		t.Fatalf("sent %d requests, expected session once then read", len(l.sent))
	}
}
