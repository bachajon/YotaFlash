// Package tune finds the calibration maps a Denso Gen-2 engine image
// describes itself, names the ones YotaFlash recognizes, and corrects the ROM
// checksums of an edited image.
//
// The maps are self-describing. A header of signed 16-bit little-endian words
// gives the sizes and an output shift, and the axes and values follow at once:
//
//	2D: [nx][ny][sh]      X axis, then ny rows of [row key][nx values]
//	3D: [nx][ny][nz][sh]  X, Y and Z axes, then nz planes of ny rows of nx values
//
// This is how the lookup routines decompiled from 04B31 read them (0x6AD88
// for 2D, 0x6BF8C for 3D). They shift the interpolated value right by sh, so a
// map's output is cell >> sh; every 2D and 3D map the code loads in the Tacoma
// calibrations has sh = 0. A 3D map has up to 25 planes. Other routines read
// 1D curves ([n][sh], then n X breakpoints and n values) and unsigned 2D maps
// without a shift word ([nx][ny]); Scan does not report those. What a map
// means is a separate question: a model profile (defs.go) names the maps it
// recognizes, and an XDF definition (xdf.go) carries names and further items
// the user mapped.
package tune

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"slices"
	"sort"

	"github.com/bachajon/YotaFlash/internal/firmware"
)

// Format says how one stored number reads: raw*Scale + Add, in Unit.
type Format struct {
	Bits   int     `json:"bits"` // 8, 16 or 32
	Signed bool    `json:"signed"`
	Float  bool    `json:"float,omitempty"` // IEEE-754 binary32
	Big    bool    `json:"big,omitempty"`   // big-endian; these ECUs store little-endian
	Scale  float64 `json:"scale"`
	Add    float64 `json:"add,omitempty"`
	Digits int     `json:"digits"` // decimal places shown
	Unit   string  `json:"unit"`
	Name   string  `json:"name"`
	// Math is an XDF equation that is not raw*Scale+Add. It is kept so the
	// definition exports unchanged; the values then show raw.
	Math string `json:"math,omitempty"`
}

// word16 is how the self-describing maps store every number.
var word16 = Format{Bits: 16, Signed: true, Scale: 1}

// Axis locates a run of breakpoints: value i is stored at Offset + i*Stride.
// An axis that is not in the image carries its breakpoints in Labels instead.
type Axis struct {
	Offset int       `json:"offset"`
	Stride int       `json:"stride"`
	Count  int       `json:"count"`
	Labels []float64 `json:"labels,omitempty"`
	Format
}

// Cells locates a map's values: plane k, row r, column c is stored at
// Offset + k*PlaneStride + r*RowStride + c*ColStride.
type Cells struct {
	Offset      int `json:"offset"`
	ColStride   int `json:"colStride"`
	RowStride   int `json:"rowStride"`
	PlaneStride int `json:"planeStride"`
	Format
}

// What a Map is, and where it came from.
const (
	KindTable = "table" // rows and columns; one row is a curve
	KindValue = "value" // a single number
	KindFlag  = "flag"  // the bits of Mask in a single number: on or off

	OriginScan    = "scan"    // found by its header, unnamed
	OriginProfile = "profile" // found by its header and named by the model profile
	OriginXDF     = "xdf"     // from a loaded XDF definition
	OriginUser    = "user"    // mapped or edited in the tune page
)

// Map is one item of a calibration: a table, a single value or a flag.
type Map struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Origin   string `json:"origin"`
	Address  int    `json:"address"`       // of the header for a found map, else of the data
	End      int    `json:"end,omitempty"` // first byte after a found map
	Name     string `json:"name"`
	Note     string `json:"note,omitempty"`
	Category string `json:"category,omitempty"`
	// Confidence is "candidate" for a profile's map whose meaning is inferred
	// and not confirmed on a vehicle.
	Confidence string `json:"confidence,omitempty"`
	// Shift is the right shift the lookup applies to a table's result: its
	// output is cell >> Shift. The cells stay raw, and Data's Format reads the
	// output, cell / 2^Shift, as the XDF equation (X/2^Shift) does.
	Shift int    `json:"shift,omitempty"`
	X     Axis   `json:"x"`
	Y     Axis   `json:"y"`
	Z     *Axis  `json:"z,omitempty"` // the plane axis of a 3D map
	Data  Cells  `json:"data"`
	Mask  uint32 `json:"mask,omitempty"` // of a flag
}

