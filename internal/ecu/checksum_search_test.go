package ecu

import (
	"context"
	"encoding/binary"
	"testing"

	"github.com/bachajon/YotaFlash/internal/firmware"
)

func TestBruteForceEngineChecksumIsReadOnly(t *testing.T) {
	image := VirtualImage(0x180000)
	calibration := "89663-04B33-"
	copy(image[0x1000:], VirtualMetadata(calibration))
	copy(image[len(image)-36:], image[0x1000:0x1024])
	binary.LittleEndian.PutUint16(image[0x3080:0x3082], 3)
	binary.LittleEndian.PutUint32(image[0x3084:0x3088], 0x12345678)
	original := append([]byte(nil), image...)
	bench, err := NewVirtualBench(BenchConfig{Engine: image, Write: true})
	if err != nil {
		t.Fatal(err)
	}
	result, err := BruteForceEngineChecksum(context.Background(), bench.Connect(), image, image, 0x12345678, 0, 5, []int{0x52}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.U16 != 3 || result.U32 != 0x12345678 || result.Attempts != 4 {
		t.Fatalf("search result = %+v", result)
	}
	if got := bench.Image("engine"); string(got) != string(original) {
		t.Fatal("read-only checksum search changed engine flash")
	}
	if result.Total != 6 || len(result.MemoryInfo) != 9 {
		t.Fatalf("search metadata = %+v", result)
	}
	if _, err := firmware.NativeRecordAt(image, engineChecksumPage, true); err != nil {
		t.Fatal(err)
	}
}
