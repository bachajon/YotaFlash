package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/bachajon/YotaFlash/internal/apppaths"
	"github.com/bachajon/YotaFlash/internal/vecu"
)

// runBlackbox serves a Virtual ECU profile to a tool on the network until
// interrupted, printing the annotated capture (without raw frames) as it
// grows. Enter power-cycles the virtual vehicle.
func runBlackbox(cfg vecu.ListenerConfig, dumpDir string) (result error) {
	state := vecu.StateDir()
	store := vecu.OpenStore(state)
	if cfg.Profile == "" {
		cfg.Profile = store.Active()
	}
	p, _, err := store.Find(cfg.Profile)
	if err != nil {
		return err
	}
	v, err := vecu.Resolve(p)
	if err != nil {
		return fmt.Errorf("profile %q: %w", p.Name, err)
	}
	bench, err := v.Bench(v.Engine, v.Gearbox, v.Faults())
	if err != nil {
		return err
	}
	if cfg.Capture == "" {
		cfg.Capture = vecu.SessionPath(apppaths.Root(), time.Now())
	}
	if dumpDir != "" {
		if err := os.MkdirAll(dumpDir, 0700); err != nil {
			return err
		}
		type committedImage struct {
			module string
			data   []byte
			at     time.Time
		}
		images := make(chan committedImage, 4)
		finished := make(chan error, 1)
		go func() {
			var saveErrors error
			for image := range images {
				name := image.module + "-" + image.at.UTC().Format("20060102T150405.000000000Z") + ".bin"
				if err := saveImage(filepath.Join(dumpDir, name), image.data); err != nil {
					fmt.Fprintf(os.Stderr, "Couldn't save committed image %s: %v\n", name, err)
					saveErrors = errors.Join(saveErrors, err)
				}
			}
			finished <- saveErrors
		}()
		bench.OnWrite(func(module string, data []byte) { images <- committedImage{module, data, time.Now()} })
		defer func() { close(images); result = errors.Join(result, <-finished) }()
	}
	var l vecu.Listener
	if err := l.Start(cfg, bench); err != nil {
		return err
	}
	s := l.Status()
	if p.StartErased != "" {
		l.Capture().Note(fmt.Sprintf("Recovery fixture: %s code flash fully erased before the first data record; cold-boot loader active, application silent. Header password retained from the source image. Not a partial-vector brick model.", p.StartErased))
	}
	fmt.Printf("Virtual ECU %q listening (%s) on %s\n", p.Name, s.Mode, s.Addr)
	fmt.Printf("Engine %s · %s\n", v.Info.Engine.Calibration, v.Info.Engine.Source)
	if t := v.Info.Transmission; t != nil {
		fmt.Printf("Transmission %s · %s\n", t.Calibration, t.Source)
	}
	if s.Mode == vecu.ModeJ2534 {
		fmt.Printf("Point the tool's WiCAN J2534 host at one of: %s\n", strings.Join(s.Targets, ", "))
	} else if s.Mode == vecu.ModeSLCAN {
		fmt.Printf("Point the tool's SLCAN TCP address at one of: %s\n", strings.Join(s.Targets, ", "))
	}
	fmt.Printf("Capture: %s\nPress Enter to power-cycle the virtual ECM, Ctrl-C to stop.\n\n", cfg.Capture)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	go func() {
		input := bufio.NewScanner(os.Stdin)
		for input.Scan() {
			if b := l.Bench(); b != nil {
				b.PowerCycle()
			}
		}
	}()
	seq := 0
	show := func() {
		lines, last, skipped := l.Capture().Since(seq, vecu.MaxLines)
		if skipped > 0 {
			fmt.Printf("… %d lines (see the capture file)\n", skipped)
		}
		for _, line := range lines {
			if line.Kind == "tx" || line.Kind == "rx" {
				continue // raw frames go to the file only
			}
			prefix := map[string]string{"note": "# ", "event": "# "}[line.Kind]
			fmt.Printf("(%.3f) %s%s\n", line.T, prefix, line.Text)
		}
		seq = last
	}
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			l.Stop()
			show()
			if err := l.Capture().Err(); err != nil {
				return fmt.Errorf("capture incomplete: %w", err)
			}
			fmt.Printf("\nCapture saved to %s\n", cfg.Capture)
			return nil
		case <-ticker.C:
			show()
			if !l.Running() {
				if s := l.Status(); s.Error != "" {
					return fmt.Errorf("listener stopped: %s", s.Error)
				}
				return nil
			}
		}
	}
}
