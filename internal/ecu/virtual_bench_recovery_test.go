package ecu

import (
	"bytes"
	"context"
	"testing"

	"github.com/bachajon/YotaFlash/internal/firmware"
)

func TestBenchStartErased(t *testing.T) {
	for _, module := range []string{"engine", "transmission"} {
		t.Run(module, func(t *testing.T) {
			engine, tcm := engineFixture(t, "89663-04B33-", true), tcmFixture("89665-04072-")
			originalEngine, originalTCM := bytes.Clone(engine), bytes.Clone(tcm)
			b, _ := newBench(t, BenchConfig{Engine: engine, Identity: VirtualIdentity{TCM: true, Gearbox: tcm},
				Gateway: true, Write: true, StartErased: module})
			index, diag, loader := 0, uint16(0x700), uint16(1)
			if module == "transmission" {
				index, diag, loader = 1, 0x701, 3
			}
			other := 1 - index
			for boot := 0; boot < 2; boot++ {
				if boot != 0 {
					b.PowerCycle()
				}
				status := b.Status()
				if !status.Cores[index].Blank || status.Cores[index].Loader != "running" || status.Cores[index].Unlocked ||
					status.Cores[other].Blank || status.Cores[other].Session != "default" || status.GatewayOpen || status.Handshakes != 0 {
					t.Fatalf("bad recovery boot: %+v", status)
				}
				if got := b.Image(module); !bytes.Equal(got, bytes.Repeat([]byte{0xff}, len(got))) {
					t.Fatal("code flash is not fully erased")
				}
				p := b.Connect()
				// Application sessions, seeds, identity, reads and arming all stay silent.
				for _, req := range [][]byte{{0x10, 2}, {0x27, 1}, {0x22, 0xf1, 0x81}, {0x23, 0x15, 1}, {0x31, 1, 0x10, 3}} {
					if got := frames(t, p, sf(diag, req...)); len(got) != 0 {
						t.Fatalf("erased app answered %X: %v", req, got)
					}
				}
				if index == 0 && len(frames(t, p, sf(0x7df, 9, 2))) != 0 {
					t.Fatal("erased engine answered functional OBD")
				}
				if len(p.Request(b.cores[other].tx, -1, []byte{0x22, 0xf1, 0x81})) == 0 ||
					len(p.Request(0x750, 0x5f, []byte{0x27, 0x51})) == 0 {
					t.Fatal("healthy peer or gateway went silent")
				}
				// A wrong credential must not get a synthetic success.
				wrong := bytes.Clone(b.cores[index].password)
				wrong[0] ^= 0xff
				if got := frames(t, p, sf(loader, wrong...)); len(got) != 0 {
					t.Fatalf("wrong password answered: %v", got)
				}
				bus := programmingBus{ctx: context.Background(), link: p, fast: true, module: Engine}
				if index == 1 {
					bus.module = Transmission
				}
				if err := bus.login(b.cores[index].password, []string{""}); err != nil {
					t.Fatalf("direct blank-ID login: %v", err)
				}
				if _, err := bus.memoryInfo(b.cores[index].size); err != nil {
					t.Fatal(err)
				}
				p.Close()
			}
			if !bytes.Equal(engine, originalEngine) || !bytes.Equal(tcm, originalTCM) {
				t.Fatal("recovery fixture modified its source image")
			}
		})
	}
}

func TestIntegrationBenchStartErasedRecovery(t *testing.T) {
	target := engineFixture(t, "89663-04B33-", true)
	b, log := newBench(t, BenchConfig{Engine: target, Identity: DemoIdentity, Gateway: true, Write: true, StartErased: "engine"})
	p := b.Connect()
	bus := programmingBus{ctx: context.Background(), link: p, fast: true}
	if err := bus.login(target[0x1004:0x1008], []string{""}); err != nil {
		t.Fatal(err)
	}
	if _, err := bus.memoryInfo(len(target)); err != nil {
		t.Fatal(err)
	}
	plan, err := firmware.PlanWrite(target)
	if err != nil {
		t.Fatal(err)
	}
	header, records := firmware.NativeRecords(target, true)
	if err := bus.write(plan, header, records, func(string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b.Image("engine"), target) || b.Status().Cores[0].Blank {
		t.Fatal("recovery did not commit the complete target")
	}
	p.Close()
	b.PowerCycle()
	p = b.Connect()
	defer p.Close()
	got, err := Dump(context.Background(), p, 0, len(target), nil)
	if err != nil || !bytes.Equal(got, target) {
		t.Fatalf("recovered application readback: %v", err)
	}
	log.has(t, "all 512 flash records received", "matches; 89663-04B33- committed in memory")
}

func TestBenchStartErasedRejectsInvalidSetup(t *testing.T) {
	for _, cfg := range []BenchConfig{
		{StartErased: "typo", Write: true},
		{StartErased: "engine"},
		{StartErased: "transmission", Write: true},
		{StartErased: "transmission", Write: true, Identity: VirtualIdentity{TCM: true}},
	} {
		cfg.Engine = VirtualFlashImage(0x200000)
		if _, err := NewVirtualBench(cfg); err == nil {
			t.Fatalf("accepted %+v", cfg.StartErased)
		}
	}
}
