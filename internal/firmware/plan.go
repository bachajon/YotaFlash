package firmware

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
)

// Plan binds an offline-verified target to its image digest and native finalizer.
type Plan struct {
	Calibration string
	Bytes       int
	SHA256      string
	Finalizer   [5]byte
}

// PlanWrite plans a write of an image whose stored checksums confirm its rule
// (SelfCheck).
func PlanWrite(image []byte) (Plan, error) {
	profile, err := SelfCheck(image)
	if err != nil {
		return Plan{}, err
	}
	return PlanWithProfile(image, profile)
}

func PlanWithProfile(image []byte, profile Profile) (Plan, error) {
	stored, err := Stored(image)
	if err != nil {
		return Plan{}, err
	}
	expected, err := Calculate(image, profile)
	if err != nil {
		return Plan{}, err
	}
	if stored != expected {
		return Plan{}, fmt.Errorf("target ROM checksums differ from the expected values")
	}
	total := uint32(0x3d38e359)
	for offset := 0; offset < len(image); offset += 4 {
		total += binary.LittleEndian.Uint32(image[offset:])
	}
	plan := Plan{Calibration: Calibration(image), Bytes: len(image), SHA256: fmt.Sprintf("%x", sha256.Sum256(image)), Finalizer: [5]byte{0x55}}
	binary.BigEndian.PutUint32(plan.Finalizer[1:], total)
	return plan, nil
}

// ValidateRecoveryImage checks the recorded target against the supplied image.
func (p Plan) ValidateRecoveryImage(image []byte) error {
	actual, err := PlanWrite(image)
	if err != nil {
		return err
	}
	if actual != p {
		return fmt.Errorf("recovery image does not match the recorded target")
	}
	return nil
}
