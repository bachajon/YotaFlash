package tune

import (
	"embed"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"sync"
)

// The built-in definitions are the Tacoma research repository's
// calibration-map XDFs, copied unchanged (xdfs/README.md). Each one describes
// the calibrations listed with it below, as firmware.Calibration reports them,
// and no others: with another build's image every table sits at the wrong
// address.
//
//go:embed xdfs/*.xdf
var builtinFiles embed.FS

// A Builtin is a bundled XDF and the calibrations it describes.
type Builtin struct {
	file         string
	calibrations []string

	once       sync.Once
	definition Definition
	err        error
}

var builtins = []*Builtin{
	// Engine, automatic.
	{file: "89663-04B31-04B33.xdf", calibrations: []string{"89663-04B31-", "89663-04B33-"}},
	{file: "89663-04A61.xdf", calibrations: []string{"89663-04A61-"}},
	{file: "89663-04B04.xdf", calibrations: []string{"89663-04B04-"}},
	{file: "89663-04B81-04B82-04B83.xdf", calibrations: []string{"89663-04B81-", "89663-04B82-", "89663-04B83-"}},
	{file: "89663-04C21.xdf", calibrations: []string{"89663-04C21-"}},
	// Engine, manual.
	{file: "89663-04A71-04A72.xdf", calibrations: []string{"89663-04A71-", "89663-04A72-"}},
	{file: "89663-04B42.xdf", calibrations: []string{"89663-04B42-"}},
	{file: "89663-04B91.xdf", calibrations: []string{"89663-04B91-"}},
	{file: "89663-04B14.xdf", calibrations: []string{"89663-04B14-"}},
	// Transmission.
	{file: "89665-04070.xdf", calibrations: []string{"89665-04070-A"}},
	{file: "89665-04072.xdf", calibrations: []string{"89665-04072-"}},
	{file: "89665-04014.xdf", calibrations: []string{"89665-04014-"}},
	{file: "89665-04041.xdf", calibrations: []string{"89665-04041-"}},
	{file: "89665-04101.xdf", calibrations: []string{"89665-04101-"}},
}

var builtinByCalibration = func() map[string]*Builtin {
	index := map[string]*Builtin{}
	for _, b := range builtins {
		for _, calibration := range b.calibrations {
			index[calibration] = b
		}
	}
	return index
}()

// BuiltinFor returns the bundled XDF for a calibration ID exactly as
// firmware.Calibration reports it (89663-04B82-, 89665-04070-A), or nil.
func BuiltinFor(calibration string) *Builtin { return builtinByCalibration[calibration] }

// BuiltinNamed returns the bundled XDF with this file name, or nil.
func BuiltinNamed(file string) *Builtin {
	for _, b := range builtins {
		if b.file == file {
			return b
		}
	}
	return nil
}

// Builtins lists the bundled XDFs.
func Builtins() []*Builtin { return slices.Clone(builtins) }

// File is the XDF's file name, as in the Tacoma repository.
func (b *Builtin) File() string { return b.file }

// Calibrations lists the calibration IDs the XDF describes.
func (b *Builtin) Calibrations() []string { return slices.Clone(b.calibrations) }

// Original is the file as bundled, for TunerPro.
func (b *Builtin) Original() ([]byte, error) { return builtinFiles.ReadFile("xdfs/" + b.file) }

// parsed reads the file once; every caller shares the result.
func (b *Builtin) parsed() (Definition, error) {
	b.once.Do(func() {
		data, err := b.Original()
		if err == nil {
			b.definition, err = ParseXDF(data)
		}
		if err != nil {
			b.err = fmt.Errorf("%s: %w", b.file, err)
		}
	})
	return b.definition, b.err
}

// Definition is the parsed file. The maps' label slices and plane axes are
// shared with every other caller: read them, do not change them.
func (b *Builtin) Definition() (Definition, error) {
	d, err := b.parsed()
	d.Maps, d.Warnings = slices.Clone(d.Maps), slices.Clone(d.Warnings)
	return d, err
}

// Check says why an image does not have the layout the XDF describes, or
// returns nil when it does. It never reads the calibration ID: an image can
// carry a listed ID and be another build, or no calibration at all (the
// Virtual ECU's image carries 89663-04B82-).
func (b *Builtin) Check(image []byte) error {
	d, err := b.parsed()
	if err != nil {
		return err
	}
	return checkBuiltinLayout(d, image, b.file)
}

