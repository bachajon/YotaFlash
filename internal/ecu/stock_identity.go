package ecu

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/bachajon/YotaFlash/internal/firmware"
	"github.com/bachajon/YotaFlash/internal/stockcuw"
)

var installedCID = regexp.MustCompile(`^8966[35][0-9A-Z]{5}00$`)

// ParseInstalledCalibration parses a complete positive 22 F181 response. The
// supported Toyota form has count 1, a 12-character CID ending in 00, and one
// to four zero terminator/padding bytes. It never selects among multiple IDs,
// accepts another module's ID, or guesses a ROM revision suffix.
func ParseInstalledCalibration(reply []byte, module Module) (string, error) {
	m, err := ModuleNamed(module.Name)
	if err != nil || module.Name != m.Name {
		return "", fmt.Errorf("invalid installed calibration module %q", module.Name)
	}
	if len(reply) < 17 || len(reply) > 20 || !bytes.Equal(reply[:4], []byte{0x62, 0xf1, 0x81, 1}) || !installedCID.Match(reply[4:16]) {
		return "", errors.New("installed calibration requires one Toyota CID in a complete 62 F1 81 reply")
	}
	for _, b := range reply[16:] {
		if b != 0 {
			return "", errors.New("installed calibration has invalid terminator or extra data")
		}
	}
	cid := string(reply[4:16])
	calibration := cid[:5] + "-" + cid[5:10] + "-"
	if !m.calibration.MatchString(calibration) {
		return "", fmt.Errorf("installed calibration belongs to another module, not %s", m.Name)
	}
	return calibration, nil
}

// blockedMetadataRead recognizes only an exact, explicit memory-read refusal.
// A transport error, arbitrary NRC, or failed diagnostic session is not evidence
// that stock-derived metadata may safely replace a live read.
func blockedMetadataRead(err error) bool {
	var refused *refusedError
	if !errors.As(err, &refused) || len(refused.request) == 0 || refused.request[0] != 0x23 || len(refused.reply) != 3 || refused.reply[0] != 0x7f || refused.reply[1] != 0x23 {
		return false
	}
	return refused.reply[2] == 0x11 || refused.reply[2] == 0x31 || refused.reply[2] == 0x33
}

func (b programmingBus) installedCalibration() (string, error) {
	reply, err := b.diagnostic(b.core().diag.tx, []byte{0x22, 0xf1, 0x81}, 2*time.Second)
	if err != nil {
		return "", fmt.Errorf("read installed calibration: %w", err)
	}
	return ParseInstalledCalibration(reply, b.core())
}

// installedMetadataFromStock is a stock-derived identity, not a live mirror
// verification. Native login, loader ID and memory checks remain mandatory.
func (b programmingBus) installedMetadataFromStock(size int, live [][]byte) (metadata, error) {
	calibration, err := b.installedCalibration()
	if err != nil {
		return metadata{}, err
	}
	lookup := b.stockLookup
	if lookup == nil {
		lookup = stockcuw.Lookup
	}
	match, err := lookup(calibration, b.core().Name, size)
	if err != nil {
		return metadata{}, fmt.Errorf("installed stock metadata: %w", err)
	}
	if !b.core().Sized(size) || len(match.Data) != size || firmware.Calibration(match.Data) != calibration {
		return metadata{}, errors.New("stock identity does not match the installed calibration/module/size")
	}
	installed := metadataOf(match.Data)
	if installed.layout() == nil {
		return metadata{}, errors.New("stock identity lacks mirrored metadata")
	}
	if _, err := firmware.SelfCheck(match.Data); err != nil {
		return metadata{}, fmt.Errorf("stock identity self-check: %w", err)
	}
	for i, block := range [][]byte{installed.header, installed.footer, installed.aux} {
		if live[i] != nil && !bytes.Equal(live[i], block) {
			return metadata{}, fmt.Errorf("live installed metadata block %d contradicts authenticated stock %s", i, calibration)
		}
	}
	// Own the metadata even when a caller's resolver reuses its backing image.
	installed.header, installed.footer, installed.aux = bytes.Clone(installed.header), bytes.Clone(installed.footer), bytes.Clone(installed.aux)
	installed.stockSource = match.File
	if b.notify != nil {
		b.notify(fmt.Sprintf("installed metadata from stock CUW %s (package SHA256 %s), %s %s; live memory reads blocked, live mirror not verified", match.File, match.SHA256, b.core().Name, calibration))
	}
	return installed, nil
}
