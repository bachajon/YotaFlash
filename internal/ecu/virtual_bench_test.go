package ecu

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bachajon/YotaFlash/internal/firmware"
)

// tcmFixture is a 1.25 MiB transmission image of a calibration, with mirrored metadata.
func tcmFixture(calibration string) []byte {
	image := VirtualImage(tcmSize)
	copy(image[0x1000:], VirtualMetadata(calibration))
	copy(image[tcmSize-36:], image[0x1000:0x1024])
	return image
}

// benchLog records what crosses the bench, for assertions.
type benchLog struct {
	mu     sync.Mutex
	lines  []string
	frames int
}

func (l *benchLog) BenchFrame(port int, fromTool bool, f Frame) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.frames++
}

func (l *benchLog) BenchMessage(port int, m BenchMessage) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf("%03X %s", m.ID, m.Describe()))
}

func (l *benchLog) BenchEvent(port int, text string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, "# "+text)
}

func (l *benchLog) has(t *testing.T, want ...string) {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	all := strings.Join(l.lines, "\n")
	for _, w := range want {
		if !strings.Contains(all, w) {
			t.Fatalf("capture lacks %q:\n%s", w, all)
		}
	}
}

func newBench(t *testing.T, cfg BenchConfig) (*VirtualBench, *benchLog) {
	t.Helper()
	b, err := NewVirtualBench(cfg)
	if err != nil {
		t.Fatal(err)
	}
	log := &benchLog{}
	b.SetObserver(log)
	return b, log
}

// The vehicle a tool identifies comes from the profile's identity and the images.
func TestBenchIdentityFromImages(t *testing.T) {
	engine, gearbox := engineFixture(t, "89663-04B33-", true), tcmFixture("89665-04072-")
	b, log := newBench(t, BenchConfig{Engine: engine, Identity: VirtualIdentity{VIN: "3TMCZ5ANXKM000002", Hardware: "04L01", TCM: true, Gearbox: gearbox}})
	link := b.Connect()
	ctx := context.Background()
	for _, tc := range []struct {
		target string
		req    []byte
		want   string
	}{
		{"engine", []byte{0x22, 0xf1, 0x90}, "62F1903TMCZ5ANXKM000002"},
		{"engine", []byte{0x22, 0x01, 0x05}, "620105\x00\x00\x00\x0004L01\x00\x00"},
		{"engine", []byte{0x22, 0xf1, 0x81}, "62F181\x018966304B3300\x00\x00\x00\x00"},
		{"transmission", []byte{0x22, 0xf1, 0x81}, "62F181\x01896650407200\x00\x00\x00\x00"},
	} {
		reply, err := RequestTo(ctx, link, tc.target, tc.req)
		got := fmt.Sprintf("%X", reply[:3]) + string(reply[3:])
		if err != nil || got != tc.want {
			t.Fatalf("%s % X = %q, %v; want %q", tc.target, tc.req, got, err, tc.want)
		}
	}
	cvn, err := VehicleInfo(ctx, link, 0x06)
	want := fmt.Sprintf("%02X%02X%02X%02X", engine[0x3087], engine[0x3086], engine[0x3085], engine[0x3084])
	if err != nil || fmt.Sprintf("%X", cvn[1:]) != want {
		t.Fatalf("CVN % X, %v; want %s", cvn, err, want)
	}
	if size, err := DetectFlashSize(ctx, link); err != nil || size != len(engine) {
		t.Fatalf("flash size %#x, %v", size, err)
	}
	// The transmission core reads its own flash in the extended session.
	if r, err := RequestTo(ctx, link, "transmission", []byte{0x10, 3}); err != nil || r[0] != 0x50 {
		t.Fatalf("10 03: % X, %v", r, err)
	}
	r, err := RequestTo(ctx, link, "transmission", []byte{0x23, 0x15, 1, 0, 0, 0x10, 0x0c, 12})
	if err != nil || string(r[1:]) != "89665-04072-" {
		t.Fatalf("TCM read % X, %v", r, err)
	}
	log.has(t, `708 ReadDataByIdentifier F190 = "3TMCZ5ANXKM000002"`, "7DF OBD mode 09 (vehicle information) PID 06 CVN",
		`709 ReadDataByIdentifier F181 = "896650407200"`)
}

