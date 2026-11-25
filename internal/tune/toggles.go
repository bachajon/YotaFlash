package tune

import (
	"bytes"
	"crypto/sha256"
	hexenc "encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/bachajon/YotaFlash/internal/firmware"
)

// Calibration toggles are named changes to some of a calibration's tables,
// for the builds each lists. A toggle names its tables by title in the
// build's built-in XDF, so it writes nothing but those tables' axes and
// values. Before it writes, every table is checked: each must hold either its
// stock values or the toggle's, so another build or an edited table is never
// patched.
//
// No calibration byte is in the source. The new values come at run time from
// Toyota's update packages in the cuw folder (Packages). The stock values come
// from the build's own stock package where one carries them, else from SHA-256
// hashes of the stock tables.
//
// There is no toggle for emissions, knock, rev or speed limits, and none for
// the TCM: the gearbox half of T-SB-0092-20 (04070 to 04072) moves its tables
// by 8 bytes, so it is not a change of values at the same addresses.

// Toggle states.
const (
	ToggleStock        = "stock"        // every table holds its stock values
	ToggleApplied      = "applied"      // every table holds the toggle's values
	TogglePartial      = "partial"      // some tables hold the toggle's values and the rest stock
	ToggleIncompatible = "incompatible" // another build, another layout, or a table that holds neither
	ToggleUnavailable  = "unavailable"  // the package with the toggle's values is missing or unreadable
)

// Item states: Unchanged is a table the toggle checks but whose values it
// does not change; Other is a table that holds neither side's values.
const (
	ToggleItemStock     = "stock"
	ToggleItemApplied   = "applied"
	ToggleItemUnchanged = "unchanged"
	ToggleItemOther     = "other"
)

// ToggleState is what a toggle does to one image.
type ToggleState struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Note   string   `json:"note"`
	Builds []string `json:"builds"`
	State  string   `json:"state"`
	Reason string   `json:"reason,omitempty"`
	// Items are the tables the toggle writes, when the image is one of its
	// builds and has the layout of its built-in XDF.
	Items []ToggleItem `json:"items,omitempty"`
}

// ToggleItem is one table of a toggle in the image: the byte runs of its
// stored axes and values, as [offset, length], and their state ("" while the
// toggle is unavailable).
type ToggleItem struct {
	Title string   `json:"title"`
	Runs  [][2]int `json:"runs"`
	State string   `json:"state,omitempty"`
}

// An Edit writes the bytes Hex spells at Offset.
type Edit struct {
	Offset int    `json:"offset"`
	Hex    string `json:"hex"`
}

// A PackageSource returns the decoded image with a calibration ID from one of
// Toyota's update packages, named by its file name in the cuw folder.
type PackageSource func(file, calibration string) ([]byte, error)

// A packageImage is one attachment of an update package.
type packageImage struct{ file, calibration string }

func (p packageImage) String() string { return fmt.Sprintf("%s (%s)", p.calibration, p.file) }

// A toggleSpec is a toggle as defined below.
type toggleSpec struct {
	id, name, note string
	builds         []string // calibration IDs as firmware.Calibration reports them
	// items are the titles the toggle writes, in the target build's built-in
	// XDF and in the patched package's.
	items []string
	// patched is the package image that holds the toggle's values.
	patched packageImage
	// stock is, per build, the stock package whose image holds the build's
	// stock values at the build's own addresses (its built-in XDF is the
	// build's).
	stock map[string]packageImage
	// hashes are, by title, the SHA-256 of each table's stock bytes, for a
	// build with no stock package.
	hashes map[string]string
}

// calibrationID is the form of a Gen-2 calibration ID at 0x100C.
var calibrationID = regexp.MustCompile(`^8966[35]-[0-9A-Z]{5}-[0-9A-Z]?$`)

var (
	tsb0092 = packageImage{"T-0022-20 - 04B33.cuw", "89663-04B33-"}
	tsb0011 = packageImage{"T-0011-21 - 04C21.cuw", "89663-04C21-"}
	tsb0012 = packageImage{"T-0012-21 - 04B82.cuw", "89663-04B82-"}
)

// bank1Lines are the ten records of a shift bank.
var bank1Lines = func() []string {
	var out []string
	for _, line := range []string{"1-2 upshift", "2-3 upshift", "3-4 upshift", "4-5 upshift", "5-6 upshift",
		"2-1 downshift", "3-2 downshift", "4-3 downshift", "5-4 downshift", "6-5 downshift"} {
		out = append(out, "Bank 1 ECT PWR: "+line)
	}
	return out
}()

