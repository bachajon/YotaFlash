package tune

import (
	"encoding/binary"
	"fmt"
	"math"
	"slices"

	"github.com/bachajon/YotaFlash/internal/vehicle"
)

// Denso's scalings in these images, read from tables whose values land on
// round numbers: engine speed is raw*0.78125 rpm (64 counts per 50 rpm) and
// temperature is raw*0.625 °C (8 counts per 5 °C).
const (
	rpmScale     = 0.78125
	celsiusScale = 0.625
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
	x                    []int  // the X axis starts with these breakpoints
	y                    []int  // the Y axis is exactly these
	planes               int    // 0 for a 2D map
	xAxis, yAxis, data   Format // Scale, Add, Digits, Unit and Name to apply
}

var profiles = []Profile{{
	ID: "toyota-tacoma-2gr-fks", Name: "Toyota Tacoma 3.5 L V6 (2GR-FKS)", families: []string{"04"},
	definitions: []definition{{
		// Found by this fingerprint in all nine 2 MiB Tacoma calibrations
		// (04A61, 04A71, 04A72, 04B33, 04B42, 04B81, 04B82, 04B91, 04C21),
		// three maps each. Row 0 of the first reads 1800, 1200, 880, 560, 400,
		// 340, 192, 112, 28, 12, 0 rpm from -30 to 80 °C.
		name: "Cold idle-up", category: "Idle",
		note: "Engine speed added to the idle target while the engine is cold, by coolant temperature; it falls to zero once warm. " +
			"The three rows are keyed 0, 1180 and 2359; what the key measures is not known. " +
			"Candidate: located by its structure, with the meaning inferred from the axis and values. Not yet confirmed on a vehicle.",
		x:     []int{-48, -32, -16, 0, 8, 16, 32, 48, 64, 96, 128},
		y:     []int{0, 1180, 2359},
		xAxis: Format{Scale: celsiusScale, Digits: 1, Unit: "°C", Name: "Coolant temperature"},
		yAxis: Format{Scale: 1, Name: "Row key"},
		data:  Format{Scale: rpmScale, Digits: 1, Unit: "rpm", Name: "Idle-up"},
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
			m.Origin, m.Note, m.Category, m.Confidence = OriginProfile, d.note, d.category, "candidate"
			apply(&m.X.Format, d.xAxis)
			apply(&m.Y.Format, d.yAxis)
			apply(&m.Data.Format, d.data)
		}
	}
}

// DemoMaps writes three synthetic maps into an image so the tune page can be
// tried on the virtual ECU: a cold idle-up map with the Tacoma profile's axis
// fingerprint and made-up values, a 16×12 surface, and an 8×6 map with two
// planes. None of the values come from a Toyota calibration.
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
	idle := profiles[0].definitions[0]
	put(len(idle.x), len(idle.y), 0)
	put(idle.x...)
	base := []int{1920, 1408, 1024, 704, 512, 384, 256, 128, 64, 16, 0} // 1500 rpm falling to 0
	for row, key := range idle.y {
		put(key)
		for _, v := range base {
			if row == 2 && v > 0 {
				v += 256 // the third row idles 200 rpm higher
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
