package tune

import (
	"encoding/binary"
	"reflect"
	"strings"
	"testing"
)

// map2D writes a 2D map at o, [nx][ny][shift], X, then rows of a key and nx
// values, and returns its end.
func map2D(image []byte, o, shift int, x, keys []int, value func(r, c int) int) int {
	words := append([]int{len(x), len(keys), shift}, x...)
	for r, key := range keys {
		words = append(words, key)
		for c := range x {
			words = append(words, value(r, c))
		}
	}
	put(image, o, words...)
	return o + 2*len(words)
}

// map3D writes a 3D map at o, [nx][ny][nz][shift], X, Y, Z, then the planes,
// and returns its end.
func map3D(image []byte, o, shift int, x, y, z []int, value func(k, r, c int) int) int {
	words := append([]int{len(x), len(y), len(z), shift}, x...)
	words = append(append(words, y...), z...)
	for k := range z {
		for r := range y {
			for c := range x {
				words = append(words, value(k, r, c))
			}
		}
	}
	put(image, o, words...)
	return o + 2*len(words)
}

func points(n, step int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = (i + 1) * step
	}
	return out
}

func TestScanReadsTheShift(t *testing.T) {
	image := make([]byte, 0x6000)
	x, keys := []int{0, 500, 1000, 1500, 2000, 3000, 4000, 6000}, []int{-400, -200, 0, 200, 400, 800}
	end := map2D(image, 0x4000, 3, x, keys, func(r, c int) int { return 8 * (1000 + 100*r + 10*c) })
	maps := Scan(image)
	if len(maps) != 1 {
		t.Fatalf("found %+v", maps)
	}
	m := maps[0]
	if m.ID != "m004000" || m.Shift != 3 || m.Name != "Map 0x004000 · 8×6 · output = cell >> 3" || m.End != end || m.Z != nil {
		t.Fatalf("shifted map = %+v", m)
	}
	// The axes and cells sit as for an unshifted map, and the cells stay raw.
	if m.X.Offset != 0x4006 || m.Y.Offset != 0x4016 || m.Y.Stride != 18 || m.Data.Offset != 0x4018 || m.Data.RowStride != 18 ||
		m.Data.Scale != 1 || m.Data.Unit != "" || cell(image, m, 0, 5, 7) != 8*(1000+500+70) {
		t.Fatalf("shifted map layout = %+v", m)
	}

	image = make([]byte, 0x6000)
	end = map3D(image, 0x4000, 2, []int{10, 20, 40, 80, 160}, []int{1, 2, 4, 8}, []int{0, 50, 100},
		func(k, r, c int) int { return 4 * (1000 + 100*k + 10*r + c) })
	maps = Scan(image)
	if len(maps) != 1 || maps[0].Shift != 2 || maps[0].Name != "Map 0x004000 · 5×4×3 · output = cell >> 2" || maps[0].End != end ||
		maps[0].Z == nil || maps[0].Z.Count != 3 || cell(image, maps[0], 2, 3, 4) != 4*(1000+200+30+4) {
		t.Fatalf("shifted 3D map = %+v", maps)
	}
}

// 3D maps have up to 25 planes: the Tacoma calibrations have 25×18×25 and
// 29×25×16 maps.
func TestScanReadsManyPlanes(t *testing.T) {
	image := make([]byte, 0x8000)
	x, y := []int{0, 100, 200, 300, 400, 500}, []int{10, 20, 30, 40, 50}
	value := func(k, r, c int) int { return 1000 + 10*k + 100*r + c }
	twelve := map3D(image, 0x4000, 0, x, y, points(12, 640), value)
	end := map3D(image, 0x5000, 0, x, y, points(maxPlanes, 640), value)
	maps := Scan(image)
	if len(maps) != 2 {
		t.Fatalf("found %+v", maps)
	}
	for i, m := range maps {
		planes := []int{12, maxPlanes}[i]
		if m.Name != []string{"Map 0x004000 · 6×5×12", "Map 0x005000 · 6×5×25"}[i] || m.Z == nil || m.Z.Count != planes ||
			m.Z.Offset != m.Address+8+2*(6+5) || m.Data.Offset != m.Address+8+2*(6+5+planes) || m.Data.PlaneStride != 2*6*5 ||
			m.End != []int{twelve, end}[i] || cell(image, m, planes-1, 4, 5) != value(planes-1, 4, 5) {
			t.Errorf("map %d = %+v", i, m)
		}
	}
}