var toggleSpecs = []toggleSpec{{
	id:   "tsb-0092-20",
	name: "Toyota T-SB-0092-20 drivability values",
	note: "The engine tables Toyota's 2019 drivability update changes from 04B31 to 04B33 (CUW T-0022-20): the six " +
		"normal-mode pedal response curves, the 5-6 upshift of shift banks 0, 2, 8 and 9 (light-pedal 5-6 from 2050 " +
		"to 2185 output rpm) and six lift-off coast 5-6 structures. Same code and table addresses in both builds, so " +
		"the 265 table bytes are the whole calibration change; the image keeps its 04B31 ID and version stamp, and " +
		"Save BIN corrects the checksums. The gearbox half of the update (04070 to 04072) moves its tables by 8 " +
		"bytes and is not a toggle: flash Toyota's 04072 image for it.",
	builds: []string{"89663-04B31-"},
	items: []string{
		"Pedal response B normal: 1st",
		"Pedal response B normal: 2nd",
		"Pedal response B normal: 3rd",
		"Pedal response B normal: 4th",
		"Pedal response B normal: 5th",
		"Pedal response B normal: 6th",
		"Bank 0 normal D: 5-6 upshift",
		"Bank 2 cold/degraded: 5-6 upshift",
		"Bank 8 [dormant]: 5-6 upshift",
		"Bank 9 hot ATF: 5-6 upshift",
		"Coast limit default thresholds: 5-6 boundary",
		"Coast limit code-4 thresholds: 5-6 boundary",
		"Coast limit bank-2 thresholds: 5-6 boundary",
		"Coast limit code-4 gate: 5-6 boundary",
		"Coast upshift floor (codes 2-5): 5-6",
		"Coast upshift floor codes 0-1 [dormant]: 5-6",
	},
	patched: tsb0092,
	// SHA-256 of each table's stored axes and values in the stock 04B31 image
	// (89663-04B31-, SHA-256 f82520d4…6df59f), checked by TestTogglesOnStockImages.
	hashes: map[string]string{
		"Pedal response B normal: 1st":                 "a202325c6596c64c148e95830654dd99bc686ad877e9a5a062605bb49e73632e",
		"Pedal response B normal: 2nd":                 "a202325c6596c64c148e95830654dd99bc686ad877e9a5a062605bb49e73632e",
		"Pedal response B normal: 3rd":                 "e1f4aed57bc5a2148b010586fdcfd2ba0dd3dd062e1152a87bc88ab8926ee59a",
		"Pedal response B normal: 4th":                 "57bce40f0f25400e034225b7a18387eb85679ebad5e261eb3850d9355c46827a",
		"Pedal response B normal: 5th":                 "57bce40f0f25400e034225b7a18387eb85679ebad5e261eb3850d9355c46827a",
		"Pedal response B normal: 6th":                 "57bce40f0f25400e034225b7a18387eb85679ebad5e261eb3850d9355c46827a",
		"Bank 0 normal D: 5-6 upshift":                 "b857f2b37f4df5efd8d3dae8cc56d599491b0ba672090002a4371676f7c1d47c",
		"Bank 2 cold/degraded: 5-6 upshift":            "b857f2b37f4df5efd8d3dae8cc56d599491b0ba672090002a4371676f7c1d47c",
		"Bank 8 [dormant]: 5-6 upshift":                "b857f2b37f4df5efd8d3dae8cc56d599491b0ba672090002a4371676f7c1d47c",
		"Bank 9 hot ATF: 5-6 upshift":                  "b857f2b37f4df5efd8d3dae8cc56d599491b0ba672090002a4371676f7c1d47c",
		"Coast limit default thresholds: 5-6 boundary": "c07606c37112f4451e648b4adfc0806c7e6f0be76858a5b6b3f2c221a8296c22",
		"Coast limit code-4 thresholds: 5-6 boundary":  "e1102d6c6872f88fd54ca38f202ad561949c45b00817c122afbeccca52e68d44",
		"Coast limit bank-2 thresholds: 5-6 boundary":  "c07606c37112f4451e648b4adfc0806c7e6f0be76858a5b6b3f2c221a8296c22",
		"Coast limit code-4 gate: 5-6 boundary":        "e1102d6c6872f88fd54ca38f202ad561949c45b00817c122afbeccca52e68d44",
		"Coast upshift floor (codes 2-5): 5-6":         "18f24dfb316c354a1fde25bf720130bfef9f0d3c4df8841ae654321898fa77e9",
		"Coast upshift floor codes 0-1 [dormant]: 5-6": "18f24dfb316c354a1fde25bf720130bfef9f0d3c4df8841ae654321898fa77e9",
	},
}, {
	id:   "pwr-2021",
	name: "Toyota 2021 gear-holding ECT PWR schedule",
	note: "Shift bank 1 from the 2021 engine calibration 04C21 (CUW T-0011-21), Toyota's own gear-holding revision. " +
		"At light pedal it moves the 3-4 upshift from 1525 to 1670 output rpm (held to 13.5 % demand instead of 10 %), " +
		"the 4-5 upshift from 2300 to 2485 and 2700, and the 4-3, 5-4 and 6-5 downshifts from 720, 1100 and 1600 to " +
		"1370, 2185 and 2700 output rpm (about 30, 49 and 60 mph), so the truck holds a lower gear longer. The other " +
		"five lines do not change. Bank 1 is selected only in ECT PWR mode, while the engine is warm, outside cruise " +
		"control, outside 4L and with ATF below 130 °C: the cold, cruise, hot-ATF and 4L banks override it, every " +
		"key-on starts in normal mode, and normal driving is unchanged. The stock lines are the same in 04B31, 04B33, " +
		"04B81, 04B82 and 04B83 and come from 04B33 (T-0022-20) or 04B82 (T-0012-21).",
	builds:  []string{"89663-04B31-", "89663-04B33-", "89663-04B81-", "89663-04B82-", "89663-04B83-"},
	items:   bank1Lines,
	patched: tsb0011,
	stock: map[string]packageImage{
		"89663-04B31-": tsb0092, "89663-04B33-": tsb0092,
		"89663-04B81-": tsb0012, "89663-04B82-": tsb0012, "89663-04B83-": tsb0012,
	},
}}

