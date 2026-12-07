package ecu

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bachajon/YotaFlash/internal/firmware"
)

// sessionTap observes the wire order and injects faults without simulator-only
// shortcuts in the production path. Simulator results establish software
// behavior, not hardware support for a verify-to-write transition.
type sessionTap struct {
	*VirtualProgram
	events                    []string
	reads, arms, erases, ends int
	fault                     string
	closing                   bool
	cancel                    context.CancelFunc
}

func (p *sessionTap) Unwrap() Link { return p.VirtualProgram }
func (p *sessionTap) Send(f Frame) error {
	d := f.Data
	if (f.ID == 0x700 || f.ID == 0x701) && d[0] == 0x10 && d[2] == 0x23 {
		p.reads++
	}
	if f.ID == 0x720 && d[0] == 2 && d[1] == 0xa0 {
		p.arms++
	}
	if f.ID == 0x720 && d[0] == 1 && d[1] == 0x80 {
		p.ends++
	}
	if (f.ID == 1 || f.ID == 3) && d[0] > 0 && d[0] <= 7 {
		c := &p.programCore
		if f.ID == 3 {
			c = p.tcm
		}
		cmd := d[1]
		if cmd == 0x17 || cmd == 0x65 || cmd == 0x42 || cmd == 0x76 {
			p.events = append(p.events, fmt.Sprintf("%d:%02x", f.ID, cmd))
		}
		if cmd == 0x42 {
			p.erases++
		}
		if cmd == 0x17 && p.fault == "transfer" {
			return errCable
		}
		if cmd == 0x50 && c.stage == 20 && p.fault == "early02" {
			c.final, c.busy = 2, 0
		}
		if cmd == 0x65 {
			p.closing = true
			if p.fault == "send65" {
				return errCable
			}
		}
	}
	return p.VirtualProgram.Send(f)
}
func (p *sessionTap) Receive(d time.Time) (Frame, error) {
	if p.closing && p.fault == "missing65" {
		return Frame{}, os.ErrDeadlineExceeded
	}
	f, err := p.VirtualProgram.Receive(d)
	if p.closing && err == nil {
		p.closing = false
		if p.fault == "bad65" {
			f.Data = []byte{1, 0x00, 0, 0, 0, 0, 0, 0}
		}
		if p.fault == "cancel65" {
			p.cancel()
		}
	}
	return f, err
}

func sessionBench(t *testing.T, size int) (*sessionTap, []VerifyTarget) {
	t.Helper()
	cal := "89663-04B82-"
	if size == 0x180000 {
		cal = "89663-04B04-"
	}
	engine := dynamicSizeFixture(t, size, cal)
	tcm := tcmTarget(t, "89665-04014-")
	v, err := NewVirtualProgram(engine, engine)
	if err != nil {
		t.Fatal(err)
	}
	if err := v.SetTransmission(tcm, tcm); err != nil {
		t.Fatal(err)
	}
	// Deliberately reversed: comparisons must be engine first.
	return &sessionTap{VirtualProgram: v}, []VerifyTarget{
		{Transmission, ThroughputSource{Data: tcm}},
		{Engine, ThroughputSource{Data: engine}},
	}
}

