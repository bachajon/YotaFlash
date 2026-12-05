package tune

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A Family folds related items of a definition into one list entry with
// named selectors, such as a shift bank and a shift line. Its members stay
// ordinary items, so edits, undo, Save and XDF downloads see no difference:
// a member is picked by its value on each dimension, and the members need not
// share a byte stride. Not every combination needs a member (the gear-hold
// lock-up set has no 6th gear).
type Family struct {
	ID   string      `json:"id"`
	Name string      `json:"name"`
	Note string      `json:"note"`
	Dims []FamilyDim `json:"dims"`
	// Members are in the definition's order.
	Members []FamilyMember `json:"members"`
	// Overlay lists the dimensions an overlay plot varies: it draws the
	// members that share the shown member's values on the other dimensions,
	// such as the ten lines of one shift bank.
	Overlay []int `json:"overlay,omitempty"`
}

// FamilyDim is one selector: its options in the order the definition first
// uses them.
type FamilyDim struct {
	Name    string   `json:"name"`
	Options []string `json:"options"`
}

// FamilyMember is one item of a family: its ID in the definition and the
// option it takes on each dimension. Group and Dashed style its line in an
// overlay: an upshift and the downshift between the same two gears share a
// group, and the downshift is dashed.
type FamilyMember struct {
	ID     string `json:"id"`
	Values []int  `json:"values"`
	Group  int    `json:"group"`
	Dashed bool   `json:"dashed,omitempty"`
}

// A familySpec finds a family by item titles: the pattern's capture groups
// are its dimensions, in order.
type familySpec struct {
	id, name, note string
	pattern        *regexp.Regexp
	dims           []string
	overlay        []int
	// style gives an overlay line's color group and dash from the member's
	// options and their indexes.
	style func(options []string, values []int) (group int, dashed bool)
}

// shiftStyle pairs 1-2 with 2-1 and 5-6 with 6-5, and dashes the downshifts.
func shiftStyle(options []string, _ []int) (int, bool) {
	line := options[1] // "5-6 upshift"
	return int(max(line[0], line[2]) - '2'), strings.HasSuffix(line, "downshift")
}

// gearStyle groups by the gear option and dashes an OFF line; onOff < 0 has none.
func gearStyle(gear, onOff int) func([]string, []int) (int, bool) {
	return func(options []string, values []int) (int, bool) {
		return values[gear], onOff >= 0 && options[onOff] == "OFF"
	}
}

