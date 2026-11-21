package ecu

import (
	"context"
	"testing"
)

func TestIntegrationDetectFlashSize(t *testing.T) {
	for _, tc := range []struct {
		name string
		size int
	}{
		{"1.25 MiB", 0x140000}, {"1.5 MiB", 0x180000}, {"2 MiB", 0x200000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			link := NewVirtual(VirtualFlashImage(tc.size))
			got, err := DetectFlashSize(context.Background(), link)
			if err != nil || got != tc.size || link.extended {
				t.Fatalf("size=%#x, err=%v, extended=%v", got, err, link.extended)
			}
		})
	}
}

func TestIntegrationDetectionDeclinesMissingAndAmbiguousMirrors(t *testing.T) {
	for _, duplicate := range []bool{false, true} {
		image := VirtualFlashImage(0x200000)
		if duplicate {
			copy(image[0x140000-signatureSize:], image[0x1000:0x1000+signatureSize])
		} else {
			image[len(image)-1] ^= 1
		}
		link := NewVirtual(image)
		if size, err := DetectFlashSize(context.Background(), link); err == nil || size != 0 || link.extended {
			t.Errorf("duplicate=%v: size=%#x, err=%v, extended=%v", duplicate, size, err, link.extended)
		}
	}
}