func TestBenchMemoryInfoProfiles(t *testing.T) {
	for _, tc := range []struct {
		module string
		size   int
		format byte
	}{
		{"engine", 1536 << 10, 0x9c},
		{"engine", 2048 << 10, 0x97},
		{"transmission", tcmSize, 0x9e},
	} {
		t.Run(fmt.Sprintf("%s/%dKiB", tc.module, tc.size>>10), func(t *testing.T) {
			core := benchCore{name: tc.module, size: tc.size}
			info := core.memoryInfo()
			if err := validateMemory(info, tc.size); err != nil {
				t.Fatal(err)
			}
			if want := []byte{4, tc.format, 1}; !bytes.Equal(info[6:], want) {
				t.Errorf("format trailer = % X, want % X", info[6:], want)
			}
		})
	}
}

// Each simulator starts at its idle loader so the test only exercises discovery.
func TestOptionalProbeFallbackOnSyntheticImages(t *testing.T) {
	for _, size := range []int{1536 << 10, 2048 << 10} {
		image := VirtualFlashImage(size)
		t.Run(fmt.Sprintf("bench/%dKiB", size>>10), func(t *testing.T) {
			b, _ := newBench(t, BenchConfig{Engine: image})
			core := b.cores[0]
			core.loader = &benchLoader{core: core, loggedIn: true}
			port := b.Connect()
			defer port.Close()

			checkOptionalProbeFallback(t, port, size)
			if core.loader.erased || !bytes.Equal(b.Image("engine"), image) {
				t.Fatal("discovery changed the bench image")
			}
		})
		t.Run(fmt.Sprintf("virtual-program/%dKiB", size>>10), func(t *testing.T) {
			v, err := NewVirtualProgram(image, image)
			if err != nil {
				t.Fatal(err)
			}
			v.loader, v.loggedIn = true, true
			v.queue = nil

			checkOptionalProbeFallback(t, v, size)
			if v.blank || !bytes.Equal(v.Engine(), image) {
				t.Fatal("discovery changed the virtual program image")
			}
		})
	}
}

func checkOptionalProbeFallback(t *testing.T, link Link, size int) {
	t.Helper()
	bus := programmingBus{ctx: context.Background(), link: link, fast: true}
	if err := bus.nativeSend([]byte{0x75}, time.Second); err != nil {
		t.Fatal(err)
	}
	reply, err := bus.native(time.Second)
	if err != nil || !bytes.Equal(reply, []byte{0xff}) {
		t.Fatalf("optional probe refusal = % X, %v", reply, err)
	}
	if _, err := bus.memoryInfo(size); err != nil {
		t.Fatalf("memory information after optional probe refusal: %v", err)
	}
}

// A vehicle without a transmission core leaves 0x701 silent, like an empty bus.
func TestBenchWithoutTCM(t *testing.T) {
	b, _ := newBench(t, BenchConfig{Engine: VirtualFlashImage(0x200000), Identity: VirtualIdentity{VIN: "3TMCZ5ANXLM000003"}})
	link := b.Connect()
	if _, err := RequestTo(context.Background(), link, "transmission", []byte{0x22, 0xf1, 0x81}); err == nil {
		t.Fatal("a missing transmission core answered")
	}
	if vin, err := VehicleInfo(context.Background(), link, 0x02); err != nil || string(vin[1:]) != "3TMCZ5ANXLM000003" {
		t.Fatalf("VIN %q, %v", vin, err)
	}
}

// YotaFlash's own writer runs its PCMflash-style write against the bench,
// which decodes what it receives and commits it in memory.
func TestIntegrationBenchWritePlaythrough(t *testing.T) {
	installed, target := engineFixture(t, "89663-04B81-", false), engineFixture(t, "89663-04B82-", true)
	b, log := newBench(t, BenchConfig{Engine: installed, Identity: VirtualIdentity{VIN: DemoIdentity.VIN, Hardware: "SIM01", TCM: true},
		Gateway: true, Write: true})
	var written []byte
	b.OnWrite(func(module string, image []byte) {
		if module == "engine" {
			written = image
		}
	})
	port := b.Connect()
	journal := filepath.Join(t.TempDir(), "recovery.json")
	var from string
	err := ProgramBIN(context.Background(), port, "virtual", journal, target, false, func(_ firmware.Plan, installed string) error {
		from = installed
		return nil
	}, nil, nil)
	if err != nil || from != "89663-04B81-" {
		t.Fatalf("write: %v (installed %q)", err, from)
	}
	if !bytes.Equal(written, target) || !bytes.Equal(b.Image("engine"), target) {
		t.Fatal("the committed image differs from the target")
	}
	log.has(t, "gateway authenticated", "engine native loader running on 0x001/0x002", "login password",
		"erase the header page 0x1FF", "a blank loader now expects password", "erase code flash pages 0x000-0x1FF",
		"all 512 flash records received", "matches; 89663-04B82- committed in memory", "engine write committed in memory: 89663-04B82-")
	if s := b.Status(); s.Cores[0].Loader != "written" || s.Latch {
		t.Fatalf("status after the write: %+v", s)
	}
	port.Close()
	b.PowerCycle()
	got, err := Dump(context.Background(), b.Connect(), 0, len(target), nil)
	if err != nil || !bytes.Equal(got, target) {
		t.Fatalf("readback after the power cycle: %v", err)
	}
}

