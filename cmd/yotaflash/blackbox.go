package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/bachajon/YotaFlash/internal/vecu"
)

// runBlackbox serves a Virtual ECU profile to a tool on the network until
// interrupted, printing the annotated capture (without raw frames) as it
// grows. Enter power-cycles the virtual vehicle.
func runBlackbox(mode, bind string, port int, name, capture string) error {
	state := vecu.StateDir()
	store := vecu.OpenStore(state)
	if name == "" {
		name = store.Active()
	}
	p, _, err := store.Find(name)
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
	if capture == "" {
		capture = vecu.SessionPath(state, time.Now())
	}
	var l vecu.Listener
	if err := l.Start(vecu.ListenerConfig{Mode: mode, Bind: bind, Port: port, Capture: capture, Profile: p.Name}, bench); err != nil {
		return err
	}
	s := l.Status()
	fmt.Printf("Virtual ECU %q listening (%s) on %s\n", p.Name, s.Mode, s.Addr)
	fmt.Printf("Engine %s · %s\n", v.Info.Engine.Calibration, v.Info.Engine.Source)
	if t := v.Info.Transmission; t != nil {
		fmt.Printf("Transmission %s · %s\n", t.Calibration, t.Source)
	}
	if s.Mode == vecu.ModeJ2534 {
		fmt.Printf("Point the tool's WiCAN J2534 host at one of: %s\n", strings.Join(s.Targets, ", "))
	} else {
		fmt.Printf("Point the tool's SLCAN TCP address at one of: %s\n", strings.Join(s.Targets, ", "))
	}
	fmt.Printf("Capture: %s\nPress Enter to power-cycle the virtual ECM, Ctrl-C to stop.\n\n", capture)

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
			fmt.Printf("\nCapture saved to %s\n", capture)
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
