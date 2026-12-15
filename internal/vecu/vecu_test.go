package vecu

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bachajon/YotaFlash/internal/ecu"
	"github.com/bachajon/YotaFlash/internal/firmware"
)

// engineImage is a checksum-correct 2 MiB engine image of a calibration, built at test time.
func engineImage(t *testing.T, calibration string) []byte {
	t.Helper()
	image := make([]byte, 0x200000)
	copy(image[0x1000:], ecu.VirtualMetadata(calibration))
	copy(image[len(image)-36:], image[0x1000:0x1024])
	copy(image[0x40000:], ecu.VirtualImage(4096))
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

func TestProfileValidation(t *testing.T) {
	good := Builtins()[0]
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		edit func(*Profile)
		want string
	}{
		{func(p *Profile) { p.Name = "" }, "profile name"},
		{func(p *Profile) { p.Name = " padded" }, "profile name"},
		{func(p *Profile) { p.VIN = "3TMCZ5AN6LM00000I" }, "VIN"},
		{func(p *Profile) { p.VIN = "SHORT" }, "VIN"},
		{func(p *Profile) { p.Hardware = "04L01\x00" }, "hardware"},
		{func(p *Profile) { p.Engine = Source{Kind: BIN} }, "choose the engine BIN"},
		{func(p *Profile) { p.Engine = Source{Kind: CUW, Path: "x.cuw"} }, "engine or transmission attachment"},
		{func(p *Profile) { p.Engine = Source{Kind: "zip"} }, "synthetic, image, bin or cuw"},
		{func(p *Profile) { p.Engine = Source{Kind: Image} }, "SHA-256 or a calibration ID"},
		{func(p *Profile) { p.Engine = Source{Kind: Image, SHA256: "xyz"} }, "64 hex characters"},
		{func(p *Profile) { p.TCM = Source{Kind: BIN} }, "choose the transmission BIN"},
		{func(p *Profile) { p.Codes = Codes{Engine: []string{"P01"}} }, "invalid DTC"},
	} {
		p := good
		tc.edit(&p)
		if err := p.Validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%+v: %v, want %q", p, err, tc.want)
		}
	}
	// A profile without a transmission core ignores its source; an empty VIN is a blank spare.
	p := good
	p.Modules.TCM, p.TCM, p.VIN = false, Source{Kind: "unused"}, ""
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestStoreSaveFindDeleteActive(t *testing.T) {
	s := OpenStore(t.TempDir())
	if s.Active() != DefaultName {
		t.Fatalf("fresh active %q", s.Active())
	}
	if _, err := os.Stat(s.Path()); !os.IsNotExist(err) {
		t.Fatal("reading created the profiles file")
	}
	mine := Builtins()[0]
	if err := s.Save(mine); err == nil || !strings.Contains(err.Error(), "built-in") {
		t.Fatalf("saved over a built-in: %v", err)
	}
	mine.Name, mine.VIN = "Bench mule", ""
	if err := s.Save(mine); err != nil {
		t.Fatal(err)
	}
	if err := s.SetActive("bench mule"); err != nil {
		t.Fatal(err)
	}
	mine.Hardware = "04L50"
	if err := s.Save(mine); err != nil { // replaces by name
		t.Fatal(err)
	}
	got, builtin, err := s.Find("BENCH MULE")
	if err != nil || builtin || got.Hardware != "04L50" {
		t.Fatalf("find: %+v %v %v", got, builtin, err)
	}
	if list, _ := s.Profiles(); len(list) != 1 {
		t.Fatalf("profiles %+v", list)
	}
	if _, builtin, _ := s.Find("2020 Tacoma AT"); !builtin {
		t.Fatal("built-in not found")
	}
	// Another store on the same directory reads what was saved.
	if again := OpenStore(filepath.Dir(filepath.Dir(s.Path()))); !strings.EqualFold(again.Active(), "Bench mule") {
		t.Fatalf("persisted active %q", again.Active())
	}
	if err := s.Delete(DefaultName); err == nil {
		t.Fatal("deleted a built-in")
	}
	if err := s.Delete("Bench mule"); err != nil || s.Active() != DefaultName {
		t.Fatalf("delete: %v, active %q", err, s.Active())
	}
	os.WriteFile(s.Path(), []byte("{"), 0o600)
	if _, err := s.Profiles(); err == nil {
		t.Fatal("a corrupt profiles file read as empty")
	}
}

// The synthetic demo is sim://'s original vehicle, and its identity comes from the image.
func TestResolveSyntheticDemo(t *testing.T) {
	v, err := Resolve(Builtins()[0])
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(v.Engine, SyntheticEngine()) || v.Gearbox != nil {
		t.Fatal("the demo's engine is not the synthetic image")
	}
	e := v.Info.Engine
	c := v.Engine[0x3084:0x3088]
	if e.Calibration != "89663-04B82-" || e.CID != "8966304B8200" || e.Bytes != 0x200000 || e.Checksums != "match" ||
		e.CVN != fmt.Sprintf("%02X%02X%02X%02X", c[3], c[2], c[1], c[0]) {
		t.Fatalf("engine info %+v", e)
	}
	if v.Info.Transmission == nil || v.Info.Transmission.CID != "896650410100" {
		t.Fatalf("transmission info %+v", v.Info.Transmission)
	}
	if id := v.Identity(); id.VIN != ecu.DemoIdentity.VIN || id.Hardware != "SIM01" || !id.TCM || id.Gearbox != nil {
		t.Fatalf("identity %+v", id)
	}
	if v.Faults() == nil {
		t.Fatal("no fault store")
	}
}

