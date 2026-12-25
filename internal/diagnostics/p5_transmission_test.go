package diagnostics

import "testing"

func TestTransmissionPreviewCatalogIsolation(t *testing.T) {
	c, err := PreviewCatalogFor("transmission")
	if err != nil || len(c.Parameters) != 8 || c.SourceSHA256 != "3ccede15a89f13d08378ae56ff8518ad570e4b3521073d48ff67324a22223fbb" {
		t.Fatal(c, err)
	}
	engine, _ := PreviewCatalog()
	if engine.SourceSHA256 == c.SourceSHA256 {
		t.Fatal("reused engine catalog")
	}
	for _, p := range c.Parameters {
		if p.ID == "1621" {
			for raw, want := range map[byte]string{4: "4th", 255: "Invalid Value", 0: "Unknown (0)"} {
				got, e := p.Decode([]byte{raw})
				if e != nil || got != want {
					t.Fatal(got, e)
				}
			}
		}
		if _, err := p.Decode(make([]byte, p.BodyBytes+1)); err == nil {
			t.Fatal("accepted different layout")
		}
	}
	if _, err := PreviewCatalogFor("body"); err == nil {
		t.Fatal("accepted unreviewed module")
	}
	c.Parameters[0].Name = "modified"
	again, _ := PreviewCatalogFor("transmission")
	if again.Parameters[0].Name == "modified" {
		t.Fatal("mutable shared catalog")
	}
}
