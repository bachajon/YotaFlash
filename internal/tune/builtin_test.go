package tune

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/bachajon/YotaFlash/internal/ecu"
	"github.com/bachajon/YotaFlash/internal/firmware"
)

// The bundled XDFs, as tuning/CALMAP-XDF.md in the Tacoma repository lists
// them: the calibration IDs at 0x100C each one is valid for, the image size
// and the item count.
var wantBuiltins = []struct {
	file         string
	calibrations []string
	size, items  int
}{
	{"89663-04B31-04B33.xdf", []string{"89663-04B31-", "89663-04B33-"}, 0x200000, 330},
	{"89663-04A61.xdf", []string{"89663-04A61-"}, 0x200000, 330},
	{"89663-04B04.xdf", []string{"89663-04B04-"}, 0x180000, 331},
	{"89663-04B81-04B82-04B83.xdf", []string{"89663-04B81-", "89663-04B82-", "89663-04B83-"}, 0x200000, 334},
	{"89663-04C21.xdf", []string{"89663-04C21-"}, 0x200000, 334},
	{"89663-04A71-04A72.xdf", []string{"89663-04A71-", "89663-04A72-"}, 0x200000, 71},
	{"89663-04B42.xdf", []string{"89663-04B42-"}, 0x200000, 71},
	{"89663-04B91.xdf", []string{"89663-04B91-"}, 0x200000, 71},
	{"89663-04B14.xdf", []string{"89663-04B14-"}, 0x180000, 72},
	{"89665-04070.xdf", []string{"89665-04070-A"}, 0x140000, 113},
	{"89665-04072.xdf", []string{"89665-04072-"}, 0x140000, 113},
	{"89665-04014.xdf", []string{"89665-04014-"}, 0x140000, 113},
	{"89665-04041.xdf", []string{"89665-04041-"}, 0x140000, 113},
	{"89665-04101.xdf", []string{"89665-04101-"}, 0x140000, 117},
}

// builtinImage is a blank image of size bytes carrying a calibration ID at
// 0x100C, padded with spaces as the stock images are.
func builtinImage(size int, calibration string) []byte {
	image := make([]byte, size)
	copy(image[0x100c:], fmt.Sprintf("%-17s", calibration))
	return image
}

func TestBuiltinIndex(t *testing.T) {
	embedded, err := fs.Glob(builtinFiles, "xdfs/*")
	if err != nil {
		t.Fatal(err)
	}
	var files, listed []string
	for _, path := range embedded {
		files = append(files, strings.TrimPrefix(path, "xdfs/"))
	}
	seen := map[string]string{}
	for _, b := range Builtins() {
		listed = append(listed, b.File())
		for _, calibration := range b.Calibrations() {
			if other, ok := seen[calibration]; ok {
				t.Errorf("%s is listed for %s and %s", calibration, other, b.File())
			}
			seen[calibration] = b.File()
		}
	}
	slices.Sort(files)
	slices.Sort(listed)
	if !slices.Equal(files, listed) {
		t.Errorf("embedded %v, indexed %v", files, listed)
	}

	want := map[string]string{}
	for _, w := range wantBuiltins {
		for _, calibration := range w.calibrations {
			want[calibration] = w.file
		}
	}
	if len(want) != 18 || len(seen) != len(want) {
		t.Errorf("the index covers %d calibrations, want the %d of the stock images", len(seen), len(want))
	}
	for calibration, file := range want {
		if seen[calibration] != file {
			t.Errorf("%s is indexed to %q, want %s", calibration, seen[calibration], file)
		}
	}

	for _, w := range wantBuiltins {
		b := BuiltinNamed(w.file)
		if b == nil {
			t.Errorf("%s is not bundled", w.file)
			continue
		}
		d, err := b.Definition()
		if err != nil || len(d.Warnings) != 0 || len(d.Maps) != w.items || d.Size != w.size || d.Title == "" {
			t.Errorf("%s: %d items in %#x bytes, %d warnings %q, %v", w.file, len(d.Maps), d.Size, len(d.Warnings), d.Warnings, err)
		}
		for _, calibration := range w.calibrations {
			image := builtinImage(d.Size, calibration)
			if got := firmware.Calibration(image); got != calibration || BuiltinFor(got) != b {
				t.Errorf("%s reads as %q and finds %v", calibration, got, BuiltinFor(got))
			}
			// The checksum profile has the XDF's size, so Save BIN can finalize what the XDF edits.
			if _, err := firmware.Lookup(image); err != nil {
				t.Errorf("%s at the size of %s: %v", calibration, w.file, err)
			}
		}
	}

	// Only the exact form firmware.Calibration reports finds a file.
	for _, calibration := range []string{"", "89663-04B31", "8966304B3100", "89663-04b31-", " 89663-04B31-", "89663-04B31- ", "89665-04070-", "89665-04070", "89663-SIM00-"} {
		if b := BuiltinFor(calibration); b != nil {
			t.Errorf("%q finds %s", calibration, b.File())
		}
	}
	for _, name := range []string{"", "89663-04A61", "xdfs/89663-04A61.xdf", "../89663-04A61.xdf", "./89663-04A61.xdf", "89663-04a61.xdf", "89663-04B33.xdf", "README.md"} {
		if b := BuiltinNamed(name); b != nil {
			t.Errorf("%q names %s", name, b.File())
		}
	}
}

