package webui

import (
	"time"

	"github.com/bachajon/YotaFlash/internal/ecu"
	"github.com/bachajon/YotaFlash/internal/firmware"
	"github.com/bachajon/YotaFlash/internal/tune"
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
	meta := ecu.VirtualMetadata("89663-04B82-") // the shared loader layout and a 04B82 password
	copy(image[0x1000:], meta)
	copy(image[len(image)-36:], meta)
	clear(image[0x3082:0x3084]) // the 0x3082 field is zero in factory images
	tune.DemoMaps(image)        // synthetic maps, so the tune page has something to edit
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
	return b.currentVirtualImage()
}

// currentVirtualImage is virtualImage for callers that hold b.mu.
func (b *backend) currentVirtualImage() []byte {
	if b.simFlash == nil {
		b.simFlash = virtualFlash()
	}
	return b.simFlash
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
		b.mu.Lock()
		if b.simFaults == nil {
			b.simFaults = ecu.NewVirtualFaults() // shared, so a clear lasts across requests
		}
		v.Faults = b.simFaults
		b.mu.Unlock()
		if b.simPacing {
			return &paced{Link: v, rate: simFrameRate}, nil
		}
		return v, nil
	}
	return ecu.Open(transport)
}
