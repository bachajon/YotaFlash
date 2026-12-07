package wicanjob

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/bachajon/YotaFlash/internal/ecu"
)

type ignitionCase struct {
	Name     string
	Replies  [][]string
	Requests []string
	OK       bool
}

type ignitionScriptLink struct {
	t     *testing.T
	tc    ignitionCase
	step  int
	queue []ecu.Frame
}

func (l *ignitionScriptLink) Send(f ecu.Frame) error {
	l.t.Helper()
	if l.step >= len(l.tc.Requests) {
		l.t.Errorf("extra command %x %x", f.ID, f.Data)
		return os.ErrInvalid
	}
	p, _ := hex.DecodeString(l.tc.Requests[l.step])
	want := bytes.Repeat([]byte{0xaa}, 8)
	want[0], want[1] = 0xe9, byte(len(p))
	copy(want[2:], p)
	if f.ID != 0x750 || !bytes.Equal(f.Data, want) {
		l.t.Errorf("request %d: %x %x want 750 %x", l.step, f.ID, f.Data, want)
		return os.ErrInvalid
	}
	for _, s := range l.tc.Replies[l.step] {
		r, _ := hex.DecodeString(s)
		d := make([]byte, 8)
		d[0], d[1] = 0xe9, byte(len(r))
		copy(d[2:], r)
		l.queue = append(l.queue, ecu.Frame{ID: 0x758, Data: d})
	}
	l.step++
	return nil
}
func (l *ignitionScriptLink) Receive(time.Time) (ecu.Frame, error) {
	if len(l.queue) == 0 {
		return ecu.Frame{}, os.ErrDeadlineExceeded
	}
	f := l.queue[0]
	l.queue = l.queue[1:]
	return f, nil
}
func (l *ignitionScriptLink) Close() error { return nil }

func TestScriptIgnitionBranches(t *testing.T) {
	data, err := os.ReadFile("../ecu/testdata/ignition.json")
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
			res := runSim(t, &tap{Link: l}, t.TempDir(), nil, simHooks{source: gatewaySource("can_start()\nprepare_ignition()\nreturn true\n")})
			if res.ok != tc.OK || l.step != len(tc.Requests) {
				t.Fatalf("ok=%v step=%d: %s\n%s", res.ok, l.step, res.text, strings.Join(res.log, "\n"))
			}
		})
	}
}

func TestScriptIgnitionPendingBeyondInitialTimeout(t *testing.T) {
	v := gatewayFixture(t)
	v.SetIgnition(ecu.VirtualIgnitionConfig{Settings: [2]byte{0xd3, 0xa5}})
	link := &tap{Link: v}
	var held *ecu.Frame
	injected := false
	res := runSim(t, link, t.TempDir(), nil, simHooks{
		source: gatewaySource("can_start()\nprepare_ignition()\nprepare_gateway()\nreturn true\n"),
		recv: func(f ecu.Frame) (ecu.Frame, bool) {
			if !injected && f.ID == 0x758 && f.Data[0] == 0xe9 {
				injected = true
				copyFrame := ecu.Frame{ID: f.ID, Data: bytes.Clone(f.Data)}
				held = &copyFrame
				return ecu.Frame{ID: 0x758, Data: []byte{0xe9, 3, 0x7f, 0x10, 0x78, 0, 0, 0}}, true
			}
			return f, true
		},
		schedule: func(now, deadline int64) (int64, ecu.Frame, bool) {
			if held != nil && now+2_000_000 <= deadline {
				f := *held
				held = nil
				return now + 2_000_000, f, true
			}
			return 0, ecu.Frame{}, false
		},
	})
	if !res.ok || !injected || held != nil {
		t.Fatalf("delayed E9 response: %s", res.text)
	}
	first := link.sent[0].f
	if first.ID != 0x750 || first.Data[0] != 0xe9 {
		t.Fatal("E9 was not first")
	}
}

func TestScriptIgnitionPendingHasTotalLimit(t *testing.T) {
	v := gatewayFixture(t)
	v.SetIgnition(ecu.VirtualIgnitionConfig{Settings: [2]byte{0xd3, 0xa5}})
	l := &tap{Link: v}
	pending := ecu.Frame{ID: 0x758, Data: []byte{0xe9, 3, 0x7f, 0x10, 0x78, 0, 0, 0}}
	res := runSim(t, l, t.TempDir(), nil, simHooks{
		source: gatewaySource("can_start()\nprepare_ignition()\nreturn true\n"),
		recv:   func(ecu.Frame) (ecu.Frame, bool) { return pending, true },
		schedule: func(now, deadline int64) (int64, ecu.Frame, bool) {
			if now+1_000_000 <= deadline {
				return now + 1_000_000, pending, true
			}
			return 0, ecu.Frame{}, false
		},
	})
	if res.ok || !strings.Contains(res.text, "180 seconds") || len(l.sent) != 1 {
		t.Fatalf("unbounded pending or resent request: %s, %d requests", res.text, len(l.sent))
	}
}

func TestScriptIgnitionRefusalStopsBeforeArm(t *testing.T) {
	u := syntheticPreverifyUpdate(t)
	v := bench(t, u)
	v.Gateway = true
	v.SetIgnition(ecu.VirtualIgnitionConfig{Settings: [2]byte{0xd3, 0xa5}})
	sd := t.TempDir()
	j, _ := jobFor(t, v, u, ModeWrite, sd)
	l := &tap{Link: v}
	res := runSim(t, l, sd, stage(t, sd, j), simHooks{recv: func(f ecu.Frame) (ecu.Frame, bool) {
		if f.ID == 0x758 && f.Data[0] == 0xe9 && f.Data[2] == 0x6e {
			return ecu.Frame{ID: 0x758, Data: []byte{0xe9, 3, 0x7f, 0x2e, 0x22, 0, 0, 0}}, true
		}
		return f, true
	}})
	if res.ok || hasEvent(res, "commit") || toolSent(l.sent, 0x700, 0x31) != 0 || toolSent(l.sent, 0x701, 0x31) != 0 {
		t.Fatalf("ignored E9 refusal: %s", res.text)
	}
	for _, s := range l.sent {
		if s.f.ID == 0x750 && s.f.Data[0] == 0x5f {
			t.Fatal("authenticated gateway after refused E9 write")
		}
	}
}
