package webui

import (
	"fmt"
	"time"

	"github.com/bachajon/YotaFlash/internal/ecu"
	"github.com/bachajon/YotaFlash/internal/firmware"
)

// simFrameRate paces the virtual ECM's CAN frames so a 2 MiB read takes about
// 10 s and the progress display has something to show. Identification and
// console requests are tiny, so they stay effectively instant.
const simFrameRate = 240_000 // frame bytes per second

// simFlashPace spreads the virtual flash transfer so the write's progress bar
// fills over a few seconds.
const simFlashPace = 4 * time.Second

// simPhasePace holds each virtual programming phase on screen for a moment.
// The simulated loader itself answers instantly.
var simPhasePace = map[string]time.Duration{
	"connect":          600 * time.Millisecond,
	"preflight":        time.Second,
	"boot":             time.Second,
	"arming":           1200 * time.Millisecond,
	"header_started":   time.Second,
	"header_committed": 500 * time.Millisecond,
	"flash_started":    500 * time.Millisecond, // the erase; simFlashPace paces the transfer
	"flash_committed":  500 * time.Millisecond,
	"verifying":        500 * time.Millisecond,
	"finalizing":       1200 * time.Millisecond,
}

// paced delivers a link's frames no faster than rate bytes per second.
type paced struct {
	ecu.Link
	rate  float64
	start time.Time
	bytes int
}

func (p *paced) Receive(deadline time.Time) (ecu.Frame, error) {
	f, err := p.Link.Receive(deadline)
	if err != nil {
		return f, err
	}
	if p.start.IsZero() {
		p.start = time.Now()
	}
	p.bytes += len(f.Data)
	due := time.Duration(float64(p.bytes) / p.rate * float64(time.Second))
	if ahead := due - time.Since(p.start); ahead > 2*time.Millisecond {
		time.Sleep(ahead)
	}
	return f, nil
}

// pace holds a virtual programming phase on screen; real adapters are never paced.
func (b *backend) pace(transport, phase string) {
	if transport == "sim://" && b.simPacing {
		time.Sleep(simPhasePace[phase])
	}
}

// The web UI's sim:// device is one stateful virtual bench ECM. Reads and
// identification see its current flash, and a completed virtual write replaces
// that flash, so a dump can be written back and a readback shows the result.

// virtualFlash is the starting image: the reader's deterministic virtual flash,
// stamped as a 04B82 calibration with valid ROM checksums so it is writable.
func virtualFlash() []byte {
	image := ecu.VirtualFlashImage(0x200000)
	copy(image[0x100c:0x101d], "89663-04B82-     ")   // space-padded calibration field
	copy(image[len(image)-36:], image[0x1000:0x1024]) // keep the metadata mirrored
	profile, err := firmware.Lookup(image)
	if err == nil {
		image, err = firmware.Fix(image, profile)
	}
	if err != nil {
		panic("virtual flash: " + err.Error()) // fixed inputs, so a failure is a bug
	}
	return image
}

func (b *backend) virtualImage() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.simFlash == nil {
		b.simFlash = virtualFlash()
	}
	return b.simFlash
}

// simSource is the rehearsal ECM's installed image for a CUW update: the
// destination relabelled as a calibration the CUW updates, with its own password.
func simSource(destination []byte, calibration string) []byte {
	installed := append([]byte(nil), destination...)
	for _, off := range []int{0x1000, len(installed) - 36} {
		copy(installed[off+12:off+29], fmt.Sprintf("%-17s", calibration))
		for i := off + 4; i < off+8; i++ {
			installed[i] ^= 0x5a
		}
	}
	return installed
}

func (b *backend) setVirtualImage(image []byte) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.simFlash = append([]byte(nil), image...)
}

// openLink opens an adapter; sim:// reaches the virtual bench ECM.
func (b *backend) openLink(transport string) (ecu.Link, error) {
	if transport == "sim://" {
		v := ecu.NewVirtual(b.virtualImage())
		if b.simPacing {
			return &paced{Link: v, rate: simFrameRate}, nil
		}
		return v, nil
	}
	return ecu.Open(transport)
}