// The calibration area starts at 0x4000: lower addresses hold vectors,
// identifiers and the checksum block. It ends where code starts, 0x55DCC to
// 0x6567C in the Tacoma images. No header in their code reads as a map, so
// the scan stops at a fixed 0x80000 rather than find the code start.
const scanStart, scanEnd = 0x4000, 0x80000

// Header limits. The largest map in the Tacoma calibrations is 29×25, and a
// 3D map has up to 25 planes.
const (
	maxPoints = 40  // on an X or Y axis
	maxPlanes = 25  // of a 3D map
	maxShift  = 15  // as in the census of the Tacoma calibrations
	maxCurve  = 128 // points of a 1D curve
)

// Scan finds the self-describing 2D and 3D maps in the image, in address
// order, and names the ones the calibration's model profile recognizes.
//
// It reads both headers at every even offset of the calibration area and
// keeps the readings whose axes strictly rise. Not every such reading is a
// map: the high half of a pointer or the axes of a larger map can read as a
// header, and the values of 1D curves or of an edited map as a shifted one.
// Scan keeps the set of readings that covers the most bytes (see keep), with a
// shifted reading losing a tie, and drops a shifted reading whose bytes the
// curves across it cover better or that starts in the values of a map it keeps
// without the shifted readings.
// Checked against the engine census in the Tacoma research repository
// (analysis/calmap/engine-census, 13 images), it reports every 2D and 3D map
// but the 14 per 2 MiB image whose axes are constant and the census's few
// shifted ones, which are records of small integers, and no other map.
func Scan(image []byte) []Map {
	view := image[:min(len(image), scanEnd)]
	var maps, curves []reading
	for o := scanStart; o+8 <= len(view); o += 2 {
		if m, ok := parse2D(view, o); ok {
			maps = append(maps, found(m))
		}
		if m, ok := parse3D(view, o); ok {
			maps = append(maps, found(m))
		}
		if end, ok := curve(view, o); ok {
			curves = append(curves, reading{start: o, end: end, weight: curveWeight * (end - o)})
		}
	}
	unshifted := slices.DeleteFunc(slices.Clone(maps), func(r reading) bool { return r.m.Shift != 0 })
	inValues := withinValues(keep(view, unshifted))
	maps = slices.DeleteFunc(maps, func(r reading) bool { return r.m.Shift != 0 && (inValues(r.start) || explained(r, curves)) })
	kept := keep(view, maps)
	name(image, kept, ProfileFor(firmware.Calibration(image)))
	return kept
}

func word(image []byte, at int) int {
	return int(int16(binary.LittleEndian.Uint16(image[at:])))
}

// run reports n values, stride bytes apart, that strictly increase. step is
// true when they also count up by one, as an index table does.
func run(image []byte, at, stride, n int) (increasing, step bool) {
	step = true
	for i := 1; i < n; i++ {
		d := word(image, at+i*stride) - word(image, at+(i-1)*stride)
		if d <= 0 {
			return false, false
		}
		step = step && d == 1
	}
	return true, step
}

// rising reports n unsigned values, stride bytes apart, that strictly increase.
func rising(image []byte, at, stride, n int) bool {
	for i := 1; i < n; i++ {
		if binary.LittleEndian.Uint16(image[at+i*stride:]) <= binary.LittleEndian.Uint16(image[at+(i-1)*stride:]) {
			return false
		}
	}
	return true
}