// Toyota's CUW update (flash, 17 verify pass, 80 on 0x720) plays along too.
func TestIntegrationBenchCUWPlaythrough(t *testing.T) {
	destination := writeFixture(t, true)
	update, err := CheckCUW(cuwFixture(t, destination, "86"))
	if err != nil {
		t.Fatal(err)
	}
	b, log := newBench(t, BenchConfig{Engine: sourceFixture(destination, "89663-04B81-"), Identity: DemoIdentity, Write: true})
	err = ProgramCUW(context.Background(), b.Connect(), "virtual", filepath.Join(t.TempDir(), "recovery.json"), update,
		approveChanges, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b.Image("engine"), destination) {
		t.Fatal("the CUW update was not committed")
	}
	log.has(t, "verify pass over records 0x000-0x1FF (17)", "verify record 511 matches the written one; verify pass complete",
		"end of reprogramming (80); 89663-04B82- committed in memory", "gateway handshake 3 (no gateway answers on the bench)")
}

// frames sends raw frames and collects every reply frame.
func frames(t *testing.T, p *BenchPort, sent ...Frame) []Frame {
	t.Helper()
	var out []Frame
	for _, f := range sent {
		if err := p.Send(f); err != nil {
			t.Fatal(err)
		}
		for {
			r, err := p.Receive(time.Time{})
			if err != nil {
				break
			}
			out = append(out, r)
		}
	}
	return out
}

func sf(id uint16, payload ...byte) Frame {
	data := bytes.Repeat([]byte{0xaa}, 8)
	data[0] = byte(len(payload))
	copy(data[1:], payload)
	return Frame{id, data}
}

// armSequence uses the captured PCMflash core arm, preceded (when requested)
// by the legacy gateway authentication and mode change recovered from CUW.
func armSequence(gateway bool) []Frame {
	var out []Frame
	if gateway {
		out = append(out, gatewaySequence()...)
	}
	return append(out,
		sf(0x700, 0x10, 2), sf(0x700, 0x27, 1), sf(0x700, 0x27, 2, 0x9a, 0x97, 0xe2, 0x15),
		sf(0x720, 0xa0, 0x27), sf(0x720, 0xa0, 0x27), sf(0x720, 0xa0, 0x27),
		sf(0x700, 0x31, 1, 0x10, 3))
}

func TestBenchIgnitionObservationDoesNotForceToolOrdering(t *testing.T) {
	b, _ := newBench(t, BenchConfig{Engine: engineFixture(t, "89663-04B82-", false),
		Identity: DemoIdentity, Gateway: true, Write: true,
		Ignition: &VirtualIgnitionConfig{Legacy: true, ObserveOnly: true}})
	p := b.Connect()
	defer p.Close()
	request := func(ae int, data, want []byte) {
		t.Helper()
		r := p.Request(0x750, ae, data)
		if len(r) != 1 || !bytes.Equal(r[0].Data, want) {
			t.Fatalf("%02x/%x: %+v; want %x", ae, data, r, want)
		}
	}
	for cycle := 0; cycle < 2; cycle++ {
		request(0x5f, []byte{0x10, 0x60}, []byte{0x7f, 0x10, 0x33})
		request(0x5f, []byte{0x27, 0x51}, append([]byte{0x67, 0x51}, virtualGatewaySeed...))
		request(0x5f, append([]byte{0x27, 0x52}, make([]byte, 16)...), []byte{0x7f, 0x27, 0x35})
		request(0x5f, []byte{0x27, 0x51}, append([]byte{0x67, 0x51}, virtualGatewaySeed...))
		request(0x5f, append([]byte{0x27, 0x52}, virtualGatewayKey...), []byte{0x67, 0x52, 0x34})
		request(0x5f, []byte{0x10, 0x60}, []byte{0x50})
		if !b.Status().GatewayOpen || b.ignition.ready() {
			t.Fatal("gateway should open without modifying ignition state")
		}
		request(0xe9, []byte{0x10, 3}, []byte{0x7f, 0x10, 0x12})
		request(0xe9, []byte{0x10, 0x70}, []byte{0x50})
		if !b.ignition.ready() {
			t.Fatal("observation mode lost the E9 responder")
		}
		b.PowerCycle()
		if b.Status().GatewayOpen || b.ignition.ready() {
			t.Fatal("reset retained gateway or ignition preparation")
		}
	}
}