// The census's false map: the last pointer of a pointer table has 4 as its
// high half, and the 1D curve after it, [2][0] and four breakpoints, makes a
// 4×2 header whose rows run into the real map behind it.
func TestScanSkipsThePointerTableDecoy(t *testing.T) {
	image := make([]byte, 0x6000)
	const table = 0x5000
	for i := range 8 {
		binary.LittleEndian.PutUint32(image[table+4*i:], uint32(0x4B700+0x90*i))
	}
	put(image, table+32, 2, 0, 152, 168, 183, 1831)
	keys := []int{0, 256, 512, 768, 1024, 1536, 2048, 3072, 4096}
	end := map2D(image, table+44, 0, []int{512, 563, 768, 922, 1024, 1280}, keys, func(r, c int) int { return 100*r + c })
	maps := Scan(image)
	if len(maps) != 1 || maps[0].ID != "m00502C" || maps[0].X.Count != 6 || maps[0].Y.Count != 9 || maps[0].End != end {
		t.Fatalf("found %+v", maps)
	}
}

// The word before a square map's header can read as a shifted header over the
// same bytes: a pointer's high half of 4 before a 4×4 map whose last column
// rises down the rows (E1243 of the census, once that column is edited). The
// unshifted reading wins the tie.
func TestScanPrefersTheUnshiftedReadingOfTheSameBytes(t *testing.T) {
	image := make([]byte, 0x6000)
	binary.LittleEndian.PutUint32(image[0x4FFC:], 0x4B700)
	end := map2D(image, 0x5000, 0, []int{56, 72, 80, 112}, []int{-16, 16, 80, 128}, func(r, c int) int {
		if c == 3 {
			return 15237 + r
		}
		return 1000 + 10*r + c
	})
	if m, ok := parse2D(image, 0x4FFE); !ok || m.Shift != 4 || m.End-m.Address != end-0x5000 {
		t.Fatalf("the word before does not read as a shifted 4×4 of the same length: %+v", m)
	}
	if maps := Scan(image); len(maps) != 1 || maps[0].ID != "m005000" || maps[0].Shift != 0 || maps[0].End != end {
		t.Fatalf("found %+v", maps)
	}
}

// Edited cells can read as a shifted header with rising axes: a row of 1 to
// 10 holds [4][5][6][7], then X 8, 9, 10 and the next row's key, Y 1 to 5 and
// Z 6 to 10 and the key after. A shifted reading that starts in a map's values
// is not believed.
func TestScanIgnoresAShiftedReadingInsideAMap(t *testing.T) {
	image := make([]byte, 0x6000)
	end := map2D(image, 0x5000, 0, points(10, 100), []int{10, 20, 30}, func(r, c int) int { return c + 1 })
	inside := 0x5000 + 6 + 2*10 + 2 + 2*3 // row 0, column 3
	if m, ok := parse3D(image, inside); !ok || m.Shift != 7 || m.End <= end {
		t.Fatalf("the cells do not read as a larger shifted 3D map: %+v", m)
	}
	if maps := Scan(image); len(maps) != 1 || maps[0].ID != "m005000" || maps[0].End != end {
		t.Fatalf("found %+v", maps)
	}
}

// An unsigned 2D map has no shift word: [nx][ny], then X and the rows. When
// its first breakpoint is 1 to 15 the same bytes read as a shifted map, with
// the X axis and row keys a word later, so the shift is not believed.
func TestScanSkipsAnUnsignedMapsShiftedReading(t *testing.T) {
	unsigned := func(second int) []byte {
		image := make([]byte, 0x6000)
		words := []int{6, 5, 5, second, 200, 400, 800, 1600}
		for r, key := range []int{2000, 3000, 4000, 5000, 6000} {
			words = append(words, key)
			for c := range 6 {
				words = append(words, 1000+10*r+c)
			}
		}
		put(image, 0x4000, words...)
		return image
	}
	if maps := Scan(unsigned(100)); len(maps) != 0 {
		t.Fatalf("an unsigned map read as %+v", maps)
	}
	// A breakpoint below the would-be shift breaks the unsigned reading, and
	// the shifted one stands.
	if maps := Scan(unsigned(3)); len(maps) != 1 || maps[0].Shift != 5 || maps[0].X.Count != 6 || maps[0].Y.Count != 5 {
		t.Fatalf("found %+v", maps)
	}
}