// shiftable tells whether a header's shift can be believed. A shifted header
// is sixteen times likelier by chance, and no 2D or 3D map the Tacoma code
// loads has one, so it needs four points on the X and Y axes.
func shiftable(nx, ny int) bool { return nx >= 4 && ny >= 4 }

func raw(offset, stride, count int) Axis {
	return Axis{Offset: offset, Stride: stride, Count: count, Format: word16}
}

// table starts a map read from its header at o.
func table(o, end, shift int, dims string) Map {
	m := Map{ID: fmt.Sprintf("m%06X", o), Kind: KindTable, Origin: OriginScan, Address: o, End: end, Shift: shift,
		Name: fmt.Sprintf("Map 0x%06X · %s", o, dims)}
	if shift != 0 {
		m.Name += fmt.Sprintf(" · output = cell >> %d", shift)
	}
	return m
}

// parse2D reads a 2D map at o: [nx][ny][sh], the X axis, then ny rows of
// [row key][nx values]. A shift is not believed where the same bytes read as
// an unsigned map without a shift word: [nx][ny], then X from the would-be
// shift on and rows a word earlier.
func parse2D(image []byte, o int) (Map, bool) {
	if o+6 > len(image) {
		return Map{}, false
	}
	nx, ny, shift := word(image, o), word(image, o+2), word(image, o+4)
	if nx < 2 || nx > maxPoints || ny < 2 || ny > maxPoints || shift < 0 || shift > maxShift {
		return Map{}, false
	}
	x, row := o+6, 2+2*nx
	end := x + 2*nx + ny*row
	if end > len(image) {
		return Map{}, false
	}
	xUp, xStep := run(image, x, 2, nx)
	yUp, yStep := run(image, x+2*nx, row, ny)
	if !xUp || !yUp || xStep && yStep {
		return Map{}, false
	}
	if shift != 0 && (!shiftable(nx, ny) || rising(image, o+4, 2, nx) && rising(image, o+4+2*nx, row, ny)) {
		return Map{}, false
	}
	m := table(o, end, shift, fmt.Sprintf("%d×%d", nx, ny))
	m.X, m.Y = raw(x, 2, nx), raw(x+2*nx, row, ny)
	m.Data = Cells{Offset: x + 2*nx + 2, ColStride: 2, RowStride: row, Format: word16}
	return m, true
}

// parse3D reads a 3D map at o: [nx][ny][nz][sh], the X, Y and Z axes, then nz
// planes of ny rows of nx values.
func parse3D(image []byte, o int) (Map, bool) {
	if o+8 > len(image) {
		return Map{}, false
	}
	nx, ny, nz, shift := word(image, o), word(image, o+2), word(image, o+4), word(image, o+6)
	if nx < 2 || nx > maxPoints || ny < 2 || ny > maxPoints || nz < 1 || nz > maxPlanes || shift < 0 || shift > maxShift {
		return Map{}, false
	}
	x := o + 8
	y, z := x+2*nx, x+2*nx+2*ny
	data := z + 2*nz
	end := data + 2*nx*ny*nz
	if end > len(image) {
		return Map{}, false
	}
	xUp, xStep := run(image, x, 2, nx)
	yUp, yStep := run(image, y, 2, ny)
	zUp, _ := run(image, z, 2, nz)
	if !xUp || !yUp || !zUp || xStep && yStep || shift != 0 && !shiftable(nx, ny) {
		return Map{}, false
	}
	m := table(o, end, shift, fmt.Sprintf("%d×%d×%d", nx, ny, nz))
	planes := raw(z, 2, nz)
	m.X, m.Y, m.Z = raw(x, 2, nx), raw(y, 2, ny), &planes
	m.Data = Cells{Offset: data, ColStride: 2, RowStride: 2 * nx, PlaneStride: 2 * nx * ny, Format: word16}
	return m, true
}

