// Package tune finds the calibration maps a Denso Gen-2 engine image
// describes itself, names the ones YotaFlash recognizes, and corrects the ROM
// checksums of an edited image.
//
// The maps are self-describing. A header is a zero-terminated list of
// dimension sizes, followed at once by signed 16-bit little-endian data:
//
//	2D: [nx][ny][0]      X axis, then ny rows of [row key][nx values]
//	3D: [nx][ny][nz][0]  X, Y and Z axes, then nz planes of ny rows of nx values
//
// This layout was read from the bench 04B82 image and holds in every 2 MiB
// Tacoma calibration checked (04A61 to 04C21): each map ends exactly where the
// next header begins. What a map means is a separate question: a model
// profile (defs.go) names the maps it recognizes, and an XDF definition
// (xdf.go) carries names and further items the user mapped.
package tune

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"

	"github.com/bachajon/YotaFlash/internal/firmware"
)

// Format says how one stored number reads: raw*Scale + Add, in Unit.
type Format struct {
	Bits   int     `json:"bits"` // 8, 16 or 32
	Signed bool    `json:"signed"`
	Big    bool    `json:"big,omitempty"` // big-endian; these ECUs store little-endian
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
	X          Axis   `json:"x"`
	Y          Axis   `json:"y"`
	Z          *Axis  `json:"z,omitempty"` // the plane axis of a 3D map
	Data       Cells  `json:"data"`
	Mask       uint32 `json:"mask,omitempty"` // of a flag
}

// The calibration area. Lower addresses hold vectors, identifiers and the
// checksum block; above it is code.
const scanStart, scanEnd = 0x4000, 0x80000

// Scan finds every self-describing map in the image, in address order, and
// names the ones the calibration's model profile recognizes.
func Scan(image []byte) []Map {
	limit := min(len(image), scanEnd)
	var maps []Map
	for o := scanStart; o+8 <= limit; {
		if m, ok := parse(image[:limit], o); ok {
			maps = append(maps, m)
			o = m.End
			continue
		}
		o += 2
	}
	name(image, maps, ProfileFor(firmware.Calibration(image)))
	return maps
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

func parse(image []byte, o int) (Map, bool) {
	nx, ny, nz := word(image, o), word(image, o+2), word(image, o+4)
	if nx < 3 || nx > 40 || ny < 2 || ny > 40 {
		return Map{}, false
	}
	m := Map{ID: fmt.Sprintf("m%06X", o), Kind: KindTable, Origin: OriginScan, Address: o}
	raw := func(offset, stride, count int) Axis {
		return Axis{Offset: offset, Stride: stride, Count: count, Format: word16}
	}
	switch {
	case nz == 0: // rows carry their own key
		x, row := o+6, 2+2*nx
		m.End = x + 2*nx + ny*row
		if m.End > len(image) {
			return Map{}, false
		}
		xUp, xStep := run(image, x, 2, nx)
		yUp, yStep := run(image, x+2*nx, row, ny)
		if !xUp || !yUp || xStep && yStep {
			return Map{}, false
		}
		m.X, m.Y = raw(x, 2, nx), raw(x+2*nx, row, ny)
		m.Data = Cells{Offset: x + 2*nx + 2, ColStride: 2, RowStride: row, Format: word16}
		m.Name = fmt.Sprintf("Map 0x%06X · %d×%d", o, nx, ny)
	case nz >= 1 && nz <= 8 && word(image, o+6) == 0:
		x := o + 8
		y, z := x+2*nx, x+2*nx+2*ny
		data := z + 2*nz
		m.End = data + 2*nx*ny*nz
		if m.End > len(image) {
			return Map{}, false
		}
		xUp, xStep := run(image, x, 2, nx)
		yUp, yStep := run(image, y, 2, ny)
		zUp, _ := run(image, z, 2, nz)
		if !xUp || !yUp || !zUp || xStep && yStep {
			return Map{}, false
		}
		planes := raw(z, 2, nz)
		m.X, m.Y, m.Z = raw(x, 2, nx), raw(y, 2, ny), &planes
		m.Data = Cells{Offset: data, ColStride: 2, RowStride: 2 * nx, PlaneStride: 2 * nx * ny, Format: word16}
		m.Name = fmt.Sprintf("Map 0x%06X · %d×%d×%d", o, nx, ny, nz)
	default:
		return Map{}, false
	}
	return m, true
}

// Summary describes an image for the tune page.
type Summary struct {
	Calibration string `json:"calibration"`
	Bytes       int    `json:"bytes"`
	SHA256      string `json:"sha256"`
	// Checksums is "ok", "stale" (Finalize will correct them), or "unknown"
	// when the calibration has no checksum profile and cannot be finalized.
	Checksums string `json:"checksums"`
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
	if profile, err := firmware.Lookup(image); err == nil {
		stored, err1 := firmware.Stored(image)
		expected, err2 := firmware.Calculate(image, profile)
		if err1 == nil && err2 == nil {
			s.Checksums = "stale"
			if stored == expected {
				s.Checksums = "ok"
			}
		}
	}
	return s
}

// Finalize returns a copy of an edited image with its ROM checksums corrected,
// ready for the writer's offline checks.
func Finalize(image []byte) ([]byte, error) {
	profile, err := firmware.Lookup(image)
	if err != nil {
		return nil, err
	}
	return firmware.Fix(image, profile)
}