// A run of 1D curves, [8][0] X(8) Y(8), where the last two values of one and
// the next one's size read as a shifted 6×5 header with rising axes: the
// curves cover those bytes better.
func TestScanSkipsAShiftedHeaderAcrossCurves(t *testing.T) {
	image := make([]byte, 0x6000)
	curve := func(o int, x, y []int) {
		put(image, o, append(append([]int{8, 0}, x...), y...)...)
	}
	curve(0x4000, points(8, 10), []int{16, 12, 10, 8, 7, 6, 6, 5})
	curve(0x4024, points(8, 100), []int{1, 2, 3, 4, 1000, 5, 6, 7})
	curve(0x4048, []int{1050, 1100, 1200, 1300, 1400, 1500, 1600, 1700}, []int{2000, 2100, 2200, 2300, 2400, 2500, 2600, 3000})
	curve(0x406C, points(8, 50), points(8, 1))
	if m, ok := parse2D(image, 0x4020); !ok || m.Shift != 8 || m.X.Count != 6 || m.Y.Count != 5 {
		t.Fatalf("the decoy does not read as a shifted map: %+v", m)
	}
	if maps := Scan(image); len(maps) != 0 {
		t.Fatalf("found %+v", maps)
	}
}

// A 2×2 map is thin evidence on its own; the Tacoma calibrations keep theirs
// in runs, a zero word apart. A two-column map with many rows stands alone.
func TestScanKeepsThinMapsInRuns(t *testing.T) {
	image := make([]byte, 0x6000)
	value := func(r, c int) int { return 4096 * (r + c + 1) }
	first := map2D(image, 0x4000, 0, []int{0, 1000}, []int{-50, 200}, value)
	second := map2D(image, first+2, 0, []int{100, 900}, []int{-50, 200}, value)
	map2D(image, 0x4400, 0, []int{0, 8192}, points(10, 256), value)
	map2D(image, 0x4800, 0, []int{0, 1000}, []int{-50, 200}, value) // alone
	maps := Scan(image)
	var got []string
	for _, m := range maps {
		got = append(got, m.Name)
	}
	if want := []string{"Map 0x004000 · 2×2", "Map 0x004018 · 2×2", "Map 0x004400 · 2×10"}; !reflect.DeepEqual(got, want) || maps[1].End != second {
		t.Fatalf("found %q, want %q", got, want)
	}
}

// A profile names a shifted map by its axes; the note keeps the shift.
func TestNamingKeepsTheShift(t *testing.T) {
	image := make([]byte, 0x6000)
	x, keys := []int{0, 500, 1000, 1500, 2000, 3000, 4000, 6000}, []int{-400, -200, 0, 200, 400, 800}
	map2D(image, 0x4000, 3, x, keys, func(r, c int) int { return 8 * (1000 + 100*r + 10*c) })
	maps := Scan(image)
	one := Format{Scale: 1}
	name(image, maps, &Profile{definitions: []definition{{name: "Test", note: "A test map.", x: x, y: keys, xAxis: one, yAxis: one, data: one}}})
	if len(maps) != 1 || maps[0].Name != "Test" || maps[0].Note != "A test map. Output = cell >> 3." || maps[0].Shift != 3 {
		t.Fatalf("named = %+v", maps)
	}
}