func TestBenchIgnitionBeforeGateway(t *testing.T) {
	b, _ := newBench(t, BenchConfig{Engine: engineFixture(t, "89663-04B82-", false),
		Identity: DemoIdentity, Gateway: true, Write: true,
		Ignition: &VirtualIgnitionConfig{Settings: [2]byte{0xd3, 0xa5}}})
	p := b.Connect()
	defer p.Close()
	// Read IDs can detect the gateway before preparation, without unlocking it.
	if kind, err := DetectGateway(context.Background(), p); err != nil || kind != GatewayLegacy {
		t.Fatalf("gateway detection before E9: %q, %v", kind, err)
	}
	if b.Status().GatewayOpen || b.ignition.ready() {
		t.Fatal("gateway detection prepared programming")
	}
	// The fixture still enforces E9 before security access, so a writer cannot
	// pass this integration test by authenticating only the central gateway.
	if got := frames(t, p, gatewaySequence()[1]); len(got) != 0 {
		t.Fatal("gateway security access allowed before E9")
	}
	for _, raw := range []string{"e9021003aaaaaaaa", "e903222001aaaaaa", "e9052e2001d3e5aa"} {
		if got := frames(t, p, Frame{0x750, gatewayHex(raw)}); len(got) != 1 || got[0].Data[0] != 0xe9 {
			t.Fatalf("E9 reply %+v", got)
		}
	}
	frames(t, p, armSequence(true)...)
	if s := b.Status(); !s.GatewayOpen || s.Cores[0].Loader != "running" {
		t.Fatalf("%+v", s)
	}
	b.PowerCycle()
	if got := frames(t, p, gatewaySequence()[1]); len(got) != 0 {
		t.Fatal("cold boot retained E9 preparation")
	}
}

// Gateway authentication and mode change use extended address 5F before the arm; a failed arm latches until a power cycle, as on the bench ECM.
func TestBenchGatewayUnlockAndAbortLatch(t *testing.T) {
	b, log := newBench(t, BenchConfig{Engine: engineFixture(t, "89663-04B82-", false), Identity: DemoIdentity, Gateway: true, Write: true})
	p := b.Connect()
	replies := frames(t, p, armSequence(false)...)
	last := replies[len(replies)-1]
	if last.ID != 0x708 || !bytes.Equal(last.Data[:5], []byte{4, 0x71, 1, 0x10, 3}) {
		t.Fatalf("arm reply %+v", last)
	}
	if s := b.Status(); s.Cores[0].Loader != "" || !s.Latch {
		t.Fatalf("an arm without the gateway unlock started the loader: %+v", s)
	}
	log.has(t, "arm was accepted without gateway authentication and programming mode (27 51/52, 10 60)")

	// The latch holds even when the sequence is right.
	frames(t, p, armSequence(true)...)
	if s := b.Status(); s.Cores[0].Loader != "" || !s.GatewayOpen {
		t.Fatalf("latched arm started the loader: %+v", s)
	}
	log.has(t, "the abort latch is set: the application warm-reboots")

	b.PowerCycle()
	replies = frames(t, p, armSequence(true)...)
	if replies[0].ID != 0x758 || !bytes.Equal(replies[0].Data, []byte{0x5f, 1, 0x7e, 0, 0, 0, 0, 0}) {
		t.Fatalf("gateway reply %+v", replies[0])
	}
	if s := b.Status(); s.Cores[0].Loader != "running" || s.Latch || s.Handshakes != 3 {
		t.Fatalf("cold-boot arm: %+v", s)
	}
	// The application is halted; the loader logs in with the installed password.
	if got := frames(t, p, sf(0x700, 0x3e, 0)); len(got) != 0 {
		t.Fatalf("halted application answered: %+v", got)
	}
	password := engineFixture(t, "89663-04B82-", false)[0x1004:0x1008]
	login := frames(t, p, sf(1, 0), sf(1, 0), sf(1, 0x20, 7, 1, 0, 2, 0), sf(1, 7, 0), sf(1, password...))
	if len(login) != 2 || !bytes.Equal(login[0].Data[:2], []byte{1, 0x3c}) || !bytes.Equal(login[1].Data[:8], []byte{0x10, 16, '8', '9', '6', '6', '3', '-'}) {
		t.Fatalf("login replies %+v", login)
	}
	rest := frames(t, p, Frame{1, []byte{0x30, 0, 0, 0, 0, 0, 0, 0}})
	if len(rest) != 2 || string(rest[0].Data[1:]) != "04B82- " {
		t.Fatalf("identity consecutive frames %+v", rest)
	}
}