// A BIN source loads the file; a CUW source must name the right attachment.
func TestResolveBINSource(t *testing.T) {
	dir := t.TempDir()
	image := engineImage(t, "89663-04B31-")
	path := filepath.Join(dir, "dump.bin")
	if err := os.WriteFile(path, image, 0o600); err != nil {
		t.Fatal(err)
	}
	p, _ := Builtin("Your own BIN")
	if _, err := Resolve(p); err == nil || !strings.Contains(err.Error(), "choose the engine BIN") {
		t.Fatalf("the template resolved without a file: %v", err)
	}
	p.Name, p.Engine.Path, p.Modules.TCM = "Own", path, false
	v, err := Resolve(p)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(v.Engine, image) || v.Info.Engine.Calibration != "89663-04B31-" || v.Info.Engine.Source != path || v.Info.Transmission != nil {
		t.Fatalf("resolved %+v", v.Info)
	}
	p.Engine.Path = filepath.Join(dir, "missing.bin")
	if _, err := Resolve(p); err == nil {
		t.Fatal("a missing file resolved")
	}
	p.Modules.TCM, p.Engine.Path, p.TCM = true, path, Source{Kind: BIN, Path: path}
	if _, err := Resolve(p); err == nil || !strings.Contains(err.Error(), "no transmission image") {
		t.Fatalf("an engine BIN served as the transmission: %v", err)
	}
	p.TCM = Source{Kind: CUW, Path: path, Attachment: "engine"}
	if _, err := Resolve(p); err == nil || !strings.Contains(err.Error(), "cannot be the transmission") {
		t.Fatalf("an engine attachment served as the transmission: %v", err)
	}
}

// cuwDir is the CUW directory for the env-gated tests, or skips.
func cuwDir(t *testing.T) string {
	t.Helper()
	dir := os.Getenv("YOTAFLASH_CUW_DIR")
	if dir == "" {
		dir = filepath.Join("..", "..", "cuw")
	}
	if _, err := os.Stat(filepath.Join(dir, "T-0012-21 - 04B82.cuw")); err != nil {
		t.Skip("no CUW directory: set YOTAFLASH_CUW_DIR or run in the repository")
	}
	abs, _ := filepath.Abs(dir)
	t.Setenv("YOTAFLASH_CUW_DIR", abs)
	return abs
}

// SeedStore files the images of the named CUW packages (from the repository
// or YOTAFLASH_CUW_DIR) into a fresh store, skipping the test when the
// packages are not here: the repository ships no Toyota files, so these
// tests need a checkout that still has them.
func SeedStore(t *testing.T, files ...string) {
	t.Helper()
	t.Setenv("YOTAFLASH_STATE_DIR", t.TempDir())
	for _, file := range files {
		path := filepath.Join(cuwDir(t), file)
		images, err := firmware.LoadImages(path)
		if err != nil {
			t.Skipf("%s: %v", file, err)
		}
		if _, err := StoreImages(images, file); err != nil {
			t.Fatal(err)
		}
	}
}

// The built-ins resolve their calibrations from the image store.
func TestBuiltinCUWProfilesResolve(t *testing.T) {
	SeedStore(t, "T-0022-20 - 04B33.cuw", "T-0012-21 - 04B82.cuw")
	for _, tc := range []struct{ name, engine, tcm string }{
		{"2019 Tacoma AT after T-SB-0092-20", "89663-04B33-", "89665-04072-"},
		{"2020 Tacoma AT", "89663-04B82-", "89665-04101-"},
	} {
		p, _ := Builtin(tc.name)
		v, err := Resolve(p)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if v.Info.Engine.Calibration != tc.engine || v.Info.Transmission.Calibration != tc.tcm ||
			v.Info.Engine.Checksums != "match" || v.Info.Transmission.Checksums != "match" || len(v.Gearbox) != 0x140000 {
			t.Fatalf("%s: %+v %+v", tc.name, v.Info.Engine, v.Info.Transmission)
		}
		// What a tool reads through the bench comes from the images.
		b, err := v.Bench(v.Engine, v.Gearbox, v.Faults())
		if err != nil {
			t.Fatal(err)
		}
		link := b.Connect()
		for target, cal := range map[string]string{"engine": tc.engine, "transmission": tc.tcm} {
			r, err := ecu.RequestTo(context.Background(), link, target, []byte{0x22, 0xf1, 0x81})
			if want := strings.ReplaceAll(cal[:11], "-", "") + "00"; err != nil || !bytes.Contains(r, []byte(want)) {
				t.Fatalf("%s %s F181 % X, %v; want %s", tc.name, target, r, err, want)
			}
		}
	}
}

func TestCaptureRingAndFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.log")
	c, err := NewCapture(path, "title")
	if err != nil {
		t.Fatal(err)
	}
	c.BenchFrame(1, true, ecu.Frame{ID: 0x700, Data: []byte{2, 0x10, 3, 0, 0, 0, 0, 0}})
	c.BenchMessage(1, ecu.BenchMessage{FromTool: true, ID: 0x700, AE: -1, Data: []byte{0x10, 3}})
	c.BenchMessage(1, ecu.BenchMessage{ID: 0x708, AE: -1, Data: []byte{0x7f, 0x10, 0x22}})
	c.BenchEvent(0, "power cycle")
	lines, last, skipped := c.Since(0, 100)
	if len(lines) != 6 || last != 6 || skipped != 0 || lines[2].Kind != "tx" || lines[3].Kind != "req" || lines[4].Kind != "neg" || lines[5].Kind != "event" {
		t.Fatalf("lines %+v", lines)
	}
	if !strings.Contains(lines[4].Text, "NEG DiagnosticSessionControl: conditions not correct (NRC 22)") {
		t.Fatalf("negative reply %q", lines[4].Text)
	}
	if lines, _, skipped = c.Since(2, 2); len(lines) != 2 || lines[0].Seq != 5 || skipped != 2 {
		t.Fatalf("limited %+v skipped %d", lines, skipped)
	}
	for range 2 * MaxLines {
		c.Note("x")
	}
	if lines, _, skipped = c.Since(0, 10); len(lines) != 10 || skipped != c.seq-10 {
		t.Fatalf("after overflow: %d lines, %d skipped", len(lines), skipped)
	}
	c.Close()
	data, _ := os.ReadFile(path)
	if n := strings.Count(string(data), "\n"); n != 6+2*MaxLines || !strings.Contains(string(data), "tx 700#0210030000000000") {
		t.Fatalf("file has %d lines", n)
	}
	var buf bytes.Buffer
	c.WriteTo(&buf)
	if !bytes.Equal(buf.Bytes(), data) {
		t.Fatal("download differs from the file")
	}
}

// The listener serves YotaFlash's own client, records the session to a file
// and stops cleanly.
func TestIntegrationListenerSession(t *testing.T) {
	v, err := Resolve(Builtins()[0])
	if err != nil {
		t.Fatal(err)
	}
	bench, err := v.Bench(v.Engine, v.Gearbox, v.Faults())
	if err != nil {
		t.Fatal(err)
	}
	var l Listener
	path := SessionPath(t.TempDir(), time.Now())
	if err := l.Start(ListenerConfig{Mode: "can", Bind: "127.0.0.1", Port: 1}, bench); err == nil {
		t.Fatal("an unknown mode started")
	}
	if err := l.Start(ListenerConfig{Bind: "::1", Port: 1}, bench); err == nil {
		t.Fatal("an IPv6 bind started")
	}
	port := freePort(t)
	if err := l.Start(ListenerConfig{Bind: "127.0.0.1", Port: port, Capture: path, Profile: v.Profile.Name}, bench); err != nil {
		t.Fatal(err)
	}
	defer l.Stop()
	if err := l.Start(ListenerConfig{Bind: "127.0.0.1", Port: port}, bench); err == nil {
		t.Fatal("started twice")
	}
	s := l.Status()
	if !s.Running || s.Mode != ModeJ2534 || len(s.Targets) != 1 || s.Targets[0] != s.Addr || s.Bench == nil {
		t.Fatalf("status %+v", s)
	}
	link, err := ecu.Open("j2534://" + s.Addr)
	if err != nil {
		t.Fatal(err)
	}
	if r, err := ecu.Request(context.Background(), link, []byte{0x22, 0xf1, 0x90}); err != nil || string(r[3:]) != ecu.DemoIdentity.VIN {
		t.Fatalf("VIN % X, %v", r, err)
	}
	link.Close()
	l.Stop()
	if l.Running() {
		t.Fatal("still running")
	}
	data, _ := os.ReadFile(path)
	for _, want := range []string{`profile "Synthetic demo"`, "# [1] tool connected", `ReadDataByIdentifier F190 = "3TMCZ5AN6LM000001"`, "# listener stopped"} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("capture file lacks %q:\n%s", want, data)
		}
	}
}

// freePort is a loopback port the system just handed out.
func freePort(t *testing.T) int {
	t.Helper()
	socket, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	return socket.Addr().(*net.TCPAddr).Port
}

func TestTargetsForEveryInterface(t *testing.T) {
	all := Targets("0.0.0.0", 6809)
	if len(all) == 0 || !strings.HasSuffix(all[len(all)-1], ":6809") || !strings.HasPrefix(all[len(all)-1], "127.") {
		t.Fatalf("targets %v", all)
	}
	if got := Targets("10.0.0.5", 3333); len(got) != 1 || got[0] != "10.0.0.5:3333" {
		t.Fatalf("bound targets %v", got)
	}
}
