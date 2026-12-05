package tune

import (
	"bytes"
	"crypto/sha256"
	hexenc "encoding/hex"
	"errors"
	"fmt"
	"hash/fnv"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bachajon/YotaFlash/internal/firmware"
)

// layoutImage is a blank image with a calibration ID that passes its
// built-in XDF's layout check: a dims header before every table with a
// 16-bit X axis.
func layoutImage(t *testing.T, calibration string) []byte {
	t.Helper()
	b := BuiltinFor(calibration)
	d, err := b.Definition()
	if err != nil {
		t.Fatal(err)
	}
	image := builtinImage(d.Size, calibration)
	for _, m := range d.Maps {
		if m.X.Labels != nil || m.X.Bits != 16 {
			continue
		}
		builtinPut(image, m.X.Offset-4, m.X.Count)
		if m.Y.Labels == nil {
			builtinPut(image, m.X.Offset-2, m.Y.Count)
		}
	}
	if err := b.Check(image); err != nil {
		t.Fatalf("synthetic %s: %v", calibration, err)
	}
	return image
}

// fill writes made-up words into the tables with these titles: the stock
// side, or the patched side, which differs in every word. Neither comes from
// a Toyota calibration.
func fill(t *testing.T, image []byte, titles []string, patched bool) {
	t.Helper()
	items, err := itemsByTitle(BuiltinFor(firmware.Calibration(image)), titles)
	if err != nil {
		t.Fatal(err)
	}
	for _, title := range titles {
		h := fnv.New32a()
		h.Write([]byte(title))
		at := 0
		for _, r := range footprint(items[title]) {
			for o := r[0]; o < r[0]+r[1]; o += 2 {
				w := 1000 + int(h.Sum32()%500) + 7*at
				if patched {
					w += 100 + at
				}
				builtinPut(image, o, w)
				at++
			}
		}
	}
}

// toggleFixture is a synthetic 04B31 image and the package images the two
// toggles read, with toggle A's hashes taken from the synthetic stock tables.
// Toggle B changes five of its ten bank-1 lines, as 04C21 does.
type toggleFixture struct {
	specs    []toggleSpec
	image    []byte
	packages map[string][]byte // by calibration
}

var changedBank1 = []string{"Bank 1 ECT PWR: 3-4 upshift", "Bank 1 ECT PWR: 4-5 upshift",
	"Bank 1 ECT PWR: 4-3 downshift", "Bank 1 ECT PWR: 5-4 downshift", "Bank 1 ECT PWR: 6-5 downshift"}

func newToggleFixture(t *testing.T) *toggleFixture {
	t.Helper()
	a, b := toggleSpecs[0], toggleSpecs[1]
	f := &toggleFixture{image: layoutImage(t, "89663-04B31-"), packages: map[string][]byte{}}
	fill(t, f.image, a.items, false)
	fill(t, f.image, b.items, false)
	update := layoutImage(t, "89663-04B33-")
	fill(t, update, a.items, true)
	fill(t, update, b.items, false)
	f.packages["89663-04B33-"] = update
	pwr := layoutImage(t, "89663-04C21-")
	fill(t, pwr, b.items, false)
	fill(t, pwr, changedBank1, true)
	f.packages["89663-04C21-"] = pwr
	b82 := layoutImage(t, "89663-04B82-")
	fill(t, b82, b.items, false)
	f.packages["89663-04B82-"] = b82

	tables, err := a.resolve(BuiltinFor("89663-04B31-"))
	if err != nil {
		t.Fatal(err)
	}
	a.hashes = map[string]string{}
	for _, tb := range tables {
		sum := sha256.Sum256(gather(f.image, tb.runs))
		a.hashes[tb.title] = hexenc.EncodeToString(sum[:])
	}
	f.specs = []toggleSpec{a, b}
	return f
}

func (f *toggleFixture) source(file, calibration string) ([]byte, error) {
	image, ok := f.packages[calibration]
	if !ok {
		return nil, fmt.Errorf("%s is not in the fixture", file)
	}
	return image, nil
}

