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
	AllowMismatch bool // full comparison may differ from installed calibration; transfer must complete
	Data          []byte
	Records       [][]byte              // nil: encode Data
	Progress      func(done, total int) // optional image-byte progress for UI clients
	// BlockProgress reports completed native 4 KiB comparisons during a
	// detailed verify. Unlike Progress, it advances only after a whole record
	// has been checked, so callers can display discrete block progress.
	BlockProgress func(done, total int)
}

// ThroughputPass is one verify-only pass (17) at one frame spacing.
type ThroughputPass struct {
	Mismatch   bool          `json:"mismatch,omitempty"`
	Gap        time.Duration `json:"gap"`   // requested spacing of consecutive frames
	First      int           `json:"first"` // records verified, inclusive
	Last       int           `json:"last"`
	Bytes      int           `json:"bytes"` // record bytes in a successful pass; zero on failure
	AdapterISO bool          `json:"adapterISO"`
	PDUs       int           `json:"pdus"`
	Frames     int           `json:"frames"` // CAN frames sent, status polls included
	Elapsed    time.Duration `json:"elapsed"`
	Error      string        `json:"error,omitempty"`
}

// BlockComparison is the result of one native 4 KiB record comparison. Page is
// the loader's record number, and Offset is its byte offset in the image. A
// detailed dry run populates one entry per record; entries after a transport
// failure are intentionally absent so callers can display them as unchecked.
type BlockComparison struct {
	Page   int    `json:"page"`
	Offset int    `json:"offset"`
	Status string `json:"status"` // match, different, or error
	Bytes  int    `json:"bytes,omitempty"`
	Error  string `json:"error,omitempty"`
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
	Module        string            `json:"module"`
	Installed     string            `json:"installed"`
	TargetAdler32 string            `json:"targetAdler32,omitempty"`
	TargetSHA256  string            `json:"targetSHA256,omitempty"`
	MemoryInfo    []byte            `json:"memoryInfo"`
	Transformed   bool              `json:"transformed"`
	Records       int               `json:"records"`     // flash records in the image
	RecordBytes   int               `json:"recordBytes"` // their total size; an update streams them twice
	Passes        []ThroughputPass  `json:"passes"`
	Blocks        []BlockComparison `json:"blocks,omitempty"`
}

// VerifyPages compares only the selected native 4 KiB records with the
// installed flash using loader command 17. It is intentionally narrower than
// VerifyAll: a mismatch is reported on the individual pass and does not abort
// the remaining selected pages, while transport and loader errors still stop
// the probe. The loader is left open when this returns; no erase, write,
// finalizer, application restart, or comparison-session close is sent.
//
// The page numbers are native record indexes, not byte offsets. For example,
// page 1 covers 0x1000-0x1fff and page 0x52 covers 0x52000-0x52fff.
func VerifyPages(ctx context.Context, link Link, m Module, source ThroughputSource, pages []int, notify func(string)) (ThroughputReport, error) {
	return VerifyPagesWithOptions(ctx, link, m, source, pages, notify)
}

// VerifyPagesWithOptions is VerifyPages with the same optional stock-identity
// resolver used by the normal writer. A caller that already has a trusted
// matching image can supply it when a read-locked application refuses the
// metadata reads needed to authenticate the loader.
func VerifyPagesWithOptions(ctx context.Context, link Link, m Module, source ThroughputSource, pages []int, notify func(string), options ...ProgramOptions) (ThroughputReport, error) {
	report := ThroughputReport{Module: m.Name}
	if checksum, ok := firmware.StoredAdler32(source.Data); ok {
		report.TargetAdler32 = checksum
	}
	if len(pages) == 0 {
		return report, errors.New("no native records selected")
	}
	if len(source.Data) == 0 || !m.Sized(len(source.Data)) {
		return report, fmt.Errorf("a %d-byte image is not a %s image", len(source.Data), m.Name)
	}
	seen := make(map[int]bool, len(pages))
	for _, page := range pages {
		if page < 0 || page >= len(source.Data)/firmware.PageSize {
			return report, fmt.Errorf("native record %#x is outside the %d-record image", page, len(source.Data)/firmware.PageSize)
		}
		if seen[page] {
			return report, fmt.Errorf("native record %#x was selected more than once", page)
		}
		seen[page] = true
	}

	// This probe is a fingerprinting tool: a page mismatch is useful data, not
	// a reason to stop before checking the other selected pages.
	source.AllowMismatch = true
	if link == nil {
		return report, errors.New("page verification requires a transport")
	}
	counter := &countingLink{Link: link}
	b := programmingBus{ctx: ctx, link: counter, module: m, fast: simulated(link), notify: notify, stockLookup: stockLookup(options)}
	installed, err := b.readInstalled(len(source.Data))
	if err != nil {
		return report, fmt.Errorf("installed %s: %w", m.Label(), err)
	}
	report.Installed = installed.calibration()
	if notify != nil {
		notify("arming")
	}
	if err = b.arm(); err != nil {
		return report, fmt.Errorf("arm loader: %w", err)
	}
	if notify != nil {
		notify("login")
	}
	if err = b.login(installed.password(), []string{installed.calibration()}); err != nil {
		return report, err
	}
	info, err := b.comparisonMemory(len(source.Data))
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
	for _, record := range records {
		report.RecordBytes += len(record)
	}
	for _, page := range pages {
		p, passErr := b.measureVerify(counter, source, records, 0, page, page)
		report.Passes = append(report.Passes, p)
		if passErr != nil {
			return report, passErr
		}
	}
	return report, nil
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
	pdus   int
}

