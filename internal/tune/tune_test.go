package tune

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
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
	idle, hill, planes := maps[0], maps[1], maps[2]

	if idle.Address != 0x20002 || idle.ID != "m020002" || idle.Name != "Cold idle-up" || idle.Confidence != "candidate" || idle.Note == "" ||
		idle.Kind != KindTable || idle.Origin != OriginProfile || idle.Category != "Idle" || idle.X.Count != 11 || idle.Y.Count != 3 || idle.Z != nil {
		t.Fatalf("idle-up = %+v", idle)
	}
	if idle.X.Unit != "°C" || idle.X.Scale != 0.625 || idle.Data.Unit != "rpm" || idle.Data.Scale != 0.78125 || idle.Data.Digits != 1 ||
		idle.Data.Bits != 16 || !idle.Data.Signed || idle.Data.ColStride != 2 {
		t.Fatalf("idle-up units = %+v %+v", idle.X, idle.Data)
	}
	// -30 °C, row keys 0/1180/2359, 1500 rpm cold and 0 warm; the third row is 200 rpm higher.
	if word(image, idle.X.Offset) != -48 || word(image, idle.Y.Offset+2*idle.Y.Stride) != 2359 ||
		cell(image, idle, 0, 0, 0) != 1920 || cell(image, idle, 0, 0, 10) != 0 || cell(image, idle, 0, 2, 0) != 2176 {
		t.Fatal("idle-up axes or cells are not where the layout says")
	}
	if idle.End != 0x20002+6+2*11+3*(2+2*11) {
		t.Fatalf("idle-up end = %#x", idle.End)
	}

	if hill.Address != 0x20202 || hill.Name != "Map 0x020202 · 16×12" || hill.Confidence != "" || hill.Origin != OriginScan || hill.X.Scale != 1 || hill.Data.Unit != "" {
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
	for name, words := range map[string][]int{
		"index table":          {3, 4, 0, 5, 6, 7, 8, 1, 2, 3, 9, 1, 2, 3, 10, 1, 2, 3, 11, 1, 2, 3},
		"falling X axis":       {3, 2, 0, 30, 20, 10, 1, 5, 5, 5, 2, 5, 5, 5},
		"repeated row key":     {3, 2, 0, 10, 20, 30, 7, 5, 5, 5, 7, 5, 5, 5},
		"one row":              {3, 1, 0, 10, 20, 30, 1, 5, 5, 5},
		"3D without its zero":  {3, 2, 2, 9, 10, 20, 30, 1, 2, 5, 6, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1},
		"3D with falling Z":    {3, 2, 2, 0, 10, 20, 30, 1, 2, 6, 5, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1},
		"too many planes":      {3, 2, 9, 0, 10, 20, 30, 1, 2},
		"a map past the image": {40, 40, 0, 1, 2, 3},
	} {
		image := make([]byte, 0x4100)
		put(image, 0x4000, words...)
		if name == "a map past the image" {
			image = image[:0x4010]
		}
		if maps := Scan(image); len(maps) != 0 {
			t.Errorf("%s: found %+v", name, maps)
		}
	}
	// The same rows with a rising key are a map, and nothing below the calibration area is scanned.
	image := make([]byte, 0x4100)
	valid := []int{3, 2, 0, 10, 20, 30, 7, 5, 5, 5, 8, 5, 5, 5}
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
	if len(maps) != 4 || maps[0].Name != "Cold idle-up 1" || maps[3].Name != "Cold idle-up 2" {
		t.Fatalf("names: %q … %q (%d maps)", maps[0].Name, maps[len(maps)-1].Name, len(maps))
	}
}

// TestScanRealImages checks the scanner and the cold idle-up definition on
// real calibrations, which stay outside the repository: set
// YOTAFLASH_TUNE_IMAGES to a directory of 2 MiB engine BINs.
func TestScanRealImages(t *testing.T) {
	dir := os.Getenv("YOTAFLASH_TUNE_IMAGES")
	if dir == "" {
		t.Skip("set YOTAFLASH_TUNE_IMAGES to scan real engine images")
	}
	paths, _ := filepath.Glob(filepath.Join(dir, "*.bin"))
	checked := 0
	for _, path := range paths {
		image, err := os.ReadFile(path)
		if err != nil || len(image) != 0x200000 {
			continue
		}
		checked++
		maps := Scan(image)
		var idle []Map
		for i, m := range maps {
			if m.Confidence == "candidate" {
				idle = append(idle, m)
			}
			if i > 0 && m.Address < maps[i-1].End {
				t.Errorf("%s: map %s overlaps the one before it", filepath.Base(path), m.ID)
			}
		}
		if len(idle) != 3 || idle[0].Name != "Cold idle-up 1" {
			t.Errorf("%s: %d cold idle-up maps among %d", filepath.Base(path), len(idle), len(maps))
			continue
		}
		// Row 0 of the first: 1800 rpm at -30 °C falling to 0 at 80 °C.
		if got := [3]int{cell(image, idle[0], 0, 0, 0), cell(image, idle[0], 0, 0, 1), cell(image, idle[0], 0, 0, 10)}; got != [3]int{2304, 1536, 0} {
			t.Errorf("%s: idle-up row 0 = %v", filepath.Base(path), got)
		}
		t.Logf("%s: %d maps, cold idle-up at %#x %#x %#x", filepath.Base(path), len(maps), idle[0].Address, idle[1].Address, idle[2].Address)
	}
	if checked == 0 {
		t.Fatal("no 2 MiB images in YOTAFLASH_TUNE_IMAGES")
	}
}
