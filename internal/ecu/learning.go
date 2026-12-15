package ecu

import (
	"context"
	"fmt"
	"time"
)

// ResetLearning clears a module's learned values the way Techstream does,
// as captured on the 2017 bench ECM on November 25, 2026. No SecurityAccess.
//
// Engine (Engine > Utility): in the default session, routine 0x1183 started
// with option 5A, the functional OBD clear (04), then the routine's result
// (02 on the bench). TCM (Transmission > Utility > Reset Memory, the ECT's
// learned shift and lock-up values): in the extended session, routine 0x1187,
// whose result reads 01 while it runs (about 5 s) and 00 when done.
// progress, if set, receives notes while the TCM's reset runs.
func ResetLearning(ctx context.Context, link Link, m Module, progress func(string)) error {
	switch m.Name {
	case Engine.Name:
		return resetEngineLearning(ctx, link)
	case Transmission.Name:
		return resetTransmissionLearning(ctx, link, progress)
	}
	return fmt.Errorf("no learned-value reset for %q", m.Name)
}

// routine sends a request and requires its positive reply.
func routine(ctx context.Context, link Link, to address, req []byte) ([]byte, error) {
	reply, err := transact(ctx, link, to, req)
	if err != nil {
		return nil, err
	}
	if reply[0] != req[0]+0x40 {
		return nil, fmt.Errorf("% X refused: % X", req, reply)
	}
	return reply, nil
}

func resetEngineLearning(ctx context.Context, link Link) error {
	for _, req := range [][]byte{{0x10, 1}, {0x31, 1, 0x11, 0x83, 0x5a}} {
		if _, err := routine(ctx, link, toyota, req); err != nil {
			return fmt.Errorf("engine learned-value reset: %w", err)
		}
	}
	if _, err := routine(ctx, link, obd, []byte{0x04}); err != nil {
		return fmt.Errorf("engine learned-value reset, clearing codes: %w", err)
	}
	reply, err := routine(ctx, link, toyota, []byte{0x31, 3, 0x11, 0x83})
	if err != nil {
		return fmt.Errorf("engine learned-value reset result: %w", err)
	}
	if len(reply) < 5 || reply[4] != 2 {
		return fmt.Errorf("engine learned-value reset reported % X (02 means done)", reply)
	}
	return nil
}

// tcmResetTimeout bounds the TCM's reset; it took about 5 s on the bench.
const tcmResetTimeout = 30 * time.Second

func resetTransmissionLearning(ctx context.Context, link Link, progress func(string)) error {
	for _, req := range [][]byte{{0x10, 1}, {0x10, 3}, {0x31, 1, 0x11, 0x87}} {
		if _, err := routine(ctx, link, gearbox, req); err != nil {
			return fmt.Errorf("TCM Reset Memory: %w", err)
		}
	}
	defer transact(context.Background(), link, gearbox, []byte{0x10, 1})
	if progress != nil {
		progress("The TCM is clearing its learned values")
	}
	fast := simulated(link)
	deadline := time.Now().Add(tcmResetTimeout)
	for {
		if !fast {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(250 * time.Millisecond):
			}
		}
		reply, err := routine(ctx, link, gearbox, []byte{0x31, 3, 0x11, 0x87})
		if err != nil {
			return fmt.Errorf("TCM Reset Memory result: %w", err)
		}
		switch {
		case len(reply) >= 5 && reply[4] == 0:
			return nil
		case len(reply) < 5 || reply[4] != 1:
			return fmt.Errorf("TCM Reset Memory reported % X (01 running, 00 done)", reply)
		case !time.Now().Before(deadline):
			return fmt.Errorf("TCM Reset Memory still running after %s", tcmResetTimeout)
		}
	}
}
