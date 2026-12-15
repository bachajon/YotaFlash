package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/bachajon/YotaFlash/internal/firmware"
)

func TestIntegrationCUWCommands(t *testing.T) {
	path := filepath.Join("..", "..", "cuw", "T-0012-21 - 04B82.cuw")
	if _, err := os.Stat(path); err != nil {
		t.Skip("the repository ships no CUW packages; this needs one in cuw/")
	}
	out := t.TempDir()
	if err := runCUW([]string{"decode", path, out}); err != nil {
		t.Fatal(err)
	}
	images, err := firmware.LoadImages(path)
	if err != nil {
		t.Fatal(err)
	}
	engine, err := firmware.SelectImage(images, "engine", "")
	if err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(out, "prepared.bin")
	if err := prepare(path, output, "", true, imageOptions{module: "engine"}); err != nil {
		t.Fatal(err)
	}
	prepared, err := os.ReadFile(output)
	if err != nil || !bytes.Equal(prepared, engine.Data) {
		t.Fatalf("prepared engine differs from factory BIN: %v", err)
	}
	if err := prepare(path, output, "", true, imageOptions{module: "engine"}); err == nil {
		t.Fatal("overwrote prepared image")
	}
	prepared[0x40000] ^= 1
	profile, err := firmware.Lookup(prepared)
	if err != nil {
		t.Fatal(err)
	}
	modified, err := firmware.Fix(prepared, profile)
	if err != nil {
		t.Fatal(err)
	}
	replacement := filepath.Join(out, "replacement.bin")
	if err = os.WriteFile(replacement, modified, 0600); err != nil {
		t.Fatal(err)
	}
	index := "1"
	if images[0].Module != "engine" {
		index = "2"
	}
	rebuilt := filepath.Join(out, "rebuilt.cuw")
	if err := runCUW([]string{"reencode", "-attachment", index + "=" + replacement, path, rebuilt}); err != nil {
		t.Fatal(err)
	}
	replaced, err := firmware.LoadImages(rebuilt)
	if err != nil {
		t.Fatal(err)
	}
	updated, err := firmware.SelectImage(replaced, "engine", engine.Calibration)
	if err != nil || !bytes.Equal(updated.Data, modified) {
		t.Fatalf("decoded replacement did not match: %v", err)
	}
	for i, original := range images {
		if original.Module != "engine" && !bytes.Equal(replaced[i].Data, original.Data) {
			t.Fatalf("changed unrelated attachment %d", i+1)
		}
	}
}
