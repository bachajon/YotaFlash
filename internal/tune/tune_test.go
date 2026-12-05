package tune

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bachajon/YotaFlash/internal/firmware"
)

// demoImage is a blank Tacoma calibration with the demo maps.
func demoImage() []byte {
	image := make([]byte, 0x80000)
	copy(image[0x100c:], "89663-04B82-     ")
	DemoMaps(image)
	return image
}

func cell(image []byte, m Map, plane, row, col int) int {
	return word(image, m.Data.Offset+plane*m.Data.PlaneStride+row*m.Data.RowStride+2*col)
}

func TestScanFindsTheDemoMaps(t *testing.T) {
	image := demoImage()
	maps := Scan(image)
	if len(maps) != 3 {
		t.Fatalf("found %d maps: %+v", len(maps), maps)
	}
	enrichment, hill, planes := maps[0], maps[1], maps[2]

	if enrichment.Address != 0x20002 || enrichment.ID != "m020002" || enrichment.Name != "After-start enrichment" ||
		enrichment.Confidence != "" || !strings.Contains(enrichment.Note, "emissions-relevant") || enrichment.Shift != 0 ||
		enrichment.Kind != KindTable || enrichment.Origin != OriginProfile || enrichment.Category != "Fuel" ||
		enrichment.X.Count != 11 || enrichment.Y.Count != 3 || enrichment.Z != nil {
		t.Fatalf("after-start enrichment = %+v", enrichment)
	}
	if enrichment.X.Unit != "°C" || enrichment.X.Scale != 0.625 || enrichment.Data.Unit != "%" || enrichment.Data.Scale != 100.0/512 ||
		enrichment.Data.Digits != 1 || enrichment.Data.Bits != 16 || !enrichment.Data.Signed || enrichment.Data.ColStride != 2 {
		t.Fatalf("after-start enrichment units = %+v %+v", enrichment.X, enrichment.Data)
	}
	// -30 °C, row keys 0/1180/2359, +375 % cold and 0 warm; the third row adds 50 % more.
	if word(image, enrichment.X.Offset) != -48 || word(image, enrichment.Y.Offset+2*enrichment.Y.Stride) != 2359 ||
		cell(image, enrichment, 0, 0, 0) != 1920 || cell(image, enrichment, 0, 0, 10) != 0 || cell(image, enrichment, 0, 2, 0) != 2176 {
		t.Fatal("after-start enrichment axes or cells are not where the layout says")
	}
	if enrichment.End != 0x20002+6+2*11+3*(2+2*11) {
		t.Fatalf("after-start enrichment end = %#x", enrichment.End)
	}

	if hill.Address != 0x20202 || hill.Name != "Map 0x020202 · 16×12" || hill.Confidence != "" || hill.Origin != OriginScan ||
		hill.X.Scale != 1 || hill.Data.Unit != "" || hill.Shift != 0 {
		t.Fatalf("hill = %+v", hill)
	}
	if word(image, hill.X.Offset+2*15) != 512+512*15 || word(image, hill.Y.Offset+11*hill.Y.Stride) != 640+512*11 || cell(image, hill, 0, 11, 9) != 8000 {
		t.Fatal("hill axes or cells are not where the layout says")
	}

	if planes.Address != 0x20800 || planes.Z == nil || planes.Z.Count != 2 || planes.Name != "Map 0x020800 · 8×6×2" {
		t.Fatalf("planes = %+v", planes)
	}
	if word(image, planes.Z.Offset+2) != 4096 || cell(image, planes, 0, 5, 7) != 1000+300*7+500*5 || cell(image, planes, 1, 5, 7) != (1000+300*7+500*5)*6/5 {
		t.Fatal("plane axes or cells are not where the layout says")
	}
	if planes.End != planes.Data.Offset+2*planes.Data.PlaneStride {
		t.Fatalf("planes end = %#x", planes.End)
	}
}

func put(image []byte, at int, values ...int) {
	for i, v := range values {
		binary.LittleEndian.PutUint16(image[at+2*i:], uint16(int16(v)))
	}
}

