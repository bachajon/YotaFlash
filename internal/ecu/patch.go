package ecu

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/bachajon/YotaFlash/internal/firmware"
)

// PatchNativePages writes selected complete native records to an already
// logged-in loader. It is deliberately lower-level than ProgramBIN: it does
// not arm, authenticate, or assume a full-image erase. The caller must supply
// the complete target BIN so the records and memory geometry are unambiguous.
//
// This is an experimental path for same-image repairs such as restoring a
// read-lock page. The loader's middle-range erase semantics and partial
// finalization are not established for every hardware revision; callers should
// use it only on an isolated bench unit and verify the selected records before
// ending the session.
func PatchNativePages(ctx context.Context, link Link, m Module, source ThroughputSource, pages []int, notify func(string)) error {
	return patchNativePages(ctx, link, m, source, pages, nil, notify)
}

// PatchNativePagesWithMemory is PatchNativePages for a caller that has just
// completed VerifyPages on the same loader session. Repeating the 0x3C memory
// probe is not harmless on every loader, so the verified memory response can
// be carried forward instead.
func PatchNativePagesWithMemory(ctx context.Context, link Link, m Module, source ThroughputSource, pages []int, memory []byte, notify func(string)) error {
	return patchNativePages(ctx, link, m, source, pages, memory, notify)
}

func patchNativePages(ctx context.Context, link Link, m Module, source ThroughputSource, pages []int, memory []byte, notify func(string)) error {
	if link == nil {
		return errors.New("page patch requires a transport")
	}
	if len(source.Data) == 0 || !m.Sized(len(source.Data)) {
		return fmt.Errorf("a %d-byte image is not a %s image", len(source.Data), m.Name)
	}
	count := len(source.Data) / firmware.PageSize
	seen := make(map[int]bool, len(pages))
	for _, page := range pages {
		if page < 0 || page >= count {
			return fmt.Errorf("native record %#x is outside the %d-record image", page, count)
		}
		if seen[page] {
			return fmt.Errorf("native record %#x was selected more than once", page)
		}
		seen[page] = true
	}
	if len(pages) == 0 {
		return errors.New("no native records selected")
	}
	b := programmingBus{ctx: ctx, link: link, module: m, fast: simulated(link), notify: notify}
	info := memory
	var err error
	if len(info) == 0 {
		info, err = b.comparisonMemory(len(source.Data))
		if err != nil {
			return fmt.Errorf("read loader memory info: %w", err)
		}
	} else if err := validateMemory(info, len(source.Data)); err != nil {
		return fmt.Errorf("verified loader memory info: %w", err)
	}
	transformed := info[7]&0x80 != 0
	if source.Records != nil {
		if !transformed {
			return errors.New("CUW records need a loader that takes transformed ZV; use the BIN")
		}
	} else {
		_, source.Records = firmware.NativeRecords(source.Data, transformed)
	}
	for _, page := range pages {
		if notify != nil {
			notify(fmt.Sprintf("erase and write native record 0x%03X", page))
		}
		erase := []byte{0x42, byte(page >> 8), byte(page), byte(page >> 8), byte(page), 0xff}
		if err := b.command(erase, 15*time.Second); err != nil {
			return fmt.Errorf("record 0x%03X erase: %w", page, err)
		}
		if err := b.stream(source.Records[page:page+1], 0x40, "patch"); err != nil {
			return fmt.Errorf("record 0x%03X write: %w", page, err)
		}
	}
	// Verify every changed record while the same loader session is still open.
	for _, page := range pages {
		if notify != nil {
			notify(fmt.Sprintf("verify native record 0x%03X", page))
		}
		pass, err := b.measureVerify(&countingLink{Link: link}, source, source.Records, 0, page, page)
		if err != nil {
			return fmt.Errorf("record 0x%03X verify: %w", page, err)
		}
		if pass.Mismatch {
			return fmt.Errorf("record 0x%03X verify mismatch", page)
		}
	}
	// Toyota's engine path closes the loader through the 0x720 reprogramming
	// handshake. There is no response to 80; the caller must power-cycle and
	// test the application afterward.
	if err := b.send(0x720, []byte{1}, []byte{0x80}); err != nil {
		return fmt.Errorf("end reprogramming: %w", err)
	}
	return b.pause(200 * time.Millisecond)
}
