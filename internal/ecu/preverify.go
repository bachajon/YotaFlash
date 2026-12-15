package ecu

import (
	"errors"
	"fmt"
	"time"
)

// verifyBeforeWrite compares the entire target without erasing. Status 02 is
// expected for a new tune/calibration; only a fully completed comparison may
// proceed. A short transfer, failed status poll, or missing closing ACK aborts.
func (b programmingBus) verifyBeforeWrite(records [][]byte) error {
	if len(records) == 0 {
		return fmt.Errorf("pre-write verify: no records")
	}
	if b.notify != nil {
		b.notify("preverifying")
	}
	last := len(records) - 1
	if err := b.command([]byte{0x17, 0, 0, byte(last >> 8), byte(last), 0xff}, 15*time.Second); err != nil {
		return fmt.Errorf("pre-write verify start: %w", err)
	}
	mismatch := false
	for i, record := range records {
		for start := 0; start < len(record); start += 1024 {
			end := min(start+1024, len(record))
			if err := b.command(record[start:end], 5*time.Second); err != nil {
				return fmt.Errorf("pre-write verify record %d: %w", i, err)
			}
			err := b.status(0x20)
			if err != nil {
				if !errors.Is(err, errVerifyMismatch) || i != last || end != len(record) {
					return fmt.Errorf("pre-write verify record %d (incomplete comparison): %w", i, err)
				}
				mismatch = true
			}
			b.report(i, end, len(record), len(records))
		}
	}
	if b.notify != nil {
		if mismatch {
			b.notify("preverify_mismatch")
		} else {
			b.notify("preverify_match")
		}
	}
	return nil
}
