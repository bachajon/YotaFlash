package wicanjob

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/bachajon/YotaFlash/internal/ecu"
)

// These tests use synthetic flash and the real Berry VM, including native
// login interlocks. Nothing relies on proprietary CUWs or a physical adapter.
func TestScriptDryRunFirst(t *testing.T) {
	for _, kind := range []string{"CUW both", "engine BIN", "TCM BIN"} {
		for _, answer := range []string{"write", "cancel"} {
			t.Run(kind+"/"+answer, func(t *testing.T) {
				u := syntheticPreverifyUpdate(t)
				v := bench(t, u)
				v.Gateway = kind == "CUW both"
				v.SetIgnition(ecu.VirtualIgnitionConfig{Settings: [2]byte{0xd3, 0xa5}})
				sd := t.TempDir()
				var job Job
				if kind == "CUW both" {
					job, _ = jobFor(t, v, u, ModeWrite, sd)
				} else {
					module := "engine"
					if kind == "TCM BIN" {
						module = "transmission"
					}
					part, _ := u.Part(module)
					job, _ = jobForSource(t, v, Source{BIN: part.Image.Data}, ModeWrite, sd)
				}
				job.DryRunFirst = true
				job.Preverify = true // A full dry run supersedes the older per-part preverify.
				// Final 02 still requires the complete transfer and status ACKs.
				// Only a core switch sends 65; the first write target stays open.
				v.Engine()[0x40000] ^= 1
				v.Gearbox()[0x40000] ^= 1
				engine, tcm := bytes.Clone(v.Engine()), bytes.Clone(v.Gearbox())
				link := &tap{Link: v}
				prompts, authorized := 0, false
				res := runSim(t, link, sd, stage(t, sd, job), simHooks{
					answer: func(text, choices string) string {
						prompts++
						if text != DryRunReady || choices != "write,cancel" {
							t.Errorf("unexpected prompt: %q / %q", text, choices)
						}
						if !bytes.Equal(engine, v.Engine()) || !bytes.Equal(tcm, v.Gearbox()) {
							t.Error("flash changed before authorization")
						}
						for i, p := range job.Parts {
							id := uint16(1)
							if p.Module.Name == "transmission" {
								id = 3
							}
							closes := 1
							if i == 0 {
								closes = 0
							}
							if toolSent(link.sent, id, 0x17) != 1 || toolSent(link.sent, id, 0x65) != closes || toolSent(link.sent, id, 0x42) != 0 {
								t.Errorf("%s did not complete compare with the expected retained loader", p.Module.Name)
							}
						}
						authorized = answer == "write"
						return answer
					},
					abort: func(kind, text string) bool {
						if kind == "commit" && !authorized {
							t.Error("flash_commit before authorization")
						}
						return false
					},
				})
				if !res.ok || prompts != 1 {
					t.Fatalf("prompts=%d ok=%v: %s\n%s", prompts, res.ok, res.text, strings.Join(res.log, "\n"))
				}
				if toolSent(link.sent, 0x700, 0x31) != 1 || toolSent(link.sent, 0x701, 0x31) != 1 {
					t.Error("expected exactly one arm per core")
				}
				if kind == "CUW both" {
					var comparisons, erases []uint16
					for _, sent := range link.sent {
						for _, id := range []uint16{1, 3} {
							if singleFrame(sent.f, id, 0x17) {
								comparisons = append(comparisons, id)
							}
							if singleFrame(sent.f, id, 0x42) {
								erases = append(erases, id)
							}
						}
					}
					if fmt.Sprint(comparisons[:2]) != "[1 3]" || answer == "write" && fmt.Sprint(erases) != "[3 1]" {
						t.Errorf("compare order %v, erase order %v", comparisons, erases)
					}
				}
				if answer == "cancel" {
					if res.text != DryRunCancelled || hasEvent(res, "commit") || !bytes.Equal(engine, v.Engine()) || !bytes.Equal(tcm, v.Gearbox()) {
						t.Fatal("cancel changed flash or committed")
					}
				} else {
					for i, p := range job.Parts {
						id, got := uint16(1), v.Engine()
						if p.Module.Name == "transmission" {
							id, got = 3, v.Gearbox()
						}
						want, _ := u.Part(p.Module.Name)
						passes := 1
						if !p.BIN() {
							passes = 2
						} // Dry run, then strict CUW post-write compare.
						if toolSent(link.sent, id, 0x17) != passes {
							t.Errorf("%s repeated a pre-write comparison", p.Module.Name)
						}
						opens := 2
						if i == 0 {
							opens = 1
						}
						if toolSent(link.sent, id, 0x76) != opens || !bytes.Equal(got, want.Image.Data) {
							t.Errorf("%s: expected %d loader opens and a matching write", p.Module.Name, opens)
						}
					}
				}
			})
		}
	}
}