// Requests share one parse of each file; what one caller does to its copy of
// the item list does not reach another.
func TestBuiltinDefinitionIsShared(t *testing.T) {
	b := BuiltinFor("89665-04072-")
	image := builtinImage(0x140000, "89665-04072-")
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d, err := b.Definition()
			if err != nil || len(d.Maps) != 113 {
				t.Errorf("%d maps, %v", len(d.Maps), err)
				return
			}
			d.Maps[0].Name = "changed"
			if b.Check(image) == nil {
				t.Error("a blank image passes")
			}
		}()
	}
	wg.Wait()
	if d, _ := b.Definition(); d.Maps[0].Name == "changed" {
		t.Fatal("a caller's change reached the shared definition")
	}
}

func builtinPut(image []byte, at int, words ...int) {
	for i, w := range words {
		binary.LittleEndian.PutUint16(image[at+2*i:], uint16(int16(w)))
	}
}

// builtinLabels is an axis that is not stored in the image.
func builtinLabels(count int) Axis {
	return Axis{Count: count, Labels: make([]float64, count), Format: Format{Bits: 16, Signed: true, Scale: 1}}
}

// builtinFixture is a synthetic definition with the four header layouts, a
// table with an 8-bit axis and a value (neither has a header to check), and an
// image they fit.
func builtinFixture() (Definition, []byte) {
	i16 := Format{Bits: 16, Signed: true, Scale: 1}
	stored := func(offset, count, stride int) Axis {
		return Axis{Offset: offset, Stride: stride, Count: count, Format: i16}
	}
	table := func(name string, x, y Axis, data, rowStride int) Map {
		return Map{ID: name, Kind: KindTable, Origin: OriginXDF, Name: name, Address: data, X: x, Y: y,
			Data: Cells{Offset: data, ColStride: 2, RowStride: rowStride, Format: i16}}
	}
	image := make([]byte, 0x20000)
	// 1D [n][shift] X Y: 5 breakpoints, then 5 values.
	builtinPut(image, 0x1000, 5, 0)
	curve := table("curve", stored(0x1004, 5, 2), builtinLabels(1), 0x100e, 10)
	// 2D [nx][ny][shift] X, then 3 rows of a key and 4 values.
	builtinPut(image, 0x2000, 4, 3, 7)
	surface := table("surface", stored(0x2006, 4, 2), stored(0x200e, 3, 10), 0x2010, 10)
	// 3D [nx][ny][nz][shift] X Y Z: one plane of the two as a table.
	builtinPut(image, 0x3000, 4, 3, 2, 0)
	plane := table("plane", stored(0x3008, 4, 2), stored(0x3010, 3, 2), 0x301a, 8)
	// Unsigned 2D [nx][ny] X, with no shift word: 2 rows of a key and 3 values.
	builtinPut(image, 0x6000, 3, 2)
	unsigned := table("unsigned", stored(0x6004, 3, 2), stored(0x600a, 2, 8), 0x600c, 8)
	small := table("bytes", Axis{Offset: 0x4000, Stride: 1, Count: 4, Format: Format{Bits: 8, Scale: 1}}, builtinLabels(1), 0x4004, 8)
	value := Map{ID: "value", Kind: KindValue, Origin: OriginXDF, Name: "value", Address: 0x5000, X: builtinLabels(1), Y: builtinLabels(1),
		Data: Cells{Offset: 0x5000, ColStride: 2, RowStride: 2, Format: i16}}
	return Definition{Title: "test", Size: len(image), Maps: []Map{curve, surface, plane, unsigned, small, value}}, image
}

