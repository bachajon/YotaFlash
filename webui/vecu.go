package webui

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/bachajon/YotaFlash/internal/firmware"
	"github.com/bachajon/YotaFlash/internal/vecu"
)

// The Virtual ECU page's requests. Every GET needs ?token=; every POST the
// X-YF-Token header and, when the browser sends one, a matching Origin.
//
//	GET  /api/vecu/profiles             every profile with what a tool reads from it, and the active one
//	GET  /api/vecu/profile?name=        one profile
//	GET  /api/vecu/images               the stored calibration images (by SHA-256)
//	POST /api/vecu/image?name=          a CUW or BIN body: decode and store its images
//	POST /api/vecu/profile/save         {profile, replace}: save (replace renames a saved profile)
//	POST /api/vecu/profile/delete       {name}
//	POST /api/vecu/profile/activate     {name}: the profile sim:// presents
//	POST /api/vecu/listener/start       {mode, bind, port}: serve the active profile to tools
//	POST /api/vecu/listener/stop
//	POST /api/vecu/listener/powercycle  cold-boot the listener's virtual vehicle
//	GET  /api/vecu/listener/status
//	GET  /api/vecu/listener/log?since=  capture lines after a sequence number
//	GET  /api/vecu/listener/download    the session's capture file

type vecuInput struct {
	Name      string        `json:"name"`
	Replace   string        `json:"replace"`
	Profile   *vecu.Profile `json:"profile"`
	Mode      string        `json:"mode"`
	Transport string        `json:"transport"`
	Mirror    string        `json:"mirror"`
	Bind      string        `json:"bind"`
	Port      int           `json:"port"`
}

// profileEntry is a profile for the page: what a tool reads from it, or why it cannot be used.
type profileEntry struct {
	Profile  vecu.Profile   `json:"profile"`
	Builtin  bool           `json:"builtin"`
	Identity *vecu.Identity `json:"identity,omitempty"`
	Error    string         `json:"error,omitempty"`
}

func entry(p vecu.Profile, builtin bool) profileEntry {
	e := profileEntry{Profile: p, Builtin: builtin}
	if v, err := vecu.Resolve(p); err != nil {
		e.Error = printable(err.Error())
	} else {
		e.Identity = &v.Info
	}
	return e
}

func (b *backend) serveVirtualGet(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	switch r.URL.Path {
	case "/api/vecu/profiles":
		var list []profileEntry
		for _, p := range vecu.Builtins() {
			list = append(list, entry(p, true))
		}
		saved, err := b.profiles.Profiles()
		for _, p := range saved {
			list = append(list, entry(p, false))
		}
		b.mu.Lock()
		active := b.vehicleLocked().Profile.Name
		note := b.simNote
		b.mu.Unlock()
		cuws := vecu.CUWFiles()
		if cuws == nil {
			cuws = []string{}
		}
		stored := vecu.StoredImages()
		if stored == nil {
			stored = []vecu.StoredImage{}
		}
		out := event{"profiles": list, "active": active, "note": note, "cuwDir": vecu.CUWDir(), "cuws": cuws,
			"stored": stored, "store": b.profiles.Path(), "listener": b.listener.Running()}
		if err != nil {
			out["storeError"] = printable(err.Error())
		}
		reply(w, 200, out)
	case "/api/vecu/profile":
		p, builtin, err := b.profiles.Find(query.Get("name"))
		if err != nil {
			failure(w, 404, err)
			return
		}
		reply(w, 200, entry(p, builtin))
	case "/api/vecu/images":
		stored := vecu.StoredImages()
		if stored == nil {
			stored = []vecu.StoredImage{}
		}
		reply(w, 200, event{"images": stored})
	case "/api/vecu/listener/status":
		reply(w, 200, b.listener.Status())
	case "/api/vecu/listener/log":
		c := b.listener.Capture()
		if c == nil {
			reply(w, 200, event{"lines": []vecu.Line{}, "seq": 0, "skipped": 0, "running": false})
			return
		}
		since, _ := strconv.Atoi(query.Get("since"))
		lines, last, skipped := c.Since(since, 1000)
		if lines == nil {
			lines = []vecu.Line{}
		}
		reply(w, 200, event{"lines": lines, "seq": last, "skipped": skipped, "running": b.listener.Running()})
	case "/api/vecu/listener/download":
		c := b.listener.Capture()
		if c == nil {
			failure(w, 404, errors.New("no listener session has been captured yet"))
			return
		}
		name := "yotaflash-virtual-ecu-" + time.Now().Format("20060102-150405") + ".log"
		if c.Path() != "" {
			name = "yotaflash-virtual-ecu-" + strings.TrimPrefix(filepath.Base(c.Path()), "capture-")
		}
		var buf bytes.Buffer
		if _, err := c.WriteTo(&buf); err != nil {
			failure(w, 500, err)
			return
		}
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Write(buf.Bytes())
	}
}

// uploadVirtualImage is POST /api/vecu/image: a CUW package or a BIN (or a
// read's bytes) in the body, filed in the image store by SHA-256, so a
// profile can use it without the repository shipping Toyota files.
func (b *backend) uploadVirtualImage(w http.ResponseWriter, r *http.Request) {
	data, err := readImage(w, r)
	if err != nil {
		failure(w, 400, err)
		return
	}
	name := r.URL.Query().Get("name")
	if name == "" || len(name) > 128 || strings.ContainsAny(name, "/\\\x00") {
		name = "upload"
	}
	images, err := firmware.DecodeImages(data, name)
	if err != nil {
		failure(w, 400, err)
		return
	}
	stored, err := vecu.StoreImages(images, name)
	if err != nil {
		failure(w, 500, err)
		return
	}
	b.traffic.note(fmt.Sprintf("Virtual ECU: stored %d image(s) from %s", len(stored), name))
	reply(w, 200, event{"ok": true, "images": stored})
}