// footprint is the byte runs of an item's stored numbers (its axes and
// cells), merged and in address order.
func footprint(m Map) [][2]int {
	var spans [][2]int
	add := func(offset, size int) { spans = append(spans, [2]int{offset, offset + size}) }
	for _, a := range []*Axis{&m.X, &m.Y, m.Z} {
		if a != nil && a.Labels == nil {
			for i := range a.Count {
				add(a.Offset+i*a.Stride, a.Bits/8)
			}
		}
	}
	planes := 1
	if m.Z != nil {
		planes = m.Z.Count
	}
	d := m.Data
	for k := range planes {
		for r := range m.Y.Count {
			for c := range m.X.Count {
				add(d.Offset+k*d.PlaneStride+r*d.RowStride+c*d.ColStride, d.Bits/8)
			}
		}
	}
	slices.SortFunc(spans, func(a, b [2]int) int { return a[0] - b[0] })
	var runs [][2]int // [offset, length]
	for _, s := range spans {
		if n := len(runs); n > 0 && s[0] <= runs[n-1][0]+runs[n-1][1] {
			runs[n-1][1] = max(runs[n-1][1], s[1]-runs[n-1][0])
			continue
		}
		runs = append(runs, [2]int{s[0], s[1] - s[0]})
	}
	return runs
}

// gather reads an item's runs out of an image, end to end.
func gather(image []byte, runs [][2]int) []byte {
	var out []byte
	for _, r := range runs {
		out = append(out, image[r[0]:r[0]+r[1]]...)
	}
	return out
}

// sameShape reports whether two footprints hold the same number of bytes in
// runs of the same lengths.
func sameShape(a, b [][2]int) bool {
	return slices.EqualFunc(a, b, func(x, y [2]int) bool { return x[1] == y[1] })
}

// itemsByTitle finds each title once among a built-in XDF's items.
func itemsByTitle(b *Builtin, titles []string) (map[string]Map, error) {
	d, err := b.parsed()
	if err != nil {
		return nil, err
	}
	out := map[string]Map{}
	for _, title := range titles {
		n := 0
		for _, m := range d.Maps {
			if m.Name == title {
				out[title] = m
				n++
			}
		}
		if n != 1 {
			return nil, fmt.Errorf("%s has %d items titled %q", b.File(), n, title)
		}
	}
	return out, nil
}