func TestXDFCarriesTheShift(t *testing.T) {
	image := make([]byte, 0x6000)
	x, keys := []int{0, 500, 1000, 1500, 2000, 3000, 4000, 6000}, []int{-400, -200, 0, 200, 400, 800}
	map2D(image, 0x4000, 3, x, keys, func(r, c int) int { return 8 * (1000 + 100*r + 10*c) })
	map3D(image, 0x5000, 2, []int{10, 20, 40, 80, 160}, []int{1, 2, 4, 8}, []int{0, 50},
		func(k, r, c int) int { return 4 * (1000 + 100*k + 10*r + c) })
	maps := Scan(image)
	if len(maps) != 2 {
		t.Fatalf("found %+v", maps)
	}
	scaled := maps[0]
	scaled.ID, scaled.Origin, scaled.Name = "u1", OriginUser, "Scaled"
	scaled.Data.Format.Scale, scaled.Data.Format.Add, scaled.Data.Format.Unit = 0.5, -10, "%"
	maps = append(maps, scaled)
	file, err := Definition{Title: "Shifted", Maps: maps}.XDF()
	if err != nil {
		t.Fatal(err)
	}
	// TunerPro shows the lookup's output: the shift divides the raw value.
	for _, text := range []string{`<MATH equation="(X/8)">`, `<MATH equation="(X/4)">`, `<MATH equation="(X/8)*0.5-10">`} {
		if !strings.Contains(string(file), text) {
			t.Errorf("the XDF lacks %s", text)
		}
	}
	back, err := ParseXDF(file)
	if err != nil || len(back.Maps) != 4 || len(back.Warnings) != 0 {
		t.Fatalf("read back %+v, %v", back, err)
	}
	want := layout(maps[0])
	want.Category = "Found in the image"
	if got := layout(back.Maps[0]); !reflect.DeepEqual(got, want) {
		t.Errorf("2D map\n got %+v\nwant %+v", got, want)
	}
	for _, m := range back.Maps[1:3] {
		if m.Shift != 2 || m.Data.Scale != 1 || m.Data.Math != "" || !strings.Contains(m.Name, "plane") {
			t.Errorf("plane = %+v", m)
		}
	}
	if s := back.Maps[3]; s.Shift != 3 || s.Data.Scale != 0.5 || s.Data.Add != -10 || s.Data.Unit != "%" {
		t.Errorf("scaled = %+v", s)
	}

	// Another tool's (X/8) is a scale like any other.
	foreign, err := ParseXDF([]byte(strings.Replace(string(file), "<author>YotaFlash</author>", "<author>TunerPro user</author>", 1)))
	if err != nil || len(foreign.Maps) != 4 || foreign.Maps[0].Shift != 0 || foreign.Maps[0].Data.Scale != 0.125 {
		t.Fatalf("foreign = %+v, %v", foreign.Maps, err)
	}

	if err := maps[0].check(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Map){
		"a shift of 16":    func(m *Map) { m.Shift = 16 },
		"a negative shift": func(m *Map) { m.Shift = -1 },
		"a shifted value":  func(m *Map) { m.Kind, m.X, m.Y, m.Z = KindValue, index(1), index(1), nil },
		"a shifted flag":   func(m *Map) { m.Kind, m.Mask, m.X, m.Y, m.Z = KindFlag, 1, index(1), index(1), nil },
	} {
		m := maps[0]
		change(&m)
		if err := m.check(); err == nil {
			t.Errorf("%s passed the check", name)
		}
	}
}

func TestUnshifted(t *testing.T) {
	for equation, want := range map[string]struct {
		rest  string
		shift int
	}{
		"(X/8)":           {"X", 3},
		"(X/2)*0.5+10":    {"X*0.5+10", 1},
		"(X/32768)":       {"X", 15},
		"(X/65536)":       {"(X/65536)", 0},
		"(X/6)":           {"(X/6)", 0},
		"(X/1)":           {"(X/1)", 0},
		"X/8":             {"X/8", 0},
		"(X/8)+(X/8)":     {"(X/8)+(X/8)", 0},
		"14.7/(X/8)":      {"14.7/(X/8)", 0},
		"(X/8)*(X/8)":     {"(X/8)*(X/8)", 0},
		"(x/8)":           {"(x/8)", 0},
		"X*0.625":         {"X*0.625", 0},
		"(X/99999999999)": {"(X/99999999999)", 0},
	} {
		if rest, shift := unshifted(equation); rest != want.rest || shift != want.shift {
			t.Errorf("%q = %q, %d", equation, rest, shift)
		}
	}
	if got := shifted(&xdfMath{Equation: "14.7/x+EXP(X)"}, 4).Equation; got != "14.7/(X/16)+EXP((X/16))" {
		t.Errorf("shifted = %q", got)
	}
}