func TestCheckBuiltinLayout(t *testing.T) {
	d, image := builtinFixture()
	if err := checkBuiltinLayout(d, image, "test.xdf"); err != nil {
		t.Fatalf("the fixture is refused: %v", err)
	}
	refuse := func(name, reason string, d Definition, image []byte) {
		t.Helper()
		if err := checkBuiltinLayout(d, image, "test.xdf"); err == nil || err.Error() != reason {
			t.Errorf("%s: %v, want %q", name, err, reason)
		}
	}

	wrong := bytes.Clone(image)
	builtinPut(wrong, 0x2002, 4) // the surface's row count
	refuse("a row count", "1 of 4 table headers differ from test.xdf", d, wrong)
	wrong = bytes.Clone(image)
	builtinPut(wrong, 0x1000, 6)
	refuse("a 1D count", "1 of 4 table headers differ from test.xdf", d, wrong)

	// Another build of the same layout a few bytes away, as 04072 is 8 bytes
	// from 04070. Each count has one slot, so a word or two off is refused;
	// one header form can read as another a word away (a 2D map 2 bytes higher
	// as an unsigned one), so not every table differs.
	for offset, reason := range map[int]string{
		8: "4 of 4", 4: "3 of 4", 2: "2 of 4", -2: "2 of 4", -4: "3 of 4", -8: "4 of 4",
	} {
		moved := make([]byte, len(image))
		if offset > 0 {
			copy(moved[offset:], image)
		} else {
			copy(moved, image[-offset:])
		}
		refuse(fmt.Sprintf("%+d bytes off", offset), reason+" table headers differ from test.xdf", d, moved)
	}

	refuse("a shorter image", "test.xdf is for 0.125 MiB images; this one is 131071 bytes", d, image[:len(image)-1])
	refuse("a longer image", "test.xdf is for 0.125 MiB images; this one is 0.25 MiB", d, append(bytes.Clone(image), image...))

	outside := d
	outside.Maps = append(slices.Clone(d.Maps), d.Maps[5])
	outside.Maps[6].Data.Offset = len(image) - 1
	refuse("an item past the end", "1 of 7 items of test.xdf lie outside the image", outside, image)

	early := d
	early.Maps = slices.Clone(d.Maps)
	early.Maps[0].X.Offset = 6
	refuse("X with no room for a header", "1 of 4 table headers differ from test.xdf", early, image)

	headless := d
	headless.Maps = d.Maps[4:]
	refuse("nothing to check", "test.xdf has no table header to check the image against", headless, image)

	unsized := d
	unsized.Size = 0
	refuse("no region", "test.xdf gives no image size", unsized, image)

	// A big-endian axis reads its header big-endian.
	big := d
	big.Maps = slices.Clone(d.Maps[:1])
	big.Maps[0].X.Big = true
	refuse("a little-endian header for a big-endian axis", "1 of 1 table headers differ from test.xdf", big, image)
	swapped := bytes.Clone(image)
	swapped[0x1000], swapped[0x1001] = 0, 5
	if err := checkBuiltinLayout(big, swapped, "test.xdf"); err != nil {
		t.Errorf("big-endian header: %v", err)
	}

	for n, want := range map[int]string{0x200000: "2 MiB", 0x180000: "1.5 MiB", 0x140000: "1.25 MiB", 1000: "1000 bytes", 0: "0 bytes"} {
		if got := builtinSize(n); got != want {
			t.Errorf("builtinSize(%#x) = %q, want %q", n, got, want)
		}
	}
}

