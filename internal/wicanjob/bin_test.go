package wicanjob

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bachajon/YotaFlash/internal/ecu"
	"github.com/bachajon/YotaFlash/internal/firmware"
)

// These run the script's BIN write in wican-flash-sim against VirtualProgram
// and compare it with YotaFlash's ProgramBIN, frame for frame.

// destinations are T-0022-20's decoded engine (04B33, 2 MiB) and TCM (04072)
// images: BINs as a read of the bench ECM gives them.
func destinations(t *testing.T) (engine, tcm []byte) {
	t.Helper()
	u := update(t)
	e, _ := u.Part("engine")
	g, _ := u.Part("transmission")
	return bytes.Clone(e.Image.Data), bytes.Clone(g.Image.Data)
}

// tuned changes a byte of a map area and corrects the checksums: a tune of the
// same calibration, which the BIN writer takes over the installed one.
func tuned(t *testing.T, image []byte) []byte {
	t.Helper()
	out := bytes.Clone(image)
	out[0x40000] ^= 0x01
	profile, err := firmware.Lookup(out)
	if err != nil {
		t.Fatal(err)
	}
	fixed, err := firmware.Fix(out, profile)
	if err != nil {
		t.Fatal(err)
	}
	return fixed
}

// binBench is a VirtualProgram whose module of image runs installed and whose
// loader expects image.
func binBench(t *testing.T, installed, image []byte) *ecu.VirtualProgram {
	t.Helper()
	m, err := ecu.ModuleOf(image)
	if err != nil {
		t.Fatal(err)
	}
	engine, tcm := destinations(t)
	if m.Name == ecu.Engine.Name {
		v, err := ecu.NewVirtualProgram(installed, image)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	v, err := ecu.NewVirtualProgram(engine, engine)
	if err != nil {
		t.Fatal(err)
	}
	_ = tcm
	if err := v.SetTransmission(installed, image); err != nil {
		t.Fatal(err)
	}
	return v
}

// jobForSource is what YotaFlash's wican command builds for src on v: an
// identify run on the simulator, then the source's gates.
func jobForSource(t *testing.T, v *ecu.VirtualProgram, src Source, mode, sd string) (Job, map[string]any) {
	t.Helper()
	idJob := Job{Mode: ModeIdentify, Parts: src.Cores(), Dir: "/sd/yotaflash/test"}
	res := runSim(t, &tap{Link: v}, sd, stage(t, sd, idJob), simHooks{})
	if !res.ok {
		t.Fatalf("identify: %s", res.text)
	}
	found := map[string]Identity{}
	for _, l := range res.log {
		if id, ok := ParseIdentity(l); ok {
			found[id.Module] = id
		}
	}
	parts, _, err := src.Gate(found)
	if err != nil {
		t.Fatal(err)
	}
	job := Job{Mode: mode, Parts: parts, Dir: "/sd/yotaflash/test"}
	return job, stage(t, sd, job)
}

func programBIN(t *testing.T, link ecu.Link, image []byte) error {
	t.Helper()
	return ecu.ProgramBIN(context.Background(), link, "virtual", filepath.Join(t.TempDir(), "j.json"), image, false,
		func(firmware.Plan, string) error { return nil }, nil, nil)
}

// The script's BIN write sends ProgramBIN's frames, and leaves the same flash.
func TestScriptBINWriteMatchesProgramBIN(t *testing.T) {
	engine, tcm := destinations(t)
	cases := map[string]struct{ installed, image []byte }{
		"engine tune":    {engine, tuned(t, engine)},
		"engine reflash": {engine, engine},
		"TCM reflash":    {tcm, tcm},
		"TCM tune":       {tcm, tuned(t, tcm)},
	}
	if data, err := os.ReadFile("../../cuw/T-0034-18 - 04B04.cuw"); err == nil {
		if u, err := ecu.CheckCUW(data); err == nil {
			if e, ok := u.Part("engine"); ok {
				cases["1.5 MiB engine tune"] = struct{ installed, image []byte }{e.Image.Data, tuned(t, e.Image.Data)}
			}
		}
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			sd := t.TempDir()
			v := binBench(t, c.installed, c.image)
			_, params := jobForSource(t, v, Source{BIN: c.image}, ModeWrite, sd)
			ours := &tap{Link: v}
			res := runSim(t, ours, sd, params, simHooks{})
			if !res.ok {
				t.Fatalf("write: %s\n%s", res.text, strings.Join(res.log, "\n"))
			}
			ref := binBench(t, c.installed, c.image)
			theirs := &tap{Link: ref}
			if err := programBIN(t, theirs, c.image); err != nil {
				t.Fatal(err)
			}
			compareFrames(t, ours.sent, theirs.sent)
			if !bytes.Equal(v.Engine(), ref.Engine()) || !bytes.Equal(v.Gearbox(), ref.Gearbox()) {
				t.Fatal("the flash differs from ProgramBIN's")
			}
			m, _ := ecu.ModuleOf(c.image)
			got := v.Engine()
			if m.Name == ecu.Transmission.Name {
				got = v.Gearbox()
			}
			if !bytes.Equal(got, c.image) {
				t.Fatal("the core does not hold the BIN")
			}
			checkSpacing(t, ours.bus, 300)
			if !hasEvent(res, "commit") || toolSent(ours.sent, 0x720, 0x80) != 0 {
				t.Fatal("no commit, or an 80 after a BIN")
			}
		})
	}
}