func TestVerifyAllFullCoresAndReentry(t *testing.T) {
	for _, size := range []int{0x180000, 0x200000} {
		for _, mode := range []string{"BIN", "CUW", "adapter"} {
			t.Run(fmt.Sprintf("%x/%s", size, mode), func(t *testing.T) {
				v, targets := sessionBench(t, size)
				engine, tcm := bytes.Clone(v.Engine()), bytes.Clone(v.Gearbox())
				var link Link = v
				if mode == "adapter" {
					link = &virtualISOAdapter{Link: v}
				}
				if mode == "CUW" {
					for i := range targets {
						_, targets[i].Source.Records = firmware.NativeRecords(targets[i].Source.Data, true)
					}
				}
				var session VerifySession
				var notes []string
				reports, err := VerifyAll(context.Background(), link, targets, &session, func(m Module, note string) {
					if note == "arming" && v.reads != 6 {
						t.Fatalf("arm before all installed metadata: %d reads", v.reads)
					}
					if note == "login" {
						notes = append(notes, m.Name)
					}
				})
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(notes, []string{"engine", "transmission"}) {
					t.Fatal(notes)
				}
				if len(reports) != 2 || session.state == nil || v.arms != 3 || v.erases != 0 || v.ends != 0 {
					t.Fatalf("invalid session/reports: %+v", reports)
				}
				for i, count := range []int{size / 4096, 320} {
					r := reports[i]
					if r.Records != count || len(r.Passes) != 1 {
						t.Fatalf("report %+v", r)
					}
					p := r.Passes[0]
					if p.First != 0 || p.Last != count-1 || p.Bytes != r.RecordBytes || p.Error != "" || p.Mismatch {
						t.Fatalf("incomplete pass %+v", p)
					}
					if mode == "adapter" && (!p.AdapterISO || p.PDUs == 0 || p.Frames != 0) {
						t.Fatal(p)
					}
				}
				want := []string{"1:76", "1:17", "1:65", "3:76", "3:17"}
				if !reflect.DeepEqual(v.events, want) {
					t.Fatal(v.events)
				}
				if !v.tcm.loggedIn || v.tcm.stage != 21 {
					t.Fatal("final comparison did not retain the TCM loader")
				}
				// This test subsequently re-enters both cores. Explicitly release
				// the retained TCM first; the writer instead continues to erase.
				b := programmingBus{ctx: context.Background(), link: link, module: Transmission, fast: true}
				if err := b.closeComparison(); err != nil {
					t.Fatal(err)
				}
				// Exercise each previously closed core again, with the other core
				// checked between its two logins, without re-arming or power cycling.
				for _, target := range []VerifyTarget{targets[1], targets[0]} {
					b := programmingBus{ctx: context.Background(), link: link, module: target.Module, fast: true}
					installed := metadataOf(target.Source.Data)
					if err := b.login(installed.password(), []string{installed.calibration()}); err != nil {
						t.Fatal(err)
					}
					if _, err := b.comparisonMemory(len(target.Source.Data)); err != nil {
						t.Fatal(err)
					}
					_, records := firmware.NativeRecords(target.Source.Data, true)
					if err := b.verifyBeforeWrite(records); err != nil {
						t.Fatal(err)
					}
					if err := b.command([]byte{0x65}, time.Second); err != nil {
						t.Fatal(err)
					}
				}
				if !bytes.Equal(v.Engine(), engine) || !bytes.Equal(v.Gearbox(), tcm) {
					t.Fatal("dry run changed flash")
				}
			})
		}
	}
}

func TestVerifyAllMismatchAndFailures(t *testing.T) {
	for _, fault := range []string{"", "strict02", "early02", "transfer", "send65", "missing65", "bad65", "cancel65", "missing02ack"} {
		t.Run(fault, func(t *testing.T) {
			v, targets := sessionBench(t, 0x180000)
			engine, tcm := bytes.Clone(v.Engine()), bytes.Clone(v.Gearbox())
			// Full 04014 TCM mismatch, matching the observed record geometry.
			targets[0].Source.Data = bytes.Clone(tcm)
			targets[0].Source.Data[0x40000] ^= 1
			targets[0].Source.AllowMismatch = fault != "strict02"
			targets[1].Source.AllowMismatch = true
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			v.fault, v.cancel = fault, cancel
			var link Link = v
			if fault == "missing02ack" {
				// Reuse the status-ACK fault injector on the engine core.
				targets = targets[1:]
				targets[0].Source.Data = bytes.Clone(engine)
				targets[0].Source.Data[0x40000] ^= 1
				targets[0].Source.AllowMismatch = true
				link = &preverifyTap{VirtualProgram: v.VirtualProgram, fault: "missing closing ACK"}
			}
			var session VerifySession
			reports, err := VerifyAll(ctx, link, targets, &session, nil)
			if fault == "" {
				if err != nil || session.state == nil || !reports[1].Passes[0].Mismatch || reports[1].Passes[0].Last != 319 {
					t.Fatalf("full mismatch: %v %+v", err, reports)
				}
			} else {
				if err == nil || session.state != nil {
					t.Fatalf("failed check issued session: %v", err)
				}
				if fault == "cancel65" && !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			}
			if !bytes.Equal(v.Engine(), engine) || !bytes.Equal(v.Gearbox(), tcm) || v.erases != 0 || v.ends != 0 {
				t.Fatal("failed dry run changed flash")
			}
		})
	}
}

