package firmware

import "testing"

func TestStoredAdler32(t *testing.T) {
	image := make([]byte, 0x3088)
	image[0x3084], image[0x3085], image[0x3086], image[0x3087] = 0xCA, 0xE6, 0x3C, 0x10
	if got, ok := StoredAdler32(image); !ok || got != "103CE6CA" {
		t.Fatalf("Adler-32 = %q, %v", got, ok)
	}
	if got, ok := StoredAdler32(image[:0x3087]); ok || got != "" {
		t.Fatalf("short Adler-32 = %q, %v", got, ok)
	}
}