// A toggleTable is one table of a resolved toggle: its runs in the target
// image and in the patched package's image.
type toggleTable struct {
	title         string
	runs, patched [][2]int
}

// resolve finds the toggle's tables in a build's built-in XDF and in the
// patched package's.
func (s toggleSpec) resolve(target *Builtin) ([]toggleTable, error) {
	source := BuiltinFor(s.patched.calibration)
	if source == nil {
		return nil, fmt.Errorf("no built-in XDF for %s", s.patched.calibration)
	}
	mine, err := itemsByTitle(target, s.items)
	if err != nil {
		return nil, err
	}
	theirs, err := itemsByTitle(source, s.items)
	if err != nil {
		return nil, err
	}
	tables := make([]toggleTable, len(s.items))
	for i, title := range s.items {
		t := toggleTable{title: title, runs: footprint(mine[title]), patched: footprint(theirs[title])}
		if !sameShape(t.runs, t.patched) {
			return nil, fmt.Errorf("%q has a different layout in %s and %s", title, target.File(), source.File())
		}
		tables[i] = t
	}
	return tables, nil
}

// packageImageFrom reads a package image and checks its calibration and its
// layout against its built-in XDF.
func packageImageFrom(src PackageSource, p packageImage) ([]byte, error) {
	image, err := src(p.file, p.calibration)
	if err != nil {
		return nil, err
	}
	if got := firmware.Calibration(image); got != p.calibration {
		return nil, fmt.Errorf("%s holds %q, not %s", p.file, got, p.calibration)
	}
	b := BuiltinFor(p.calibration)
	if b == nil {
		return nil, fmt.Errorf("no built-in XDF for %s", p.calibration)
	}
	if err := b.Check(image); err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	return image, nil
}

// toggleSides are a resolved toggle's tables with both sides' bytes, end to
// end in the order of each table's runs. stock is nil for a table checked by
// hash.
type toggleSides struct {
	tables          []toggleTable
	stock, patched  [][]byte
	hashes          []string
	packagesMissing error // the patched or stock package could not be read
}

// prepare checks an image against the toggle and reads the package sides. A
// state is returned when the toggle stops there: another build or layout.
func (s toggleSpec) prepare(image []byte, src PackageSource) (ToggleState, *toggleSides) {
	st := ToggleState{ID: s.id, Name: s.name, Note: s.note, Builds: slices.Clone(s.builds), State: ToggleIncompatible}
	calibration := firmware.Calibration(image)
	if !slices.Contains(s.builds, calibration) {
		builds := make([]string, len(s.builds))
		for i, b := range s.builds {
			builds[i] = strings.TrimSuffix(b, "-")
		}
		this := "this one has no calibration ID"
		if calibrationID.MatchString(calibration) {
			this = "this one is " + strings.TrimSuffix(calibration, "-")
		}
		st.Reason = fmt.Sprintf("for %s images; %s", strings.Join(builds, ", "), this)
		return st, nil
	}
	target := BuiltinFor(calibration)
	if target == nil {
		st.Reason = "no built-in XDF for " + calibration
		return st, nil
	}
	if err := target.Check(image); err != nil {
		st.Reason = "the image does not have the layout of its built-in XDF: " + err.Error()
		return st, nil
	}
	tables, err := s.resolve(target)
	if err != nil {
		st.State, st.Reason = ToggleUnavailable, err.Error()
		return st, nil
	}
	sides := &toggleSides{tables: tables, stock: make([][]byte, len(tables)), patched: make([][]byte, len(tables)), hashes: make([]string, len(tables))}
	for i, t := range tables {
		st.Items = append(st.Items, ToggleItem{Title: t.title, Runs: t.runs})
		sides.hashes[i] = s.hashes[t.title]
	}
	patched, err := packageImageFrom(src, s.patched)
	if err != nil {
		sides.packagesMissing = err
		return st, sides
	}
	for i, t := range tables {
		sides.patched[i] = gather(patched, t.patched)
	}
	if p, ok := s.stock[calibration]; ok {
		if BuiltinFor(p.calibration) != target {
			sides.packagesMissing = fmt.Errorf("%s does not share the built-in XDF of %s", p, calibration)
			return st, sides
		}
		stock, err := packageImageFrom(src, p)
		if err != nil {
			sides.packagesMissing = err
			return st, sides
		}
		for i, t := range tables {
			sides.stock[i] = gather(stock, t.runs)
		}
	}
	return st, sides
}