func TestVerifyAllStandaloneClosesBoth(t *testing.T) {
	v, targets := sessionBench(t, 0x180000)
	engine, tcm := bytes.Clone(v.Engine()), bytes.Clone(v.Gearbox())
	if _, err := VerifyAll(context.Background(), v, targets, nil, nil); err != nil {
		t.Fatal(err)
	}
	want := []string{"1:76", "1:17", "1:65", "3:76", "3:17", "3:65"}
	if !reflect.DeepEqual(v.events, want) || v.loggedIn || v.tcm.loggedIn || v.erases != 0 || v.ends != 0 {
		t.Fatalf("standalone comparison left an open login or changed flash: %v", v.events)
	}
	if !bytes.Equal(engine, v.Engine()) || !bytes.Equal(tcm, v.Gearbox()) {
		t.Fatal("standalone comparison changed flash")
	}
}

func TestVerifyAllDetailedRecordsNativeBlockDiffs(t *testing.T) {
	v, targets := sessionBench(t, 0x180000)
	engine, tcm := bytes.Clone(v.Engine()), bytes.Clone(v.Gearbox())
	for i := range targets {
		if targets[i].Module.Name == Engine.Name {
			targets[i].Source.Data = bytes.Clone(targets[i].Source.Data)
			targets[i].Source.Data[3*firmware.PageSize+0x40] ^= 1
			targets[i].Source.AllowMismatch = true
		}
	}
	reports, err := VerifyAll(context.Background(), v, targets, nil, nil, ProgramOptions{Detailed: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(reports) != 2 || len(reports[0].Blocks) != reports[0].Records || len(reports[1].Blocks) != reports[1].Records {
		t.Fatalf("incomplete detailed report: %+v", reports)
	}
	for _, report := range reports {
		for _, block := range report.Blocks {
			want := "match"
			if report.Module == Engine.Name && block.Page == 3 {
				want = "different"
			}
			if block.Status != want || block.Offset != block.Page*firmware.PageSize || block.Bytes != firmware.PageSize || block.Error != "" {
				t.Fatalf("unexpected %s block: %+v", report.Module, block)
			}
		}
	}
	if !bytes.Equal(v.Engine(), engine) || !bytes.Equal(v.Gearbox(), tcm) || v.erases != 0 {
		t.Fatal("detailed dry run changed flash")
	}
}

func TestVerifyAllValidatesBeforeArm(t *testing.T) {
	for _, bad := range []string{"empty", "duplicate", "module", "size", "count", "emptyrecord", "recorddata"} {
		t.Run(bad, func(t *testing.T) {
			v, targets := sessionBench(t, 0x180000)
			switch bad {
			case "empty":
				targets = nil
			case "duplicate":
				targets[1] = targets[0]
			case "module":
				targets[0].Module = Module{Name: "bogus"}
			case "size":
				targets[0].Source.Data = targets[0].Source.Data[:4096]
			default:
				_, targets[0].Source.Records = firmware.NativeRecords(targets[0].Source.Data, true)
				switch bad {
				case "count":
					targets[0].Source.Records = targets[0].Source.Records[:319]
				case "emptyrecord":
					targets[0].Source.Records[0] = nil
				case "recorddata":
					targets[0].Source.Data = bytes.Clone(targets[0].Source.Data)
					targets[0].Source.Data[0x40000] ^= 1
				}
			}
			var session VerifySession
			if _, err := VerifyAll(context.Background(), v, targets, &session, nil); err == nil {
				t.Fatal("accepted invalid targets")
			}
			if v.arms != 0 || v.reads != 0 || session.state != nil {
				t.Fatal("validation touched bus or issued session")
			}
		})
	}
}

func TestVerifySessionBINHandoffAndGate(t *testing.T) {
	for _, test := range []string{"success", "empty", "decline", "cancel", "target", "link", "installed", "powercycle"} {
		t.Run(test, func(t *testing.T) {
			v, targets := sessionBench(t, 0x180000)
			target := targets[1]
			before := bytes.Clone(v.Engine())
			var session VerifySession
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			journal := filepath.Join(t.TempDir(), "write.json")
			err := ProgramBIN(ctx, v, "sim", journal, target.Source.Data, false, func(firmware.Plan, string) error {
				if test == "empty" {
					return nil
				}
				var link Link = v
				if test == "link" {
					link = &sessionTap{VirtualProgram: v.VirtualProgram}
				}
				if test == "installed" {
					v.image[0x3082] ^= 1
				}
				if _, err := VerifyAll(ctx, link, []VerifyTarget{target}, &session, nil); err != nil {
					return err
				}
				if v.erases != 0 || v.ends != 0 {
					t.Fatal("write before approval")
				}
				switch test {
				case "decline":
					return errCable
				case "cancel":
					cancel()
				case "target":
					target.Source.Data[0x40000] ^= 1
				case "powercycle":
					v.PowerCycle()
				}
				return nil
			}, nil, nil, ProgramOptions{Preverify: true, Session: &session})
			if test == "success" {
				if err != nil || v.arms != 3 || v.erases != 2 || !bytes.Equal(v.Engine(), target.Source.Data) {
					t.Fatalf("handoff failed: %v, events %v", err, v.events)
				}
				if strings.Count(strings.Join(v.events, ","), "1:17") != 1 {
					t.Fatal("legacy preverify repeated session comparison")
				}
				if strings.Count(strings.Join(v.events, ","), "1:76") != 1 || strings.Contains(strings.Join(v.events, ","), "1:65") {
					t.Fatalf("BIN restarted the retained loader: %v", v.events)
				}
			} else {
				if err == nil || v.erases != 0 {
					t.Fatalf("unsafe handoff: %v", err)
				}
				if test != "installed" && !bytes.Equal(v.Engine(), before) {
					t.Fatal("failed handoff changed flash")
				}
				if _, err := os.Stat(journal); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("journal created: %v", err)
				}
			}
			if session.state != nil && !session.state.used {
				t.Fatal("proof survived write attempt or declined approval")
			}
		})
	}
}

func TestVerifySessionCUWHandoffBothSizes(t *testing.T) {
	for _, size := range []int{0x180000, 0x200000} {
		t.Run(fmt.Sprintf("%x", size), func(t *testing.T) {
			v, targets := sessionBench(t, size)
			v.Gateway = true // Require authentication before the one arm sequence.
			var update CUWUpdate
			for i := range targets {
				target := &targets[i]
				_, target.Source.Records = firmware.NativeRecords(target.Source.Data, true)
				plan, err := CheckProgrammable(target.Source.Data)
				if err != nil {
					t.Fatal(err)
				}
				update.Parts = append(update.Parts, CUWPart{Module: target.Module, Plan: plan, Image: firmware.Image{Data: target.Source.Data, Records: target.Source.Records}})
				// Same-calibration tune difference: full mismatch is allowed before
				// the write, while post-write verification remains strict.
				target.Source.AllowMismatch = true
			}
			v.image[0x40000] ^= 1
			v.id.Gearbox[0x40000] ^= 1
			var session VerifySession
			err := ProgramCUW(context.Background(), v, "sim", filepath.Join(t.TempDir(), "write.json"), update, func([]Change) error {
				_, err := VerifyAll(context.Background(), v, targets, &session, nil)
				if v.erases != 0 {
					t.Fatal("erase before approval")
				}
				return err
			}, nil, nil, nil, ProgramOptions{Session: &session})
			if err != nil {
				t.Fatal(err)
			}
			if v.arms != 3 || v.erases != 2 || v.ends != 1 || !bytes.Equal(v.Engine(), targets[1].Source.Data) || !bytes.Equal(v.Gearbox(), targets[0].Source.Data) {
				t.Fatalf("bad update: %v", v.events)
			}
			want := []string{"1:76", "1:17", "1:65", "3:76", "3:17", "3:42", "3:17", "3:65", "1:76", "1:42", "1:17"}
			if !reflect.DeepEqual(v.events, want) {
				t.Fatalf("expected retained TCM, then normal engine login; got %v", v.events)
			}
		})
	}
}

func TestVerifySessionBindingAndSingleUse(t *testing.T) {
	for _, test := range []string{"singleuse", "records", "subset", "duplicate", "identity", "cancel", "failedrerun", "order"} {
		t.Run(test, func(t *testing.T) {
			v, targets := sessionBench(t, 0x180000)
			for i := range targets {
				_, targets[i].Source.Records = firmware.NativeRecords(targets[i].Source.Data, true)
			}
			installed := []metadata{metadataOf(v.Gearbox()), metadataOf(v.Engine())}
			var session VerifySession
			if _, err := VerifyAll(context.Background(), v, targets, &session, nil); err != nil {
				t.Fatal(err)
			}
			copySession := session
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			switch test {
			case "records":
				targets[0].Source.Records[0][7] ^= 1
			case "subset":
				targets, installed = targets[:1], installed[:1]
			case "duplicate":
				targets[1] = targets[0]
			case "identity":
				installed[0].aux = []byte{1, 1}
			case "cancel":
				cancel()
			case "order":
				targets[0], targets[1] = targets[1], targets[0]
				installed[0], installed[1] = installed[1], installed[0]
			case "failedrerun":
				if _, err := VerifyAll(ctx, v, nil, &session, nil); err == nil {
					t.Fatal("empty repeat passed")
				}
			}
			err := session.consume(ctx, v, targets, installed)
			if (err == nil) != (test == "singleuse") {
				t.Fatalf("binding check: %v", err)
			}
			if err := copySession.consume(context.Background(), v, targets, installed); err == nil {
				t.Fatal("copied proof reused")
			}
		})
	}
}

func TestVerifySessionRecoveryIgnoresProof(t *testing.T) {
	v, targets := sessionBench(t, 0x180000)
	image := targets[1].Source.Data
	journal := filepath.Join(t.TempDir(), "write.json")
	ctx, cancel := context.WithCancel(context.Background())
	err := ProgramBIN(ctx, v, "sim", journal, image, false, approve, nil, func(int, int) { cancel() })
	if err == nil {
		t.Fatal("expected interrupted write")
	}
	v.PowerCycle()
	// An invalid proof must neither prevent normal recovery nor bypass its
	// boot checks. No recovery path calls consume or checks proof memory.
	session := VerifySession{state: &verifiedSession{used: true}}
	if err := ProgramBIN(context.Background(), v, "sim", journal, image, true, approve, nil, nil, ProgramOptions{Session: &session, Preverify: true}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(v.Engine(), image) {
		t.Fatal("recovery failed")
	}
}

func TestVerifyCloseWaitsAndCancels(t *testing.T) {
	for _, cancelDuringPause := range []bool{false, true} {
		t.Run(fmt.Sprint(cancelDuringPause), func(t *testing.T) {
			v, _ := sessionBench(t, 0x180000)
			// Start at a completed dry stream, with all status ACKs drained.
			v.loader, v.loggedIn, v.compared, v.stage = true, true, true, 21
			ctx := context.Background()
			if cancelDuringPause {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 50*time.Millisecond)
				defer cancel()
			}
			b := programmingBus{ctx: ctx, link: v, module: Engine} // real pause
			started := time.Now()
			err := b.closeComparison()
			if cancelDuringPause {
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("pause did not cancel: %v", err)
				}
			} else if err != nil || time.Since(started) < 500*time.Millisecond {
				t.Fatalf("close skipped settling pause: %v", err)
			}
			if v.loggedIn || v.compared || v.stage != 0 {
				t.Fatal("65 did not release login")
			}
		})
	}
}

