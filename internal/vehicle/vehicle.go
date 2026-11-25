// Package vehicle decodes what a VIN and a Toyota engine calibration say about
// the vehicle, offline: nothing is looked up online.
package vehicle

import (
	"maps"
	"slices"
	"strings"
)

// Info is the decoded vehicle. Fields are empty when unknown.
type Info struct {
	VIN        string `json:"vin,omitempty"`
	Valid      bool   `json:"valid"`          // 17 legal characters with a matching check digit
	CheckDigit bool   `json:"checkDigit"`     // the region uses the North American check digit
	Year       int    `json:"year,omitempty"` // model year
	Make       string `json:"make,omitempty"`
	Model      string `json:"model,omitempty"`
	Generation string `json:"generation,omitempty"` // e.g. "third generation (2016–2023)"
	Country    string `json:"country,omitempty"`    // where it was built
	Image      string `json:"image,omitempty"`      // bundled picture name, e.g. tacoma-2020-2023
}

// Known reports whether anything useful was decoded.
func (i Info) Known() bool { return i.Year != 0 || i.Model != "" || i.Make != "" }

// Decode reads a VIN and an engine calibration (a part number such as
// 89663-04B82 or an ID such as 8966304B8200). Either may be empty.
func Decode(vin, calibration string) Info {
	info := Info{VIN: strings.ToUpper(strings.TrimSpace(vin))}
	if WellFormedVIN(info.VIN) {
		info.CheckDigit = strings.ContainsRune("12345", rune(info.VIN[0])) // North America
		info.Valid = !info.CheckDigit || checkDigit(info.VIN) == info.VIN[8]
		info.Year = ModelYear(info.VIN)
		info.Make, info.Country = manufacturer(info.VIN[:3])
	} else {
		info.VIN = ""
	}
	if model, ok := calibrationModels[CalibrationFamily(calibration)]; ok && (info.Make == "" || info.Make == model.make) {
		// A make that disagrees with the VIN means the model code is not what we think.
		info.Model, info.Make = model.name, model.make
		if model.name == "Corolla" && strings.HasPrefix(info.VIN, "SB1") && info.Year >= 2015 && info.Year <= 2018 {
			model = auris // Corolla and Auris share the code; the UK plant built the Auris
			info.Model = model.name
		}
		for _, g := range model.generations {
			if info.Year >= g.from && info.Year <= g.to {
				info.Generation = g.name
				for _, img := range g.images {
					if info.Year >= img.from && info.Year <= img.to {
						info.Image = img.name
					}
				}
			}
		}
	}
	return info
}

// WellFormedVIN checks the length and alphabet independently of the regional check digit.
func WellFormedVIN(vin string) bool {
	if len(vin) != 17 {
		return false
	}
	for _, c := range vin {
		if !(c >= '0' && c <= '9' || c >= 'A' && c <= 'Z') || c == 'I' || c == 'O' || c == 'Q' {
			return false
		}
	}
	return true
}

// checkDigit is the North American check digit (49 CFR 565) for position 9.
func checkDigit(vin string) byte {
	weights := [17]int{8, 7, 6, 5, 4, 3, 2, 10, 0, 9, 8, 7, 6, 5, 4, 3, 2}
	sum := 0
	for i := 0; i < 17; i++ {
		c := vin[i]
		v := int(c - '0')
		if c >= 'A' {
			// Letters run 1–9 in groups: A–H, J–R (skipping O and Q), S–Z.
			v = [26]int{1, 2, 3, 4, 5, 6, 7, 8, 0, 1, 2, 3, 4, 5, 0, 7, 0, 9, 2, 3, 4, 5, 6, 7, 8, 9}[c-'A']
		}
		sum += v * weights[i]
	}
	if r := sum % 11; r != 10 {
		return byte('0' + r)
	}
	return 'X'
}

