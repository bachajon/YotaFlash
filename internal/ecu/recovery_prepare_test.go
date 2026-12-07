package ecu

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bachajon/YotaFlash/internal/firmware"
)

type recoveryTraceLink struct {
	Link
	sent   []Frame
	filter func(Frame) (Frame, error)
}

func (l *recoveryTraceLink) Unwrap() Link { return l.Link }
func (l *recoveryTraceLink) Send(f Frame) error {
	l.sent = append(l.sent, Frame{f.ID, bytes.Clone(f.Data)})
	return l.Link.Send(f)
}
func (l *recoveryTraceLink) Receive(d time.Time) (Frame, error) {
	f, err := l.Link.Receive(d)
	if err == nil && l.filter != nil {
		return l.filter(f)
	}
	return f, err
}
func recoveryFrameIndex(sent []Frame, id uint16, payload ...byte) int {
	for i, f := range sent {
		if f.ID == id && len(f.Data) > len(payload) && int(f.Data[0]) == len(payload) && bytes.Equal(f.Data[1:1+len(payload)], payload) {
			return i
		}
	}
	return -1
}
func recoveryJournal(t *testing.T, target []byte, info []byte) string {
	t.Helper()
	plan, err := CheckProgrammable(target)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "recovery.json")
	if err := saveRecovery(path, recoveryRecord{Version: 3, Adapter: "virtual", Target: plan,
		Source: bytes.Clone(target[0x1000:0x1024]), MemoryInfo: bytes.Clone(info), Phase: "flash_started"}, true); err != nil {
		t.Fatal(err)
	}
	return path
}

// Exercise public journaled recovery, including preparation of the healthy peer.
func TestIntegrationRecoveryPreparesHealthyPeer(t *testing.T) {
	for _, tc := range []struct {
		size   int
		cal    string
		module Module
	}{
		{0x180000, "89663-04B04-", Engine},
		{0x200000, "89663-04B33-", Engine},
		{0x200000, "89663-04B33-", Transmission},
	} {
		for _, adapter := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s-%x/adapter-%v", tc.module.Name, tc.size, adapter), func(t *testing.T) {
				engine := dynamicSizeFixture(t, tc.size, tc.cal)
				tcm := tcmTarget(t, "89665-04072-")
				b, _ := newBench(t, BenchConfig{Engine: engine, Identity: VirtualIdentity{TCM: true, Gearbox: tcm},
					Write: true, Gateway: true, Ignition: &VirtualIgnitionConfig{Legacy: true}, StartErased: tc.module.Name})
				target, peer, targetIndex := engine, tcm, 0
				if tc.module.Name == Transmission.Name {
					target, peer, targetIndex = tcm, engine, 1
				}
				path := recoveryJournal(t, target, b.cores[targetIndex].memoryInfo())
				p := b.Connect()
				trace := &recoveryTraceLink{Link: p}
				var link Link = trace
				if adapter {
					link = &virtualISOAdapter{Link: trace}
				}
				if err := ProgramBIN(context.Background(), link, "virtual", path, target, true, approve, nil, nil); err != nil {
					t.Fatal(err)
				}
				status := b.Status()
				if !status.GatewayOpen || status.Cores[1-targetIndex].Loader != "running" {
					t.Fatalf("recovery bypassed gateway or healthy peer: %+v", status)
				}
				peerCore := b.cores[1-targetIndex]
				if !bytes.Equal(b.Image(tc.module.Name), target) || !bytes.Equal(b.Image(peerCore.name), peer) {
					t.Fatal("target differs or recovery changed sibling flash")
				}
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Fatalf("journal retained: %v", err)
				}
				arm := recoveryFrameIndex(trace.sent, peerCore.tx, 0x31, 1, 0x10, 3)
				login := recoveryFrameIndex(trace.sent, tc.module.tx, target[0x1004:0x1008]...)
				if arm < 0 || login <= arm {
					t.Fatal("healthy peer was not armed before target login")
				}
				if recoveryFrameIndex(trace.sent, tc.module.diag.tx, 0x27, 1) >= 0 || recoveryFrameIndex(trace.sent, tc.module.diag.tx, 0x31, 1, 0x10, 3) >= 0 {
					t.Fatal("recovery tried to unlock/arm the silent target application")
				}
				p.Close()
				b.PowerCycle()
				p = b.Connect()
				defer p.Close()
				got, err := DumpModule(context.Background(), p, tc.module, 0, len(target), 250, nil)
				if err != nil || !bytes.Equal(got, target) {
					t.Fatalf("full recovered readback: %v", err)
				}
			})
		}
	}
}
func TestRecoveryConfirmationPrecedesPreparation(t *testing.T) {
	target := engineFixture(t, "89663-04B33-", true)
	b, _ := newBench(t, BenchConfig{Engine: target, Write: true, Gateway: true, StartErased: "engine"})
	p := b.Connect()
	defer p.Close()
	trace := &recoveryTraceLink{Link: p}
	path := recoveryJournal(t, target, b.cores[0].memoryInfo())
	err := ProgramBIN(context.Background(), trace, "virtual", path, target, true,
		func(firmware.Plan, string) error { return context.Canceled }, nil, nil)
	if err != context.Canceled {
		t.Fatal(err)
	}
	for _, f := range trace.sent {
		if f.ID == 0x750 || f.ID == 1 || f.ID == 3 {
			t.Fatalf("prepared before approval: %03X#%X", f.ID, f.Data)
		}
	}
}

