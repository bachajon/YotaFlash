package diagnostics

import "testing"

func TestConfigurationPackageOverlap(t *testing.T) {
	r, err := Configurations()
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Configurations) != 36 {
		t.Fatalf("got %d configurations", len(r.Configurations))
	}
	packages, err := Packages()
	if err != nil {
		t.Fatal(err)
	}
	var target DiagnosticPackage
	for _, p := range packages.Packages {
		if p.File == "T-0022-20 - 04B33.cuw" {
			target = p
		}
	}
	matched := 0
	for _, c := range r.Configurations {
		if target.OverlapsConfiguration(c) {
			matched++
			if c.Engine != "2GR-FKS" || c.Year < 2019 || c.Year > 2020 {
				t.Fatalf("wrong overlap: %+v", c)
			}
		}
	}
	if matched != 8 {
		t.Fatalf("04B33 overlaps %d configurations, want 8", matched)
	}
	for _, years := range []string{"", "2019-2020", "20-19", "19-20-21", "19-XX", "2x"} {
		target.ModelYears = years
		if target.OverlapsConfiguration(Configuration{Model: "Tacoma", Engine: "2GR-FKS", Year: 2019}) {
			t.Errorf("accepted unresolved year format %q", years)
		}
	}
}
