package tune

import (
	"encoding/binary"
	"fmt"
	"math"
	"slices"

	"github.com/bachajon/YotaFlash/internal/vehicle"
)

// Denso's scalings in these images: temperature is raw*0.625 °C (8 counts per
// 5 °C, the census's float scale descriptors), and a fuel equivalence ratio
// counts 512 as 1.0 (0xE6EC6 in 04B31 adds the enrichment requests to 512).
const (
	celsiusScale    = 0.625
	enrichmentScale = 100.0 / 512 // % per count
)

// A Profile is the definition base for one vehicle's engine calibrations: the
// maps YotaFlash can name in them. Addresses move between calibrations, so a
// definition matches by its axes and resolves to an address per image.
type Profile struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	families    []string // calibration model codes: 89663-04B82 is "04"
	definitions []definition
}

type definition struct {
	name, note, category string
	confidence           string // "candidate" when the meaning is inferred, not traced in code
	x                    []int  // the X axis starts with these breakpoints
	y                    []int  // the Y axis is exactly these
	planes               int    // 0 for a 2D map
	xAxis, yAxis, data   Format // Scale, Add, Digits, Unit and Name to apply
}

var profiles = []Profile{{
	ID: "toyota-tacoma-2gr-fks", Name: "Toyota Tacoma 3.5 L V6 (2GR-FKS)", families: []string{"04"},
	definitions: []definition{{
		// E0657-E0659 of the census: found by this fingerprint in all eleven
		// 2 MiB Tacoma calibrations (04A61, 04A71, 04A72, 04B31, 04B33, 04B42,
		// 04B81, 04B82, 04B83, 04B91, 04C21), three maps each, at 0x22DA6,
		// 0x22E0A and 0x22E6E in 04B31; the 1.5 MiB 04B04 and 04B14 have none.
		// Row 0 of the first falls from 2304 (+450 %) at -30 °C to 0 at 80 °C.
		name: "After-start enrichment", category: "Fuel",
		note: "Fuel added after a start, by coolant temperature. In 04B31 the code (0xC4026) posts the looked-up value " +
			"to the fuel-enrichment requests, and 0xE6EC6 adds those to 512, a fuel equivalence ratio of 1.0: 512 adds 100 %. " +
			"The code picks one of the three maps by two RAM values and keys the rows 0, 1180 and 2359 by a third; " +
			"none is identified yet. The Tacoma XDFs leave it out as emissions-relevant. " +
			"Traced in the 04B31 code and matched in the other calibrations by its axes; not confirmed on a vehicle. " +
			"It is not the idle target: that is the warm base byte table and the coolant curves in the built-in XDFs.",
		x:     []int{-48, -32, -16, 0, 8, 16, 32, 48, 64, 96, 128},
		y:     []int{0, 1180, 2359},
		xAxis: Format{Scale: celsiusScale, Digits: 1, Unit: "°C", Name: "Coolant temperature"},
		yAxis: Format{Scale: 1, Name: "Row key"},
		data:  Format{Scale: enrichmentScale, Digits: 1, Unit: "%", Name: "Enrichment"},
	}},
}}

// Profiles lists the built-in model profiles.
func Profiles() []Profile { return slices.Clone(profiles) }

// ProfileFor returns the profile for an engine calibration such as
// 89663-04B82, or nil when YotaFlash has none for its model.
func ProfileFor(calibration string) *Profile {
	family := vehicle.CalibrationFamily(calibration)
	for i := range profiles {
		if family != "" && slices.Contains(profiles[i].families, family) {
			return &profiles[i]
		}
	}
	return nil
}

func axisValues(image []byte, a Axis) []int {
	values := make([]int, a.Count)
	for i := range values {
		values[i] = word(image, a.Offset+i*a.Stride)
	}
	return values
}

// name applies a profile's definitions; several maps matching one are
// numbered in address order.
func name(image []byte, maps []Map, profile *Profile) {
	if profile == nil {
		return
	}
	apply := func(to *Format, from Format) {
		to.Scale, to.Add, to.Digits, to.Unit, to.Name = from.Scale, from.Add, from.Digits, from.Unit, from.Name
	}
	for _, d := range profile.definitions {
		var matched []*Map
		for i := range maps {
			m := &maps[i]
			planes := 0
			if m.Z != nil {
				planes = m.Z.Count
			}
			x := axisValues(image, m.X)
			if planes != d.planes || len(x) < len(d.x) || !slices.Equal(x[:len(d.x)], d.x) || !slices.Equal(axisValues(image, m.Y), d.y) {
				continue
			}
			matched = append(matched, m)
		}
		for i, m := range matched {
			m.Name = d.name
			if len(matched) > 1 {
				m.Name = fmt.Sprintf("%s %d", d.name, i+1)
			}
			m.Origin, m.Note, m.Category, m.Confidence = OriginProfile, d.note, d.category, d.confidence
			if m.Shift != 0 {
				m.Note += fmt.Sprintf(" Output = cell >> %d.", m.Shift)
			}
			apply(&m.X.Format, d.xAxis)
			apply(&m.Y.Format, d.yAxis)
			apply(&m.Data.Format, d.data)
		}
	}
}

// DemoMaps writes three synthetic maps into an image so the tune page can be
// tried on the virtual ECU: an after-start enrichment map with the Tacoma
// profile's axis fingerprint and made-up values, a 16×12 surface, and an 8×6
// map with two planes. None of the values come from a Toyota calibration.
func DemoMaps(image []byte) {
	if len(image) < 0x21000 {
		return
	}
	at := 0
	put := func(values ...int) {
		for _, v := range values {
			binary.LittleEndian.PutUint16(image[at:], uint16(int16(v)))
			at += 2
		}
	}

	at = 0x20002
	enrichment := profiles[0].definitions[0]
	put(len(enrichment.x), len(enrichment.y), 0)
	put(enrichment.x...)
	base := []int{1920, 1408, 1024, 704, 512, 384, 256, 128, 64, 16, 0} // +375 % falling to 0
	for row, key := range enrichment.y {
		put(key)
		for _, v := range base {
			if row == 2 && v > 0 {
				v += 256 // the third row adds 50 % more
			}
			put(v)
		}
	}

	at = 0x20202 // a smooth hill, for the table and surface views
	const nx, ny = 16, 12
	put(nx, ny, 0)
	for i := range nx {
		put(512 + 512*i)
	}
	for j := range ny {
		put(640 + 512*j)
		for i := range nx {
			ridge := math.Exp(-math.Pow(float64(i-9)/5, 2))
			put(int(math.Round(2000 + 6000*ridge*(0.35+0.65*float64(j)/(ny-1)))))
		}
	}

	at = 0x20800 // two planes
	const px, py = 8, 6
	put(px, py, 2, 0)
	for i := range px {
		put(256 * i)
	}
	for j := range py {
		put(384 + 384*j)
	}
	put(0, 4096)
	for plane := range 2 {
		for j := range py {
			for i := range px {
				put((1000 + 300*i + 500*j) * (5 + plane) / 5)
			}
		}
	}
}