func TestVirtualComparisonInterlockBothDirections(t *testing.T) {
	for _, first := range []Module{Engine, Transmission} {
		t.Run(first.Name, func(t *testing.T) {
			v, targets := sessionBench(t, 0x180000)
			b := programmingBus{ctx: context.Background(), link: v, module: Transmission, fast: true}
			if err := b.arm(); err != nil {
				t.Fatal(err)
			}
			var source, other VerifyTarget
			for _, target := range targets {
				if target.Module.Name == first.Name {
					source = target
				} else {
					other = target
				}
			}
			b.module = first
			meta := metadataOf(source.Source.Data)
			if err := b.login(meta.password(), []string{meta.calibration()}); err != nil {
				t.Fatal(err)
			}
			if _, err := b.comparisonMemory(len(source.Source.Data)); err != nil {
				t.Fatal(err)
			}
			_, records := firmware.NativeRecords(source.Source.Data, true)
			if err := b.verifyBeforeWrite(records); err != nil {
				t.Fatal(err)
			}
			b.module = other.Module
			meta = metadataOf(other.Source.Data)
			if err := b.login(meta.password(), []string{meta.calibration()}); !errors.Is(err, os.ErrDeadlineExceeded) {
				t.Fatalf("opposite login bypassed interlock: %v", err)
			}
			b.module = first
			if err := b.closeComparison(); err != nil {
				t.Fatal(err)
			}
			b.module = other.Module
			if err := b.login(meta.password(), []string{meta.calibration()}); err != nil {
				t.Fatal(err)
			}
			if _, err := b.comparisonMemory(len(other.Source.Data)); err != nil {
				t.Fatal(err)
			}
		})
	}
}
