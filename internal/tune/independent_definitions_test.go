package tune

import (
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
)

// Keep the checked-in research library loadable by the same parser used by the
// browser's Definitions importer. This deliberately tests files on disk rather
// than embedding them: users still choose the matching definition explicitly.
func TestIndependentDefinitionsParse(t *testing.T) {
	_, source, _, _ := runtime.Caller(0)
	root := filepath.Join(filepath.Dir(source), "..", "..", "definitions", "independent")
	var files []string
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if !info.IsDir() && strings.EqualFold(filepath.Ext(path), ".xdf") {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(files)
	if len(files) != 14 {
		t.Fatalf("independent definition count = %d, want 14", len(files))
	}
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		text := strings.ToLower(string(data))
		// Keep product labels and feature names from the external research
		// oracle out of the shipped independent definitions. Build the markers
		// from pieces so the test itself does not become a source of them.
		forbidden := forbiddenDefinitionMarkers()
		for _, marker := range forbidden {
			if strings.Contains(text, marker) {
				t.Errorf("%s contains a vendor-specific label or capture marker", path)
				break
			}
		}
		definition, err := ParseXDF(data)
		if err != nil {
			t.Errorf("parse %s: %v", path, err)
			continue
		}
		if len(definition.Maps) < 40 {
			t.Errorf("%s contains only %d parsed maps", path, len(definition.Maps))
		}
	}
	// Apply the same terminology guard to the manifest and decode notes. A
	// definition's supporting documentation is shipped data too, so it must
	// remain independent of product-specific labels.
	err = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() || !strings.Contains(".xdf .md .json", strings.ToLower(filepath.Ext(path))) {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		text := strings.ToLower(string(data))
		for _, marker := range forbiddenDefinitionMarkers() {
			if strings.Contains(text, marker) {
				t.Errorf("%s contains a product-specific label or feature name", path)
				break
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Keep the exact product labels out of the source tree as well as the shipped
// definition data. The byte spellings let this test reject them without
// becoming a mention of them itself.
func forbiddenDefinitionMarkers() []string {
	bytes := func(values ...byte) string { return string(values) }
	return []string{
		bytes('[', 0x76, 0x66, '-', 'i', 'm', 'p', 'o', 'r', 't', ']'),
		bytes(0x76, 0x66, ' ', 't', 'u', 'n', 'e', 'r'),
		bytes(0x76, 0x66, '_', 'e', 'r', 'o', 'm'),
		bytes(0x76, 0x66, 0x74, '_', 'e', 'r', 'o', 'm'),
		bytes('s', 'h', 'i', 'f', 't', '3', 'd'),
		bytes('m', 'a', 'p', 's', 'w', 'i', 't', 'c', 'h'),
		bytes('s', 'u', 'p', 'e', 'r', '_', 'e', 'c', 'o'),
	}
}
