package tune

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// The families each kind of engine XDF resolves, with their option counts.
var (
	automaticFamilies = map[string][]int{
		"shift-banks":    {11, 10},
		"lockup-full":    {5, 5, 2},
		"lockup-flex":    {3, 6, 2},
		"torque-maps":    {5, 2},
		"pedal-response": {2, 8},
		"spark-mbt":      {2},
		"knock-limit":    {2, 2},
		"knock-event":    {3},
	}
	manualFamilies = map[string][]int{
		"torque-maps-mt": {5},
		"pedal-curves":   {6},
		"spark-mbt":      {2},
		"knock-limit":    {2, 2},
		"knock-event":    {3},
	}
	// The combinations no table fills: the gear-hold and S-limit sets have no 6th gear.
	familyGaps = map[string][]string{
		"lockup-full": {"Gear-hold · 6th · ON", "Gear-hold · 6th · OFF"},
		"lockup-flex": {"S-limit · 6th · ON", "S-limit · 6th · OFF"},
	}
)

// TestFamiliesResolveInEveryEngineXDF folds every bundled engine XDF: each
// family it should have resolves completely, no item lands in two, every item
// a family's titles match is in it, and an overlay draws only curves. The TCM
// files have none.
func TestFamiliesResolveInEveryEngineXDF(t *testing.T) {
	for _, b := range Builtins() {
		d, err := b.Definition()
		if err != nil {
			t.Fatal(err)
		}
		families := Families(d)
		byID := map[string]*Map{}
		for i := range d.Maps {
			byID[d.Maps[i].ID] = &d.Maps[i]
		}
		var want map[string][]int
		switch {
		case strings.HasPrefix(b.File(), "89665-"):
			if len(families) != 0 {
				t.Errorf("%s: %d families", b.File(), len(families))
			}
			continue
		case len(d.Maps) < 100:
			want = manualFamilies
		default:
			want = map[string][]int{}
			for id, dims := range automaticFamilies {
				want[id] = dims
			}
			// The 2020 and 2021 builds look the cruise upshift hold up per gear.
			if slices.Contains([]string{"89663-04B81-04B82-04B83.xdf", "89663-04C21.xdf"}, b.File()) {
				want["cruise-hold"] = []int{5}
			}
		}
		var got []string
		taken := map[string]string{}
		for _, f := range families {
			got = append(got, f.ID)
			counts := make([]int, len(f.Dims))
			product := 1
			for i, dim := range f.Dims {
				counts[i] = len(dim.Options)
				product *= len(dim.Options)
			}
			if !slices.Equal(counts, want[f.ID]) {
				t.Errorf("%s: %s has options %v, want %v", b.File(), f.ID, counts, want[f.ID])
			}
			filled := map[string]bool{}
			for _, member := range f.Members {
				if other, ok := taken[member.ID]; ok {
					t.Errorf("%s: %s is in %s and %s", b.File(), byID[member.ID].Name, other, f.ID)
				}
				taken[member.ID] = f.ID
				var key []string
				for i, v := range member.Values {
					key = append(key, f.Dims[i].Options[v])
				}
				filled[strings.Join(key, " · ")] = true
			}
			var gaps []string
			var walk func(prefix []string, dim int)
			walk = func(prefix []string, dim int) {
				if dim == len(f.Dims) {
					if key := strings.Join(prefix, " · "); !filled[key] {
						gaps = append(gaps, key)
					}
					return
				}
				for _, option := range f.Dims[dim].Options {
					walk(append(slices.Clone(prefix), option), dim+1)
				}
			}
			walk(nil, 0)
			if !slices.Equal(gaps, familyGaps[f.ID]) || len(f.Members)+len(gaps) != product {
				t.Errorf("%s: %s has %d members and lacks %q", b.File(), f.ID, len(f.Members), gaps)
			}
			// Every table whose title the family's pattern matches is a member.
			spec := familySpecs[slices.IndexFunc(familySpecs, func(s familySpec) bool { return s.id == f.ID })]
			matched := 0
			for _, m := range d.Maps {
				if spec.pattern.MatchString(m.Name) {
					matched++
				}
			}
			if matched != len(f.Members) {
				t.Errorf("%s: %s takes %d of the %d items its titles match", b.File(), f.ID, len(f.Members), matched)
			}
			for _, member := range f.Members {
				m := byID[member.ID]
				if len(f.Overlay) > 0 && (m.Kind != KindTable || m.Y.Count != 1 || m.Z != nil) {
					t.Errorf("%s: %s overlays %s, which is not a curve", b.File(), f.ID, m.Name)
				}
			}
		}
		var ids []string
		for id := range want {
			ids = append(ids, id)
		}
		slices.Sort(got)
		slices.Sort(ids)
		if !slices.Equal(got, ids) {
			t.Errorf("%s: families %v, want %v", b.File(), got, ids)
		}
		t.Logf("%s: %d of %d items in %d families", b.File(), len(taken), len(d.Maps), len(families))
	}
}

func TestFamilyRules(t *testing.T) {
	table := func(id, name string) Map {
		return Map{ID: id, Kind: KindTable, Name: name, X: Axis{Count: 12}, Y: Axis{Count: 1}}
	}
	d := Definition{Maps: []Map{
		table("a", "Bank 0 normal D: 1-2 upshift"),
		table("b", "Bank 0 normal D: 2-1 downshift"),
		table("c", "Bank 1 ECT PWR: 6-5 downshift"),
		table("d", "Bank 1 ECT PWR: 5-6 upshift"),
		{ID: "e", Kind: KindValue, Name: "Bank 2 cold/degraded: 1-2 upshift"},
		table("f", "Knock-event spark change, set 0"),
		table("g", "Spark MBT (best-torque advance), AFR 12.0 plane"),
		table("h", "Spark MBT (best-torque advance), AFR 12.0 plane"),
	}}
	families := Families(d)
	// One knock-event set is no family, and a repeated AFR plane spoils its family.
	if len(families) != 1 {
		t.Fatalf("%d families: %+v", len(families), families)
	}
	f := families[0]
	got := fmt.Sprintf("%v %v", f.Dims, f.Members)
	want := "[{Bank [Bank 0 normal D Bank 1 ECT PWR]} {Shift line [1-2 upshift 2-1 downshift 6-5 downshift 5-6 upshift]}] " +
		"[{a [0 0] 0 false} {b [0 1] 0 true} {c [1 2] 4 true} {d [1 3] 4 false}]"
	if f.ID != "shift-banks" || got != want || !slices.Equal(f.Overlay, []int{1}) {
		t.Fatalf("%s: %s", f.ID, got)
	}
}