// isStock reports whether a table's bytes are its stock values.
func (s *toggleSides) isStock(i int, now []byte) bool {
	if s.stock[i] != nil {
		return bytes.Equal(now, s.stock[i])
	}
	sum := sha256.Sum256(now)
	return s.hashes[i] != "" && hexenc.EncodeToString(sum[:]) == s.hashes[i]
}

// evaluate gives a toggle's state on an image, and its sides when the image
// is one the toggle can be applied to or reverted on.
func (s toggleSpec) evaluate(image []byte, src PackageSource) (ToggleState, *toggleSides) {
	st, sides := s.prepare(image, src)
	if sides == nil {
		return st, nil
	}
	if sides.packagesMissing != nil {
		st.State, st.Reason = ToggleUnavailable, sides.packagesMissing.Error()
		return st, sides
	}
	var stock, applied, other []string
	for i, t := range sides.tables {
		now := gather(image, t.runs)
		isStock, isApplied := sides.isStock(i, now), bytes.Equal(now, sides.patched[i])
		state := ToggleItemOther
		switch {
		case isStock && isApplied:
			state = ToggleItemUnchanged
		case isStock:
			state = ToggleItemStock
			stock = append(stock, t.title)
		case isApplied:
			state = ToggleItemApplied
			applied = append(applied, t.title)
		default:
			other = append(other, t.title)
		}
		st.Items[i].State = state
	}
	switch {
	case len(other) > 0:
		st.State, st.Reason = ToggleIncompatible, fmt.Sprintf("%s %s neither the stock values nor the toggle's", list(other), plural(len(other), "holds", "hold"))
	case len(applied) == 0:
		st.State = ToggleStock
	case len(stock) == 0:
		st.State = ToggleApplied
	default:
		st.State, st.Reason = TogglePartial, fmt.Sprintf("%d of %d tables hold the toggle's values; %s %s stock", len(applied), len(applied)+len(stock), list(stock), plural(len(stock), "is", "are"))
	}
	return st, sides
}

