package diagnostics

import "testing"

func TestCapabilitiesHaveConsistentSafetyFlags(t *testing.T) {
	capabilities, err := Capabilities()
	if err != nil {
		t.Fatal(err)
	}
	if len(capabilities) < 10 {
		t.Fatalf("capability matrix unexpectedly small: %d", len(capabilities))
	}
	for _, capability := range capabilities {
		if (capability.Status == "reference-only" || capability.Status == "unverified") && capability.Executable {
			t.Fatalf("unsafe capability flag: %+v", capability)
		}
	}
}

func TestCapabilitiesHaveUniqueKeys(t *testing.T) {
	capabilities, err := Capabilities()
	if err != nil {
		t.Fatal(err)
	}
	seen := make(map[string]bool, len(capabilities))
	for _, capability := range capabilities {
		if seen[capability.Key] {
			t.Fatalf("duplicate capability key %q", capability.Key)
		}
		seen[capability.Key] = true
		if (capability.Status == "implemented" || capability.Status == "preview") != capability.Executable {
			t.Fatalf("capability %q has inconsistent executable/status flags", capability.Key)
		}
	}
}
