package ecu

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bachajon/YotaFlash/internal/firmware"
)

// tcmTarget is a checksum-correct 1.25 MiB transmission image of a
// calibration with a checksum profile (89665-04014-, -04072-, -04101-, ...).
func tcmTarget(t *testing.T, calibration string) []byte {
	t.Helper()
	image := make([]byte, tcmSize)
	copy(image[0x1000:], VirtualMetadata(calibration))
	copy(image[tcmSize-36:], image[0x1000:0x1024])
	copy(image[0x20000:], VirtualImage(4096))
	profile, err := firmware.Lookup(image)
	if err != nil {
		t.Fatal(err)
	}
	fixed, err := firmware.Fix(image, profile)
	if err != nil {
		t.Fatal(err)
	}
	return fixed
}

// tcmInstalled is a TCM running another calibration (and password) with the
// destination's loader layout.
func tcmInstalled(destination []byte, calibration string) []byte {
	installed := bytes.Clone(destination)
	for _, off := range []int{0x1000, tcmSize - 36} {
		copy(installed[off:], VirtualMetadata(calibration))
	}
	return installed
}

// tcmBench is a virtual ECM whose engine keeps its flash and whose TCM runs
// installed, with target as the TCM loader's expected write.
func tcmBench(t *testing.T, installed, target []byte) *VirtualProgram {
	t.Helper()
	engine := writeFixture(t, false)
	v, err := NewVirtualProgram(engine, engine)
	if err != nil {
		t.Fatal(err)
	}
	if err := v.SetTransmission(installed, target); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestModuleOfAndNames(t *testing.T) {
	if m, err := ModuleOf(tcmTarget(t, "89665-04014-")); err != nil || m.Name != "transmission" {
		t.Fatalf("TCM image: %v, %v", m.Name, err)
	}
	if m, err := ModuleOf(writeFixture(t, false)); err != nil || m.Name != "engine" {
		t.Fatalf("engine image: %v, %v", m.Name, err)
	}
	if _, err := ModuleOf(make([]byte, tcmSize)); err == nil {
		t.Fatal("an image without a calibration has no module")
	}
	for name, want := range map[string]string{"": "engine", "ECM": "engine", "gearbox": "transmission", "TCM": "transmission"} {
		if m, err := ModuleNamed(name); err != nil || m.Name != want {
			t.Fatalf("ModuleNamed(%q) = %q, %v", name, m.Name, err)
		}
	}
	misfit := make([]byte, 0x180000)
	copy(misfit[0x1000:], VirtualMetadata("89665-04014-"))
	copy(misfit[len(misfit)-36:], misfit[0x1000:0x1024])
	if _, err := CheckProgrammable(misfit); err == nil || !strings.Contains(err.Error(), "transmission calibration, but the image is 0x180000 bytes") {
		t.Fatalf("a TCM calibration in a 1.5 MiB image is not programmable: %v", err)
	}
}

func TestTransmissionReadDetectsSizeAndDumps(t *testing.T) {
	image := tcmTarget(t, "89665-04014-")
	v := NewVirtual(writeFixture(t, false))
	v.SetIdentity(VirtualIdentity{TCM: true, Gearbox: image})
	size, err := DetectModuleSize(context.Background(), v, Transmission)
	if err != nil || size != tcmSize {
		t.Fatalf("size = %#x, %v", size, err)
	}
	got, err := DumpModule(context.Background(), v, Transmission, 0, size, 250, nil)
	if err != nil || !bytes.Equal(got, image) {
		t.Fatalf("TCM readback differs: %v", err)
	}
	if size, err := DetectFlashSize(context.Background(), v); err != nil || size != engineSize {
		t.Fatalf("the engine read is unchanged: %#x, %v", size, err)
	}
}

func TestIntegrationProgramTransmissionBIN(t *testing.T) {
	target := tcmTarget(t, "89665-04014-")
	v := tcmBench(t, tcmInstalled(target, "89665-04013-"), target)
	engine := bytes.Clone(v.image)
	path := filepath.Join(t.TempDir(), "recovery.json")
	var installed string
	var phases []string
	err := ProgramBIN(context.Background(), v, "virtual", path, target, false, func(plan firmware.Plan, from string) error {
		installed = from
		if plan.Calibration != "89665-04014-" || plan.Bytes != tcmSize {
			t.Fatalf("plan = %+v", plan)
		}
		return nil
	}, func(phase string) { phases = append(phases, phase) }, nil)
	if err != nil {
		t.Fatal(err)
	}
	if installed != "89665-04013-" || !bytes.Equal(v.Gearbox(), target) || !bytes.Equal(v.image, engine) || v.tcm.stage != 7 {
		t.Fatalf("installed %q, TCM written %v, engine untouched %v, TCM loader stage %d",
			installed, bytes.Equal(v.Gearbox(), target), bytes.Equal(v.image, engine), v.tcm.stage)
	}
	if strings.Join(phases, ",") != "header_started,header_committed,flash_started,flash_committed,finalizing" {
		t.Fatalf("phases %v", phases)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("journal left behind: %v", err)
	}
	v.PowerCycle()
	got, err := DumpModule(context.Background(), v, Transmission, 0, tcmSize, 250, nil)
	if err != nil || !bytes.Equal(got, target) {
		t.Fatalf("TCM readback after the power cycle: %v", err)
	}
}

func TestIntegrationProgramTransmissionRequiresTheTCM(t *testing.T) {
	target := tcmTarget(t, "89665-04014-")
	engine := writeFixture(t, false)
	v, err := NewVirtualProgram(engine, engine) // no transmission core answers
	if err != nil {
		t.Fatal(err)
	}
	err = ProgramBIN(context.Background(), v, "virtual", filepath.Join(t.TempDir(), "r.json"), target, false, approve, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "installed transmission (TCM) preflight") || v.loader {
		t.Fatalf("got %v", err)
	}
}

type failTCMAfterErase struct {
	*VirtualProgram
	pieces int
}

func (f *failTCMAfterErase) Send(frame Frame) error {
	if frame.ID == 3 && f.tcm.blank {
		if f.pieces++; f.pieces > 40 {
			return errCable
		}
	}
	return f.VirtualProgram.Send(frame)
}

func (f *failTCMAfterErase) Unwrap() Link { return f.VirtualProgram }

// A TCM write interrupted after erase leaves a blank TCM that boots into its
// loader; recovery finds it silent on 0x701 and logs in without arming.
func TestIntegrationTransmissionBINRecovers(t *testing.T) {
	target := tcmTarget(t, "89665-04014-")
	v := tcmBench(t, tcmInstalled(target, "89665-04013-"), target)
	path := filepath.Join(t.TempDir(), "recovery.json")
	ctx := context.Background()
	err := ProgramBIN(ctx, &failTCMAfterErase{VirtualProgram: v}, "virtual", path, target, false, approve, nil, nil)
	if !errors.Is(err, errCable) || !v.tcm.blank {
		t.Fatalf("expected an interrupted, erased TCM: %v", err)
	}
	v.PowerCycle()
	if !v.tcm.loader || v.loader {
		t.Fatal("only the blank TCM boots into its loader")
	}
	if err := ProgramBIN(ctx, v, "virtual", path, target, true, approve, nil, nil); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(v.Gearbox(), target) {
		t.Fatal("recovery did not program the TCM")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("journal left behind: %v", err)
	}
}

const twoPartManifest = `[Vehicle]
ContactType=P5-CAN
[CPU01]
NewCID=%s
CPUType=89
NumberOfTargets=1
1_TargetCalibration=896650401300
[CPU02]
NewCID=%s
CPUType=86
NumberOfTargets=2
1_TargetCalibration=8966304B8000
2_TargetCalibration=8966304B8100
`

// twoPartCUW packs a TCM and an engine destination into one CUW, as Toyota's
// automatic-transmission packages are.
func twoPartCUW(t *testing.T, tcm, engine []byte) []byte {
	t.Helper()
	cid := func(image []byte) string { return strings.ReplaceAll(firmware.Calibration(image)[:11], "-", "") + "00" }
	var attachments []firmware.Attachment
	for i, image := range [][]byte{tcm, engine} {
		payload, err := firmware.EncodeCUWPayload(image)
		if err != nil {
			t.Fatal(err)
		}
		attachments = append(attachments, firmware.Attachment{Name: fmt.Sprintf("part%d.txt", i), Payload: payload})
	}
	data, err := firmware.BuildCUW(firmware.CUW{Metadata: []byte(fmt.Sprintf(twoPartManifest, cid(tcm), cid(engine))), Attachments: attachments})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// twoPartBench is a virtual ECM running engine 04B81 and TCM tcmFrom, with
// the two-part CUW's destinations as its loaders' targets.
func twoPartBench(t *testing.T, tcmFrom string) (CUWUpdate, *VirtualProgram, []byte, []byte) {
	t.Helper()
	engine, tcm := writeFixture(t, true), tcmTarget(t, "89665-04014-")
	update, err := CheckCUW(twoPartCUW(t, tcm, engine))
	if err != nil {
		t.Fatal(err)
	}
	v, err := NewVirtualProgram(sourceFixture(engine, "89663-04B81-"), engine)
	if err != nil {
		t.Fatal(err)
	}
	installed := tcm
	if tcmFrom != "89665-04014-" {
		installed = tcmInstalled(tcm, tcmFrom)
	}
	if err := v.SetTransmission(installed, tcm); err != nil {
		t.Fatal(err)
	}
	return update, v, engine, tcm
}

func TestCheckCUWReadsBothParts(t *testing.T) {
	update, _, engine, tcm := twoPartBench(t, "89665-04013-")
	if len(update.Parts) != 2 || update.Parts[0].Module.Name != "transmission" || update.Parts[1].Module.Name != "engine" {
		t.Fatalf("parts = %+v", update.Parts)
	}
	gearbox, _ := update.Part("transmission")
	if !bytes.Equal(gearbox.Image.Data, tcm) || !slices.Equal(gearbox.Sources(), []string{"89665-04013-"}) || gearbox.Image.Target.CPUType != "89" {
		t.Fatalf("TCM part = %s from %v", gearbox.Plan.Calibration, gearbox.Sources())
	}
	if part, _ := update.Part("engine"); !bytes.Equal(part.Image.Data, engine) {
		t.Fatal("engine part differs from its destination")
	}
	only, err := update.Select("tcm")
	if err != nil || len(only.Parts) != 1 || only.Parts[0].Module.Name != "transmission" {
		t.Fatalf("select tcm: %+v, %v", only.Parts, err)
	}
}

// Toyota's order: arm both cores, TCM (ending with 65), then engine (ending
// with 80 on 0x720), each part journaled and staged before its erase.
func TestIntegrationCUWUpdatesTransmissionThenEngine(t *testing.T) {
	update, v, engine, tcm := twoPartBench(t, "89665-04013-")
	path := filepath.Join(t.TempDir(), "recovery.json")
	var notes, staged []string
	var confirmed []Change
	err := ProgramCUW(context.Background(), v, "virtual", path, update, func(changes []Change) error {
		confirmed = changes
		return nil
	}, func(part CUWPart) error {
		staged = append(staged, part.Plan.Calibration)
		return nil
	}, func(phase string) {
		if strings.HasPrefix(phase, "module_") || phase == "finalizing" {
			notes = append(notes, phase)
		}
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(confirmed) != 2 || confirmed[0].Installed != "89665-04013-" || confirmed[1].Installed != "89663-04B81-" {
		t.Fatalf("confirmed %+v", confirmed)
	}
	if strings.Join(notes, ",") != "module_transmission,finalizing,module_engine,finalizing" ||
		strings.Join(staged, ",") != "89665-04014-,89663-04B82-" {
		t.Fatalf("notes %v, staged %v", notes, staged)
	}
	if !bytes.Equal(v.Gearbox(), tcm) || !bytes.Equal(v.image, engine) || v.tcm.stage != 14 || v.stage != 14 {
		t.Fatalf("TCM written %v (stage %d), engine written %v (stage %d)", bytes.Equal(v.Gearbox(), tcm), v.tcm.stage, bytes.Equal(v.image, engine), v.stage)
	}
}

// A module that already runs its destination is reflashed, not skipped; its
// metadata must match the destination's exactly.
func TestIntegrationCUWReflashesAnUpdatedTCM(t *testing.T) {
	update, v, engine, tcm := twoPartBench(t, "89665-04014-")
	var confirmed []Change
	err := ProgramCUW(context.Background(), v, "virtual", filepath.Join(t.TempDir(), "r.json"), update, func(changes []Change) error {
		confirmed = changes
		return nil
	}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(confirmed) != 2 || confirmed[0].Module != "transmission" || confirmed[0].Installed != "89665-04014-" ||
		!bytes.Equal(v.Gearbox(), tcm) || !bytes.Equal(v.image, engine) || v.tcm.stage != 14 {
		t.Fatalf("confirmed %+v, TCM loader stage %d", confirmed, v.tcm.stage)
	}

	update, v, _, tcm = twoPartBench(t, "89665-04014-")
	other := bytes.Clone(tcm)
	for _, off := range []int{0x1004, tcmSize - 32} {
		other[off] ^= 0xff // the same calibration with another password
	}
	if err := v.SetTransmission(other, tcm); err != nil {
		t.Fatal(err)
	}
	err = ProgramCUW(context.Background(), v, "virtual", filepath.Join(t.TempDir(), "r.json"), update, func([]Change) error {
		t.Fatal("must refuse before asking for confirmation")
		return nil
	}, nil, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "installed ECM metadata differs from the same-calibration target") {
		t.Fatalf("got %v", err)
	}
}

func TestIntegrationCUWRefusesAnUnlistedTCM(t *testing.T) {
	update, v, engine, _ := twoPartBench(t, "89665-04070-")
	err := ProgramCUW(context.Background(), v, "virtual", filepath.Join(t.TempDir(), "r.json"), update, func([]Change) error {
		t.Fatal("must check every installed core before asking for confirmation")
		return nil
	}, nil, nil, nil)
	if err == nil || !strings.Contains(err.Error(), `installed transmission (TCM) preflight: installed calibration "89665-04070-" is not one this CUW updates (89665-04013-)`) {
		t.Fatalf("got %v", err)
	}
	engineOnly, err := update.Select("engine")
	if err != nil {
		t.Fatal(err)
	}
	if err := ProgramCUW(context.Background(), v, "virtual", filepath.Join(t.TempDir(), "r.json"), engineOnly, approveChanges, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(v.image, engine) || v.tcm.loggedIn {
		t.Fatal("the engine-only update must leave the TCM alone")
	}
}

type failTCMVerify struct{ *VirtualProgram }

func (f *failTCMVerify) Send(frame Frame) error {
	if frame.ID == 3 && f.tcm.stage == 12 {
		return errCable
	}
	return f.VirtualProgram.Send(frame)
}

func (f *failTCMVerify) Unwrap() Link { return f.VirtualProgram }

// An update interrupted in the TCM part journals the TCM destination; the BIN
// writer recovers the blank TCM from it, and the engine was never touched.
func TestIntegrationCUWInterruptedInTheTCMRecovers(t *testing.T) {
	update, v, _, tcm := twoPartBench(t, "89665-04013-")
	engine := bytes.Clone(v.image)
	path := filepath.Join(t.TempDir(), "recovery.json")
	ctx := context.Background()
	err := ProgramCUW(ctx, &failTCMVerify{v}, "virtual", path, update, approveChanges, nil, nil, nil)
	if !errors.Is(err, errCable) || !v.tcm.blank {
		t.Fatalf("expected an interrupted TCM: %v", err)
	}
	gearbox, _ := update.Part("transmission")
	if record, err := loadRecovery(path, recoveryRecord{Version: 3, Adapter: "virtual", Target: gearbox.Plan}); err != nil || record.Phase != "verifying" {
		t.Fatalf("journal = %+v, %v", record, err)
	}
	v.PowerCycle()
	if err := ProgramBIN(ctx, v, "virtual", path, gearbox.Image.Data, true, approve, nil, nil); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(v.Gearbox(), tcm) || !bytes.Equal(v.image, engine) {
		t.Fatal("recovery must program the TCM and leave the engine")
	}
}

// The tool listener's bench takes the same TCM writes from YotaFlash: the
// PCMflash-style BIN write and Toyota's two-part update.
func TestIntegrationBenchTakesTCMWrites(t *testing.T) {
	engine, tcm := writeFixture(t, true), tcmTarget(t, "89665-04014-")
	t.Run("BIN", func(t *testing.T) {
		b, log := newBench(t, BenchConfig{Engine: engine, Write: true,
			Identity: VirtualIdentity{TCM: true, Gearbox: tcmInstalled(tcm, "89665-04013-")}})
		if err := ProgramBIN(context.Background(), b.Connect(), "virtual", filepath.Join(t.TempDir(), "r.json"), tcm, false, approve, nil, nil); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(b.Image("transmission"), tcm) || !bytes.Equal(b.Image("engine"), engine) {
			t.Fatal("the TCM write was not committed alone")
		}
		log.has(t, "transmission native loader running on 0x003/0x004", "transmission write committed in memory: 89665-04014-")
	})
	t.Run("CUW", func(t *testing.T) {
		update, err := CheckCUW(twoPartCUW(t, tcm, engine))
		if err != nil {
			t.Fatal(err)
		}
		b, log := newBench(t, BenchConfig{Engine: sourceFixture(engine, "89663-04B81-"), Write: true,
			Identity: VirtualIdentity{TCM: true, Gearbox: tcmInstalled(tcm, "89665-04013-")}})
		if err := ProgramCUW(context.Background(), b.Connect(), "virtual", filepath.Join(t.TempDir(), "r.json"), update, approveChanges, nil, nil, nil); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(b.Image("transmission"), tcm) || !bytes.Equal(b.Image("engine"), engine) {
			t.Fatal("the update was not committed to both cores")
		}
		log.has(t, "end of TCM programming (65); 89665-04014- committed in memory", "end of reprogramming (80); 89663-04B82- committed in memory")
	})
}

// A core still in its power-up lockout (7F 27 37) is asked again every second,
// up to securityRetries times, before the arm gives up.
func TestArmWaitsOutTheSecurityLockout(t *testing.T) {
	target := tcmTarget(t, "89665-04014-")
	for _, tc := range []struct {
		lockouts int
		ok       bool
	}{{3, true}, {securityRetries, true}, {securityRetries + 1, false}} {
		v := tcmBench(t, tcmInstalled(target, "89665-04013-"), target)
		v.SecurityDelay = tc.lockouts
		var notes []string
		err := ProgramBIN(context.Background(), v, "virtual", filepath.Join(t.TempDir(), "r.json"), target, false, approve,
			func(phase string) { notes = append(notes, phase) }, nil)
		if tc.ok != (err == nil) || notes[0] != "security_delay" {
			t.Fatalf("%d lockouts: %v, notes %v", tc.lockouts, err, notes)
		}
		if !tc.ok && (!strings.Contains(err.Error(), "7F 27 37") || v.tcm.blank) {
			t.Fatalf("%d lockouts: %v", tc.lockouts, err)
		}
		if tc.ok && !bytes.Equal(v.Gearbox(), target) {
			t.Fatalf("%d lockouts: not written", tc.lockouts)
		}
	}
}

// keepsRunning is an engine whose application goes on broadcasting 0x1C4
// after accepting the arm: a failed jump to the loader.
type keepsRunning struct{ *VirtualProgram }

func (k *keepsRunning) Send(f Frame) error {
	err := k.VirtualProgram.Send(f)
	if f.ID == 0x700 && bytes.Equal(f.Data[:5], []byte{4, 0x31, 1, 0x10, 3}) {
		k.broadcast(applicationFrames)
	}
	return err
}

func (k *keepsRunning) Unwrap() Link { return k.VirtualProgram }

// One 0x1C4 frame after the arm is the application halting; a stream is it
// still running.
func TestArmTellsATrailingFrameFromARunningApplication(t *testing.T) {
	target := writeFixture(t, true)
	v, err := NewVirtualProgram(sourceFixture(target, "89663-04B81-"), target)
	if err != nil {
		t.Fatal(err)
	}
	err = ProgramBIN(context.Background(), &keepsRunning{v}, "virtual", filepath.Join(t.TempDir(), "r.json"), target, false, approve, nil, nil)
	if !errors.Is(err, errApplicationRunning) || v.blank {
		t.Fatalf("a running application must stop the write before erase: %v", err)
	}
	v.PowerCycle()
	if err := ProgramBIN(context.Background(), v, "virtual", filepath.Join(t.TempDir(), "r2.json"), target, false, approve, nil, nil); err != nil {
		t.Fatalf("the trailing frame after a good arm must not stop the write: %v", err)
	}
	if !bytes.Equal(v.image, target) {
		t.Fatal("not written")
	}
}

// The probe arms both cores, logs in to each loader, reads its map and stops:
// nothing is erased, and both cores wait in their loaders.
func TestProbeLoadersReadsBothMapsAndErasesNothing(t *testing.T) {
	target := tcmTarget(t, "89665-04014-")
	v := tcmBench(t, target, target)
	engine, gearbox := bytes.Clone(v.image), bytes.Clone(v.Gearbox())
	reports, err := ProbeLoaders(context.Background(), v, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(reports) != 2 || reports[0].Module != "transmission" || reports[1].Module != "engine" {
		t.Fatalf("reports %+v", reports)
	}
	tcm, eng := reports[0], reports[1]
	if tcm.Installed != "89665-04014-" || tcm.Loader != tcm.Installed || tcm.End != tcmSize-1 || !tcm.Transformed ||
		tcm.MemoryText() != "00 00 00 13 FF FF 04 9E 01" || tcm.Error != "" {
		t.Fatalf("TCM report %+v", tcm)
	}
	if eng.Installed != "89663-04B82-" || eng.End != engineSize-1 || eng.Error != "" {
		t.Fatalf("engine report %+v", eng)
	}
	if !v.loader || !v.tcm.loader || v.blank || v.tcm.blank || !bytes.Equal(v.image, engine) || !bytes.Equal(v.Gearbox(), gearbox) {
		t.Fatal("the probe must leave both cores in their loaders with their flash untouched")
	}

	// Without a TCM the engine alone is probed.
	only, err := NewVirtualProgram(engine, engine)
	if err != nil {
		t.Fatal(err)
	}
	if reports, err := ProbeLoaders(context.Background(), only, nil); err != nil || len(reports) != 1 || reports[0].Module != "engine" {
		t.Fatalf("engine-only probe: %+v, %v", reports, err)
	}
}

// After the TCM's loader compared records (17) and no 65 closed it, the engine
// loader does not answer a login, as on the bench ECM on November 29, 2026.
// Toyota's update closes the TCM with 65 first; a TCM loader only logged in
// (the loader probe) keeps the engine's login working.
func TestEngineLoginAfterTCMCompare(t *testing.T) {
	target := tcmTarget(t, "89665-04014-")
	v := tcmBench(t, target, target)
	if _, err := MeasureThroughput(context.Background(), v, Transmission, ThroughputSource{Data: target}, []time.Duration{time.Millisecond}, 8, false, nil); err != nil {
		t.Fatal(err)
	}
	b := programmingBus{ctx: context.Background(), link: v, fast: true, module: Engine}
	err := b.login(v.image[0x1004:0x1008], []string{firmware.Calibration(v.image)})
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("engine login after the TCM's compare: %v", err)
	}
}
