package main

import (
	"encoding/binary"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/bachajon/YotaFlash/internal/firmware"
)

type imageOptions struct {
	module, calibration, stock, reference string
	inspect, adlerOnly                    bool
}

func describeImage(image firmware.Image, profile firmware.Profile, profileErr error) {
	status := "unknown profile"
	if profileErr == nil {
		stored, _ := firmware.Stored(image.Data)
		actual, err := firmware.Calculate(image.Data, profile)
		if err == nil && stored == actual {
			status = "match"
			if !firmware.Verified(image.Data) {
				status = "match (unverified calibration, self-checked)"
			}
		} else {
			status = "mismatch"
		}
	} else if _, err := firmware.SelfCheck(image.Data); err == nil {
		status = "match (unverified calibration, self-checked)"
	} else if _, err := firmware.Rule(image.Data); err == nil {
		status = "mismatch"
	}
	fmt.Printf("%s: %s / %s / %#x bytes / %s / ROM checksums %s\n", image.Name, image.Calibration, image.Module, len(image.Data), image.Format, status)
	if target := image.Target; target != nil {
		fmt.Printf("  CUW: %s, CPU type %s, factory source CIDs: %s\n", target.Protocol, target.CPUType, strings.Join(target.Sources, ", "))
	}
}

func prepare(input, output, record string, correct bool, options imageOptions) error {
	images, err := firmware.LoadImages(input)
	if err != nil {
		return err
	}
	selected := options.module != "" || options.calibration != "" || options.stock != "" || options.reference != ""
	report := options.inspect || !correct && record == "" && !selected && (len(images) != 1 || images[0].Target != nil)
	if report && !selected {
		for _, image := range images {
			profile, err := firmware.Lookup(image.Data)
			describeImage(image, profile, err)
		}
		return nil
	}
	image, err := firmware.SelectImage(images, options.module, options.calibration)
	if err != nil {
		return err
	}
	profile, profileErr := firmware.Lookup(image.Data)
	switch {
	case profileErr == nil:
	case !correct:
		// An unlisted calibration is planned and reported on its own checksums.
		profile, profileErr = firmware.SelfCheck(image.Data)
	default:
		profileErr = fmt.Errorf("%s is not a verified calibration; pass -checksum-reference with its unedited image", image.Calibration)
	}
	if options.stock != "" {
		sources, err := firmware.LoadImages(options.stock)
		if err != nil {
			return err
		}
		source, err := firmware.SelectImage(sources, "", "")
		if err != nil {
			return err
		}
		if source.Format != "plaintext BIN" {
			return fmt.Errorf("stock reference must be a plaintext BIN")
		}
		if source.Calibration == image.Calibration {
			profile, profileErr = image.ProfileFrom(source)
			if profileErr != nil {
				return profileErr
			}
		} else {
			listed := image.Target != nil && slices.Contains(image.Target.Sources, source.CID())
			fmt.Fprintf(os.Stderr, "Stock reference %s: factory source match %t\n", source.Calibration, listed)
		}
	}
	if options.reference != "" {
		sources, err := firmware.LoadImages(options.reference)
		if err != nil {
			return err
		}
		source, err := firmware.SelectImage(sources, image.Module, image.Calibration)
		if err != nil {
			return err
		}
		if source.Format == "native ZV" {
			return fmt.Errorf("checksum reference must be a plaintext BIN or factory CUW")
		}
		profile, profileErr = image.ProfileFrom(source)
		if profileErr != nil {
			return profileErr
		}
	}
	if report {
		describeImage(image, profile, profileErr)
		return nil
	}
	if options.adlerOnly {
		checksum, err := firmware.Calculate(image.Data, firmware.Profile{Size: len(image.Data)})
		if err != nil {
			return err
		}
		binary.LittleEndian.PutUint32(image.Data[0x3084:], checksum.U32)
		return saveImage(output, image.Data)
	}
	if profileErr != nil {
		return profileErr
	}
	if correct {
		data, err := firmware.Fix(image.Data, profile)
		if err != nil {
			return err
		}
		return saveImage(output, data)
	}
	plan, err := firmware.PlanWithProfile(image.Data, profile)
	if err != nil {
		return err
	}
	if record != "" {
		data, err := os.ReadFile(record)
		if err != nil {
			return err
		}
		var saved firmware.Plan
		if err = json.Unmarshal(data, &saved); err != nil {
			return err
		}
		if saved != plan {
			return fmt.Errorf("image does not match verification plan")
		}
		fmt.Println("Recovery image matches verification plan")
		return nil
	}
	return json.NewEncoder(os.Stdout).Encode(plan)
}

type replacementFlags []string

func (r *replacementFlags) String() string         { return strings.Join(*r, ", ") }
func (r *replacementFlags) Set(value string) error { *r = append(*r, value); return nil }

func runCUW(args []string) error {
	if len(args) < 2 {
		return fmt.Errorf("usage: yotaflash cuw inspect FILE | decode FILE DIRECTORY | reencode [-attachment INDEX=BIN] FILE OUTPUT")
	}
	command := args[0]
	flags := flag.NewFlagSet("cuw "+command, flag.ContinueOnError)
	var replacements replacementFlags
	if command == "reencode" {
		flags.Var(&replacements, "attachment", "replace one 1-based attachment with a plaintext BIN")
	}
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	expected := 2
	if command == "inspect" {
		expected = 1
	}
	if flags.NArg() != expected || command != "inspect" && command != "decode" && command != "reencode" {
		return fmt.Errorf("invalid cuw command or argument count")
	}
	data, err := os.ReadFile(flags.Arg(0))
	if err != nil {
		return err
	}
	container, err := firmware.ParseCUW(data)
	if err != nil {
		return err
	}
	switch command {
	case "inspect", "decode":
		images, err := container.Images()
		if err != nil {
			return err
		}
		if command == "decode" {
			if err := os.MkdirAll(flags.Arg(1), 0755); err != nil {
				return err
			}
		}
		for index, image := range images {
			if command == "inspect" {
				profile, err := firmware.Lookup(image.Data)
				describeImage(image, profile, err)
				continue
			}
			// Use the validated calibration and index, independent of manifest filenames.
			path := filepath.Join(flags.Arg(1), fmt.Sprintf("%02d-%s.bin", index+1, image.Calibration))
			if err := saveImage(path, image.Data); err != nil {
				return err
			}
		}
	case "reencode":
		seen := map[int]bool{}
		for _, spec := range replacements {
			text, path, ok := strings.Cut(spec, "=")
			index, err := strconv.Atoi(text)
			if !ok || err != nil || index < 1 || index > len(container.Attachments) || seen[index] {
				return fmt.Errorf("expected a unique -attachment INDEX=BIN for an existing attachment")
			}
			seen[index] = true
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			payload, err := firmware.EncodeCUWPayload(data)
			if err != nil {
				return err
			}
			container.Attachments[index-1].Payload = payload
		}
		if _, err := container.Images(); err != nil {
			return err
		}
		output, err := firmware.BuildCUW(container)
		if err != nil {
			return err
		}
		return saveImage(flags.Arg(1), output)
	}
	return nil
}