func TestScriptDryRunBothNoPrompt(t *testing.T) {
	u := syntheticPreverifyUpdate(t)
	v := bench(t, u)
	engine, tcm := bytes.Clone(v.Engine()), bytes.Clone(v.Gearbox())
	sd := t.TempDir()
	job, _ := jobFor(t, v, u, ModeVerify, sd)
	link := &tap{Link: v}
	res := runSim(t, link, sd, stage(t, sd, job), simHooks{answer: func(text, choices string) string {
		t.Errorf("verify-only prompted: %q", text)
		return "cancel"
	}})
	if !res.ok || res.text != "engine matches, TCM matches" || hasEvent(res, "commit") || toolSent(link.sent, 0x720, 0x80) != 0 {
		t.Fatalf("verify-only: %v %s", res.ok, res.text)
	}
	for _, id := range []uint16{1, 3} {
		if toolSent(link.sent, id, 0x65) != 1 || toolSent(link.sent, id, 0x42) != 0 {
			t.Errorf("loader %d: missing close or unexpected erase", id)
		}
	}
	if !bytes.Equal(engine, v.Engine()) || !bytes.Equal(tcm, v.Gearbox()) {
		t.Fatal("verify-only changed flash")
	}
}

func TestScriptDryRun65FailureNeverAuthorizes(t *testing.T) {
	for _, tx := range []uint16{1, 3} {
		t.Run(fmt.Sprint(tx), func(t *testing.T) {
			u := syntheticPreverifyUpdate(t)
			v := bench(t, u)
			engine, tcm := bytes.Clone(v.Engine()), bytes.Clone(v.Gearbox())
			sd := t.TempDir()
			job, _ := jobFor(t, v, u, ModeWrite, sd)
			job.DryRunFirst = true
			if tx == 3 {
				// The final TCM close now occurs only in a standalone dry run.
				job, _ = jobFor(t, v, u, ModeVerify, sd)
			}
			link := &tap{Link: v}
			closing := false
			res := runSim(t, link, sd, stage(t, sd, job), simHooks{
				send: func(f ecu.Frame) error {
					if singleFrame(f, tx, 0x65) {
						closing = true
					}
					return v.Send(f)
				},
				recv: func(f ecu.Frame) (ecu.Frame, bool) { return f, !closing || f.ID != tx+1 },
				answer: func(text, choices string) string {
					t.Error("missing 65 ACK reached authorization")
					return "write"
				},
			})
			if res.ok || !logHas(res, "dry-run close (65)") || hasEvent(res, "commit") || toolSent(link.sent, 1, 0x42) != 0 || toolSent(link.sent, 3, 0x42) != 0 || !bytes.Equal(engine, v.Engine()) || !bytes.Equal(tcm, v.Gearbox()) {
				t.Fatalf("65 failure: %v %s", res.ok, res.text)
			}
		})
	}
}

func TestDryRunRuntimeBudget(t *testing.T) {
	sc := Scripts{Enabled: true, MaxRuntimeMS: MinRuntimeMS}
	st := Status{Lock: "idle"}
	if Problem(sc, st, ModeWrite, true) == "" || Problem(sc, st, ModeWrite, false) != "" {
		t.Fatal("five-minute hold must have a separate runtime allowance")
	}
	sc.MaxRuntimeMS = DryRunRuntimeMS
	if Problem(sc, st, ModeWrite, true) != "" || DryRunRuntimeMS-MinRuntimeMS < 300000 {
		t.Fatal("insufficient runtime for full hold")
	}
}
