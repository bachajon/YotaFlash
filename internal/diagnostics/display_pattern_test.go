package diagnostics

import "testing"

func TestDisplayPatternPreservesUnknownAndAmbiguousValues(t *testing.T) {
	p := DisplayPattern{Key: 29, Entries: []DisplayPatternRow{{0, "OFF", 60}, {1, "ON", 61}}}
	if err := p.Validate(1); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		raw   uint32
		label string
		known bool
	}{{0, "OFF", true}, {1, "ON", true}, {2, "", false}, {0xffffffff, "", false}} {
		label, known := p.Lookup(tc.raw)
		if label != tc.label || known != tc.known {
			t.Fatalf("%d: %q %v", tc.raw, label, known)
		}
	}
	p.Entries = append(p.Entries, DisplayPatternRow{1, "ON", 62})
	if err := p.Validate(1); err != nil {
		t.Fatal(err)
	}
	p.Entries = append(p.Entries, DisplayPatternRow{1, "OFF", 63})
	if err := p.Validate(1); err == nil {
		t.Fatal("ambiguous mapping accepted")
	}
	if _, known := p.Lookup(1); known {
		t.Fatal("ambiguous mapping guessed")
	}
}

func TestDisplayPatternBounds(t *testing.T) {
	p := DisplayPattern{Key: 1, Entries: []DisplayPatternRow{{0xffffffff, "Maximum", 0}}}
	if err := p.Validate(32); err != nil {
		t.Fatal(err)
	}
	for _, width := range []uint8{0, 8, 31, 33} {
		if err := p.Validate(width); err == nil {
			t.Fatalf("accepted width %d", width)
		}
	}
	p.Entries[0].Label = ""
	if err := p.Validate(32); err == nil {
		t.Fatal("empty label accepted")
	}
}
