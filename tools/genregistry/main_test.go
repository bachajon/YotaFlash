package main

import "testing"

func TestAddCUWPreservesAndUpdatesProfile(t *testing.T) {
	r := CUWRef{File: "test.cuw", SHA256: "hash", Attachment: "engine", ProgrammingProfile: "0P5-CAN86"}
	ref := r
	ref.ProgrammingProfile = ""
	got := addCUW([]CUWRef{r}, ref)
	if len(got) != 1 || got[0].ProgrammingProfile != r.ProgrammingProfile {
		t.Fatalf("lost annotation: %+v", got)
	}
	ref.ProgrammingProfile = "0P5-CAN87"
	got = addCUW(got, ref)
	if len(got) != 1 || got[0].ProgrammingProfile != ref.ProgrammingProfile {
		t.Fatalf("duplicate or stale annotation: %+v", got)
	}
	ref.Attachment = "transmission"
	if len(addCUW(got, ref)) != 2 {
		t.Fatal("lost separate attachment")
	}
}