func TestRecoveryPreparationFailuresLeaveFlashAndJournal(t *testing.T) {
	for _, mode := range []string{"E9 refused", "gateway refused", "TCM session refused", "TCM security refused", "TCM arm refused", "transport error", "wrong password", "memory mismatch", "cancelled"} {
		t.Run(mode, func(t *testing.T) {
			engine, tcm := engineFixture(t, "89663-04B33-", true), tcmTarget(t, "89665-04072-")
			b, _ := newBench(t, BenchConfig{Engine: engine, Identity: VirtualIdentity{TCM: true, Gearbox: tcm},
				Write: true, Gateway: true, Ignition: &VirtualIgnitionConfig{Legacy: true}, StartErased: "engine"})
			path := recoveryJournal(t, engine, b.cores[0].memoryInfo())
			journal, _ := os.ReadFile(path)
			blank := b.Image("engine")
			p := b.Connect()
			defer p.Close()
			trace := &recoveryTraceLink{Link: p}
			trace.filter = func(f Frame) (Frame, error) {
				switch {
				case mode == "E9 refused" && f.ID == 0x758 && bytes.HasPrefix(f.Data, []byte{0xe9, 1, 0x50}):
					return Frame{0x758, []byte{0xe9, 3, 0x7f, 0x10, 0x22, 0, 0, 0}}, nil
				case mode == "gateway refused" && f.ID == 0x758 && bytes.HasPrefix(f.Data, []byte{0x5f, 3, 0x67, 0x52}):
					return Frame{0x758, []byte{0x5f, 3, 0x7f, 0x27, 0x35, 0, 0, 0}}, nil
				case mode == "TCM session refused" && f.ID == 0x709 && bytes.HasPrefix(f.Data, []byte{6, 0x50, 2}):
					return sf(0x709, 0x7f, 0x10, 0x22), nil
				case mode == "TCM security refused" && f.ID == 0x709 && bytes.HasPrefix(f.Data, []byte{6, 0x67, 1}):
					return sf(0x709, 0x7f, 0x27, 0x35), nil
				case mode == "TCM arm refused" && f.ID == 0x709 && bytes.HasPrefix(f.Data, []byte{4, 0x71}):
					return sf(0x709, 0x7f, 0x31, 0x22), nil
				case mode == "transport error" && f.ID == 0x709:
					return Frame{}, errCable
				}
				return f, nil
			}
			if mode == "wrong password" {
				b.cores[0].password = []byte{0xde, 0xad, 0xbe, 0xef}
			}
			if mode == "memory mismatch" {
				b.cores[0].size = 0x180000
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if mode == "cancelled" {
				cancel()
			}
			err := ProgramBIN(ctx, trace, "virtual", path, engine, true, approve, nil, nil)
			if err == nil {
				t.Fatal("failure allowed recovery")
			}
			if mode == "transport error" && !errors.Is(err, errCable) {
				t.Fatal(err)
			}
			if mode == "cancelled" && !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			if mode == "wrong password" && !strings.Contains(err.Error(), "loader login") {
				t.Fatal(err)
			}
			if mode == "memory mismatch" && !strings.Contains(err.Error(), "memory") {
				t.Fatal(err)
			}
			after, _ := os.ReadFile(path)
			if !bytes.Equal(after, journal) || !bytes.Equal(b.Image("engine"), blank) || !bytes.Equal(b.Image("transmission"), tcm) {
				t.Fatal("failed preparation changed the journal or flash")
			}
			for _, f := range trace.sent {
				if (f.ID == 1 || f.ID == 3) && len(f.Data) >= 2 && f.Data[0] == 6 && f.Data[1] == 0x42 {
					t.Fatal("erased after failed preparation")
				}
			}
		})
	}
}

func TestIntegrationRecoveryWithoutPeerAndWithBootableTarget(t *testing.T) {
	for _, mode := range []string{"no TCM or gateway", "both loaders", "healthy engine without broadcasts"} {
		t.Run(mode, func(t *testing.T) {
			engine, tcm := engineFixture(t, "89663-04B33-", true), tcmTarget(t, "89665-04072-")
			cfg := BenchConfig{Engine: engine, Write: true, StartErased: "engine"}
			if mode != "no TCM or gateway" {
				cfg.Gateway = true
				cfg.Identity = VirtualIdentity{TCM: true, Gearbox: tcm}
			}
			if mode == "healthy engine without broadcasts" {
				cfg.StartErased = ""
			}
			b, _ := newBench(t, cfg)
			if mode == "both loaders" {
				b.cores[1].loader = &benchLoader{core: b.cores[1]}
			}
			path := recoveryJournal(t, engine, b.cores[0].memoryInfo())
			p := b.Connect()
			defer p.Close()
			trace := &recoveryTraceLink{Link: p}
			if err := ProgramBIN(context.Background(), trace, "virtual", path, engine, true, approve, nil, nil); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(b.Image("engine"), engine) {
				t.Fatal("target not restored")
			}
			if mode == "healthy engine without broadcasts" && recoveryFrameIndex(trace.sent, 0x700, 0x10, 3) < 0 {
				t.Fatal("healthy engine bypassed installed metadata preflight")
			}
		})
	}
}

func TestNormalArmStillRequiresEngineApplication(t *testing.T) {
	engine, tcm := engineFixture(t, "89663-04B33-", true), tcmTarget(t, "89665-04072-")
	b, _ := newBench(t, BenchConfig{Engine: engine, Identity: VirtualIdentity{TCM: true, Gearbox: tcm}, Write: true, StartErased: "engine"})
	p := b.Connect()
	defer p.Close()
	bus := programmingBus{ctx: context.Background(), link: p, fast: true}
	if err := bus.arm(); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("normal arm accepted silent engine: %v", err)
	}
	if b.Status().Cores[1].Loader != "" {
		t.Fatal("normal arm proceeded after missing engine")
	}
}