func (f *toggleFixture) states(t *testing.T, image []byte) map[string]ToggleState {
	t.Helper()
	out := map[string]ToggleState{}
	for _, st := range toggles(f.specs, image, f.source) {
		out[st.ID] = st
	}
	return out
}

// write applies edits to a copy of image.
func write(t *testing.T, image []byte, edits []Edit) []byte {
	t.Helper()
	out := bytes.Clone(image)
	for _, e := range edits {
		b, err := hexenc.DecodeString(e.Hex)
		if err != nil || len(b) == 0 {
			t.Fatalf("edit at %#x: %q %v", e.Offset, e.Hex, err)
		}
		copy(out[e.Offset:], b)
	}
	return out
}

// inside reports whether every byte that differs between a and b lies in one
// of the items' runs.
func inside(a, b []byte, items []ToggleItem) bool {
	for i := range a {
		if a[i] == b[i] {
			continue
		}
		in := false
		for _, item := range items {
			for _, r := range item.Runs {
				in = in || i >= r[0] && i < r[0]+r[1]
			}
		}
		if !in {
			return false
		}
	}
	return true
}

func itemStates(st ToggleState) map[string]int {
	out := map[string]int{}
	for _, item := range st.Items {
		out[item.State]++
	}
	return out
}

func TestToggleApplyAndRevert(t *testing.T) {
	f := newToggleFixture(t)
	states := f.states(t, f.image)
	a, b := states["tsb-0092-20"], states["pwr-2021"]
	if a.State != ToggleStock || a.Reason != "" || len(a.Items) != 16 || itemStates(a)[ToggleItemStock] != 16 {
		t.Fatalf("toggle A on the stock image: %+v", a)
	}
	if b.State != ToggleStock || len(b.Items) != 10 || !maps.Equal(itemStates(b), map[string]int{ToggleItemStock: 5, ToggleItemUnchanged: 5}) {
		t.Fatalf("toggle B on the stock image: %s %q %v", b.State, b.Reason, itemStates(b))
	}

	for _, id := range []string{"tsb-0092-20", "pwr-2021"} {
		edits, after, err := applyToggle(f.specs, f.image, id, f.source)
		if err != nil || len(edits) == 0 || after.State != ToggleApplied {
			t.Fatalf("%s: %d edits, %s, %v", id, len(edits), after.State, err)
		}
		applied := write(t, f.image, edits)
		if !inside(f.image, applied, after.Items) {
			t.Fatalf("%s writes outside its tables", id)
		}
		for _, other := range f.states(t, applied) {
			if want := map[bool]string{true: ToggleApplied, false: ToggleStock}[other.ID == id]; other.State != want {
				t.Fatalf("after %s, %s is %s", id, other.ID, other.State)
			}
		}
		// The new values are the patched package's, table by table.
		spec, _ := findToggle(f.specs, id)
		source := f.packages[spec.patched.calibration]
		_, sides := spec.evaluate(applied, f.source)
		for _, tb := range sides.tables {
			if !bytes.Equal(gather(applied, tb.runs), gather(source, tb.patched)) {
				t.Fatalf("%s: %s differs from the package", id, tb.title)
			}
		}
		if again, _, err := applyToggle(f.specs, applied, id, f.source); err != nil || len(again) != 0 {
			t.Fatalf("%s applied twice: %d edits, %v", id, len(again), err)
		}

		// Revert puts the opened image's bytes back.
		back, st, err := revertToggle(f.specs, f.image, id, f.source)
		if err != nil || st.State != ToggleStock {
			t.Fatalf("%s revert: %s %v", id, st.State, err)
		}
		if reverted := write(t, applied, back); !bytes.Equal(reverted, f.image) {
			t.Fatalf("%s revert does not restore the opened image", id)
		}
		// An image opened with the toggle applied reverts to itself.
		back, st, err = revertToggle(f.specs, applied, id, f.source)
		if err != nil || st.State != ToggleApplied || !bytes.Equal(write(t, f.image, back), applied) {
			t.Fatalf("%s revert on an applied image: %s %v", id, st.State, err)
		}
	}

	// Part of a toggle is partly applied, and applying it finishes the job.
	edits, _, _ := applyToggle(f.specs, f.image, "tsb-0092-20", f.source)
	first := f.states(t, f.image)["tsb-0092-20"].Items[:1]
	part := write(t, f.image, slices.DeleteFunc(slices.Clone(edits), func(e Edit) bool { return !inside(f.image, write(t, f.image, []Edit{e}), first) }))
	st := f.states(t, part)["tsb-0092-20"]
	if st.State != TogglePartial || !strings.HasPrefix(st.Reason, "1 of 16 tables hold the toggle's values; ") || itemStates(st)[ToggleItemApplied] != 1 {
		t.Fatalf("partly applied: %s %q", st.State, st.Reason)
	}
	rest, after, err := applyToggle(f.specs, part, "tsb-0092-20", f.source)
	if err != nil || after.State != ToggleApplied || !bytes.Equal(write(t, part, rest), write(t, f.image, edits)) {
		t.Fatalf("finishing a partial toggle: %s %v", after.State, err)
	}
}

