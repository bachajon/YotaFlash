package ecu

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

var engineCalibration = regexp.MustCompile(`^89663-[0-9A-Z]{5}-[0-9A-Z]?$`)

// metadata is an image's identity: the 36-byte block at 0x1000, its mirror at
// the end of flash, and the 2-byte field at 0x3082 (zero on TCM images).
type metadata struct {
	header, footer, aux []byte
	// stockSource names the authenticated package when these blocks were not
	// all read live. Equal stock mirrors do not establish live mirror equality.
	stockSource string
}

func metadataOf(image []byte) metadata {
	return metadata{header: image[0x1000:0x1024], footer: image[len(image)-36:], aux: image[0x3082:0x3084]}
}

func (m metadata) calibration() string { return string(bytes.TrimRight(m.header[12:29], " ")) }

// password is the calibration's native login password.
func (m metadata) password() []byte { return m.header[4:8] }

// layout is the loader layout every block carries apart from the password and
// calibration field, or nil when the block is not mirrored.
func (m metadata) layout() []byte {
	if len(m.header) != 36 || !bytes.Equal(m.header, m.footer) {
		return nil
	}
	return slices.Concat(m.header[:4], m.header[8:12], m.header[28:])
}

// writeBlocker reports why the installed ECM cannot take a target, following
// the hardware-proven open writer (tacoma open_flasher.py): the same
// calibration must keep identical metadata; another calibration, including a
// downgrade, must share the loader layout.
func writeBlocker(installed metadata, target []byte) error {
	destination := metadataOf(target)
	if installed.calibration() == destination.calibration() {
		if !bytes.Equal(installed.header, destination.header) || !bytes.Equal(installed.footer, destination.footer) || !bytes.Equal(installed.aux, destination.aux) {
			return errors.New("installed ECM metadata differs from the same-calibration target (fixed identity blocks or the 0x3082 field)")
		}
		return nil
	}
	if layout := installed.layout(); layout == nil || !bytes.Equal(layout, destination.layout()) {
		return fmt.Errorf("the target's loader metadata differs from the installed %s layout", installed.calibration())
	}
	return nil
}

// CheckBINInstalled applies ProgramBIN's installed-core gate to an identity
// read elsewhere (a WiCAN's identify run): header is the mirrored 36-byte
// block at 0x1000 and aux the 0x3082 field of the core image belongs to. It
// returns the installed calibration.
func CheckBINInstalled(header, aux, image []byte) (string, error) {
	m, err := ModuleOf(image)
	if err != nil {
		return "", err
	}
	if len(header) != 36 || len(aux) != 2 {
		return "", errors.New("the installed identity needs the 36-byte block and the 0x3082 field")
	}
	installed := metadata{header: header, footer: header, aux: aux}
	if installed.layout() == nil || !m.calibration.MatchString(installed.calibration()) {
		return "", fmt.Errorf("the installed %s lacks recognizable mirrored %s metadata", m.Label(), m.Name)
	}
	if err := writeBlocker(installed, image); err != nil {
		return "", err
	}
	return installed.calibration(), nil
}

// IsDowngrade reports a lower revision in the same calibration series, such
// as 89663-04B82- to 89663-04B81-. A downgrade is allowed; callers warn.
func IsDowngrade(installed, destination string) bool {
	a, b := strings.Split(installed, "-"), strings.Split(destination, "-")
	if len(a) < 2 || len(b) < 2 || a[1] == "" || len(a[1]) != len(b[1]) {
		return false
	}
	s, t := a[1], b[1]
	last, digit := len(s)-1, func(c byte) bool { return c >= '0' && c <= '9' }
	return s[:last] == t[:last] && digit(s[last]) && digit(t[last]) && t[last] < s[last]
}

// readInstalled reads the installed metadata of the core being programmed
// over diagnostics before arming.
func (b programmingBus) readInstalled(size int) (metadata, error) {
	m := b.core()
	if _, err := b.diagnostic(m.diag.tx, []byte{0x10, 3}, 2*time.Second); err != nil {
		return metadata{}, err
	}
	blocks := make([][]byte, 3)
	var readErr error
	blocked := false
	for i, field := range []struct{ offset, size int }{{0x1000, 36}, {size - 36, 36}, {0x3082, 2}} {
		request := []byte{0x23, 0x15, 1, 0, byte(field.offset >> 16), byte(field.offset >> 8), byte(field.offset), byte(field.size)}
		r, err := b.diagnostic(m.diag.tx, request, 2*time.Second)
		if blockedMetadataRead(err) {
			blocked = true
			continue // collect any readable blocks so stock cannot hide a contradiction
		}
		if err != nil {
			readErr = err
			break
		}
		if len(r) != field.size+1 || r[0] != 0x63 {
			readErr = fmt.Errorf("malformed metadata read at 0x%06X", field.offset)
			break
		}
		blocks[i] = bytes.Clone(r[1:])
	}
	_, exitErr := b.diagnostic(m.diag.tx, []byte{0x10, 1}, 2*time.Second)
	// Do not let a successful stock lookup mask failed reads or session exit.
	if err := errors.Join(readErr, exitErr); err != nil {
		return metadata{}, err
	}
	if blocks[0] != nil && blocks[1] != nil && !bytes.Equal(blocks[0], blocks[1]) {
		return metadata{}, fmt.Errorf("the installed %s has conflicting live metadata mirrors", m.Label())
	}
	if blocked {
		return b.installedMetadataFromStock(size, blocks)
	}
	installed := metadata{header: blocks[0], footer: blocks[1], aux: blocks[2]}
	if installed.layout() == nil || !m.calibration.MatchString(installed.calibration()) {
		return metadata{}, fmt.Errorf("the installed %s lacks recognizable mirrored %s metadata", m.Label(), m.Name)
	}
	return installed, nil
}

// VirtualMetadata is a metadata block for simulated images: the loader layout
// every engine (or, for an 89665- calibration, every TCM) calibration shares,
// the calibration, and a password derived from it, so each calibration logs
// in with its own.
func VirtualMetadata(calibration string) []byte {
	m := make([]byte, 36)
	sum := sha256.Sum256([]byte(calibration))
	copy(m[4:8], sum[:4])
	copy(m[8:12], []byte{0x9e, 0x5d, 0x12, 0x3a})
	copy(m[12:29], fmt.Sprintf("%-17s", calibration))
	tail := []byte{7, 7, 0, 1, 0, 2, 0}
	if strings.HasPrefix(calibration, "89665-") {
		tail = []byte{7, 1, 0, 3, 0, 4, 0}
	}
	copy(m[29:], tail)
	return m
}