// curve reads a 1D curve at o, [n][sh] then n X breakpoints that rise, signed
// or unsigned, and n values, and returns its end. Curves are not reported.
func curve(image []byte, o int) (int, bool) {
	if o+4 > len(image) {
		return 0, false
	}
	n, shift := word(image, o), word(image, o+2)
	end := o + 4 + 4*n
	if n < 2 || n > maxCurve || shift < 0 || shift > maxShift || end > len(image) {
		return 0, false
	}
	up, _ := run(image, o+4, 2, n)
	return end, up || rising(image, o+4, 2, n)
}

// A reading is one way to read the bytes from start to end: a map, or a 1D
// curve.
type reading struct {
	start, end, weight int
	m                  Map
}

// Weights per byte of a reading: a curve counts 0.85 of a map, as in the
// census's tiler.
const mapWeight, curveWeight = 20, 17

// found weighs a map reading by its bytes. A shifted one weighs a unit less,
// so it loses a tie: the word before a square map's header can read as a
// shifted header over the same bytes (a pointer's high half of 4 before a 4×4
// map, once its last column rises down the rows).
func found(m Map) reading {
	weight := mapWeight * (m.End - m.Address)
	if m.Shift != 0 {
		weight--
	}
	return reading{start: m.Address, end: m.End, weight: weight, m: m}
}

func byEnd(a, b reading) int { return cmp.Or(a.end-b.end, a.start-b.start) }

// withinValues reports, for an offset, that one of maps holds it past its X
// axis: in its rows, or in its Y and Z axes and planes. Scan asks it of the
// unshifted maps it keeps without the shifted readings: a shifted reading that
// starts there is read from a map's values, as edited cells can hold small
// rising runs that read as a header and axes. maps do not overlap and are in
// address order.
func withinValues(maps []Map) func(at int) bool {
	return func(at int) bool {
		i := sort.Search(len(maps), func(i int) bool { return maps[i].End > at })
		return i < len(maps) && maps[i].X.Offset+2*maps[i].X.Count <= at
	}
}

// explained reports that the 1D curves across a shifted reading, chosen
// without overlaps, weigh more than it does: the last values of one curve and
// the size of the next can read as a shifted header with rising axes. curves
// is in start order, and no curve is longer than 4+4*maxCurve bytes.
func explained(r reading, curves []reading) bool {
	var across []reading
	first := sort.Search(len(curves), func(i int) bool { return curves[i].start > r.start-(4+4*maxCurve) })
	for i := first; i < len(curves) && curves[i].start < r.end; i++ {
		if c := &curves[i]; r.start < c.end {
			across = append(across, *c)
		}
	}
	slices.SortStableFunc(across, byEnd)
	_, weight := choose(across)
	return weight > r.weight
}

// keep chooses, among overlapping map readings, the set with the most weight
// (weighted interval scheduling), and returns its maps in address order. A
// map with a two-point axis and four points or fewer on the other is thin
// evidence: it stays only where another chosen map ends or starts at its
// edge, at most a zero word away, as the 2×2 and 4×2 maps of the Tacoma
// calibrations do. One that stands alone gives its bytes back, and the
// choice is made again.
func keep(image []byte, rs []reading) []Map {
	slices.SortStableFunc(rs, byEnd)
	zero := func(at int) bool { return image[at] == 0 && image[at+1] == 0 }
	for {
		chosen, _ := choose(rs)
		starts, ends := map[int]bool{}, map[int]bool{}
		for _, i := range chosen {
			starts[rs[i].start], ends[rs[i].end] = true, true
		}
		alone := map[int]bool{}
		for _, i := range chosen {
			m := rs[i].m
			if min(m.X.Count, m.Y.Count) == 2 && max(m.X.Count, m.Y.Count) <= 4 &&
				!(ends[m.Address] || ends[m.Address-2] && zero(m.Address-2) || starts[m.End] || starts[m.End+2] && zero(m.End)) {
				alone[i] = true
			}
		}
		if len(alone) == 0 {
			maps := make([]Map, len(chosen))
			for k, i := range chosen {
				maps[k] = rs[i].m
			}
			return maps
		}
		rest := rs[:0]
		for i, r := range rs {
			if !alone[i] {
				rest = append(rest, r)
			}
		}
		rs = rest
	}
}