func (b *backend) serveVirtualPost(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/vecu/image" {
		b.uploadVirtualImage(w, r)
		return
	}
	var in vecuInput
	if r.URL.Path != "/api/vecu/listener/stop" && r.URL.Path != "/api/vecu/listener/powercycle" {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil {
			failure(w, 400, err)
			return
		}
	}
	switch r.URL.Path {
	case "/api/vecu/profile/save":
		if in.Profile == nil {
			failure(w, 400, errors.New("no profile supplied"))
			return
		}
		p := *in.Profile
		v, err := vecu.Resolve(p)
		if err == nil {
			err = b.profiles.Save(p)
		}
		if err == nil && in.Replace != "" && !strings.EqualFold(in.Replace, p.Name) {
			if _, builtin, findErr := b.profiles.Find(in.Replace); findErr == nil && !builtin {
				if strings.EqualFold(b.profiles.Active(), in.Replace) {
					b.profiles.SetActive(p.Name)
				}
				err = b.profiles.Delete(in.Replace)
			}
		}
		if err != nil {
			failure(w, 400, fmt.Errorf("%s", printable(err.Error())))
			return
		}
		out := event{"ok": true, "identity": v.Info}
		if strings.EqualFold(b.profiles.Active(), p.Name) {
			out["applied"], out["note"] = b.applyActive(v)
		}
		reply(w, 200, out)
	case "/api/vecu/profile/delete":
		wasActive := strings.EqualFold(b.profiles.Active(), in.Name)
		if err := b.profiles.Delete(in.Name); err != nil {
			failure(w, 400, err)
			return
		}
		out := event{"ok": true}
		if wasActive {
			v, _ := vecu.Resolve(vecu.Builtins()[0])
			out["applied"], out["note"] = b.applyActive(v)
		}
		reply(w, 200, out)
	case "/api/vecu/profile/activate":
		if b.listener.Running() {
			failure(w, 409, errors.New("stop the listener first: it presents the active profile"))
			return
		}
		v, err := b.resolveProfile(in.Name)
		if err != nil {
			failure(w, 400, fmt.Errorf("%s", printable(err.Error())))
			return
		}
		if !b.adapter.TryLock() {
			failure(w, 409, b.busyError())
			return
		}
		err = b.profiles.SetActive(v.Profile.Name)
		if err == nil {
			b.mu.Lock()
			b.applyVehicleLocked(v)
			b.simNote = ""
			b.mu.Unlock()
		}
		b.adapter.Unlock()
		if err != nil {
			failure(w, 500, err)
			return
		}
		b.traffic.note("sim:// now presents the Virtual ECU profile " + strconv.Quote(v.Profile.Name))
		reply(w, 200, event{"ok": true, "active": v.Profile.Name, "identity": v.Info})
	case "/api/vecu/listener/start":
		if b.virtualOnly {
			failure(w, http.StatusBadRequest, errors.New("the network listener requires the desktop app"))
			return
		}
		b.mu.Lock()
		vehicle := *b.vehicleLocked()
		engine, gearbox, faults := bytes.Clone(b.simFlash), bytes.Clone(b.simGearbox), b.simFaults
		b.mu.Unlock()
		bench, err := vehicle.Bench(engine, gearbox, faults)
		if err != nil {
			failure(w, 400, err)
			return
		}
		// A write a tool completes becomes sim://'s flash, so Read ECU and
		// Open in Tune show what the tool wrote.
		bench.OnWrite(func(module string, image []byte) {
			b.mu.Lock()
			if module == "engine" {
				b.simFlash, b.sim, b.simSHA = image, nil, ""
			} else {
				b.simGearbox = image
			}
			b.mu.Unlock()
			b.traffic.note(fmt.Sprintf("a tool on the Virtual ECU listener wrote the %s; sim:// now holds it", module))
		})
		cfg := vecu.ListenerConfig{Mode: in.Mode, Bind: in.Bind, Port: in.Port, Transport: in.Transport, Mirror: in.Mirror, Profile: vehicle.Profile.Name,
			Capture: vecu.SessionPath(b.state, time.Now())}
		if err := b.listener.Start(cfg, bench); err != nil {
			failure(w, 409, err)
			return
		}
		reply(w, 200, b.listener.Status())
	case "/api/vecu/listener/stop":
		b.listener.Stop()
		reply(w, 200, b.listener.Status())
	case "/api/vecu/listener/powercycle":
		bench := b.listener.Bench()
		if bench == nil {
			failure(w, 409, errors.New("the listener is not running"))
			return
		}
		bench.PowerCycle()
		reply(w, 200, b.listener.Status())
	default:
		http.NotFound(w, r)
	}
}

// applyActive makes sim:// present the re-saved or fallback active profile
// when nothing is using it, and says what happened.
func (b *backend) applyActive(v vecu.Vehicle) (bool, string) {
	if b.listener.Running() {
		return false, "The listener keeps presenting the profile as it was until it is restarted."
	}
	if !b.adapter.TryLock() {
		return false, "sim:// picks the change up when it is used for sim:// again, after the running operation."
	}
	defer b.adapter.Unlock()
	b.mu.Lock()
	b.applyVehicleLocked(v)
	b.simNote = ""
	b.mu.Unlock()
	return true, "sim:// now presents " + strconv.Quote(v.Profile.Name) + "."
}
