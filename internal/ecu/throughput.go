package ecu

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/bachajon/YotaFlash/internal/firmware"
)

// ThroughputSource is the installed calibration's image whose records the
// loader verifies: a BIN (records encoded for the loader's format) or a CUW
// attachment (its own records, for a loader that takes transformed ZV).
type ThroughputSource struct {
	Data    []byte
	Records [][]byte // nil: encode Data
}

// ThroughputPass is one verify-only pass (17) at one frame spacing.
type ThroughputPass struct {
	Gap     time.Duration `json:"gap"`   // requested spacing of consecutive frames
	First   int           `json:"first"` // records verified, inclusive
	Last    int           `json:"last"`
	Bytes   int           `json:"bytes"`  // loader record bytes streamed
	Frames  int           `json:"frames"` // CAN frames sent, status polls included
	Elapsed time.Duration `json:"elapsed"`
	Error   string        `json:"error,omitempty"`
}

// FrameTime is the average time per frame sent.
func (p ThroughputPass) FrameTime() time.Duration {
	if p.Frames == 0 {
		return 0
	}
	return p.Elapsed / time.Duration(p.Frames)
}

// BytesPerSecond is the loader record rate.
func (p ThroughputPass) BytesPerSecond() float64 {
	if p.Elapsed <= 0 {
		return 0
	}
	return float64(p.Bytes) / p.Elapsed.Seconds()
}

// ThroughputReport is what MeasureThroughput found.
type ThroughputReport struct {
	Module      string           `json:"module"`
	Installed   string           `json:"installed"`
	MemoryInfo  []byte           `json:"memoryInfo"`
	Transformed bool             `json:"transformed"`
	Records     int              `json:"records"`     // flash records in the image
	RecordBytes int              `json:"recordBytes"` // their total size; an update streams them twice
	Passes      []ThroughputPass `json:"passes"`
}

// UpdateEstimate is how long a CUW-style update (write and verify passes)
// would stream at a pass's rate, polls and erase excluded.
func (r ThroughputReport) UpdateEstimate(p ThroughputPass) time.Duration {
	rate := p.BytesPerSecond()
	if rate == 0 {
		return 0
	}
	return time.Duration(float64(2*r.RecordBytes) / rate * float64(time.Second))
}

// countingLink counts the frames sent through it.
type countingLink struct {
	Link
	frames int
}

func (c *countingLink) Send(f Frame) error {
	c.frames++
	return c.Link.Send(f)
}

func (c *countingLink) Unwrap() Link { return c.Link }

// MeasureThroughput times the native loader's verify pass (17) without
// erasing or writing: on a cold-booted ECM it arms the loader once, logs in
// with the installed calibration's password and streams the installed
// image's own records for the loader to compare with flash, at each frame
// spacing in gaps over its own run of sample records (0 or less: every
// record). With full set, a last pass verifies every record at the fastest
// spacing that passed. The first failing pass ends the run. Flash is never
// erased, so the ECM runs its calibration again once power-cycled; it waits in
// its loaders until then.
func MeasureThroughput(ctx context.Context, link Link, m Module, source ThroughputSource, gaps []time.Duration, sample int, full bool, notify func(string)) (ThroughputReport, error) {
	report := ThroughputReport{Module: m.Name}
	if len(gaps) == 0 {
		return report, errors.New("no frame spacing to measure")
	}
	size := len(source.Data)
	if !m.Sized(size) {
		return report, fmt.Errorf("a %d-byte image is not a %s image", size, m.Name)
	}
	calibration := firmware.Calibration(source.Data)
	counter := &countingLink{Link: link}
	b := programmingBus{ctx: ctx, link: counter, module: m, fast: simulated(link), notify: notify}
	installed, err := b.readInstalled(size)
	if err != nil {
		return report, fmt.Errorf("installed %s: %w", m.Label(), err)
	}
	report.Installed = installed.calibration()
	if report.Installed != calibration {
		return report, fmt.Errorf("the %s runs %s, not the image's %q: verify the installed calibration's own image", m.Label(), report.Installed, calibration)
	}
	if err = b.arm(); err != nil {
		return report, fmt.Errorf("arm loader: %w", err)
	}
	if err = b.login(installed.password(), []string{installed.calibration()}); err != nil {
		return report, err
	}
	if err = b.nativeSend([]byte{0x3c}, time.Second); err != nil {
		return report, err
	}
	if _, err = b.native(400 * time.Millisecond); err != nil && !errors.Is(err, os.ErrDeadlineExceeded) {
		return report, err
	}
	info, err := b.memoryInfo(size)
	if err != nil {
		return report, err
	}
	report.MemoryInfo, report.Transformed = info, info[7]&0x80 != 0
	records := source.Records
	if records == nil {
		_, records = firmware.NativeRecords(source.Data, report.Transformed)
	} else if !report.Transformed {
		return report, errors.New("CUW records need a loader that takes transformed ZV; use the BIN")
	}
	report.Records = len(records)
	for _, r := range records {
		report.RecordBytes += len(r)
	}
	if sample <= 0 || sample > len(records) {
		sample = len(records)
	}
	pass := func(gap time.Duration, first, last int) error {
		b.frameGap = gap
		p := ThroughputPass{Gap: gap, First: first, Last: last}
		if notify != nil {
			notify(fmt.Sprintf("verify records %d-%d, frames %v apart", first, last, gap))
		}
		counter.frames = 0
		start := time.Now()
		err := b.command([]byte{0x17, byte(first >> 8), byte(first), byte(last >> 8), byte(last), 0xff}, 15*time.Second)
		if err == nil {
			err = b.stream(records[first:last+1], 0x20, "verify")
		}
		p.Elapsed, p.Frames = time.Since(start), counter.frames
		for _, r := range records[first : last+1] {
			p.Bytes += len(r)
		}
		if err != nil {
			p.Error = err.Error()
		}
		report.Passes = append(report.Passes, p)
		return err
	}
	best := time.Duration(-1)
	for i, gap := range gaps {
		first := i * sample % len(records)
		last := min(first+sample, len(records)) - 1
		if err = pass(gap, first, last); err != nil {
			return report, err
		}
		if best < 0 || gap < best {
			best = gap
		}
	}
	if full {
		if err = pass(best, 0, len(records)-1); err != nil {
			return report, err
		}
	}
	return report, nil
}
