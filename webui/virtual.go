package webui

import (
	"bytes"
	"fmt"
	"time"

	"github.com/bachajon/YotaFlash/internal/ecu"
	"github.com/bachajon/YotaFlash/internal/vecu"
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

func (p *paced) Unwrap() ecu.Link { return p.Link }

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

// The web UI's sim:// device is one stateful virtual vehicle: the active
// Virtual ECU profile. Reads and identification see its current flash, and a
// completed virtual write (from this page or a tool on the listener) replaces
// that flash, so a dump can be written back and a readback shows the result.

// virtualFlash is the synthetic demo's starting image.
func virtualFlash() []byte { return vecu.SyntheticEngine() }

// vehicleLocked is the active profile, resolved on first use; callers hold
// b.mu. A stored profile that no longer resolves falls back to the default,
// and the page is told why.
func (b *backend) vehicleLocked() *vecu.Vehicle {
	if b.simVehicle == nil {
		name := b.profiles.Active()
		v, err := b.resolveProfile(name)
		if err != nil {
			b.simNote = fmt.Sprintf("Profile %q is not usable (%v); sim:// presents %q.", name, err, vecu.DefaultName)
			v, _ = vecu.Resolve(vecu.Builtins()[0])
		}
		b.applyVehicleLocked(v)
	}
	return b.simVehicle
}

// applyVehicleLocked makes sim:// present v from its original images and codes.
func (b *backend) applyVehicleLocked(v vecu.Vehicle) {
	b.simVehicle = &v
	b.simFlash = bytes.Clone(v.Engine)
	b.simGearbox = bytes.Clone(v.Gearbox)
	b.simFaults = v.Faults()
	b.sim, b.simSHA = nil, ""
}

// resolveProfile loads a built-in or saved profile by name.
func (b *backend) resolveProfile(name string) (vecu.Vehicle, error) {
	p, _, err := b.profiles.Find(name)
	if err != nil {
		return vecu.Vehicle{}, err
	}
	return vecu.Resolve(p)
}

// simIdentityLocked is what sim:// reports besides its engine flash.
func (b *backend) simIdentityLocked() ecu.VirtualIdentity {
	id := b.vehicleLocked().Identity()
	id.Gearbox = b.simGearbox
	return id
}

func (b *backend) virtualImage() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.currentVirtualImage()
}

// currentVirtualImage is virtualImage for callers that hold b.mu.
func (b *backend) currentVirtualImage() []byte {
	b.vehicleLocked()
	return b.simFlash
}

// syncVirtual takes the rehearsal ECM's flash after a completed virtual
// write: the engine's and, when it has one, the TCM's.
func (b *backend) syncVirtual() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.sim == nil {
		return
	}
	b.vehicleLocked()
	b.simFlash = bytes.Clone(b.sim.Engine())
	if gearbox := b.sim.Gearbox(); gearbox != nil {
		b.simGearbox = bytes.Clone(gearbox)
	}
}

func (b *backend) setVirtualImage(image []byte) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.vehicleLocked()
	b.simFlash = append([]byte(nil), image...)
}

// openLink opens an adapter; sim:// reaches the virtual vehicle.
func (b *backend) openLink(transport string) (ecu.Link, error) {
	if transport == "sim://" {
		b.mu.Lock()
		v := ecu.NewVirtual(b.currentVirtualImage())
		v.SetIdentity(b.simIdentityLocked())
		v.Gateway = b.vehicleLocked().Profile.Modules.Gateway
		v.Faults = b.simFaults // shared, so a clear lasts across requests
		b.mu.Unlock()
		if b.simPacing {
			return &paced{Link: v, rate: simFrameRate}, nil
		}
		return v, nil
	}
	return ecu.Open(transport)
}