// ModelYear reads position 10. Position 7 picks the 30-year cycle for
// light vehicles: a letter means 2010–2039, a digit 1980–2009.
func ModelYear(vin string) int {
	if !WellFormedVIN(vin) {
		return 0
	}
	const codes = "ABCDEFGHJKLMNPRSTVWXY123456789"
	i := strings.IndexByte(codes, vin[9])
	if i < 0 {
		return 0
	}
	if vin[6] >= 'A' && vin[6] <= 'Z' {
		return 2010 + i
	}
	return 1980 + i
}

// toyotaWMIs are the world manufacturer identifiers of Toyota's own plants.
var toyotaWMIs = map[string][2]string{
	"JTD": {"Toyota", "Japan"}, "JTE": {"Toyota", "Japan"}, "JTK": {"Toyota", "Japan"}, "JTL": {"Toyota", "Japan"},
	"JTM": {"Toyota", "Japan"}, "JTN": {"Toyota", "Japan"}, "JT2": {"Toyota", "Japan"}, "JT3": {"Toyota", "Japan"},
	"JTH": {"Lexus", "Japan"}, "JTJ": {"Lexus", "Japan"},
	"4T1": {"Toyota", "United States"}, "4T3": {"Toyota", "United States"}, "4T4": {"Toyota", "United States"},
	"5TD": {"Toyota", "United States"}, "5TF": {"Toyota", "United States"}, "5YF": {"Toyota", "United States"},
	"58A": {"Lexus", "United States"}, "58B": {"Lexus", "United States"},
	"2T1": {"Toyota", "Canada"}, "2T3": {"Toyota", "Canada"}, "2T2": {"Lexus", "Canada"},
	"3TM": {"Toyota", "Mexico"}, "3TY": {"Toyota", "Mexico"},
	"SB1": {"Toyota", "United Kingdom"}, "NMT": {"Toyota", "Turkey"}, "VNK": {"Toyota", "France"},
	"LVG": {"Toyota", "China"}, "LFM": {"Toyota", "China"}, "LTV": {"Toyota", "China"},
	"MR0": {"Toyota", "Thailand"}, "MR1": {"Toyota", "Thailand"}, "MR2": {"Toyota", "Thailand"},
	"AHT": {"Toyota", "South Africa"}, "6T1": {"Toyota", "Australia"},
}

// regions maps the first VIN character (ISO 3780) to a country, where one
// character names one country.
var regions = map[byte]string{
	'1': "United States", '4': "United States", '5': "United States", '2': "Canada", '3': "Mexico",
	'J': "Japan", 'K': "South Korea", 'L': "China", 'W': "Germany", 'Z': "Italy",
}

func manufacturer(wmi string) (make, country string) {
	if m, ok := toyotaWMIs[wmi]; ok {
		return m[0], m[1]
	}
	return "", regions[wmi[0]]
}

type generation struct {
	name     string
	from, to int
	images   []span // pictures, each for the years it shows (a facelift gets its own)
}

type span struct {
	name     string
	from, to int
}

type model struct {
	make, name  string
	generations []generation
}

