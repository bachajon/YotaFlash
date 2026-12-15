package ecu

import (
	"bytes"
	"context"
	"testing"
)

// A selected-record patch must change only the requested native records. This
// exercises the same narrow path used for a read-lock repair without granting
// the simulator the full-image erase/write shortcut.
func TestBenchPatchNativePages(t *testing.T) {
	installed := engineFixture(t, "89663-04B33-", false)
	target := bytes.Clone(installed)
	target[0x3000] ^= 0x01
	copy(target[0x529c4:0x529c8], []byte{0, 0, 0, 0})

	bench, _ := newBench(t, BenchConfig{
		Engine: installed,
		Identity: VirtualIdentity{
			VIN:      DemoIdentity.VIN,
			Hardware: "SIM01",
		},
		Gateway: true,
		Write:   true,
	})
	port := bench.Connect()
	defer port.Close()

	// The read-only fingerprint leaves the native loader logged in, exactly as
	// the hardware workflow does before the selective erase/write is attempted.
	if _, err := VerifyPages(context.Background(), port, Engine, ThroughputSource{Data: target}, []int{0x003, 0x052}, nil); err != nil {
		t.Fatalf("fingerprint: %v", err)
	}
	if err := PatchNativePages(context.Background(), port, Engine, ThroughputSource{Data: target}, []int{0x003, 0x052}, nil); err != nil {
		t.Fatalf("patch: %v", err)
	}
	if got := bench.Image("engine"); !bytes.Equal(got, target) {
		t.Fatalf("patched image differs from target: first differing byte %#x", firstDifference(got, target))
	}
	if !bench.cores[0].loader.done || bench.cores[0].loader.erased || bench.cores[0].blank {
		t.Fatalf("patch did not finalize: loader=%+v blank=%v", bench.cores[0].loader, bench.cores[0].blank)
	}
}

func firstDifference(a, b []byte) int {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			return i
		}
	}
	if len(a) != len(b) {
		return min(len(a), len(b))
	}
	return -1
}