// The Virtual ECU's image carries a real calibration ID (89663-04B82-), and a
// copy with any other listed ID is no more that build: every file refuses it.
func TestBuiltinsRefuseTheVirtualECUImage(t *testing.T) {
	virtual := ecu.VirtualFlashImage(0x200000) // with the metadata webui/virtual.go stamps on it
	meta := ecu.VirtualMetadata("89663-04B82-")
	copy(virtual[0x1000:], meta)
	copy(virtual[len(virtual)-36:], meta)
	b := BuiltinFor(firmware.Calibration(virtual))
	if b == nil || b.File() != "89663-04B81-04B82-04B83.xdf" {
		t.Fatalf("the virtual image finds %v", b)
	}
	if err := b.Check(virtual); err == nil || !strings.HasSuffix(err.Error(), " table headers differ from 89663-04B81-04B82-04B83.xdf") {
		t.Fatalf("the virtual image: %v", err)
	}
	for _, b := range Builtins() {
		d, _ := b.Definition()
		for _, calibration := range b.Calibrations() {
			image := ecu.VirtualFlashImage(d.Size)
			copy(image[0x100c:], fmt.Sprintf("%-17s", calibration))
			if BuiltinFor(firmware.Calibration(image)) != b {
				t.Fatalf("%s: the copy reads as %q", calibration, firmware.Calibration(image))
			}
			if err := b.Check(image); err == nil || !strings.Contains(err.Error(), " table headers differ from ") {
				t.Errorf("%s on a virtual image with %s: %v", b.File(), calibration, err)
			}
		}
	}
}

type builtinStock struct {
	name, calibration string
	data              []byte
}

// builtinStockImages reads the BINs in YOTAFLASH_TUNE_IMAGES, which stay
// outside the repository.
func builtinStockImages(t *testing.T) []builtinStock {
	t.Helper()
	dir := os.Getenv("YOTAFLASH_TUNE_IMAGES")
	if dir == "" {
		t.Skip("set YOTAFLASH_TUNE_IMAGES to a directory of stock BINs")
	}
	paths, _ := filepath.Glob(filepath.Join(dir, "*.bin"))
	var images []builtinStock
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		images = append(images, builtinStock{filepath.Base(path), firmware.Calibration(data), data})
	}
	if len(images) == 0 {
		t.Fatal("no BINs in YOTAFLASH_TUNE_IMAGES")
	}
	return images
}

// TestBuiltinsOnStockImages checks that each stock image gets its own XDF and
// passes its layout check.
func TestBuiltinsOnStockImages(t *testing.T) {
	covered := map[string]bool{}
	for _, image := range builtinStockImages(t) {
		b := BuiltinFor(image.calibration)
		if b == nil {
			t.Logf("%s: %q has no built-in definition", image.name, image.calibration)
			continue
		}
		covered[image.calibration] = true
		if err := b.Check(image.data); err != nil {
			t.Errorf("%s: %v", image.name, err)
		}
	}
	if len(covered) == 0 {
		t.Fatal("no image in YOTAFLASH_TUNE_IMAGES has a built-in definition")
	}
	for _, w := range wantBuiltins {
		for _, calibration := range w.calibrations {
			if !covered[calibration] {
				t.Logf("no %s image to check %s on", calibration, w.file)
			}
		}
	}
}

