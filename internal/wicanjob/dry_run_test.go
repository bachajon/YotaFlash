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
				// Final 02 on both cores still requires the complete transfer and 65.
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
						for _, p := range job.Parts {
							id := uint16(1)
							if p.Module.Name == "transmission" {
								id = 3
							}
							if toolSent(link.sent, id, 0x17) != 1 || toolSent(link.sent, id, 0x65) != 1 || toolSent(link.sent, id, 0x42) != 0 {
								t.Errorf("%s did not complete compare and close before hold", p.Module.Name)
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
					for _, p := range job.Parts {
						id, got := uint16(1), v.Engine()
						if p.Module.Name == "transmission" {
							id, got = 3, v.Gearbox()
						}
						want, _ := u.Part(p.Module.Name)
						if toolSent(link.sent, id, 0x76) != 2 || !bytes.Equal(got, want.Image.Data) {
							t.Errorf("%s did not reopen and write its target", p.Module.Name)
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