func (c *countingLink) Send(f Frame) error {
	c.frames++
	return c.Link.Send(f)
}

func (c *countingLink) Unwrap() Link                   { return c.Link }
func (c *countingLink) supportsPDU(tx, rx uint16) bool { return adapterFor(c.Link, tx, rx) != nil }
func (c *countingLink) sendPDU(ctx context.Context, tx, rx uint16, p []byte, timeout time.Duration) error {
	c.pdus++
	return adapterFor(c.Link, tx, rx).sendPDU(ctx, tx, rx, p, timeout)
}
func (c *countingLink) receivePDU(ctx context.Context, tx, rx uint16, deadline time.Time) ([]byte, error) {
	return adapterFor(c.Link, tx, rx).receivePDU(ctx, tx, rx, deadline)
}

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
	adapterISO := adapterFor(link, b.core().tx, b.core().rx) != nil
	if adapterISO {
		// Host CF pacing does not apply to adapter-managed ISO-TP. One full pass
		// gives meaningful coverage instead of repeating an ineffective gap sweep.
		gaps, sample, full = []time.Duration{0}, 0, false
		if notify != nil {
			notify("J2534 ISO-TP: adapter-managed segmentation and ECU flow-control pacing; testing all records once (host gap settings do not apply)")
		}
	}
	installed, err := b.readInstalled(size)
	if err != nil {
		return report, fmt.Errorf("installed %s: %w", m.Label(), err)
	}
	report.Installed = installed.calibration()
	if report.Installed != calibration && !source.AllowMismatch {
		return report, fmt.Errorf("the %s runs %s, not the image's %q: verify the installed calibration's own image", m.Label(), report.Installed, calibration)
	}
	if notify != nil {
		notify("arming")
	}
	if err = b.arm(); err != nil {
		return report, fmt.Errorf("arm loader: %w", err)
	}
	if notify != nil {
		notify("login")
	}
	if err = b.login(installed.password(), []string{installed.calibration()}); err != nil {
		return report, err
	}
	info, err := b.comparisonMemory(size)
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
		p, err := b.measureVerify(counter, source, records, gap, first, last)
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

// comparisonMemory acknowledges the login identity and reads the native map.
func (b programmingBus) comparisonMemory(size int) ([]byte, error) {
	if err := b.nativeSend([]byte{0x3c}, time.Second); err != nil {
		return nil, err
	}
	if _, err := b.native(400 * time.Millisecond); err != nil && !errors.Is(err, os.ErrDeadlineExceeded) {
		return nil, err
	}
	return b.memoryInfo(size)
}

// measureVerify is shared by the legacy spacing probe and full-session checks.
func (b programmingBus) measureVerify(counter *countingLink, source ThroughputSource, records [][]byte, gap time.Duration, first, last int) (ThroughputPass, error) {
	b.frameGap = gap
	adapterISO := adapterFor(b.link, b.core().tx, b.core().rx) != nil
	lastPercent := -5
	b.programmed = func(done, total int) {
		if source.Progress != nil {
			source.Progress(done, total)
		}
		percent := done * 100 / total
		if b.notify != nil && (percent >= lastPercent+5 || percent == 100) {
			lastPercent = percent
			b.notify(fmt.Sprintf("verify progress %d%% (%d/%d image bytes)", percent, done, total))
		}
	}
	p := ThroughputPass{Gap: gap, First: first, Last: last, AdapterISO: adapterISO}
	if b.notify != nil {
		if adapterISO {
			b.notify(fmt.Sprintf("verify records %d-%d, adapter-managed ISO-TP", first, last))
		} else {
			b.notify(fmt.Sprintf("verify records %d-%d, frames %v apart", first, last, gap))
		}
	}
	counter.frames, counter.pdus = 0, 0
	start := time.Now()
	err := b.command([]byte{0x17, byte(first >> 8), byte(first), byte(last >> 8), byte(last), 0xff}, 15*time.Second)
	if err == nil {
		err = b.stream(records[first:last+1], 0x20, "verify")
	}
	if source.AllowMismatch && errors.Is(err, errVerifyMismatch) {
		p.Mismatch = true
		err = nil
		// stream returns the final mismatch before reporting its final piece.
		b.report(last-first, len(records[last]), len(records[last]), last-first+1)
	}
	p.Elapsed, p.Frames, p.PDUs = time.Since(start), counter.frames, counter.pdus
	if err != nil {
		p.Error = err.Error()
	} else {
		for _, r := range records[first : last+1] {
			p.Bytes += len(r)
		}
	}
	return p, err
}
