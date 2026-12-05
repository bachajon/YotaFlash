package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/bachajon/YotaFlash/internal/ecu"
	"github.com/bachajon/YotaFlash/internal/firmware"
)

// defaultGaps are the frame spacings -throughput tries, slowest first: the
// writer's spacing, then toward the 500 kbit/s bus's ~0.25 ms per frame.
const defaultGaps = "1ms,600us,450us,350us,300us,250us"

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