// A table that holds neither side, another build, another layout or a missing
// package is refused, and says why.
func TestToggleRefusals(t *testing.T) {
	f := newToggleFixture(t)
	edited := bytes.Clone(f.image)
	pedal := f.states(t, f.image)["tsb-0092-20"].Items[0]
	edited[pedal.Runs[0][0]+40] ^= 1
	st := f.states(t, edited)["tsb-0092-20"]
	if st.State != ToggleIncompatible || st.Reason != `"Pedal response B normal: 1st" holds neither the stock values nor the toggle's` || itemStates(st)[ToggleItemOther] != 1 {
		t.Fatalf("an edited table: %s %q", st.State, st.Reason)
	}
	var refused ToggleRefused
	if _, _, err := applyToggle(f.specs, edited, "tsb-0092-20", f.source); !errors.As(err, &refused) || refused.State.State != ToggleIncompatible {
		t.Fatalf("applying over an edited table: %v", err)
	}
	// Revert still restores the opened bytes.
	if back, _, err := revertToggle(f.specs, f.image, "tsb-0092-20", f.source); err != nil || !bytes.Equal(write(t, edited, back), f.image) {
		t.Fatalf("revert over an edited table: %v", err)
	}
	if b := f.states(t, edited)["pwr-2021"]; b.State != ToggleStock {
		t.Fatalf("toggle B with a pedal table edited: %s", b.State)
	}

	// Other builds, whatever tables they hold.
	for calibration, want := range map[string][2]string{
		"89663-04B33-": {"for 89663-04B31 images; this one is 89663-04B33", ""},
		"89663-04B82-": {"for 89663-04B31 images; this one is 89663-04B82", ""},
		"89663-04C21-": {"for 89663-04B31 images; this one is 89663-04C21",
			"for 89663-04B31, 89663-04B33, 89663-04B81, 89663-04B82, 89663-04B83 images; this one is 89663-04C21"},
	} {
		states := f.states(t, f.packages[calibration])
		if a := states["tsb-0092-20"]; a.State != ToggleIncompatible || a.Reason != want[0] || a.Items != nil {
			t.Errorf("toggle A on %s: %s %q", calibration, a.State, a.Reason)
		}
		if b := states["pwr-2021"]; want[1] != "" && (b.State != ToggleIncompatible || b.Reason != want[1]) || want[1] == "" && b.State != ToggleStock {
			t.Errorf("toggle B on %s: %s %q", calibration, b.State, b.Reason)
		}
		if _, _, err := applyToggle(f.specs, f.packages[calibration], "tsb-0092-20", f.source); !errors.As(err, &refused) {
			t.Errorf("toggle A applied to %s: %v", calibration, err)
		}
		if _, _, err := revertToggle(f.specs, f.packages[calibration], "tsb-0092-20", f.source); !errors.As(err, &refused) {
			t.Errorf("toggle A reverted on %s: %v", calibration, err)
		}
	}
	junk := bytes.Repeat([]byte{0xff}, 0x8000)
	if a := f.states(t, junk)["tsb-0092-20"]; a.State != ToggleIncompatible || a.Reason != "for 89663-04B31 images; this one has no calibration ID" {
		t.Errorf("junk: %s %q", a.State, a.Reason)
	}
	// The 04B31 ID on another layout: a header off.
	moved := bytes.Clone(f.image)
	d, _ := BuiltinFor("89663-04B31-").Definition()
	builtinPut(moved, d.Maps[0].X.Offset-4, d.Maps[0].X.Count+1)
	if a := f.states(t, moved)["tsb-0092-20"]; a.State != ToggleIncompatible ||
		a.Reason != "the image does not have the layout of its built-in XDF: 1 of 454 table headers differ from 89663-04B31-04B33.xdf" {
		t.Errorf("another layout: %s %q", a.State, a.Reason)
	}

	// Without the package of the new values, or of the stock ones.
	for _, missing := range []string{"89663-04B33-", "89663-04C21-"} {
		g := *f
		g.packages = maps.Clone(f.packages)
		delete(g.packages, missing)
		for _, st := range g.states(t, f.image) {
			uses := st.ID == "pwr-2021" || missing == "89663-04B33-"
			if uses && (st.State != ToggleUnavailable || !strings.Contains(st.Reason, "is not in the fixture") || len(st.Items) == 0) || !uses && st.State != ToggleStock {
				t.Errorf("without %s, %s is %s %q", missing, st.ID, st.State, st.Reason)
			}
			if !uses {
				continue
			}
			if _, _, err := applyToggle(g.specs, f.image, st.ID, g.source); !errors.As(err, &refused) || refused.State.State != ToggleUnavailable {
				t.Errorf("without %s, %s applies: %v", missing, st.ID, err)
			}
			if back, _, err := revertToggle(g.specs, f.image, st.ID, g.source); err != nil || len(back) != len(st.Items) {
				t.Errorf("without %s, %s does not revert: %d edits, %v", missing, st.ID, len(back), err)
			}
		}
	}
	// A package holding another image, or another layout.
	g := *f
	g.packages = maps.Clone(f.packages)
	g.packages["89663-04C21-"] = f.packages["89663-04B82-"]
	if b := g.states(t, f.image)["pwr-2021"]; b.State != ToggleUnavailable || b.Reason != `T-0011-21 - 04C21.cuw holds "89663-04B82-", not 89663-04C21-` {
		t.Errorf("a package with another image: %s %q", b.State, b.Reason)
	}
	g.packages["89663-04C21-"] = builtinImage(0x200000, "89663-04C21-")
	if b := g.states(t, f.image)["pwr-2021"]; b.State != ToggleUnavailable || !strings.Contains(b.Reason, "table headers differ from 89663-04C21.xdf") {
		t.Errorf("a package with another layout: %s %q", b.State, b.Reason)
	}
	if _, _, err := applyToggle(f.specs, f.image, "nothing", f.source); !errors.Is(err, ErrNoToggle) {
		t.Errorf("an unknown toggle: %v", err)
	}
	if _, _, err := revertToggle(f.specs, f.image, "nothing", f.source); !errors.Is(err, ErrNoToggle) {
		t.Errorf("an unknown toggle: %v", err)
	}
}