// checkBuiltinLayout checks an image against a definition: the image is the
// size of the XDF's region, every item lies inside it, and every table whose X
// axis is stored in 16 bits has its Denso dims header just before X. The
// header holds the dimension counts and the output's right shift, which an
// unsigned 2D map leaves out:
//
//	1D: [n][shift] X Y
//	2D: [nx][ny][shift] X, or [nx][ny] X, then rows of [key][values]
//	3D: [nx][ny][nz][shift] X Y Z, then the planes
//
// so a curve, whose Y is not stored, has its count two words before X, and a
// table has its X and Y counts in one of those three slots. Every such header
// must match. name is the file, for the reason.
func checkBuiltinLayout(d Definition, image []byte, name string) error {
	if d.Size <= 0 {
		return fmt.Errorf("%s gives no image size", name)
	}
	if len(image) != d.Size {
		return fmt.Errorf("%s is for %s images; this one is %s", name, builtinSize(d.Size), builtinSize(len(image)))
	}
	outside := 0
	for _, m := range d.Maps {
		if !builtinInside(m, len(image)) {
			outside++
		}
	}
	if outside > 0 {
		return fmt.Errorf("%d of %d items of %s lie outside the image", outside, len(d.Maps), name)
	}
	headers, differ := 0, 0
	for _, m := range d.Maps {
		checkable, ok := builtinHeader(image, m)
		if !checkable {
			continue
		}
		headers++
		if !ok {
			differ++
		}
	}
	switch {
	case headers == 0:
		return errors.New(name + " has no table header to check the image against")
	case differ > 0:
		return fmt.Errorf("%d of %d table headers differ from %s", differ, headers, name)
	}
	return nil
}

// builtinHeader reports whether a map has an X axis stored in 16 bits
// (checkable) and, if so, whether its header precedes it (ok).
func builtinHeader(image []byte, m Map) (checkable, ok bool) {
	x := m.X
	if x.Labels != nil || x.Bits != 16 {
		return false, false
	}
	if x.Offset < 8 || x.Offset > len(image) {
		return true, false
	}
	var order binary.ByteOrder = binary.LittleEndian
	if x.Big {
		order = binary.BigEndian
	}
	before := func(words int) int { return int(order.Uint16(image[x.Offset-2*words:])) }
	if m.Y.Labels != nil {
		return true, before(2) == x.Count // [n][shift] X
	}
	// [nx][ny] X, [nx][ny][shift] X, [nx][ny][nz][shift] X
	for words := 2; words <= 4; words++ {
		if before(words) == x.Count && before(words-1) == m.Y.Count {
			return true, true
		}
	}
	return true, false
}

// builtinInside reports whether every stored number of m lies in an image of
// size bytes.
func builtinInside(m Map, size int) bool {
	// within checks values of width bytes from offset, along runs of {count, stride}.
	within := func(offset, width int, runs ...[2]int) bool {
		lo, hi := offset, offset+width
		for _, r := range runs {
			step := (r[0] - 1) * r[1]
			lo, hi = lo+min(step, 0), hi+max(step, 0)
		}
		return lo >= 0 && hi <= size
	}
	axis := func(a *Axis) bool {
		return a == nil || a.Labels != nil || within(a.Offset, a.Bits/8, [2]int{a.Count, a.Stride})
	}
	planes := 1
	if m.Z != nil {
		planes = m.Z.Count
	}
	d := m.Data
	return axis(&m.X) && axis(&m.Y) && axis(m.Z) &&
		within(d.Offset, d.Bits/8, [2]int{planes, d.PlaneStride}, [2]int{m.Y.Count, d.RowStride}, [2]int{m.X.Count, d.ColStride})
}

// builtinSize writes an image size as the docs do: 2 MiB, 1.5 MiB, 1.25 MiB.
func builtinSize(n int) string {
	if n <= 0 || n%(64<<10) != 0 {
		return strconv.Itoa(n) + " bytes"
	}
	return strconv.FormatFloat(float64(n)/(1<<20), 'f', -1, 64) + " MiB"
}
