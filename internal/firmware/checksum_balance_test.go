package firmware

import (
	"bytes"
	"hash/adler32"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

var editSizes = []int{2, 64, 1024, 4096, 9216, 20480, 65536}

func bundledImages(t *testing.T) map[string][]byte {
	t.Helper()
	packages, err := filepath.Glob("../../cuw/*.cuw")
	if err != nil || len(packages) == 0 {
		t.Skip("the repository ships no CUW packages; these need them in cuw/")
	}
	images := map[string][]byte{}
	for _, path := range packages {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		container, err := ParseCUW(data)
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := container.Images()
		if err != nil {
			t.Fatal(err)
		}
		for _, image := range decoded {
			images[image.Calibration] = image.Data
		}
	}
	return images
}

// independentWordSum adds the low and high bytes separately, unlike WordSum.
func independentWordSum(image []byte) uint16 {
	var low, high uint64
	for i := 0; i < len(image); i += 2 {
		low += uint64(image[i])
		high += uint64(image[i+1])
	}
	return uint16(low + high<<8)
}

func zeroedAdler(image []byte) uint32 {
	zeroed := bytes.Clone(image)
	clear(zeroed[0x3080:0x3088])
	return adler32.Checksum(zeroed)
}

// adlerS1Wraps counts how often Adler's s1 wrapped modulo 65521. The old
// per-calibration u16 formula was wrong whenever an edit changed this count.
func adlerS1Wraps(image []byte) uint64 {
	var sum uint64
	for i, b := range image {
		if i < 0x3080 || i >= 0x3088 {
			sum += uint64(b)
		}
	}
	return (sum + 1) / 65521
}

// checkOriginal asserts that preparation reproduces an untouched original byte-exactly.
func checkOriginal(t *testing.T, name string, image []byte) {
	t.Helper()
	profile, err := Lookup(image)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	fixed, err := Fix(image, profile)
	if err != nil || !bytes.Equal(fixed, image) {
		t.Fatalf("%s: checksums not reproduced byte-exactly: %v", name, err)
	}
	stored, _ := Stored(image)
	if stored.U32 != zeroedAdler(image) {
		t.Fatalf("%s: stored Adler-32 %#08x", name, stored.U32)
	}
	sum := independentWordSum(image)
	if profile.UsesU16 && sum != EngineWordSum {
		t.Fatalf("%s: engine word sum %#04x", name, sum)
	}
	// Gearbox images do not balance, which is why the rule must not apply to them.
	if !profile.UsesU16 && (stored.U16 != 0 || sum == EngineWordSum) {
		t.Fatalf("%s: gearbox u16 %#04x, word sum %#04x", name, stored.U16, sum)
	}
}

func TestBundledImagesRoundTripByteExactly(t *testing.T) {
	engines := 0
	for cal, image := range bundledImages(t) {
		checkOriginal(t, cal, image)
		if profile, _ := Lookup(image); profile.UsesU16 {
			engines++
		}
	}
	if engines != 11 {
		t.Fatalf("checked %d engine calibrations", engines)
	}
}

// TestRealImagesRoundTripByteExactly checks local plaintext dumps, which stay
// outside the repository: set YOTAFLASH_TUNE_IMAGES to a directory of BINs.
// Every image there of a listed calibration and size must be an untouched original.
func TestRealImagesRoundTripByteExactly(t *testing.T) {
	dir := os.Getenv("YOTAFLASH_TUNE_IMAGES")
	if dir == "" {
		t.Skip("set YOTAFLASH_TUNE_IMAGES to check real images")
	}
	paths, _ := filepath.Glob(filepath.Join(dir, "*.bin"))
	checked := map[string]bool{}
	for _, path := range paths {
		image, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Lookup(image); err != nil {
			continue
		}
		checkOriginal(t, filepath.Base(path), image)
		checked[Calibration(image)] = true
	}
	if len(checked) == 0 {
		t.Fatal("no image of a listed calibration in YOTAFLASH_TUNE_IMAGES")
	}
	t.Logf("checked %d calibrations: %v", len(checked), slices.Sorted(maps.Keys(checked)))
}

func TestRandomEditsBalanceTo0xAA55(t *testing.T) {
	images := bundledImages(t)
	rng := rand.New(rand.NewPCG(0x3080, 0x3084))
	moved := 0
	for _, cal := range []string{"89663-04B33-", "89663-04B04-"} {
		stock := images[cal]
		profile, err := Lookup(stock)
		if err != nil {
			t.Fatal(err)
		}
		for _, size := range editSizes {
			for _, scattered := range []bool{false, true} {
				edited := bytes.Clone(stock)
				start := 0x4000 + rng.IntN(len(stock)-size-0x4100)
				for i := range size {
					offset := start + i
					if scattered {
						offset = 0x4000 + rng.IntN(len(stock)-0x4100)
					}
					edited[offset] = byte(rng.Uint32())
				}
				fixed, err := Fix(edited, profile)
				if err != nil {
					t.Fatal(err)
				}
				stored, _ := Stored(fixed)
				if sum := independentWordSum(fixed); sum != EngineWordSum || stored.U32 != zeroedAdler(fixed) {
					t.Fatalf("%s, %d bytes, scattered %t: word sum %#04x, Adler-32 %#08x", cal, size, scattered, sum, stored.U32)
				}
				if !bytes.Equal(fixed[:0x3080], edited[:0x3080]) || !bytes.Equal(fixed[0x3082:0x3084], edited[0x3082:0x3084]) ||
					!bytes.Equal(fixed[0x3088:], edited[0x3088:]) {
					t.Fatalf("%s, %d bytes: preparation touched bytes outside the checksum fields", cal, size)
				}
				if again, err := Fix(fixed, profile); err != nil || !bytes.Equal(again, fixed) {
					t.Fatalf("%s, %d bytes: preparation was not idempotent: %v", cal, size, err)
				}
				if adlerS1Wraps(edited) != adlerS1Wraps(stock) {
					moved++
				}
			}
		}
	}
	if moved <= len(editSizes) {
		t.Fatalf("only %d edits moved Adler's s1 wrap count", moved)
	}
}

func TestNonzero0x3082IsKeptAndCounted(t *testing.T) {
	edited := bytes.Clone(bundledImages(t)["89663-04B82-"])
	edited[0x3082], edited[0x3083] = 0x34, 0x12
	clear(edited[0x10000:0x15000])
	fixed, err := Fix(edited, Profile{len(edited), true})
	if err != nil {
		t.Fatal(err)
	}
	if fixed[0x3082] != 0x34 || fixed[0x3083] != 0x12 || independentWordSum(fixed) != EngineWordSum {
		t.Fatalf("field %x, word sum %#04x", fixed[0x3082:0x3084], independentWordSum(fixed))
	}
}

func TestGearboxEditsKeepU16Zero(t *testing.T) {
	stock := bundledImages(t)["89665-04072-"]
	profile, err := Lookup(stock)
	if err != nil || profile.UsesU16 {
		t.Fatalf("gearbox profile %+v, %v", profile, err)
	}
	rng := rand.New(rand.NewPCG(0x3084, 0x3080))
	for _, size := range editSizes {
		edited := bytes.Clone(stock)
		start := 0x4000 + rng.IntN(len(stock)-size-0x4100)
		for i := range size {
			edited[start+i] = byte(rng.Uint32())
		}
		fixed, err := Fix(edited, profile)
		if err != nil {
			t.Fatal(err)
		}
		if stored, _ := Stored(fixed); stored.U16 != 0 || stored.U32 != zeroedAdler(fixed) {
			t.Fatalf("%d bytes: stored %+v", size, stored)
		}
	}
}