// The families of the bundled engine XDFs, by their titles. Each XDF resolves
// some of them; TestFamiliesResolveInEveryEngineXDF checks every family
// against every engine file. Items that fit none stay in the flat list.
var familySpecs = []familySpec{{
	id: "shift-banks", name: "Shift banks",
	note: "Each bank holds ten shift lines: five upshifts (1-2 to 5-6) and five downshifts (2-1 to 6-5), " +
		"output-shaft rpm against shift demand. Pick a bank and a line; Overlay plots the bank's ten lines together.",
	pattern: regexp.MustCompile(`^(Bank \d [^:]+|Override 0x[0-9A-F]+ \[dormant\]): (\d-\d (?:upshift|downshift))$`),
	dims:    []string{"Bank", "Shift line"}, overlay: []int{1}, style: shiftStyle,
}, {
	id: "lockup-full", name: "Lock-up full (schedule 2)",
	note:    "Full lock-up ON and OFF lines per set and gear. The gear-hold set has no 6th gear. Overlay plots the set's lines together.",
	pattern: regexp.MustCompile(`^Lock-up full \(sched 2\) ([^:]+): (\d(?:st|nd|rd|th)) (ON|OFF)$`),
	dims:    []string{"Set", "Gear", "Switch"}, overlay: []int{1, 2}, style: gearStyle(1, 2),
}, {
	id: "lockup-flex", name: "Lock-up flex (schedule 1)",
	note:    "Flex-slip lock-up ON and OFF lines per set and gear. The S-limit set has no 6th gear. Overlay plots the set's lines together.",
	pattern: regexp.MustCompile(`^Lock-up flex \(sched 1\) ([^:]+): (\d(?:st|nd|rd|th)) (ON|OFF)$`),
	dims:    []string{"Set", "Gear", "Switch"}, overlay: []int{1, 2}, style: gearStyle(1, 2),
}, {
	id: "torque-maps", name: "Torque maps",
	note:    "Engine torque request per gear: map A with the converter locked, map B with it open.",
	pattern: regexp.MustCompile(`^Torque map (\d(?:st|nd|rd|th)) ([AB] \((?:lock-up engaged|converter open)\))$`),
	dims:    []string{"Gear", "Map"},
}, {
	id: "torque-maps-mt", name: "Torque maps",
	note:    "Engine torque request per gear.",
	pattern: regexp.MustCompile(`^Torque map (\d(?:st|nd|rd|th)) gear$`),
	dims:    []string{"Gear"},
}, {
	id: "pedal-response", name: "Pedal response",
	note:    "Pedal to shaped demand per gear: table B in normal mode, table A in ECT PWR. Overlay plots the table's gears together.",
	pattern: regexp.MustCompile(`^Pedal response (B normal|A ECT PWR): (R|N-P|\d(?:st|nd|rd|th))$`),
	dims:    []string{"Table", "Gear"}, overlay: []int{1}, style: gearStyle(1, -1),
}, {
	id: "pedal-curves", name: "Pedal curves",
	note:    "Pedal curve per gear. Overlay plots the six gears together.",
	pattern: regexp.MustCompile(`^Pedal curve: (\d(?:st|nd|rd|th)) gear$`),
	dims:    []string{"Gear"}, overlay: []int{0}, style: gearStyle(0, -1),
}, {
	id: "cruise-hold", name: "Cruise upshift hold",
	note:    "Cruise upshift hold time per current gear (1st to 5th). Overlay plots the five gears together.",
	pattern: regexp.MustCompile(`^Cruise upshift hold time vs drive-force margin: (\d(?:st|nd|rd|th)) gear$`),
	dims:    []string{"Gear"}, overlay: []int{0}, style: gearStyle(0, -1),
}, {
	id: "spark-mbt", name: "Spark MBT (best-torque advance)",
	note:    "Best-torque spark advance, one plane per AFR.",
	pattern: regexp.MustCompile(`^Spark MBT \(best-torque advance\), (AFR [0-9.]+) plane$`),
	dims:    []string{"AFR plane"},
}, {
	id: "knock-limit", name: "Knock-limit spark",
	note:    "Knock-limited spark advance: two pairs of maps A and B.",
	pattern: regexp.MustCompile(`^Knock-limit spark, (pair \d) (map [AB])$`),
	dims:    []string{"Pair", "Map"},
}, {
	id: "knock-event", name: "Knock-event spark change",
	note:    "Spark change on a knock event, one set per RPM and load class (see Knock-event set by RPM and load class).",
	pattern: regexp.MustCompile(`^Knock-event spark change, (set \d)$`),
	dims:    []string{"Set"},
}}

// capital writes an option as a dropdown shows it: "pair 1" as "Pair 1".
func capital(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(r)) + s[n:]
}

// Families folds a definition's tables into the families their titles name.
// A family needs at least two members and one table per combination of its
// options; one that repeats a combination is left out. An item belongs to at
// most one family, the first that takes it.
func Families(d Definition) []Family {
	taken := map[string]bool{}
	var out []Family
	for _, spec := range familySpecs {
		f := Family{ID: spec.id, Name: spec.name, Note: spec.note, Overlay: spec.overlay}
		for _, name := range spec.dims {
			f.Dims = append(f.Dims, FamilyDim{Name: name})
		}
		seen := map[string]bool{}
		unique := true
		for _, m := range d.Maps {
			match := spec.pattern.FindStringSubmatch(m.Name)
			if m.Kind != KindTable || match == nil || taken[m.ID] {
				continue
			}
			options := make([]string, len(spec.dims))
			member := FamilyMember{ID: m.ID, Values: make([]int, len(spec.dims))}
			for i := range spec.dims {
				options[i] = capital(match[i+1])
				at := slices.Index(f.Dims[i].Options, options[i])
				if at < 0 {
					at = len(f.Dims[i].Options)
					f.Dims[i].Options = append(f.Dims[i].Options, options[i])
				}
				member.Values[i] = at
			}
			key := strings.Join(options, "\x00")
			unique = unique && !seen[key]
			seen[key] = true
			if spec.style != nil {
				member.Group, member.Dashed = spec.style(options, member.Values)
			}
			f.Members = append(f.Members, member)
		}
		if len(f.Members) < 2 || !unique {
			continue
		}
		for _, m := range f.Members {
			taken[m.ID] = true
		}
		out = append(out, f)
	}
	return out
}
