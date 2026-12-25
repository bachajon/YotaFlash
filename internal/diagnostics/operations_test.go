package diagnostics

import "testing"

func TestOperationRegistryIsReferenceOnly(t *testing.T) {
	r, err := Operations()
	if err != nil {
		t.Fatal(err)
	}
	if r == nil || len(r.Operations) != 3 {
		t.Fatalf("registry = %#v", r)
	}
	for _, operation := range r.Operations {
		if operation.Executable {
			t.Fatalf("reference operation is executable: %s", operation.Key)
		}
		if len(operation.Missing) == 0 {
			t.Fatalf("operation has no validation gaps: %s", operation.Key)
		}
	}
}

func TestActiveReferencesAreRawAndNonExecutable(t *testing.T) {
	ref, err := ActiveReferences()
	if err != nil {
		t.Fatal(err)
	}
	for _, module := range []string{"engine", "transmission"} {
		m := ref.References[module]
		if m.Executable || len(m.Tables) != 2 || len(m.Tables[0].Records) < 40 {
			t.Fatalf("invalid %s active reference", module)
		}
	}
	if len(ref.NativeLabels) == 0 || ref.NativeLabels[0].Text == "" {
		t.Fatal("missing unassigned native label inventory")
	}
}

func TestActiveSignalReferencesAreProvenanceOnly(t *testing.T) {
	ref, err := ActiveSignalReferences()
	if err != nil {
		t.Fatal(err)
	}
	if ref.Executable || len(ref.Sources) != 7 {
		t.Fatalf("invalid signal reference: %#v", ref)
	}
	for _, source := range ref.Sources {
		if len(source.Accessors) == 0 || len(source.Limitations) == 0 {
			t.Fatalf("incomplete signal provenance: %#v", source)
		}
	}
}

func TestManagementReferencesAreReferenceOnly(t *testing.T) {
	ref, err := ManagementReferences()
	if err != nil {
		t.Fatal(err)
	}
	if ref.Executable || len(ref.Categories) != 366 {
		t.Fatalf("invalid management reference: %#v", ref)
	}
}

func TestTechstreamDDBManifestIsReferenceOnly(t *testing.T) {
	manifest, err := LoadTechstreamDDBManifest()
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Executable || len(manifest.Files) != 142 {
		t.Fatalf("invalid DDB manifest: %#v", manifest)
	}
}

func TestOperationRegistryKeepsNativeProvenance(t *testing.T) {
	r, err := Operations()
	if err != nil {
		t.Fatal(err)
	}
	byKey := make(map[string]Operation, len(r.Operations))
	for _, operation := range r.Operations {
		byKey[operation.Key] = operation
	}
	for _, key := range []string{"p5.active-test.discover", "p5.active-test.single", "p5.active-test.stop"} {
		operation, ok := byKey[key]
		if !ok || len(operation.SourceSHA256) == 0 {
			t.Fatalf("missing native provenance for %s: %#v", key, operation)
		}
	}
	if len(byKey["p5.active-test.single"].Evidence) < 5 {
		t.Fatal("single active-test evidence is too sparse")
	}
}
