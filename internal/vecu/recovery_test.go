package vecu

import (
	"bytes"
	"testing"
)

func TestSavedProfileStartErased(t *testing.T) {
	p := Builtins()[0]
	p.Name, p.StartErased = "Interrupted engine write", "engine"
	s := OpenStore(t.TempDir())
	if err := s.Save(p); err != nil {
		t.Fatal(err)
	}
	p, _, err := s.Find(p.Name)
	if err != nil || p.StartErased != "engine" {
		t.Fatalf("saved recovery profile: %+v, %v", p, err)
	}
	v, err := Resolve(p)
	if err != nil {
		t.Fatal(err)
	}
	original := bytes.Clone(v.Engine)
	b, err := v.Bench(v.Engine, v.Gearbox, v.Faults())
	if err != nil {
		t.Fatal(err)
	}
	if s := b.Status(); !s.Cores[0].Blank || s.Cores[0].Loader != "running" || s.Cores[1].Blank {
		t.Fatalf("recovery startup not applied: %+v", s)
	}
	if !bytes.Equal(v.Engine, original) {
		t.Fatal("source image was modified")
	}
}

func TestProfileRejectsInvalidErasedState(t *testing.T) {
	for _, edit := range []func(*Profile){
		func(p *Profile) { p.StartErased = "typo" },
		func(p *Profile) { p.StartErased, p.Write = "engine", false },
		func(p *Profile) { p.StartErased, p.Modules.TCM = "transmission", false },
		func(p *Profile) { p.StartErased = "transmission" }, // synthetic TCM has no backing flash
	} {
		p := Builtins()[0]
		edit(&p)
		if err := p.Validate(); err == nil {
			t.Fatalf("accepted invalid recovery profile: %+v", p)
		}
	}
}
