package wicanjob

import (
	"bytes"
	"strings"
	"testing"

	"github.com/bachajon/YotaFlash/internal/ecu"
)

// Run the actual Berry script through the firmware VM against the same erased
// application / healthy sibling fixture used for the external-tool captures.
// Synthetic images keep this regression independent of downloaded CUW files.
func TestScriptColdRecoveryPreparesHealthyPeer(t *testing.T) {
	for _, module := range []string{"engine", "transmission"} {
		for _, kind := range []string{"bin", "cuw"} {
			t.Run(module+"/"+kind, func(t *testing.T) {
				u := syntheticPreverifyUpdate(t)
				engine, _ := u.Part("engine")
				tcm, _ := u.Part("transmission")
				part, _ := u.Part(module)
				sd := t.TempDir()
				var params map[string]any
				if kind == "bin" {
					_, params = jobForSource(t, bench(t, u), Source{BIN: part.Image.Data}, ModeWrite, sd)
				} else {
					sel, _ := u.Select(module)
					_, params = jobFor(t, bench(t, u), sel, ModeWrite, sd)
				}
				params["mode"] = ModeRecover
				b, err := ecu.NewVirtualBench(ecu.BenchConfig{Engine: engine.Image.Data,
					Identity: ecu.VirtualIdentity{TCM: true, Gearbox: tcm.Image.Data}, Write: true,
					Gateway: true, Ignition: &ecu.VirtualIgnitionConfig{Legacy: true}, StartErased: module})
				if err != nil {
					t.Fatal(err)
				}
				p := b.Connect()
				defer p.Close()
				link := &tap{Link: p}
				res := runSim(t, link, sd, params, simHooks{args: []string{"-locked", "1"}, answer: func(string, string) string { return "power-cycled" }})
				if !res.ok {
					t.Fatalf("%s\n%s", res.text, strings.Join(res.log, "\n"))
				}
				peer, peerDiag, peerImage, targetDiag := "transmission", uint16(0x701), tcm.Image.Data, uint16(0x700)
				if module == "transmission" {
					peer, peerDiag, peerImage, targetDiag = "engine", 0x700, engine.Image.Data, 0x701
				}
				if !b.Status().GatewayOpen || toolSent(link.sent, peerDiag, 0x31) != 1 || toolSent(link.sent, targetDiag, 0x31) != 0 || toolSent(link.sent, targetDiag, 0x27) != 0 {
					t.Fatalf("incorrect recovery preparation: %+v", b.Status())
				}
				if !bytes.Equal(b.Image(module), part.Image.Data) || !bytes.Equal(b.Image(peer), peerImage) {
					t.Fatal("recovery target differs or healthy sibling flash changed")
				}
				for _, e := range res.events {
					if strings.HasPrefix(e, "commit ") {
						break
					}
					if e == "state untouched" {
						t.Fatal("cold recovery reported erased flash as untouched before commit")
					}
				}
			})
		}
	}
}

func TestScriptRecoveryPreparationStopsOnRefusal(t *testing.T) {
	for _, mode := range []string{"gateway", "TCM session", "TCM security"} {
		t.Run(mode, func(t *testing.T) {
			u := syntheticPreverifyUpdate(t)
			engine, _ := u.Part("engine")
			tcm, _ := u.Part("transmission")
			sd := t.TempDir()
			_, params := jobForSource(t, bench(t, u), Source{BIN: engine.Image.Data}, ModeWrite, sd)
			params["mode"] = ModeRecover
			b, err := ecu.NewVirtualBench(ecu.BenchConfig{Engine: engine.Image.Data,
				Identity: ecu.VirtualIdentity{TCM: true, Gearbox: tcm.Image.Data}, Write: true, Gateway: true, StartErased: "engine"})
			if err != nil {
				t.Fatal(err)
			}
			p := b.Connect()
			defer p.Close()
			link := &tap{Link: p}
			res := runSim(t, link, sd, params, simHooks{answer: func(string, string) string { return "power-cycled" }, recv: func(f ecu.Frame) (ecu.Frame, bool) {
				switch {
				case mode == "gateway" && f.ID == 0x758 && bytes.HasPrefix(f.Data, []byte{0x5f, 3, 0x67, 0x52}):
					return ecu.Frame{ID: f.ID, Data: []byte{0x5f, 3, 0x7f, 0x27, 0x35, 0, 0, 0}}, true
				case mode == "TCM session" && f.ID == 0x709 && bytes.HasPrefix(f.Data, []byte{6, 0x50, 2}):
					return ecu.Frame{ID: f.ID, Data: []byte{3, 0x7f, 0x10, 0x22, 0, 0, 0, 0}}, true
				case mode == "TCM security" && f.ID == 0x709 && bytes.HasPrefix(f.Data, []byte{6, 0x67, 1}):
					return ecu.Frame{ID: f.ID, Data: []byte{3, 0x7f, 0x27, 0x35, 0, 0, 0, 0}}, true
				}
				return f, true
			}})
			if res.ok || hasEvent(res, "commit") || toolSent(link.sent, 1, 0x42) != 0 || toolSent(link.sent, 3, 0x42) != 0 {
				t.Fatalf("ignored %s refusal: %s", mode, res.text)
			}
			if !bytes.Equal(b.Image("engine"), bytes.Repeat([]byte{0xff}, len(engine.Image.Data))) || !bytes.Equal(b.Image("transmission"), tcm.Image.Data) {
				t.Fatal("refused preparation changed flash")
			}
		})
	}
}

func TestScriptStillPoweredRecoveryKeepsSession(t *testing.T) {
	u := syntheticPreverifyUpdate(t)
	part, _ := u.Part("engine")
	sd := t.TempDir()
	v := bench(t, u)
	v.Gateway = true
	v.Restartable = true // Existing session restart remains a fixture assumption.
	_, params := jobForSource(t, v, Source{BIN: part.Image.Data}, ModeWrite, sd)
	params["retries"], params["outage_s"] = 0, 10
	ref := bench(t, u)
	ref.Gateway = true
	reference := &tap{Link: ref}
	if res := runSim(t, reference, sd, params, simHooks{}); !res.ok {
		t.Fatal(res.text)
	}
	cut := &cutter{link: v, from: frameIndex(reference.sent, 1, []byte{0x42, 0, 0}, 1) + 1, to: 1 << 30}
	if cut.from <= 1 {
		t.Fatal("missing full erase in reference")
	}
	res := runSim(t, &tap{Link: v}, sd, params, simHooks{send: cut.send})
	if res.ok {
		t.Fatal("cut transfer succeeded")
	}
	params["mode"] = ModeRecover
	link := &tap{Link: v}
	res = runSim(t, link, sd, params, simHooks{args: []string{"-locked", "1"}, answer: func(string, string) string { return "still-powered" }})
	if !res.ok || !bytes.Equal(v.Engine(), part.Image.Data) {
		t.Fatalf("recovery: %s", res.text)
	}
	if toolSent(link.sent, 0x750) != 0 || toolSent(link.sent, 0x700, 0x31) != 0 || toolSent(link.sent, 0x701, 0x31) != 0 {
		t.Fatal("still-powered recovery repeated gateway preparation or arm")
	}
}