// choose picks, from readings in order of their end, the ones with the most
// weight that do not overlap, and returns their indices in address order and
// their weight.
func choose(rs []reading) ([]int, int) {
	best := make([]int, len(rs)+1) // best[i] is the most weight rs[:i] can give
	prev := make([]int, len(rs))   // prev[i] readings end by the start of rs[i]
	for i, r := range rs {
		prev[i] = sort.Search(i, func(k int) bool { return rs[k].end > r.start })
		best[i+1] = max(best[i], r.weight+best[prev[i]])
	}
	var chosen []int
	for i := len(rs); i > 0; {
		if r := rs[i-1]; r.weight+best[prev[i-1]] > best[i-1] {
			chosen = append(chosen, i-1)
			i = prev[i-1]
		} else {
			i--
		}
	}
	slices.Reverse(chosen)
	return chosen, best[len(rs)]
}

// Summary describes an image for the tune page.
type Summary struct {
	Calibration string `json:"calibration"`
	Bytes       int    `json:"bytes"`
	SHA256      string `json:"sha256"`
	// Checksums is "ok" (the stored checksums confirm the module's rule),
	// "stale" (a rule applies but the stored values differ; Finalize corrects
	// them), or "unknown" (no rule for this part number and size).
	Checksums string `json:"checksums"`
	// Verified marks a calibration whose rule was confirmed on stock images;
	// any other is trusted on its own checksums (firmware.SelfCheck).
	Verified bool `json:"verified"`
	// Profile is the model profile whose definitions named the maps, or nil
	// when the calibration belongs to none.
	Profile *Profile `json:"profile"`
	Maps    []Map    `json:"maps"`
}

// Describe scans an image and reports its ROM checksum state.
func Describe(image []byte) Summary {
	s := Summary{Calibration: firmware.Calibration(image), Bytes: len(image),
		SHA256: fmt.Sprintf("%x", sha256.Sum256(image)), Checksums: "unknown", Maps: Scan(image)}
	s.Profile = ProfileFor(s.Calibration)
	if s.Maps == nil {
		s.Maps = []Map{}
	}
	s.Verified = firmware.Verified(image)
	if _, err := firmware.Rule(image); err == nil {
		s.Checksums = "stale"
		if _, err := firmware.SelfCheck(image); err == nil {
			s.Checksums = "ok"
		}
	}
	return s
}

// Finalize returns a copy of an edited image with its ROM checksums corrected,
// ready for the writer's offline checks. The rule is the verified profile of
// its calibration or, for any other, the one reference confirms: the image as
// opened, of the same calibration and size, whose own checksums satisfy it.
func Finalize(image, reference []byte) ([]byte, error) {
	profile, err := firmware.Lookup(image)
	if err != nil {
		if _, err := firmware.Rule(image); err != nil {
			return nil, err
		}
		if reference == nil {
			return nil, fmt.Errorf("%s is not a verified calibration; open its unedited image so its own checksums confirm the rule", firmware.Calibration(image))
		}
		if firmware.Calibration(reference) != firmware.Calibration(image) || len(reference) != len(image) {
			return nil, fmt.Errorf("the checksum reference must be the same calibration and size")
		}
		if !bytes.Equal(image[0x3082:0x3084], reference[0x3082:0x3084]) {
			return nil, fmt.Errorf("the edit changes the uncharacterized field at 0x3082")
		}
		if profile, err = firmware.SelfCheck(reference); err != nil {
			return nil, fmt.Errorf("%s is not a verified calibration and the opened image does not confirm its rule: %w", firmware.Calibration(image), err)
		}
	}
	return firmware.Fix(image, profile)
}
