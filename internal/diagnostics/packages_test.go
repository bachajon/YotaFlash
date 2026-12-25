package diagnostics

import "testing"

func TestPackageCalibrationLinks(t *testing.T) {
	r, err := Packages()
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Packages) != 11 || r.Executable {
		t.Fatalf("unexpected package reference: %d", len(r.Packages))
	}
	for _, tc := range []struct{ cid, destination, relation string }{
		{"8966304B3100", "8966304B3300", "source"},
		{"8966304B3300", "8966304B3300", "destination"},
		{"896650407000", "896650407200", "source"},
	} {
		links := r.LinksForCalibration(tc.cid)
		if len(links) != 1 || links[0].Destination != tc.destination || links[0].Relation != tc.relation {
			t.Errorf("%s: %+v", tc.cid, links)
		}
	}
	for _, cid := range []string{"", "04B33", "8966304B3399", "89663-04B33-"} {
		if links := r.LinksForCalibration(cid); len(links) != 0 {
			t.Errorf("guessed an exact CID link for %q: %+v", cid, links)
		}
	}
	r.Packages[0].Controllers[0].Sources[0] = "changed"
	fresh, err := Packages()
	if err != nil || fresh.Packages[0].Controllers[0].Sources[0] == "changed" {
		t.Fatal("caller changed the embedded package reference")
	}
}
