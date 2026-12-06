// genregistry maintains internal/registry/calibrations.json from the Toyota
// CUW packages in cuw/ and from extra verified images given with -image.
//
//	go run ./tools/genregistry [-image file.bin ...]
//
// It merges: entries it derives are updated, fields it does not derive
// (XDF assignments, hardware, notes, hand-added images and calibrations) are kept, so the
// JSON stays hand-editable and users can add verified SHA-256s by pull
// request without the packages themselves.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/bachajon/YotaFlash/internal/ecu"
	"github.com/bachajon/YotaFlash/internal/firmware"
)

type CUWRef struct {
	File        string `json:"file"`
	SHA256      string `json:"sha256"`
	Attachment  string `json:"attachment"`
	ImageSHA256 string `json:"image_sha256,omitempty"`
}

type Entry struct {
	ID       string   `json:"id"`                // firmware.Calibration form, e.g. 89663-04B33-
	Module   string   `json:"module"`            // engine or transmission
	Size     int      `json:"size"`              // image bytes
	XDF      string   `json:"xdf,omitempty"`     // the bundled XDF that describes it
	Images   []string `json:"images,omitempty"`  // SHA-256 of known-good images
	Updates  []string `json:"updates,omitempty"` // calibrations the CUW applies to
	CUWs     []CUWRef `json:"cuws,omitempty"`    // packages that install it
	Hardware []string `json:"hardware,omitempty"`
	Notes    string   `json:"notes,omitempty"`
}

type Registry struct {
	Version      int     `json:"version"`
	Calibrations []Entry `json:"calibrations"`
}

const path = "internal/registry/calibrations.json"

func main() {
	var images multiFlag
	flag.Var(&images, "image", "a verified plaintext image to add to its calibration's entry")
	flag.Parse()

	var reg Registry
	if data, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(data, &reg); err != nil {
			fatal("%s: %v", path, err)
		}
	}
	reg.Version = 1
	byID := map[string]*Entry{}
	for i := range reg.Calibrations {
		byID[reg.Calibrations[i].ID] = &reg.Calibrations[i]
	}

	// Without packages (the repository ships none) the registry keeps its
	// entries as they are and only the derived files are rewritten.
	cuws, _ := filepath.Glob("cuw/*.cuw")
	sort.Strings(cuws)
	for _, file := range cuws {
		data, err := os.ReadFile(file)
		if err != nil {
			fatal("%v", err)
		}
		update, err := ecu.CheckCUW(data)
		if err != nil {
			fatal("%s: %v", file, err)
		}
		sum := sha256.Sum256(data)
		for _, part := range update.Parts {
			cal := firmware.Calibration(part.Image.Data)
			if cal == "" {
				fatal("%s %s: no calibration ID", file, part.Module.Name)
			}
			e := byID[cal]
			if e == nil {
				e = &Entry{ID: cal}
				byID[cal] = e
				reg.Calibrations = append(reg.Calibrations, *e)
				e = &reg.Calibrations[len(reg.Calibrations)-1]
				for i := range reg.Calibrations { // slice growth moved the backing array
					byID[reg.Calibrations[i].ID] = &reg.Calibrations[i]
				}
			}
			e.Module = part.Module.Name
			e.Size = len(part.Image.Data)
			imageSum := sha256.Sum256(part.Image.Data)
			e.Images = add(e.Images, hex.EncodeToString(imageSum[:]))
			e.Updates = union(e.Updates, part.Sources())
			e.CUWs = addCUW(e.CUWs, CUWRef{File: filepath.Base(file), SHA256: hex.EncodeToString(sum[:]), Attachment: part.Module.Name, ImageSHA256: hex.EncodeToString(imageSum[:])})
		}
	}

	for _, file := range images {
		data, err := os.ReadFile(file)
		if err != nil {
			fatal("%v", err)
		}
		cal := firmware.Calibration(data)
		if cal == "" {
			fatal("%s: no calibration ID", file)
		}
		e := byID[cal]
		if e == nil {
			reg.Calibrations = append(reg.Calibrations, Entry{ID: cal})
			e = &reg.Calibrations[len(reg.Calibrations)-1]
			for i := range reg.Calibrations {
				byID[reg.Calibrations[i].ID] = &reg.Calibrations[i]
			}
		}
		if e.Module == "" {
			if m, err := ecu.ModuleOf(data); err == nil {
				e.Module = m.Name
			}
		}
		if e.Size == 0 {
			e.Size = len(data)
		}
		sum := sha256.Sum256(data)
		e.Images = add(e.Images, hex.EncodeToString(sum[:]))
	}

	for i := range reg.Calibrations {
		e := &reg.Calibrations[i]
		sort.Strings(e.Images)
		sort.Strings(e.Updates)
		sort.Strings(e.Hardware)
		sort.Slice(e.CUWs, func(a, b int) bool {
			if e.CUWs[a].File != e.CUWs[b].File {
				return e.CUWs[a].File < e.CUWs[b].File
			}
			return e.CUWs[a].Attachment < e.CUWs[b].Attachment
		})
	}
	sort.Slice(reg.Calibrations, func(a, b int) bool { return reg.Calibrations[a].ID < reg.Calibrations[b].ID })

	out, err := json.MarshalIndent(reg, "", "  ")
	if err != nil {
		fatal("%v", err)
	}
	if err := os.WriteFile(path, append(out, '\n'), 0o644); err != nil {
		fatal("%v", err)
	}
	fmt.Printf("%s: %d calibrations\n", path, len(reg.Calibrations))

	// cuw/SHA256SUMS lets anyone check a downloaded package with the
	// standard tools: sha256sum -c cuw/SHA256SUMS (hashes only, no content).
	sums := map[string]string{}
	for _, e := range reg.Calibrations {
		for _, ref := range e.CUWs {
			if old, ok := sums[ref.File]; ok && old != ref.SHA256 {
				fatal("%s: two SHA-256s (%s, %s)", ref.File, old, ref.SHA256)
			}
			sums[ref.File] = ref.SHA256
		}
	}
	var names []string
	for name := range sums {
		names = append(names, name)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, name := range names {
		fmt.Fprintf(&b, "%s  %s\n", sums[name], name)
	}
	if err := os.WriteFile("cuw/SHA256SUMS", []byte(b.String()), 0o644); err != nil {
		fatal("%v", err)
	}
	fmt.Printf("cuw/SHA256SUMS: %d packages\n", len(names))
}

type multiFlag []string

func (m *multiFlag) String() string { return fmt.Sprint([]string(*m)) }
func (m *multiFlag) Set(v string) error {
	*m = append(*m, v)
	return nil
}

func add(list []string, v string) []string {
	for _, s := range list {
		if s == v {
			return list
		}
	}
	return append(list, v)
}

func union(list, more []string) []string {
	for _, v := range more {
		list = add(list, v)
	}
	return list
}

func addCUW(list []CUWRef, ref CUWRef) []CUWRef {
	for i, r := range list {
		if r.SHA256 == ref.SHA256 && r.Attachment == ref.Attachment {
			list[i].ImageSHA256 = ref.ImageSHA256
			return list
		}
	}
	return append(list, ref)
}

func fatal(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "genregistry: "+format+"\n", args...)
	os.Exit(1)
}
