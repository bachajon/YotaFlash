package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"time"

	"github.com/bachajon/YotaFlash/internal/ecu"
	"github.com/bachajon/YotaFlash/internal/firmware"
)

// defaultGaps are the frame spacings -throughput tries, slowest first: the
// writer's spacing, then toward the 500 kbit/s bus's ~0.25 ms per frame.
const defaultGaps = "1ms,600us,450us,350us,300us,250us"

func parseVerifyPages(text string) ([]int, error) {
	var pages []int
	for _, field := range strings.Split(text, ",") {
		field = strings.TrimSpace(field)
		if field == "" {
			return nil, fmt.Errorf("empty native record in %q", text)
		}
		page, err := strconv.ParseInt(field, 0, 32)
		if err != nil || page < 0 {
			return nil, fmt.Errorf("invalid native record %q (use decimal or 0x-prefixed hexadecimal)", field)
		}
		pages = append(pages, int(page))
	}
	return pages, nil
}

// verifyPages compares selected native 4 KiB records with a BIN (or a CUW
// attachment) and never sends an erase, write, finalizer, or session close.
func verifyPages(address, input, module, pageList string) error {
	data, err := os.ReadFile(input)
	if err != nil {
		return err
	}
	pages, err := parseVerifyPages(pageList)
	if err != nil {
		return err
	}
	var m ecu.Module
	var source ecu.ThroughputSource
	if firmware.IsCUW(data) {
		update, err := ecu.CheckCUW(data)
		if err != nil {
			return err
		}
		if module == "" {
			module = ecu.Engine.Name
		}
		update, err = update.Select(module)
		if err != nil {
			return err
		}
		part := update.Parts[0]
		m, source = part.Module, ecu.ThroughputSource{Data: part.Image.Data, Records: part.Image.Records}
	} else {
		m, err = ecu.ModuleOf(data)
		if err != nil {
			return err
		}
		if module != "" {
			want, err := ecu.ModuleNamed(module)
			if err != nil || want.Name != m.Name {
				return fmt.Errorf("%s is a %s image, not %s", firmware.Calibration(data), m.Name, module)
			}
		}
		source = ecu.ThroughputSource{Data: data}
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	link, err := ecu.Open(address)
	if err != nil {
		return err
	}
	defer link.Close()
	fmt.Fprintf(os.Stderr, "Selected-page loader probe on %s, %s %s: nothing is erased or written.\n", address, m.Name, firmware.Calibration(source.Data))
	report, err := ecu.VerifyPages(ctx, link, m, source, pages, func(note string) {
		if note == "security_delay" {
			note = "Security lockout after power-up (7F 27 37); asking again every second for up to 10 s"
		}
		fmt.Fprintln(os.Stderr, note)
	})
	if report.Installed != "" {
		fmt.Printf("%s: installed %s, loader memory % X, %d records\n", report.Module, report.Installed, report.MemoryInfo, report.Records)
		for _, p := range report.Passes {
			status := "MATCH"
			if p.Mismatch {
				status = "MISMATCH"
			}
			if p.Error != "" {
				status = "ERROR: " + p.Error
			}
			start := p.First * firmware.PageSize
			end := start + firmware.PageSize - 1
			fmt.Printf("record 0x%03X [%#06x-%#06x]: %s\n", p.First, start, end, status)
		}
	}
	if report.MemoryInfo != nil || len(report.Passes) > 0 {
		fmt.Println("The ECM remains in its loader session; power-cycle it before anything else.")
	}
	return err
}

// patchPages first fingerprints the selected records, then—only when every
// selected record matches—applies the experimental narrow erase/write path to
// the same loader session. This is intentionally a bench-only command; it is
// not a substitute for a normal full-image write.
func patchPages(address, input, module, pageList string, loaderOpen bool) error {
	data, err := os.ReadFile(input)
	if err != nil {
		return err
	}
	pages, err := parseVerifyPages(pageList)
	if err != nil {
		return err
	}
	var m ecu.Module
	var source ecu.ThroughputSource
	if firmware.IsCUW(data) {
		update, err := ecu.CheckCUW(data)
		if err != nil {
			return err
		}
		if module == "" {
			module = ecu.Engine.Name
		}
		update, err = update.Select(module)
		if err != nil {
			return err
		}
		part := update.Parts[0]
		m, source = part.Module, ecu.ThroughputSource{Data: part.Image.Data, Records: part.Image.Records}
	} else {
		m, err = ecu.ModuleOf(data)
		if err != nil {
			return err
		}
		if module != "" {
			want, err := ecu.ModuleNamed(module)
			if err != nil || want.Name != m.Name {
				return fmt.Errorf("%s is a %s image, not %s", firmware.Calibration(data), m.Name, module)
			}
		}
		source = ecu.ThroughputSource{Data: data}
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	link, err := ecu.Open(address)
	if err != nil {
		return err
	}
	defer link.Close()
	if !loaderOpen {
		fmt.Fprintf(os.Stderr, "Selected-page unlock test on %s, %s %s: verifying before any erase.\n", address, m.Name, firmware.Calibration(source.Data))
		report, err := ecu.VerifyPages(ctx, link, m, source, pages, func(note string) {
			if note == "security_delay" {
				note = "Security lockout after power-up (7F 27 37); asking again every second for up to 10 s"
			}
			fmt.Fprintln(os.Stderr, note)
		})
		if err != nil {
			return err
		}
		for _, pass := range report.Passes {
			if pass.Mismatch {
				return fmt.Errorf("record 0x%03X did not match the supplied target; no patch was attempted", pass.First)
			}
		}
	} else {
		fmt.Fprintf(os.Stderr, "Using the already logged-in loader on %s; selected records were matched by the preceding probe.\n", address)
	}
	fmt.Fprintln(os.Stderr, "All selected records matched; applying the narrow patch in the existing loader session.")
	if err := ecu.PatchNativePages(ctx, link, m, source, pages, func(note string) { fmt.Fprintln(os.Stderr, note) }); err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "Selected records were verified after writing. Power-cycle the ECM before testing the application.")
	return nil
}

// measureThroughput times verify-only passes over the installed image (a BIN,
// or the CUW attachment for module) and prints each pass. The ECM then waits
// in its loaders until it is power-cycled.
func measureThroughput(address, input, module, gapList string, sample int, full bool) error {
	data, err := os.ReadFile(input)
	if err != nil {
		return err
	}
	var gaps []time.Duration
	for _, field := range strings.Split(gapList, ",") {
		gap, err := time.ParseDuration(strings.TrimSpace(field))
		if err != nil || gap <= 0 || gap > 10*time.Millisecond {
			return fmt.Errorf("invalid frame spacing %q (e.g. 1ms or 300us)", field)
		}
		gaps = append(gaps, gap)
	}
	var m ecu.Module
	var source ecu.ThroughputSource
	if firmware.IsCUW(data) {
		update, err := ecu.CheckCUW(data)
		if err == nil {
			if module == "" {
				module = ecu.Engine.Name
			}
			update, err = update.Select(module)
		}
		if err != nil {
			return err
		}
		part := update.Parts[0]
		m, source = part.Module, ecu.ThroughputSource{Data: part.Image.Data, Records: part.Image.Records}
	} else {
		if m, err = ecu.ModuleOf(data); err != nil {
			return err
		}
		if module != "" {
			if want, err := ecu.ModuleNamed(module); err != nil || want.Name != m.Name {
				return fmt.Errorf("%s is a %s image, not %s", firmware.Calibration(data), m.Name, module)
			}
		}
		source = ecu.ThroughputSource{Data: data}
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	link, err := ecu.Open(address)
	if err != nil {
		return err
	}
	defer link.Close()
	fmt.Fprintf(os.Stderr, "Verify-only throughput test on %s, %s %s: nothing is erased or written.\n", address, m.Name, firmware.Calibration(source.Data))
	report, err := ecu.MeasureThroughput(ctx, link, m, source, gaps, sample, full, func(note string) {
		if note == "security_delay" {
			note = "Security lockout after power-up (7F 27 37); asking again every second for up to 10 s"
		}
		fmt.Fprintln(os.Stderr, note)
	})
	if report.MemoryInfo != nil {
		fmt.Printf("%s: loader %s, memory info % X, %d records, %d record bytes (an update streams them twice)\n",
			report.Module, report.Installed, report.MemoryInfo, report.Records, report.RecordBytes)
		if len(report.Passes) > 0 && !report.Passes[0].AdapterISO {
			fmt.Printf("%-8s %-11s %8s %9s %10s %8s %13s\n", "spacing", "records", "frames", "time", "per frame", "KiB/s", "update est.")
		}
		for _, p := range report.Passes {
			if p.AdapterISO {
				fmt.Printf("adapter ISO-TP: records %d-%d, %d payload submissions, %s, %.1f KiB/s", p.First, p.Last, p.PDUs, p.Elapsed.Round(time.Millisecond), p.BytesPerSecond()/1024)
				if p.Error != "" {
					fmt.Printf(" FAILED: %s", p.Error)
				}
				fmt.Println()
				continue
			}
			line := fmt.Sprintf("%-8v %-11s %8d %9s %10s %8.1f %13s", p.Gap, fmt.Sprintf("%d-%d", p.First, p.Last), p.Frames,
				p.Elapsed.Round(time.Millisecond), p.FrameTime().Round(time.Microsecond), p.BytesPerSecond()/1024, report.UpdateEstimate(p).Round(time.Second))
			if p.Error != "" {
				line = fmt.Sprintf("%-8v %-11s %8d %9s  FAILED: %s", p.Gap, fmt.Sprintf("%d-%d", p.First, p.Last), p.Frames, p.Elapsed.Round(time.Millisecond), p.Error)
			}
			fmt.Println(line)
		}
	}
	if report.Passes != nil || report.MemoryInfo != nil {
		fmt.Println("The ECM now waits in its loaders: power-cycle it before anything else.")
	}
	if err == nil {
		fmt.Println("Verify passed for the tested records and spacing. A full matching pass checks data transfer and comparison under current conditions. Erase/program reliability still requires separate validation.")
	}
	return err
}