func TestScanRejectsWhatIsNotAMap(t *testing.T) {
	planes := []int{3, 2, maxPlanes + 1, 0, 10, 20, 30, 1, 2}
	for z := range maxPlanes + 1 {
		planes = append(planes, 100*z)
	}
	for name, words := range map[string][]int{
		"index table":             {3, 4, 0, 5, 6, 7, 8, 1, 2, 3, 9, 1, 2, 3, 10, 1, 2, 3, 11, 1, 2, 3},
		"falling X axis":          {3, 3, 0, 30, 20, 10, 1, 5, 5, 5, 2, 5, 5, 5, 3, 5, 5, 5},
		"repeated row key":        {3, 3, 0, 10, 20, 30, 7, 5, 5, 5, 7, 5, 5, 5, 8, 5, 5, 5},
		"one row":                 {3, 1, 0, 10, 20, 30, 1, 5, 5, 5},
		"a shift on a 3×2 grid":   {3, 2, 2, 9, 10, 20, 30, 1, 2, 5, 6, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1},
		"3D with falling Z":       {3, 2, 2, 0, 10, 20, 30, 1, 2, 6, 5, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1},
		"too many planes":         planes,
		"a shift above 15":        {4, 4, 16, 10, 20, 30, 40, 1, 5, 5, 5, 5, 2, 5, 5, 5, 5, 3, 5, 5, 5, 5, 4, 5, 5, 5, 5},
		"a lone 2×2 map":          {2, 2, 0, 10, 20, 1, 5, 5, 2, 5, 5},
		"a lone 2-column map":     {2, 4, 0, 10, 20, 1, 5, 5, 2, 5, 5, 3, 5, 5, 4, 5, 5},
		"a lone 2-row map":        {4, 2, 0, 10, 20, 30, 40, 1, 5, 5, 5, 5, 2, 5, 5, 5, 5},
		"a map past the image":    {40, 40, 0, 1, 2, 3},
		"a 3D map past the image": {3, 2, 2, 0, 10, 20, 30},
	} {
		image := make([]byte, 0x4400)
		put(image, 0x4000, words...)
		if strings.HasSuffix(name, "past the image") {
			image = image[:0x4010]
		}
		if maps := Scan(image); len(maps) != 0 {
			t.Errorf("%s: found %+v", name, maps)
		}
	}
	// The same rows with a rising key are a map, and nothing below the calibration area is scanned.
	image := make([]byte, 0x4100)
	valid := []int{3, 3, 0, 10, 20, 30, 7, 5, 5, 5, 8, 5, 5, 5, 9, 5, 5, 5}
	put(image, 0x4000, valid...)
	put(image, 0x3000, valid...)
	if maps := Scan(image); len(maps) != 1 || maps[0].Address != 0x4000 {
		t.Fatalf("found %+v", maps)
	}
}

// The names belong to a model profile: an image of another model, or of none,
// keeps its maps but they stay unnamed.
func TestNamesNeedTheModelProfile(t *testing.T) {
	if p := ProfileFor("89663-04B82-"); p == nil || p.ID != "toyota-tacoma-2gr-fks" || ProfileFor("8966304C2100") != p {
		t.Fatalf("Tacoma profile = %+v", p)
	}
	for _, calibration := range []string{"", "89663-0E123", "junk"} {
		if p := ProfileFor(calibration); p != nil {
			t.Errorf("%q has profile %s", calibration, p.ID)
		}
	}
	image := demoImage()
	copy(image[0x100c:], "89663-0E123-     ")
	maps := Scan(image)
	if len(maps) != 3 || maps[0].Name != "Map 0x020002 · 11×3" || maps[0].Origin != OriginScan || maps[0].Confidence != "" || maps[0].Data.Unit != "" {
		t.Fatalf("another model's maps = %+v", maps)
	}
	if s := Describe(image); s.Profile != nil {
		t.Fatalf("profile = %+v", s.Profile)
	}
	if s := Describe(demoImage()); s.Profile == nil || s.Profile.Name != "Toyota Tacoma 3.5 L V6 (2GR-FKS)" {
		t.Fatalf("profile = %+v", s.Profile)
	}
}

func TestSeveralMatchesAreNumbered(t *testing.T) {
	image := demoImage()
	copy(image[0x30002:], image[0x20002:0x20002+6+2*11+3*(2+2*11)])
	maps := Scan(image)
	if len(maps) != 4 || maps[0].Name != "After-start enrichment 1" || maps[3].Name != "After-start enrichment 2" {
		t.Fatalf("names: %q … %q (%d maps)", maps[0].Name, maps[len(maps)-1].Name, len(maps))
	}
}