// Every toggle resolves on every build it lists, its stock side is a package
// with the build's own XDF or a hash per table, and none is for the TCM.
func TestToggleSpecs(t *testing.T) {
	ids := map[string]bool{}
	for _, s := range toggleSpecs {
		if ids[s.id] || s.name == "" || s.note == "" || len(s.items) == 0 || len(s.builds) == 0 {
			t.Errorf("%q: incomplete or repeated", s.id)
		}
		ids[s.id] = true
		if (len(s.hashes) == 0) == (len(s.stock) == 0) {
			t.Errorf("%s: stock side by hashes %d and packages %d", s.id, len(s.hashes), len(s.stock))
		}
		for _, title := range s.items {
			if len(s.hashes) > 0 && len(s.hashes[title]) != 64 {
				t.Errorf("%s: no hash for %q", s.id, title)
			}
		}
		if len(s.hashes) > 0 && len(s.hashes) != len(s.items) {
			t.Errorf("%s: %d hashes for %d tables", s.id, len(s.hashes), len(s.items))
		}
		for _, build := range s.builds {
			target := BuiltinFor(build)
			if !strings.HasPrefix(build, "89663-") || target == nil {
				t.Errorf("%s: build %s", s.id, build)
				continue
			}
			if _, err := s.resolve(target); err != nil {
				t.Errorf("%s on %s: %v", s.id, build, err)
			}
			if p, ok := s.stock[build]; len(s.stock) > 0 && (!ok || BuiltinFor(p.calibration) != target) {
				t.Errorf("%s: the stock package for %s is %v", s.id, build, p)
			}
		}
	}
}

