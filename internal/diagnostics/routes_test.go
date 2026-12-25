package diagnostics

import "testing"

func TestTacomaPlanPreservesSharedRoutesAndAddressExtensions(t *testing.T) {
	p, err := PlanConfiguration(12044)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Probes) != 27 || len(p.Skipped) != 1 || p.Skipped[0].Candidate.Number != 59 {
		t.Fatalf("probe/skip counts: %d/%d", len(p.Probes), len(p.Skipped))
	}
	engineAliases, gatewayTargets := 0, map[uint8]bool{}
	for _, probe := range p.Probes {
		r := probe.Route
		if r.Address == 0x700 {
			engineAliases = len(probe.Candidates)
			if r.Initialization.Frame.Request != "3E00" {
				t.Fatal("wrong P5 initialization")
			}
		}
		if r.Addressing == "extended_can" {
			if r.Address != 0x750 || *r.ResponseID != 0x758 {
				t.Fatal("wrong extended CAN pair")
			}
			if gatewayTargets[*r.AddressExtension] {
				t.Fatal("duplicate address extension")
			}
			gatewayTargets[*r.AddressExtension] = true
		}
	}
	if engineAliases != 2 || !gatewayTargets[0x5f] || !gatewayTargets[0xe9] {
		t.Fatalf("aliases=%d gateway targets=%v", engineAliases, gatewayTargets)
	}
}

func TestAllConfigurationsHaveCompleteProbePlans(t *testing.T) {
	c, err := Configurations()
	if err != nil {
		t.Fatal(err)
	}
	for _, configuration := range c.Configurations {
		p, err := PlanConfiguration(configuration.Key)
		if err != nil {
			t.Fatalf("%d: %v", configuration.Key, err)
		}
		want, got := 0, len(p.Skipped)
		for _, group := range configuration.Groups {
			want += len(group.Candidates)
		}
		for _, probe := range p.Probes {
			got += len(probe.Candidates)
		}
		if got != want {
			t.Fatalf("configuration %d lost candidates: %d/%d", configuration.Key, got, want)
		}
	}
	if _, err := PlanConfiguration(0); err == nil {
		t.Fatal("unknown configuration accepted")
	}
}

func TestRouteCatalogRejectsUnsupportedProbeChanges(t *testing.T) {
	c, err := Routes()
	if err != nil {
		t.Fatal(err)
	}
	var r RouteReference
	for _, item := range c.Routes {
		if item.ECUNumber == 372 {
			r = item
		}
	}
	if r.Initialization == nil {
		t.Fatal("engine route missing")
	}
	r.Initialization.Frame.Request = "1002"
	if r.validate() == nil {
		t.Fatal("programming session accepted as a probe")
	}
	r.Initialization.Frame.Request = "3E00"
	wrong := uint16(0x758)
	r.ResponseID = &wrong
	if r.validate() == nil {
		t.Fatal("unrelated response route accepted")
	}
	fresh, err := Routes()
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range fresh.Routes {
		if item.ECUNumber == 372 && item.Initialization.Frame.Request != "3E00" {
			t.Fatal("caller mutated shared catalog")
		}
	}
}
