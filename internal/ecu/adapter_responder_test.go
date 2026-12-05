package ecu

import (
	"bytes"
	"context"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/bachajon/YotaFlash/internal/firmware"
)

// Both ends speak the normal serialized SLCAN format. The tester can skip its
// wall-clock hardware waits while still exchanging every frame with the responder.
type syntheticTester struct{ *slcan }

func (*syntheticTester) simulatedBus() {}

func adapterPipe() (*slcan, *syntheticTester) {
	a, b := net.Pipe()
	link := func(c net.Conn) *slcan {
		return &slcan{ReadWriteCloser: c, timeout: func(d time.Duration) error { return c.SetReadDeadline(time.Now().Add(d)) }}
	}
	return link(a), &syntheticTester{link(b)}
}

func TestIntegrationAdapterWriteAndReadback(t *testing.T) {
	installed := engineFixture(t, "89663-04B81-", false)
	target := engineFixture(t, "89663-04B82-", true)
	b, _ := newBench(t, BenchConfig{Engine: installed, Identity: DemoIdentity, Gateway: true, Write: true})
	primary, tester := adapterPipe()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	done := make(chan error, 1)
	go func() { done <- ServeAdapter(ctx, primary, nil, b) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
		tester.Close()
	}()
	if err := ProgramBIN(ctx, tester, "virtual", filepath.Join(t.TempDir(), "journal.json"), target, false, func(firmware.Plan, string) error { return nil }, nil, nil); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b.Image("engine"), target) {
		t.Fatal("committed image differs")
	}
	b.PowerCycle()
	got, err := Dump(ctx, tester, 0, len(target), nil)
	if err != nil || !bytes.Equal(got, target) {
		t.Fatalf("readback differs, %v", err)
	}
}

func TestAdapterWindowSelection(t *testing.T) {
	head := Frame{1, []byte{0x10, 34, 1, 2, 3, 4, 5, 6}}
	for _, mode := range []string{"primary", "mirror", "both lose", "different data", "wrong header", "short data"} {
		t.Run(mode, func(t *testing.T) {
			w := windowReceiver{window: 4}
			feed := func(src int, f Frame) []Frame {
				t.Helper()
				out, err := w.accept(src, f)
				if err != nil {
					t.Fatal(err)
				}
				return out
			}
			if len(feed(0, head)) != 1 {
				t.Fatal("missing first frame")
			}
			h := Frame{head.ID, bytes.Clone(head.Data)}
			if mode == "wrong header" {
				h.Data[3]++
			}
			if len(feed(1, h)) != 0 {
				t.Fatal("mirror repeated first frame")
			}
			var delivered []Frame
			conflict := false
			for i := byte(1); i <= 4; i++ {
				for src := 0; src < 2; src++ {
					f := Frame{1, []byte{0x20 + i, i, 0, 0, 0, 0, 0, 0}}
					if i == 2 {
						if mode == "both lose" || src == 0 && (mode == "mirror" || mode == "wrong header") {
							continue
						}
						if mode == "different data" && src == 1 {
							f.Data[1]++
						}
						if mode == "short data" {
							f.Data = f.Data[:2]
						}
					}
					out, err := w.accept(src, f)
					if err != nil {
						conflict = true
						break
					}
					delivered = append(delivered, out...)
				}
				if conflict {
					break
				}
			}
			switch mode {
			case "primary", "mirror":
				if len(delivered) != 4 || w.used == [2]int{} {
					t.Fatal("unexpected delivery", len(delivered), w.used)
				}
				if mode == "mirror" && w.used[1] != 1 {
					t.Fatal("mirror did not fill the missing window")
				}
			case "different data":
				if !conflict || len(delivered) != 0 {
					t.Fatal("accepted disagreement")
				}
			default:
				if len(delivered) != 0 || conflict {
					t.Fatal("accepted incomplete or unrelated data")
				}
			}
		})
	}
}
