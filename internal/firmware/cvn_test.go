package firmware

import "testing"

func TestCVNUsesOBDDisplayOrder(t *testing.T) {
	image := make([]byte, 0x3088)
	image[0x3084], image[0x3085], image[0x3086], image[0x3087] = 0xCA, 0xE6, 0x3C, 0x10
	if got, ok := CVN(image); !ok || got != "103CE6CA" {
		t.Fatalf("CVN = %q, %v", got, ok)
	}
	if got, ok := CVN(image[:0x3087]); ok || got != "" {
		t.Fatalf("short CVN = %q, %v", got, ok)
	}
}
