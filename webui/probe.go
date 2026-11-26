package webui

import (
	"bytes"
	"net/http"
	"strings"

	"github.com/bachajon/YotaFlash/internal/ecu"
)

// serveProbe arms the ECM and reads each native loader's memory map, erasing
// nothing: POST /api/probe {"transport": ...}. The caller holds the adapter.
// The ECM then waits in its loaders until it is power-cycled.
func (b *backend) serveProbe(w http.ResponseWriter, r *http.Request, transport string) {
	link, err := b.probeLink(transport)
	if err != nil {
		failure(w, 400, err)
		return
	}
	link = b.traffic.tap(link, "probe · "+transport)
	defer link.Close()
	var notes []string
	reports, err := ecu.ProbeLoaders(r.Context(), link, func(note string) { notes = append(notes, phaseText[note]) })
	if err != nil {
		failure(w, 502, err)
		return
	}
	out := make([]event, 0, len(reports))
	for _, rep := range reports {
		out = append(out, event{"module": rep.Module, "installed": rep.Installed, "loader": rep.Loader,
			"memoryInfo": rep.MemoryText(), "start": rep.Start, "end": rep.End, "transformed": rep.Transformed, "error": rep.Error})
	}
	reply(w, 200, event{"loaders": out, "notes": notes})
}

// probeLink opens the adapter; on sim:// it is a rehearsal ECM whose loaders
// expect no write, built from the virtual vehicle's current flash.
func (b *backend) probeLink(transport string) (ecu.Link, error) {
	if !strings.HasPrefix(transport, "sim://") {
		return b.open(transport)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	engine := b.currentVirtualImage()
	v, err := ecu.NewVirtualProgram(engine, bytes.Clone(engine))
	if err != nil {
		return nil, err
	}
	profile := b.vehicleLocked().Profile
	v.SetIdentity(b.simIdentityLocked())
	if b.simGearbox != nil {
		if err := v.SetTransmission(b.simGearbox, bytes.Clone(b.simGearbox)); err != nil {
			return nil, err
		}
	}
	v.Faults = b.simFaults
	v.Gateway, v.NoWrite = profile.Modules.Gateway, !profile.Write
	return v, nil
}
