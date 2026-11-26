package ecu

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/bachajon/YotaFlash/internal/vehicle"
)

// ReadVIN returns the engine's single Mode 09 PID 02 VIN. An erased field is
// returned as ""; a missing, truncated or malformed response is an error.
func ReadVIN(ctx context.Context, link Link) (string, error) {
	data, err := VehicleInfo(ctx, link, 2)
	if err != nil {
		return "", err
	}
	if len(data) != 18 || data[0] != 1 {
		return "", fmt.Errorf("unexpected OBD VIN record: % X", data)
	}
	raw := data[1:]
	if bytes.Count(raw, raw[:1]) == 17 && bytes.IndexByte([]byte{0, 0xff, ' ', '0'}, raw[0]) >= 0 {
		return "", nil
	}
	vin := string(raw)
	if !vehicle.WellFormedVIN(vin) {
		return "", fmt.Errorf("ECM reported malformed VIN bytes: % X", raw)
	}
	return vin, nil
}

// ValidateVINChange checks the proposed value before opening an adapter.
func ValidateVINChange(expected, next string) error {
	if expected != "" && !vehicle.WellFormedVIN(expected) {
		return errors.New("invalid current VIN")
	}
	if !vehicle.WellFormedVIN(next) || next == strings.Repeat("0", 17) {
		return errors.New("enter a 17-character uppercase VIN without I, O or Q")
	}
	if !vehicle.Decode(next, "").Valid {
		return errors.New("the new VIN's North American check digit does not match")
	}
	if expected == next {
		return errors.New("the ECM already has that VIN")
	}
	return nil
}

// WriteVIN follows the 2019 Tacoma Techstream VIN utility, including its
// functional emissions clear. The caller must disclose that clear. Only the
// routine result is polled. Never retry a start with an uncertain outcome.
func WriteVIN(ctx context.Context, link Link, expected, next string) error {
	if err := ValidateVINChange(expected, next); err != nil {
		return err
	}
	bus := programmingBus{ctx: ctx, link: link}
	if _, err := bus.diagnostic(toyota.tx, []byte{0x10, 1}, 2*time.Second); err != nil {
		return fmt.Errorf("enter default diagnostic session: %w", err)
	}
	current, err := ReadVIN(ctx, link)
	if err != nil {
		return fmt.Errorf("read current VIN: %w", err)
	}
	if current != expected {
		return fmt.Errorf("current VIN changed to %q; read it again before writing", current)
	}
	start := []byte{0x31, 1, 0x11, 0xfe}
	resp, err := bus.diagnostic(toyota.tx, append(start, next...), 5*time.Second)
	if err != nil {
		var refused *refusedError
		if errors.As(err, &refused) {
			return fmt.Errorf("ECM rejected VIN write: %w", err)
		}
		return fmt.Errorf("VIN write outcome unknown; read the VIN before retrying: %w", err)
	}
	if !bytes.Equal(resp, []byte{0x71, 1, 0x11, 0xfe}) {
		return fmt.Errorf("unexpected VIN write response % X; read the VIN before retrying", resp)
	}
	if err := clearOBD(ctx, link, obd, "engine"); err != nil {
		return fmt.Errorf("VIN write acknowledged, emissions clear failed; read the VIN before retrying: %w", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if err := bus.pause(200 * time.Millisecond); err != nil {
			return fmt.Errorf("VIN write acknowledged, result unverified: %w", err)
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return errors.New("VIN write acknowledged, routine remained busy; read the VIN before retrying")
		}
		resp, err = bus.diagnostic(toyota.tx, []byte{0x31, 3, 0x11, 0xfe}, remaining)
		if err != nil {
			return fmt.Errorf("VIN write acknowledged, result unverified: %w", err)
		}
		if len(resp) != 5 || !bytes.Equal(resp[:4], []byte{0x71, 3, 0x11, 0xfe}) {
			return fmt.Errorf("unexpected VIN routine result: % X", resp)
		}
		switch resp[4] {
		case 1:
			continue
		case 2:
			got, err := ReadVIN(ctx, link)
			if err != nil {
				return fmt.Errorf("VIN routine completed, readback failed: %w", err)
			}
			if got != next {
				return fmt.Errorf("VIN readback mismatch: ECM reported %q, expected %q", got, next)
			}
			return nil
		default:
			return fmt.Errorf("VIN routine returned status %02X; read the VIN before retrying", resp[4])
		}
	}
}