// calibrationModels maps the model code in a Toyota engine calibration
// (89663-04xxx) to the vehicle and its bundled pictures. Tacoma (04) is
// verified on YotaFlash's calibrations; the others use Toyota's part-number
// model codes for the README's candidate vehicles and are unverified, so
// Decode also requires the VIN's make to agree.
var calibrationModels = map[string]model{
	"04": {"Toyota", "Tacoma", []generation{
		{name: "first generation (1995–2004)", from: 1995, to: 2004},
		{name: "second generation (2005–2015)", from: 2005, to: 2015},
		{name: "third generation (2016–2023)", from: 2016, to: 2023,
			images: []span{{"tacoma-2016-2019", 2016, 2019}, {"tacoma-2020-2023", 2020, 2023}}},
		{name: "fourth generation (2024–)", from: 2024, to: 2100},
	}},
	"0E": {"Toyota", "Highlander", []generation{
		{name: "third generation (2014–2019)", from: 2014, to: 2019, images: []span{{"highlander-2017-2019", 2017, 2019}}},
		{name: "fourth generation (2020–)", from: 2020, to: 2100, images: []span{{"highlander-2020-2023", 2020, 2023}}},
	}},
	"08": {"Toyota", "Sienna", []generation{
		{name: "third generation (2011–2020)", from: 2011, to: 2020,
			images: []span{{"sienna-2017", 2017, 2017}, {"sienna-2018-2020", 2018, 2020}}},
	}},
	"07": {"Toyota", "Avalon", []generation{
		{name: "fourth generation (2013–2018)", from: 2013, to: 2018, images: []span{{"avalon-2016-2018", 2016, 2018}}},
		{name: "fifth generation (2019–2022)", from: 2019, to: 2022, images: []span{{"avalon-2019-2022", 2019, 2022}}},
	}},
	"06": {"Toyota", "Camry", []generation{
		{name: "seventh generation (2012–2017)", from: 2012, to: 2017, images: []span{{"camry-2015-2017", 2015, 2017}}},
		{name: "eighth generation (2018–2024)", from: 2018, to: 2024,
			images: []span{{"camry-2018-2020", 2018, 2020}, {"camry-2021-2024", 2021, 2024}}},
	}},
	"48": {"Lexus", "RX", []generation{
		{name: "fourth generation (2016–2022)", from: 2016, to: 2022,
			images: []span{{"rx-2016-2019", 2016, 2019}, {"rx-2020-2022", 2020, 2022}}},
	}},
	"33": {"Lexus", "ES", []generation{
		{name: "seventh generation (2019–)", from: 2019, to: 2100,
			images: []span{{"es-2019-2021", 2019, 2021}, {"es-2022-2024", 2022, 2024}}},
	}},
	"53": {"Lexus", "IS", []generation{
		{name: "third generation (2014–)", from: 2014, to: 2100,
			images: []span{{"is-2016", 2014, 2016}, {"is-2017-2020", 2017, 2020}, {"is-2021-2023", 2021, 2023}}},
	}},
	"30": {"Lexus", "GS", []generation{
		{name: "fourth generation (2013–2020)", from: 2013, to: 2020, images: []span{{"gs-2016-2020", 2016, 2020}}},
	}},
	"78": {"Lexus", "NX", []generation{
		{name: "first generation (2015–2021)", from: 2015, to: 2021,
			images: []span{{"nx-2015-2017", 2015, 2017}, {"nx-2018-2021", 2018, 2021}}},
	}},
	"24": {"Lexus", "RC", []generation{
		{name: "first generation (2015–)", from: 2015, to: 2100,
			images: []span{{"rc-2015-2018", 2015, 2018}, {"rc-2019-2022", 2019, 2022}}},
	}},
	"02": {"Toyota", "Corolla", []generation{
		{name: "eleventh generation (2013–2018)", from: 2013, to: 2018, images: []span{{"corolla-2015-2018", 2015, 2018}}},
		{name: "twelfth generation (2019–)", from: 2019, to: 2100, images: []span{{"corolla-2019", 2019, 2019}}},
	}},
}

var auris = model{"Toyota", "Auris", []generation{
	{name: "second generation (2012–2018)", from: 2012, to: 2018, images: []span{{"auris-2015-2018", 2015, 2018}}},
}}

// Images lists every bundled picture the decoder can name.
func Images() []string {
	var names []string
	for _, m := range append(slices.Collect(maps.Values(calibrationModels)), auris) {
		for _, g := range m.generations {
			for _, img := range g.images {
				names = append(names, img.name)
			}
		}
	}
	slices.Sort(names)
	return names
}

// CalibrationFamily is the model code of an engine calibration: "04" for
// 89663-04B82 or 8966304B8200.
func CalibrationFamily(calibration string) string {
	c := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(calibration), "-", ""))
	if len(c) < 7 || !strings.HasPrefix(c, "8966") || (c[4] != '1' && c[4] != '3') {
		return ""
	}
	return c[5:7]
}