// Leaving the programming session without arming sets the latch; a profile
// whose write path does not play along refuses the arm outright.
func TestBenchLatchAndRefusedWrite(t *testing.T) {
	b, log := newBench(t, BenchConfig{Engine: VirtualFlashImage(0x200000), Identity: DemoIdentity, Write: true})
	p := b.Connect()
	frames(t, p, sf(0x700, 0x10, 2), sf(0x700, 0x10, 1))
	if !b.Status().Latch {
		t.Fatal("leaving the programming session did not latch")
	}
	log.has(t, "abort latch set: the engine left the programming session without arming")

	b, _ = newBench(t, BenchConfig{Engine: VirtualFlashImage(0x200000), Identity: DemoIdentity})
	replies := frames(t, b.Connect(), armSequence(false)...)
	if last := replies[len(replies)-1]; !bytes.Equal(last.Data[:4], []byte{3, 0x7f, 0x31, 0x22}) {
		t.Fatalf("arm with the write path off: %+v", last)
	}

	// A tool that disconnects mid-session latches too.
	b, _ = newBench(t, BenchConfig{Engine: VirtualFlashImage(0x200000), Identity: DemoIdentity, Write: true})
	p = b.Connect()
	frames(t, p, sf(0x700, 0x10, 2))
	p.Close()
	if !b.Status().Latch {
		t.Fatal("a disconnect in the programming session did not latch")
	}
}

// Long replies wait for the tool's flow control and honor its block size.
func TestBenchFlowControlBlockSize(t *testing.T) {
	b, _ := newBench(t, BenchConfig{Engine: VirtualFlashImage(0x200000), Identity: DemoIdentity})
	p := b.Connect()
	got := frames(t, p, sf(0x700, 0x22, 0xf1, 0x90))
	if len(got) != 1 || got[0].Data[0] != 0x10 || got[0].Data[1] != 20 {
		t.Fatalf("first frame %+v", got)
	}
	if got = frames(t, p, Frame{0x700, []byte{0x30, 1, 0, 0, 0, 0, 0, 0}}); len(got) != 1 || got[0].Data[0] != 0x21 {
		t.Fatalf("block size 1 sent %+v", got)
	}
	if got = frames(t, p, Frame{0x700, []byte{0x30, 0, 0, 0, 0, 0, 0, 0}}); len(got) != 1 || got[0].Data[0] != 0x22 {
		t.Fatalf("remaining frames %+v", got)
	}
}

// A profile's own trouble codes replace the bench capture.
func TestBenchProfileTroubleCodes(t *testing.T) {
	faults, err := NewVirtualFaultsFor([]string{"P0171-00", "P0300-00"}, []string{"P0705-00"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewVirtualFaultsFor([]string{"bogus"}, nil); err == nil {
		t.Fatal("an invalid code was accepted")
	}
	b, _ := newBench(t, BenchConfig{Engine: VirtualFlashImage(0x200000), Identity: DemoIdentity, Faults: faults})
	link := b.Connect()
	dtcs, err := ReadDTCs(context.Background(), link)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, d := range dtcs {
		ids = append(ids, d.ID()+":"+strings.Join(d.OBD, "+"))
	}
	if strings.Join(ids, " ") != "P0171-00:stored+pending P0300-00:stored+pending P0705-00:stored+pending" {
		t.Fatalf("codes %v", ids)
	}
	if how, err := ClearDTCs(context.Background(), link, nil); err != nil || how != "OBD 04, engine and transmission" {
		t.Fatalf("clear: %q, %v", how, err)
	}
	if dtcs, _ = ReadDTCs(context.Background(), link); len(dtcs) != 0 {
		t.Fatalf("codes after a clear: %+v", dtcs)
	}
}