// TestScanRealImages checks the scanner and the after-start enrichment
// definition on real images, which stay outside the repository: set
// YOTAFLASH_TUNE_IMAGES to a directory of engine and TCM BINs. The counts are
// the census's 2D and 3D maps per calibration (analysis/calmap/engine-census
// in the Tacoma research repository) less the ones Scan leaves out on
// purpose: 14 with constant axes in each 2 MiB image, and the few with a
// shift, which are small-integer records (no code or pointer refers to them).
func TestScanRealImages(t *testing.T) {
	dir := os.Getenv("YOTAFLASH_TUNE_IMAGES")
	if dir == "" {
		t.Skip("set YOTAFLASH_TUNE_IMAGES to scan real engine images")
	}
	census := map[string]struct{ maps, constant, shifted int }{
		"89663-04A61-": {328, 14, 3}, "89663-04B31-": {327, 14, 2}, "89663-04B33-": {327, 14, 2}, "89663-04B81-": {327, 14, 2},
		"89663-04B82-": {327, 14, 2}, "89663-04B83-": {327, 14, 2}, "89663-04C21-": {328, 14, 3}, "89663-04A71-": {296, 14, 3},
		"89663-04A72-": {296, 14, 3}, "89663-04B42-": {295, 14, 2}, "89663-04B91-": {296, 14, 3},
		"89663-04B04-": {368, 0, 5}, "89663-04B14-": {337, 0, 5}, // 1.5 MiB
	}
	paths, _ := filepath.Glob(filepath.Join(dir, "*.bin"))
	checked := map[string]bool{}
	for _, path := range paths {
		image, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		file, calibration, scanned := filepath.Base(path), firmware.Calibration(image), Scan(image)
		if strings.HasPrefix(calibration, "89665-") {
			if len(scanned) != 0 { // a TCM: its tables use other formats
				t.Errorf("%s: %d maps in a TCM image, the first %+v", file, len(scanned), scanned[0])
			}
			checked[calibration] = true
			continue
		}
		want, ok := census[calibration]
		if !ok {
			continue
		}
		checked[calibration] = true
		if got := want.maps - want.constant - want.shifted; len(scanned) != got {
			t.Errorf("%s: %d maps, want %d", file, len(scanned), got)
		}
		var enrichment []Map
		big := map[string]int{}
		for i, m := range scanned {
			if i > 0 && m.Address < scanned[i-1].End {
				t.Errorf("%s: map %s overlaps the one before it", file, m.ID)
			}
			if m.Shift != 0 {
				t.Errorf("%s: map %s has a shift", file, m.ID)
			}
			if m.Origin == OriginProfile {
				enrichment = append(enrichment, m)
			}
			if m.Z != nil && m.Z.Count > 8 {
				big[fmt.Sprintf("%d×%d×%d", m.X.Count, m.Y.Count, m.Z.Count)]++
			}
		}
		// The three 3D maps past the old limit of 8 planes are in every image.
		if fmt.Sprint(big) != "map[25×18×25:2 29×25×16:1]" {
			t.Errorf("%s: 3D maps of more than 8 planes: %v", file, big)
		}
		if len(image) != 0x200000 {
			if len(enrichment) != 0 {
				t.Errorf("%s: %d after-start enrichment maps in a 1.5 MiB image", file, len(enrichment))
			}
			continue
		}
		if len(enrichment) != 3 || enrichment[0].Name != "After-start enrichment 1" || enrichment[2].Name != "After-start enrichment 3" {
			t.Errorf("%s: %d after-start enrichment maps among %d", file, len(enrichment), len(scanned))
			continue
		}
		// Row 0 of the first: +450 % at -30 °C falling to 0 at 80 °C.
		first := enrichment[0]
		if got := [3]int{cell(image, first, 0, 0, 0), cell(image, first, 0, 0, 1), cell(image, first, 0, 0, 10)}; got != [3]int{2304, 1536, 0} {
			t.Errorf("%s: after-start enrichment row 0 = %v", file, got)
		}
		t.Logf("%s: %d maps, after-start enrichment at %#x %#x %#x", file, len(scanned), enrichment[0].Address, enrichment[1].Address, enrichment[2].Address)
	}
	if len(checked) == 0 {
		t.Fatal("no Tacoma engine or TCM images in YOTAFLASH_TUNE_IMAGES")
	}
	t.Logf("checked %d calibrations", len(checked))
}