// A BIN dry run compares the BIN's records with the flash (17), as the
// throughput check does, and erases nothing.
func TestScriptBINVerify(t *testing.T) {
	engine, _ := destinations(t)
	for _, c := range []struct {
		name      string
		installed []byte
		ok        bool
	}{{"same", engine, true}, {"tune", tuned(t, engine), false}} {
		t.Run(c.name, func(t *testing.T) {
			sd := t.TempDir()
			// the installed image and the BIN share their identity block, so the gates pass
			v := binBench(t, c.installed, engine)
			_, params := jobForSource(t, v, Source{BIN: engine}, ModeVerify, sd)
			link := &tap{Link: v}
			res := runSim(t, link, sd, params, simHooks{})
			if res.ok != c.ok || hasEvent(res, "commit") || toolSent(link.sent, 1, 0x42) != 0 {
				t.Fatalf("verify %s: ok %v (%s)\n%s", c.name, res.ok, res.text, strings.Join(res.log, "\n"))
			}
			if !bytes.Equal(v.Engine(), c.installed) {
				t.Fatal("a dry run changed the flash")
			}
		})
	}
}

// A BIN write cut after its erase starts again from 05 in the same power
// cycle. This rests on VirtualProgram.Restartable, an assumption.
func TestScriptBINRetriesInSession(t *testing.T) {
	engine, _ := destinations(t)
	image := tuned(t, engine)
	sd := t.TempDir()
	v := binBench(t, engine, image)
	_, params := jobForSource(t, v, Source{BIN: image}, ModeWrite, sd)
	v.Restartable = true
	ref := binBench(t, engine, image)
	refTap := &tap{Link: ref}
	if err := programBIN(t, refTap, image); err != nil {
		t.Fatal(err)
	}
	from := frameIndex(refTap.sent, 1, []byte{0x50}, 80) + 3
	c := &cutter{link: v, from: from, to: from + 200} // the piece in flight and about 50 polls
	ours := &tap{Link: v}
	res := runSim(t, ours, sd, params, simHooks{send: c.send})
	if !res.ok || !logHas(res, "attempt 1 failed") || !logHas(res, "the loader answers again") || toolSent(ours.sent, 1, 0x05) != 3 { // the memory step's 05, then one per attempt
		t.Fatalf("retry: %v %s (05 sent %d times)\n%s", res.ok, res.text, toolSent(ours.sent, 1, 0x05), strings.Join(res.log, "\n"))
	}
	if !bytes.Equal(v.Engine(), image) {
		t.Fatal("the engine does not hold the BIN")
	}
}

// A BIN write left half-written is recovered by the script's recover mode:
// with the ECM still powered, or after a power cycle with the destination's
// password, which the header record put in place.
func TestScriptBINRecover(t *testing.T) {
	engine, _ := destinations(t)
	image := tuned(t, engine)
	for _, answer := range []string{"still-powered", "power-cycled"} {
		t.Run(answer, func(t *testing.T) {
			sd := t.TempDir()
			v := binBench(t, engine, image)
			_, params := jobForSource(t, v, Source{BIN: image}, ModeWrite, sd)
			v.Restartable = true
			params["retries"] = 0
			params["outage_s"] = 10
			ref := binBench(t, engine, image)
			refTap := &tap{Link: ref}
			if err := programBIN(t, refTap, image); err != nil {
				t.Fatal(err)
			}
			c := &cutter{link: v, from: frameIndex(refTap.sent, 1, []byte{0x50}, 80) + 3, to: 1 << 30}
			res := runSim(t, &tap{Link: v}, sd, params, simHooks{send: c.send})
			if res.ok || !logHas(res, "next: recover engine") {
				t.Fatalf("the cut write: %v %s", res.ok, res.text)
			}
			if written, _ := HeaderWritten(res.log); !written {
				t.Fatal("the log does not say the header record was written")
			}
			// the loader must report the interrupted write's memory map again
			params["engine_memory"] = MemoryMap(res.log, "engine")
			if params["engine_memory"] == "" {
				t.Fatal("no memory map in the log")
			}
			if answer == "power-cycled" {
				v.PowerCycle()
				params["recover_password"] = "target"
			}
			params["mode"] = ModeRecover
			link := &tap{Link: v}
			res = runSim(t, link, sd, params, simHooks{answer: func(string, string) string { return answer }})
			if !res.ok || !logHas(res, "done: engine recovered") {
				t.Fatalf("recover: %v %s\n%s", res.ok, res.text, strings.Join(res.log, "\n"))
			}
			if (answer == "still-powered" && toolSent(link.sent, 0x750) != 0) || toolSent(link.sent, 0x700, 0x31) != 0 || toolSent(link.sent, 0x720, 0x80) != 0 {
				t.Fatal("recovery disturbed the active session, armed the dead engine, or sent 80")
			}
			if !bytes.Equal(v.Engine(), image) {
				t.Fatal("the engine does not hold the BIN")
			}
		})
	}
}