// TestBuiltinsRefuseOtherBuilds runs every XDF's layout check on every stock
// image it is not for. An image of the same size must fail on its table
// headers, so the check refuses it whatever calibration ID it carries.
func TestBuiltinsRefuseOtherBuilds(t *testing.T) {
	images := builtinStockImages(t)
	pairs := 0
	for _, b := range Builtins() {
		d, err := b.Definition()
		if err != nil {
			t.Fatal(err)
		}
		var row []string
		for _, image := range images {
			if slices.Contains(b.Calibrations(), image.calibration) {
				continue
			}
			err := b.Check(image.data)
			switch {
			case err == nil:
				t.Errorf("%s accepts %s", b.File(), image.name)
			case len(image.data) == d.Size && !strings.Contains(err.Error(), " table headers differ from "):
				t.Errorf("%s on %s: %v", b.File(), image.name, err)
			case len(image.data) == d.Size:
				pairs++
				row = append(row, strings.TrimSuffix(image.name, ".bin")+" "+strings.Join(strings.Fields(err.Error())[:3], " "))
			}
		}
		t.Logf("%s: headers that differ on %s", b.File(), strings.Join(row, ", "))
	}
	if pairs == 0 {
		t.Fatal("no two images of the same size in YOTAFLASH_TUNE_IMAGES")
	}
}

// TestBuiltinsRefuseDisplacedImages moves each stock image's calibration area
// 2 to 8 bytes either way, as a build with a word or more ahead of its tables
// would be: its own XDF must refuse it.
func TestBuiltinsRefuseDisplacedImages(t *testing.T) {
	for _, image := range builtinStockImages(t) {
		b := BuiltinFor(image.calibration)
		if b == nil {
			continue
		}
		for _, offset := range []int{-8, -6, -4, -2, 2, 4, 6, 8} {
			moved := bytes.Clone(image.data)
			if offset > 0 {
				copy(moved[0x4000+offset:], image.data[0x4000:])
				clear(moved[0x4000 : 0x4000+offset])
			} else {
				copy(moved[0x4000:], image.data[0x4000-offset:])
			}
			if err := b.Check(moved); err == nil || !strings.Contains(err.Error(), " table headers differ from ") {
				t.Errorf("%s moved %+d bytes: %v", image.name, offset, err)
			}
		}
	}
}

// TestBuiltinsMatchTheTacomaRepo compares the bundle with the generator's
// output: set YOTAFLASH_TACOMA_REPO to the Tacoma research checkout.
func TestBuiltinsMatchTheTacomaRepo(t *testing.T) {
	repo := os.Getenv("YOTAFLASH_TACOMA_REPO")
	if repo == "" {
		t.Skip("set YOTAFLASH_TACOMA_REPO to the Tacoma checkout to compare the bundled XDFs")
	}
	// Every file the generator wrote is bundled; tuning/ also holds older, hand-made ones.
	paths, _ := filepath.Glob(filepath.Join(repo, "tuning", "*.xdf"))
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.HasPrefix(data, []byte("<!-- Written by tools/gen_calmap_xdf.py")) && BuiltinNamed(filepath.Base(path)) == nil {
			t.Errorf("tuning/%s is not bundled", filepath.Base(path))
		}
	}
	for _, b := range Builtins() {
		bundled, err := b.Original()
		if err != nil {
			t.Fatal(err)
		}
		source, err := os.ReadFile(filepath.Join(repo, "tuning", b.File()))
		if err != nil {
			t.Errorf("%s: %v", b.File(), err)
			continue
		}
		if !bytes.Equal(bundled, source) {
			t.Errorf("%s differs from tuning/%s: refresh it as xdfs/README.md says", b.File(), b.File())
		}
	}
}