// Packages reads a package from YOTAFLASH_CUW_DIR, decodes it, and finds the
// attachment by calibration.
func TestPackages(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("YOTAFLASH_CUW_DIR", dir)
	image := layoutImage(t, "89663-04B33-")
	fill(t, image, toggleSpecs[0].items, true)
	payload, err := firmware.EncodeCUWPayload(image)
	if err != nil {
		t.Fatal(err)
	}
	manifest := "[Vehicle]\nContactType=P5-CAN\n[CPU01]\nNewCID=8966304B3300\nCPUType=86\nNumberOfTargets=1\n1_TargetCalibration=8966304B3100\n"
	data, err := firmware.BuildCUW(firmware.CUW{Metadata: []byte(manifest), Attachments: []firmware.Attachment{{Name: "engine.txt", Payload: payload}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "T-0022-20 - 04B33.cuw"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := Packages("T-0022-20 - 04B33.cuw", "89663-04B33-")
	if err != nil || !bytes.Equal(got, image) {
		t.Fatalf("decoded %d bytes, %v", len(got), err)
	}
	if _, err := Packages("T-0022-20 - 04B33.cuw", "89665-04072-"); err == nil || err.Error() != "T-0022-20 - 04B33.cuw has no 89665-04072- image" {
		t.Errorf("a missing attachment: %v", err)
	}
	if _, err := Packages("T-0011-21 - 04C21.cuw", "89663-04C21-"); err == nil || err.Error() != "T-0011-21 - 04C21.cuw is not in YOTAFLASH_CUW_DIR "+dir {
		t.Errorf("a missing package: %v", err)
	}
	for _, name := range []string{"../T-0022-20 - 04B33.cuw", "T-0022-20 - 04B33", ""} {
		if _, err := Packages(name, "89663-04B33-"); err == nil || !strings.HasSuffix(err.Error(), "is not a package file name") {
			t.Errorf("%q: %v", name, err)
		}
	}
	// A changed file is decoded again.
	os.WriteFile(filepath.Join(dir, "T-0022-20 - 04B33.cuw"), data[:len(data)-1], 0o644)
	if _, err := Packages("T-0022-20 - 04B33.cuw", "89663-04B33-"); err == nil || !strings.HasPrefix(err.Error(), "T-0022-20 - 04B33.cuw: ") {
		t.Errorf("a truncated package: %v", err)
	}
	// The whole path: toggles read the folder.
	f := newToggleFixture(t)
	for _, st := range Toggles(f.image) {
		if st.State != ToggleUnavailable {
			t.Errorf("%s with one broken package: %s %q", st.ID, st.State, st.Reason)
		}
	}
}

// repoCUW points Packages at the repository's cuw folder unless the caller
// chose one.
func repoCUW(t *testing.T) {
	t.Helper()
	if os.Getenv("YOTAFLASH_CUW_DIR") == "" {
		dir, err := filepath.Abs("../../cuw")
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv("YOTAFLASH_CUW_DIR", dir)
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("YOTAFLASH_CUW_DIR"), "T-0022-20 - 04B33.cuw")); err != nil {
		t.Skip("the repository ships no CUW packages; this needs them in cuw/")
	}
}

// The bundled packages carry both toggles' values: T-0022-20's 04B33 differs
// from 04B31's hashes in every table of toggle A, and T-0011-21's bank 1
// differs from 04B33's and 04B82's in five of its ten lines.
func TestIntegrationTogglePackages(t *testing.T) {
	repoCUW(t)
	for _, s := range toggleSpecs {
		patched, err := packageImageFrom(Packages, s.patched)
		if err != nil {
			t.Fatal(err)
		}
		for _, build := range s.builds {
			tables, err := s.resolve(BuiltinFor(build))
			if err != nil {
				t.Fatal(err)
			}
			var stock []byte
			if p, ok := s.stock[build]; ok {
				if stock, err = packageImageFrom(Packages, p); err != nil {
					t.Fatal(err)
				}
			}
			changed := 0
			for _, tb := range tables {
				now := gather(patched, tb.patched)
				sum := sha256.Sum256(now)
				if stock != nil && !bytes.Equal(now, gather(stock, tb.runs)) || stock == nil && hexenc.EncodeToString(sum[:]) != s.hashes[tb.title] {
					changed++
				}
			}
			if want := map[string]int{"tsb-0092-20": 16, "pwr-2021": 5}[s.id]; changed != want {
				t.Errorf("%s on %s: %d tables change, want %d", s.id, build, changed, want)
			}
		}
	}
}

// stockImage reads one stock BIN from YOTAFLASH_TUNE_IMAGES.
func stockImage(t *testing.T, images []builtinStock, calibration string) []byte {
	t.Helper()
	for _, image := range images {
		if image.calibration == calibration {
			return image.data
		}
	}
	t.Fatalf("no %s image in YOTAFLASH_TUNE_IMAGES", calibration)
	return nil
}

// The identity, version and checksum bytes 04B31 and 04B33 differ in: the
// cal-ID blocks at 0x1004 and 0x1084 and their copy at 0x1FFFE0, the ID digit
// at 0x49DC, the version stamp at 0x64881, and the checksums.
var tsbIdentity = func() map[int]bool {
	out := map[int]bool{0x1016: true, 0x1096: true, 0x3080: true, 0x3081: true, 0x49DC: true, 0x64881: true, 0x1FFFF2: true}
	for _, start := range []int{0x1004, 0x1084, 0x3084, 0x1FFFE0} {
		for i := range 4 {
			out[start+i] = true
		}
	}
	return out
}()

// TestTogglesOnStockImages runs both toggles on the stock images in
// YOTAFLASH_TUNE_IMAGES with the repository's packages.
func TestTogglesOnStockImages(t *testing.T) {
	images := builtinStockImages(t)
	repoCUW(t)
	b31, b33 := stockImage(t, images, "89663-04B31-"), stockImage(t, images, "89663-04B33-")

	// Toggle A turns 04B31 into 04B33 but for its ID, version and checksums.
	edits, after, err := ApplyToggle(b31, "tsb-0092-20")
	if err != nil || after.State != ToggleApplied {
		t.Fatalf("toggle A on 04B31: %s %q %v", after.State, after.Reason, err)
	}
	applied := write(t, b31, edits)
	written := 0
	for i := range applied {
		if applied[i] != b31[i] {
			written++
		}
		if (applied[i] != b33[i]) != tsbIdentity[i] {
			t.Fatalf("toggle A: byte %#x is %#02x, 04B33 %#02x", i, applied[i], b33[i])
		}
	}
	if written != 265 || !inside(b31, applied, after.Items) {
		t.Fatalf("toggle A wrote %d bytes", written)
	}
	if firmware.Calibration(applied) != "89663-04B31-" {
		t.Fatal("toggle A changed the calibration ID")
	}
	saved, err := Finalize(applied, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(saved[:0x3080], applied[:0x3080]) || !bytes.Equal(saved[0x3088:], applied[0x3088:]) || Describe(saved).Checksums != "ok" {
		t.Fatal("Save changes more than the checksum fields")
	}
	back, st, err := RevertToggle(b31, "tsb-0092-20")
	if err != nil || st.State != ToggleStock || !bytes.Equal(write(t, applied, back), b31) {
		t.Fatalf("toggle A revert: %s %v", st.State, err)
	}

	// Toggle B on the five builds: stock, then 04C21's bank 1.
	b21 := stockImage(t, images, "89663-04C21-")
	pwr, _ := itemsByTitle(BuiltinFor("89663-04C21-"), bank1Lines)
	builds := toggleSpecs[1].builds
	var first map[string][]byte
	for _, image := range images {
		states := map[string]ToggleState{}
		for _, st := range Toggles(image.data) {
			states[st.ID] = st
		}
		if a := states["tsb-0092-20"]; (a.State == ToggleStock) != (image.calibration == "89663-04B31-") ||
			image.calibration != "89663-04B31-" && (a.State != ToggleIncompatible || !strings.HasPrefix(a.Reason, "for 89663-04B31 images; this one ")) {
			t.Errorf("%s: toggle A is %s %q", image.name, a.State, a.Reason)
		}
		b := states["pwr-2021"]
		if !slices.Contains(builds, image.calibration) {
			if b.State != ToggleIncompatible {
				t.Errorf("%s: toggle B is %s", image.name, b.State)
			}
			continue
		}
		if b.State != ToggleStock || !maps.Equal(itemStates(b), map[string]int{ToggleItemStock: 5, ToggleItemUnchanged: 5}) {
			t.Errorf("%s: toggle B is %s %q %v", image.name, b.State, b.Reason, itemStates(b))
			continue
		}
		// The stock side: all five builds hold the same bank 1.
		mine, _ := itemsByTitle(BuiltinFor(image.calibration), bank1Lines)
		lines := map[string][]byte{}
		for _, title := range bank1Lines {
			lines[title] = gather(image.data, footprint(mine[title]))
		}
		if first == nil {
			first = lines
		} else if !maps.EqualFunc(first, lines, bytes.Equal) {
			t.Errorf("%s: bank 1 differs from the first build's", image.name)
		}
		edits, after, err := ApplyToggle(image.data, "pwr-2021")
		if err != nil || after.State != ToggleApplied {
			t.Errorf("%s: toggle B applies as %s %v", image.name, after.State, err)
			continue
		}
		applied := write(t, image.data, edits)
		for _, title := range bank1Lines {
			if !bytes.Equal(gather(applied, footprint(mine[title])), gather(b21, footprint(pwr[title]))) {
				t.Errorf("%s: %s differs from 04C21", image.name, title)
			}
		}
		if !inside(image.data, applied, after.Items) {
			t.Errorf("%s: toggle B writes outside bank 1", image.name)
		}
		back, st, err := RevertToggle(image.data, "pwr-2021")
		if err != nil || st.State != ToggleStock || !bytes.Equal(write(t, applied, back), image.data) {
			t.Errorf("%s: toggle B revert: %s %v", image.name, st.State, err)
		}
		t.Logf("%s: toggle B writes %d runs", image.name, len(edits))
	}
}

// An unlisted calibration is finalized with the rule its opened image confirms.
func TestFinalizeTakesTheRuleFromTheOpenedImage(t *testing.T) {
	opened := make([]byte, 0x180000)
	copy(opened[0x1000:], []byte{0, 0, 0, 0, 1, 2, 3, 4, 0x9e, 0x5d, 0x12, 0x3a})
	copy(opened[0x100c:], "89663-04B03-     ")
	copy(opened[len(opened)-36:], opened[0x1000:0x1024])
	opened, err := firmware.Fix(opened, firmware.Profile{Size: len(opened), UsesU16: true})
	if err != nil {
		t.Fatal(err)
	}
	if s := Describe(opened); s.Checksums != "ok" || s.Verified {
		t.Fatalf("opened: %+v", s)
	}
	edited := bytes.Clone(opened)
	edited[0x50000] = 0x42
	if s := Describe(edited); s.Checksums != "stale" {
		t.Fatalf("edited: %s", s.Checksums)
	}
	if _, err := Finalize(edited, nil); err == nil || !strings.Contains(err.Error(), "not a verified calibration") {
		t.Fatalf("finalized an unlisted calibration with no reference: %v", err)
	}
	if _, err := Finalize(edited, edited); err == nil {
		t.Fatal("an edited image cannot vouch for its own rule")
	}
	saved, err := Finalize(edited, opened)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := firmware.PlanWrite(saved); err != nil || saved[0x50000] != 0x42 {
		t.Fatalf("saved tune is not writable: %v", err)
	}
}