// The gates are ProgramBIN's: a BIN for another loader layout is refused
// before anything is staged.
func TestGateBIN(t *testing.T) {
	engine, tcm := destinations(t)
	id := Identity{Module: "engine", Header: engine[0x1000:0x1024], Aux: engine[0x3082:0x3084], Mirrored: true}
	if _, ch, err := GateBIN(tuned(t, engine), id); err != nil || !ch.BIN || ch.Installed != "89663-04B33-" || ch.Plan.Finalizer[0] != 0x55 {
		t.Fatalf("tune: %+v %v", ch, err)
	}
	if _, _, err := GateBIN(engine, Identity{Module: "engine", Header: engine[0x1000:0x1024], Aux: engine[0x3082:0x3084]}); err == nil {
		t.Fatal("an unmirrored identity passed")
	}
	other := bytes.Clone(engine[0x1000:0x1024])
	other[33] ^= 0xff // the loader layout
	if _, _, err := GateBIN(engine, Identity{Module: "engine", Header: other, Aux: engine[0x3082:0x3084], Mirrored: true}); err == nil {
		t.Fatal("another loader layout passed")
	}
	if _, err := SourceOf(tcm, "engine"); err == nil {
		t.Fatal("a TCM BIN was taken for the engine")
	}
	if s, err := SourceOf(tcm, ""); err != nil || s.Cores()[0].Module.Name != "transmission" {
		t.Fatalf("TCM BIN: %v", err)
	}
}

// sentCommand reports a loader command (a single frame on the engine loader
// with this payload prefix).
func sentCommand(f []byte, prefix ...byte) bool {
	return len(f) > len(prefix) && f[0]>>4 == 0 && bytes.HasPrefix(f[1:], prefix)
}

// A finalizer whose answer is lost is asked again on its own; the written
// records are never erased again for it, and the run ends "check-bin".
func TestScriptBINFinalizerLost(t *testing.T) {
	engine, _ := destinations(t)
	image := tuned(t, engine)
	sd := t.TempDir()
	v := binBench(t, engine, image)
	_, params := jobForSource(t, v, Source{BIN: image}, ModeWrite, sd)
	v.Restartable = true
	finalizing := false
	link := &tap{Link: v}
	res := runSim(t, link, sd, params, simHooks{
		send: func(f ecu.Frame) error {
			if f.ID == 1 && sentCommand(f.Data, 0x55) {
				finalizing = true
			}
			return v.Send(f)
		},
		recv: func(f ecu.Frame) (ecu.Frame, bool) { return f, !(finalizing && f.ID == 2) },
	})
	if res.ok || !logHas(res, "next: check-bin engine") || !hasEvent(res, "state unknown") {
		t.Fatalf("finalizer lost: %v %s\n%s", res.ok, res.text, strings.Join(res.log, "\n"))
	}
	if n := toolSent(link.sent, 1, 0x42); n != 2 {
		t.Fatalf("%d erases: the written records were erased again", n)
	}
	if n := toolSent(link.sent, 1, 0x55); n != 3 {
		t.Fatalf("the finalizer went %d times, not 3", n)
	}
	if o := Advise(Result{Lock: "failed", ECU: "unknown", Log: res.log}); o.Step != "check-bin" {
		t.Fatalf("advice %+v", o)
	}
}

// A failure before any erase (the write's 05 unanswered) ends the run with
// nothing written: power-cycle, not recover.
func TestScriptBINFailsBeforeErase(t *testing.T) {
	engine, _ := destinations(t)
	image := tuned(t, engine)
	sd := t.TempDir()
	v := binBench(t, engine, image)
	_, params := jobForSource(t, v, Source{BIN: image}, ModeWrite, sd)
	fives := 0
	link := &tap{Link: v}
	res := runSim(t, link, sd, params, simHooks{
		send: func(f ecu.Frame) error {
			if f.ID == 1 && sentCommand(f.Data, 0x05) {
				fives++
			}
			return v.Send(f)
		},
		recv: func(f ecu.Frame) (ecu.Frame, bool) { return f, !(fives >= 2 && f.ID == 2) },
	})
	if res.ok || !logHas(res, "next: power-cycle") || logHas(res, "next: recover") || toolSent(link.sent, 1, 0x42) != 0 {
		t.Fatalf("before the erase: %v %s\n%s", res.ok, res.text, strings.Join(res.log, "\n"))
	}
	if !bytes.Equal(v.Engine(), engine) {
		t.Fatal("the flash changed")
	}
}