// list names up to three titles.
func list(titles []string) string {
	quoted := make([]string, 0, 3)
	for _, t := range titles[:min(3, len(titles))] {
		quoted = append(quoted, fmt.Sprintf("%q", t))
	}
	out := strings.Join(quoted, ", ")
	if len(titles) > 3 {
		out += fmt.Sprintf(" and %d more", len(titles)-3)
	}
	return out
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// edits writes want over the runs, emitting only the byte runs that differ
// from the image.
func edits(image []byte, runs [][2]int, want []byte) []Edit {
	var out []Edit
	at := 0
	for _, r := range runs {
		for i := 0; i < r[1]; {
			if image[r[0]+i] == want[at+i] {
				i++
				continue
			}
			j := i
			for j < r[1] && image[r[0]+j] != want[at+j] {
				j++
			}
			out = append(out, Edit{Offset: r[0] + i, Hex: hexenc.EncodeToString(want[at+i : at+j])})
			i = j
		}
		at += r[1]
	}
	return out
}

func findToggle(specs []toggleSpec, id string) (toggleSpec, bool) {
	for _, s := range specs {
		if s.id == id {
			return s, true
		}
	}
	return toggleSpec{}, false
}

// ErrNoToggle is the error for an ID no toggle has.
var ErrNoToggle = errors.New("no toggle has that ID")

// A ToggleRefused error says why a toggle cannot be applied to an image.
type ToggleRefused struct{ State ToggleState }

func (e ToggleRefused) Error() string {
	return fmt.Sprintf("%s is %s on this image: %s", e.State.Name, e.State.State, e.State.Reason)
}

func toggles(specs []toggleSpec, image []byte, src PackageSource) []ToggleState {
	out := make([]ToggleState, len(specs))
	for i, s := range specs {
		out[i], _ = s.evaluate(image, src)
	}
	return out
}

func applyToggle(specs []toggleSpec, image []byte, id string, src PackageSource) ([]Edit, ToggleState, error) {
	s, ok := findToggle(specs, id)
	if !ok {
		return nil, ToggleState{}, ErrNoToggle
	}
	st, sides := s.evaluate(image, src)
	if st.State != ToggleStock && st.State != TogglePartial && st.State != ToggleApplied {
		return nil, st, ToggleRefused{st}
	}
	after := bytes.Clone(image)
	var out []Edit
	for i, t := range sides.tables {
		for _, e := range edits(image, t.runs, sides.patched[i]) {
			out = append(out, e)
			b, _ := hexenc.DecodeString(e.Hex)
			copy(after[e.Offset:], b)
		}
	}
	st, _ = s.evaluate(after, src)
	return out, st, nil
}

func revertToggle(specs []toggleSpec, opened []byte, id string, src PackageSource) ([]Edit, ToggleState, error) {
	s, ok := findToggle(specs, id)
	if !ok {
		return nil, ToggleState{}, ErrNoToggle
	}
	st, sides := s.evaluate(opened, src)
	if sides == nil {
		return nil, st, ToggleRefused{st}
	}
	var out []Edit
	for _, t := range sides.tables {
		for _, r := range t.runs {
			out = append(out, Edit{Offset: r[0], Hex: hexenc.EncodeToString(opened[r[0] : r[0]+r[1]])})
		}
	}
	return out, st, nil
}

// Toggles reports every toggle's state on an image, with the package images
// from Packages.
func Toggles(image []byte) []ToggleState { return toggles(toggleSpecs, image, Packages) }

// ApplyToggle returns the edits that give an image the toggle's values, and
// the toggle's state after them. It refuses (ToggleRefused) an image that is
// not one of the toggle's builds, lacks its layout, has a table that holds
// neither side's values, or whose package is missing.
func ApplyToggle(image []byte, id string) ([]Edit, ToggleState, error) {
	return applyToggle(toggleSpecs, image, id, Packages)
}

// RevertToggle returns the edits that put the opened image's own bytes back
// in the toggle's tables, and the toggle's state on the opened image, which
// the tables hold once the edits are made. It needs no package, only an image
// of one of the toggle's builds with its layout.
func RevertToggle(opened []byte, id string) ([]Edit, ToggleState, error) {
	return revertToggle(toggleSpecs, opened, id, Packages)
}

// ---- update packages ------------------------------------------------------------

// The cuw folder holds Toyota's update packages, as the repository ships them.
const cuwFolder = "cuw"

// cuwDirs lists where Packages looks: YOTAFLASH_CUW_DIR alone when it is set,
// else cuw in the working directory, then cuw next to the executable.
func cuwDirs() []string {
	if dir := os.Getenv("YOTAFLASH_CUW_DIR"); dir != "" {
		return []string{dir}
	}
	dirs := []string{cuwFolder}
	if abs, err := filepath.Abs(cuwFolder); err == nil {
		dirs[0] = abs
	}
	if exe, err := os.Executable(); err == nil {
		dirs = append(dirs, filepath.Join(filepath.Dir(exe), cuwFolder))
	}
	return dirs
}

type decodedPackage struct {
	size    int64
	modTime int64
	images  []firmware.Image
}

var (
	packageMu    sync.Mutex
	packageCache = map[string]decodedPackage{}
)

// Packages finds an update package in the first cuw folder that has it,
// decodes it once (again if the file changes), and returns the image with the
// calibration ID.
func Packages(file, calibration string) ([]byte, error) {
	if file != filepath.Base(file) || !strings.HasSuffix(file, ".cuw") {
		return nil, fmt.Errorf("%q is not a package file name", file)
	}
	dirs := cuwDirs()
	var path string
	var info os.FileInfo
	for _, dir := range dirs {
		if i, err := os.Stat(filepath.Join(dir, file)); err == nil && i.Mode().IsRegular() {
			path, info = filepath.Join(dir, file), i
			break
		}
	}
	if path == "" {
		where := "YOTAFLASH_CUW_DIR " + dirs[0]
		if os.Getenv("YOTAFLASH_CUW_DIR") == "" {
			where = strings.Join(dirs, " or ") + " (set YOTAFLASH_CUW_DIR to the folder of Toyota's update packages)"
		}
		return nil, fmt.Errorf("%s is not in %s", file, where)
	}
	packageMu.Lock()
	defer packageMu.Unlock()
	cached, ok := packageCache[path]
	if !ok || cached.size != info.Size() || cached.modTime != info.ModTime().UnixNano() {
		images, err := firmware.LoadImages(path)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		cached = decodedPackage{size: info.Size(), modTime: info.ModTime().UnixNano(), images: images}
		packageCache[path] = cached
	}
	for _, image := range cached.images {
		if image.Calibration == calibration {
			return image.Data, nil
		}
	}
	return nil, fmt.Errorf("%s has no %s image", file, calibration)
}
