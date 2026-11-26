package ecu

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"
)

// LoaderReport is what one core's native loader says about itself.
type LoaderReport struct {
	Module      string `json:"module"`      // "engine" or "transmission"
	Installed   string `json:"installed"`   // the calibration the application reported before the arm
	Loader      string `json:"loader"`      // the loader's identity after login (it must match Installed)
	MemoryInfo  []byte `json:"memoryInfo"`  // GetMemoryInfo's 9 bytes
	Start       int    `json:"start"`       // first flash address
	End         int    `json:"end"`         // last flash address, inclusive
	Transformed bool   `json:"transformed"` // bit 7 of byte 7: the loader takes transformed ZV
	Error       string `json:"error,omitempty"`
}

// MemoryText formats a GetMemoryInfo reply, e.g. "00 00 00 17 FF FF 04 9C 01".
func (r LoaderReport) MemoryText() string { return fmt.Sprintf("% X", r.MemoryInfo) }

// ProbeLoaders arms a cold-booted ECM, logs in to each core's native loader
// with its installed calibration's password and reads the loader's memory map
// (76), the TCM first as Toyota's tool does, then stops: nothing is erased or
// written. Both cores stay in their loaders until the ECM is power-cycled. A
// TCM that does not answer is left out; the engine must answer. notify, if
// set, receives notes such as "security_delay".
func ProbeLoaders(ctx context.Context, link Link, notify func(string)) ([]LoaderReport, error) {
	b := programmingBus{ctx: ctx, link: link, fast: simulated(link), notify: notify}
	type core struct {
		module    Module
		size      int
		installed metadata
	}
	var cores []core
	for _, m := range []Module{Transmission, Engine} {
		size, err := DetectModuleSize(ctx, link, m)
		if err == nil {
			b.module = m
			var installed metadata
			if installed, err = b.readInstalled(size); err == nil {
				cores = append(cores, core{m, size, installed})
				continue
			}
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if m.Name == Engine.Name {
			return nil, fmt.Errorf("installed %s: %w", m.Label(), err)
		}
	}
	// The arm needs the TCM to answer when it is probed.
	b.module = cores[0].module
	if err := b.arm(); err != nil {
		return nil, fmt.Errorf("arm loader: %w", err)
	}
	var reports []LoaderReport
	for _, c := range cores {
		b.module = c.module
		report := LoaderReport{Module: c.module.Name, Installed: c.installed.calibration()}
		info, loader, err := b.probeLoader(c.installed)
		report.Loader = loader
		if err == nil {
			report.MemoryInfo = info
			report.Start = int(info[0])<<16 | int(info[1])<<8 | int(info[2])
			report.End = int(info[3])<<16 | int(info[4])<<8 | int(info[5])
			report.Transformed = info[7]&0x80 != 0
			err = validateMemory(info, c.size)
		}
		if err != nil {
			report.Error = err.Error()
		}
		reports = append(reports, report)
	}
	return reports, nil
}

// probeLoader logs in to the core's loader and reads its memory map.
func (b programmingBus) probeLoader(installed metadata) (info []byte, loader string, err error) {
	if err = b.login(installed.password(), []string{installed.calibration()}); err != nil {
		return nil, "", err
	}
	loader = installed.calibration()
	// Toyota acknowledges the loader identity (3C) before asking for the map.
	if err = b.nativeSend([]byte{0x3c}, time.Second); err != nil {
		return nil, loader, err
	}
	if _, err = b.native(400 * time.Millisecond); err != nil && !errors.Is(err, os.ErrDeadlineExceeded) {
		return nil, loader, err
	}
	info, err = b.rawMemoryInfo(nil)
	if err == nil && len(info) != 9 {
		err = fmt.Errorf("memory info is %d bytes, not 9: % X", len(info), info)
	}
	return info, loader, err
}
