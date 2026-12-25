// Package webui serves the YotaFlash browser client and ECU read API.
package webui

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"mime"
	"net"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bachajon/YotaFlash/internal/apppaths"
	"github.com/bachajon/YotaFlash/internal/diagnostics"
	"github.com/bachajon/YotaFlash/internal/ecu"
	"github.com/bachajon/YotaFlash/internal/stockcuw"
	"github.com/bachajon/YotaFlash/internal/vecu"
	"github.com/bachajon/YotaFlash/internal/vehicle"
	"github.com/bachajon/YotaFlash/internal/wicanjob"
)

//go:embed static
var assets embed.FS

type event map[string]any

type readJob struct {
	id      string
	cancel  context.CancelFunc
	mu      sync.Mutex
	changes chan struct{}
	events  []event
	done    bool
	result  []byte
	name    string // download filename of result
	// what a read runs on, for a page that reattaches: transport, device (a
	// WiCAN's address) and module
	about event
	// delivered: a stream sent the job's end, or its image was downloaded; a
	// page that loads after that does not reattach
	delivered bool
}

func (j *readJob) publish(e event, done bool, result []byte) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.events = append(j.events, e)
	j.done, j.result = done, result
	if name, ok := e["name"].(string); ok {
		j.name = name
	}
	close(j.changes)
	j.changes = make(chan struct{})
}

// progressEvery spaces progress events: the reader and writer report every
// block, which would grow a job's replayable event log by thousands.
const progressEvery = 200 * time.Millisecond

// throttle passes the first report, then at most one per progressEvery, and always the last.
type throttle struct{ last time.Time }

func (t *throttle) due(done, total int) bool {
	if done < total && !t.last.IsZero() && time.Since(t.last) < progressEvery {
		return false
	}
	t.last = time.Now()
	return true
}

func (j *readJob) finished() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.done
}

type backend struct {
	diagnosticLiveID     string
	diagnosticLiveCancel context.CancelFunc

	virtualOnly            bool // browser build: only the in-process simulator is available
	host, token, transport string
	adapter                sync.Mutex
	mu                     sync.Mutex
	latest                 *readJob
	open                   func(string) (ecu.Link, error)
	stockLookup            stockcuw.Resolver   // nil uses the authenticated local CUW registry
	devices                func() []ecu.Device // local adapters for the device menu
	probe                  func() []ecu.Device // devices with each USB port asked for SLCAN
	traffic                traffic             // the open link's CAN messages, for the console
	bus                    monitor             // the receive-only bus monitor

	legacyRecoveryRoot string
	state              string              // durable directory for interrupted-write recovery
	writer             *writeJob           // latest write or recovery run
	sim                *ecu.VirtualProgram // rehearsal bench ECM behind sim://
	simSHA             string              // target the rehearsal ECM was built for
	simVehicle         *vecu.Vehicle       // the active Virtual ECU profile, resolved
	simNote            string              // why the stored active profile was not usable
	simFlash           []byte              // current engine flash of the virtual vehicle
	simGearbox         []byte              // current transmission flash (nil: the synthetic core)
	simFaults          *ecu.VirtualFaults  // trouble codes of the virtual vehicle
	profiles           *vecu.Store         // saved Virtual ECU profiles and the active one
	listener           vecu.Listener       // the reverse-engineering listener
	readLockMu         sync.Mutex
	readLockProposals  map[string]*readLockProposal
	readLockSearches   map[string]*readJob

	wicanSim string // wican-flash-sim for the virtual WiCAN (YOTAFLASH_WICAN_SIM); "" without one
	wicanURL string // the virtual WiCAN's loopback address once it serves
	wicanV   *wicanjob.Virtual
	wicanLn  net.Listener
	// wicanWrap, in tests, wraps the virtual WiCAN's bus (to cut a write)
	wicanWrap func(ecu.Link) ecu.Link

	confirmFloor time.Duration           // earliest a confirmation is accepted after asking
	simPacing    bool                    // slow sim:// so progress is visible (tests turn it off)
	phaseHook    func(*writeJob, string) // tests only: observe programming phases
}

type input struct {
	ExpectedVIN      *string // an explicit empty string denotes an unprogrammed ECM
	VIN              string
	ClearEmissions   bool
	Transport        string
	Size             string
	Module           string // read: engine (default) or transmission
	Device           string // read: a WiCAN Pro's address: the read runs on the WiCAN
	Hex              string
	Target           string   // console: engine (default), transmission or obd
	Codes            []string // DTCs to clear, e.g. P0171-00
	All              bool     // clear every code
	ConfigurationKey int      `json:"configuration_key"` // reviewed diagnostic configuration
}

var sizes = map[string]int{"Auto": 0, "1.28M": 0x140000, "1.5M": 0x180000, "2M": 0x200000}

func randomID() string {
	var data [24]byte
	if _, err := rand.Read(data[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(data[:])
}

func NewHandler(host, transport string) http.Handler {
	state := apppaths.Root()
	previous, err := apppaths.LegacyRecoveryRoot(state, vecu.StateDir())
	if err != nil {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "Unable to locate recovery records: "+err.Error(), http.StatusServiceUnavailable)
		})
	}
	b := &backend{host: host, token: randomID(), transport: transport, state: state, legacyRecoveryRoot: previous, profiles: vecu.OpenStore(vecu.StateDir()), readLockProposals: make(map[string]*readLockProposal), readLockSearches: make(map[string]*readJob),
		confirmFloor: holdToConfirm, simPacing: true, devices: ecu.Devices, probe: ecu.ProbeDevices, wicanSim: os.Getenv("YOTAFLASH_WICAN_SIM")}
	b.open = b.openLink
	return b
}

func reply(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(body)
}

func failure(w http.ResponseWriter, status int, err error) {
	reply(w, status, event{"error": err.Error()})
}

func (b *backend) authorized(token string) bool {
	return subtle.ConstantTimeCompare([]byte(token), []byte(b.token)) == 1
}

func (b *backend) job(id string) *readJob {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.latest != nil && b.latest.id == id {
		return b.latest
	}
	return nil
}

func (b *backend) readLockJob(id string) *readJob {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.readLockSearches[id]
}

func (b *backend) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'")
	if r.Host != b.host {
		failure(w, 403, errors.New("invalid local host"))
		return
	}
	query := r.URL.Query()
	if r.Method == http.MethodGet {
		switch r.URL.Path {
		case "/", "/index.html":
			page, _ := assets.ReadFile("static/index.html")
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, strings.ReplaceAll(string(page), "{{TOKEN}}", b.token))
		case "/static/legal.txt", "/static/app.js", "/static/console.js", "/static/dtc.js", "/static/diagnostics.js", "/static/freeze.js", "/static/health.js", "/static/vecu.js", "/static/tune-host.js", "/static/tunerbro/editor.js", "/static/tunerbro/editor.css",
			"/static/registry.js", "/static/registry.css", "/static/tunerbro/flash-shell.css", "/static/tunerbro/worker.js", "/static/tunerbro/LICENSE.txt", "/static/tunerbro/NOTICE.txt", "/static/tunerbro/preact-license.txt", "/static/tunerbro/saxes-license.txt",
			"/static/tunerbro/xmlchars-license.txt", "/static/tunerbro/ajv-license.txt", "/static/style.css":
			http.FileServer(http.FS(assets)).ServeHTTP(w, r)
		case vehicleImage(r.URL.Path):
			http.FileServer(http.FS(assets)).ServeHTTP(w, r)
		case "/api/info":
			reply(w, 200, event{"name": "YotaFlash", "version": "Go", "sizes": []string{"Auto", "1.28M", "1.5M", "2M"},
				"default_size": "2M", "default_transport": b.transport, "wican_virtual": b.wicanSim != "", "virtual_only": b.virtualOnly})
		case "/api/diagnostics/catalog":
			if !b.authorized(query.Get("token")) {
				failure(w, 403, errors.New("invalid token"))
				return
			}
			serveDiagnosticCatalog(w)
		case "/api/diagnostics/dtc-reference":
			if !b.authorized(query.Get("token")) {
				failure(w, 403, errors.New("invalid token"))
				return
			}
			module, id := query.Get("module"), query.Get("id")
			if module == "" || id == "" {
				failure(w, 400, errors.New("module and exact id are required"))
				return
			}
			description, ok := diagnostics.DescribeP5DTCID(module, id)
			if !ok {
				failure(w, 404, errors.New("exact DTC reference not found"))
				return
			}
			reply(w, 200, event{"description": description, "reference_only": true})
		case "/api/tune/independent", "/api/tune/independent/file":
			serveIndependentDefinition(w, r)
		case "/api/write/status", "/api/write/stream":
			b.serveWriteGet(w, r)
		case "/api/readlock/status", "/api/readlock/stream":
			if !b.authorized(query.Get("token")) {
				failure(w, 403, errors.New("invalid token"))
				return
			}
			job := b.readLockJob(query.Get("job"))
			if r.URL.Path == "/api/readlock/stream" {
				if job == nil {
					failure(w, 404, errors.New("read-lock search not found"))
					return
				}
				stream(w, r, job)
				return
			}
			if job == nil {
				reply(w, 200, event{})
				return
			}
			job.mu.Lock()
			active := event{"job": job.id, "done": job.done}
			job.mu.Unlock()
			reply(w, 200, event{"active": active})
		case "/api/wican/status":
			if !b.authorized(query.Get("token")) {
				failure(w, 403, errors.New("invalid token"))
				return
			}
			b.serveWiCANStatus(w, r)
		case "/api/vecu/profiles", "/api/vecu/profile", "/api/vecu/listener/status", "/api/vecu/listener/log", "/api/vecu/listener/download":
			if !b.authorized(query.Get("token")) {
				failure(w, 403, errors.New("invalid token"))
				return
			}
			b.serveVirtualGet(w, r)
		case "/api/devices":
			if !b.authorized(query.Get("token")) {
				failure(w, 403, errors.New("invalid token"))
				return
			}
			replyDevices(w, b.devices())
		case "/api/traffic":
			if !b.authorized(query.Get("token")) {
				failure(w, 403, errors.New("invalid token"))
				return
			}
			since, _ := strconv.Atoi(query.Get("since"))
			lines, last, skipped := b.traffic.since(since)
			reply(w, 200, event{"lines": lines, "seq": last, "skipped": skipped, "operation": b.operation()})
		case "/api/traffic/log", "/api/monitor", "/api/monitor/log":
			if !b.authorized(query.Get("token")) {
				failure(w, 403, errors.New("invalid token"))
				return
			}
			stamp := time.Now().Format("20060102-150405")
			switch r.URL.Path {
			case "/api/monitor":
				since, _ := strconv.Atoi(query.Get("since"))
				reply(w, 200, b.bus.poll(since))
			case "/api/traffic/log":
				attach(w, "yotaflash-can-"+stamp+".log", b.traffic.download())
			default:
				attach(w, "yotaflash-bus-"+stamp+".log", b.bus.candump())
			}
		case "/api/registry", "/api/registry/download", "/api/registry/file":
			b.serveRegistry(w, r)
		case "/api/read/status":
			if !b.authorized(query.Get("token")) {
				failure(w, 403, errors.New("invalid token"))
				return
			}
			reply(w, 200, b.readStatus())
		case "/api/read/stream", "/api/read/download":
			if !b.authorized(query.Get("token")) {
				failure(w, 403, errors.New("invalid token"))
				return
			}
			job := b.job(query.Get("job"))
			if job == nil {
				failure(w, 404, errors.New("read job not found"))
				return
			}
			if r.URL.Path == "/api/read/stream" {
				stream(w, r, job)
				return
			}
			job.mu.Lock()
			result, name := job.result, job.name
			if result != nil {
				job.delivered = true
			}
			job.mu.Unlock()
			if result == nil {
				failure(w, 409, errors.New("read is incomplete"))
				return
			}
			w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Write(result)
		default:
			http.NotFound(w, r)
		}
		return
	}
	if r.Method != http.MethodPost {
		failure(w, 405, errors.New("method not allowed"))
		return
	}
	if !b.authorized(r.Header.Get("X-YF-Token")) || (r.Header.Get("Origin") != "" && r.Header.Get("Origin") != "http://"+b.host) {
		failure(w, 403, errors.New("invalid token or origin"))
		return
	}
	if r.URL.Path == "/api/write" || r.URL.Path == "/api/recover" || strings.HasPrefix(r.URL.Path, "/api/write/") {
		b.serveWritePost(w, r)
		return
	}
	if r.URL.Path == "/api/readlock/proposal" || r.URL.Path == "/api/readlock/unlock" {
		b.serveReadLockPost(w, r)
		return
	}
	if r.URL.Path == "/api/readlock/cancel" {
		b.cancelReadLockSearch(w, r)
		return
	}
	if r.URL.Path == "/api/registry/import" {
		b.importRegistryCUW(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/tune/") {
		b.serveTune(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/wican/") {
		b.serveWiCANPost(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/vecu/") {
		b.serveVirtualPost(w, r)
		return
	}
	switch r.URL.Path {
	case "/api/monitor/start":
		var in input
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil {
			failure(w, 400, err)
			return
		}
		if err := b.startMonitor(in.Transport); err != nil {
			failure(w, 409, err)
			return
		}
		reply(w, 200, event{"ok": true})
		return
	case "/api/monitor/stop":
		b.stopMonitor()
		reply(w, 200, event{"ok": true})
		return
	}
	if r.URL.Path == "/api/devices/probe" {
		// The probe opens ports, so it waits for no operation and blocks one from starting.
		if !b.adapter.TryLock() {
			failure(w, 409, errors.New("an ECU operation is in progress"))
			return
		}
		defer b.adapter.Unlock()
		replyDevices(w, b.probe())
		return
	}
	if r.URL.Path == "/api/diagnostics/trace-review" {
		if !b.authorized(query.Get("token")) {
			failure(w, 403, errors.New("invalid token"))
			return
		}
		if r.Method != http.MethodPost {
			failure(w, 405, errors.New("method not allowed"))
			return
		}
		serveDiagnosticTraceReview(w, r)
		return
	}
	if r.URL.Path == "/api/read/follow" {
		b.followWiCANRead(w, query.Get("device"))
		return
	}
	if r.URL.Path == "/api/diagnostics/live-stop" {
		b.stopDiagnosticLive(w, r)
		return
	}
	if r.URL.Path == "/api/read/cancel" {
		job := b.job(query.Get("job"))
		if job == nil {
			failure(w, 404, errors.New("read job not found"))
			return
		}
		job.cancel()
		reply(w, 200, event{"ok": true})
		return
	}
	var in input
	if r.URL.Path != "/api/selftest" {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil {
			failure(w, 400, err)
			return
		}
	}
	if !b.adapter.TryLock() {
		if op := b.operation(); op != "" && r.URL.Path == "/api/send" {
			failure(w, 409, fmt.Errorf("the console is read-only while a %s runs", op))
			return
		}
		failure(w, 409, b.busyError())
		return
	}
	if r.URL.Path == "/api/read" {
		size, ok := sizes[in.Size]
		module, err := ecu.ModuleNamed(in.Module)
		if !ok {
			err = errors.New("unknown flash size")
		}
		if err != nil {
			b.adapter.Unlock()
			failure(w, 400, err)
			return
		}
		var c *wicanjob.Client
		if in.Device != "" {
			c, err = b.wicanReadClient(in.Device)
			if err != nil {
				b.adapter.Unlock()
				failure(w, 400, err)
				return
			}
		}
		ctx, cancel := context.WithCancel(context.Background())
		job := &readJob{id: randomID(), cancel: cancel, changes: make(chan struct{}),
			about: event{"transport": in.Transport, "module": module.Name}}
		if c != nil {
			job.about["device"] = in.Device
		}
		b.mu.Lock()
		b.latest = job
		b.mu.Unlock()
		if c != nil {
			go b.startWiCANRead(ctx, job, c, size, module)
		} else {
			go b.runRead(ctx, job, in.Transport, size, module)
		}
		reply(w, 202, event{"job": job.id})
		return
	}
	defer b.adapter.Unlock()
	switch r.URL.Path {
	case "/api/selftest":
		image := ecu.VirtualImage(5003)
		got, err := ecu.Dump(r.Context(), ecu.NewVirtual(image), 0, len(image), nil)
		if err != nil {
			failure(w, 500, err)
			return
		}
		reply(w, 200, event{"ok": sha256.Sum256(image) == sha256.Sum256(got), "bytes": len(got)})
	case "/api/vin/read", "/api/vin/write":
		write := r.URL.Path == "/api/vin/write"
		if write {
			if in.ExpectedVIN == nil || !in.ClearEmissions {
				failure(w, 400, errors.New("confirm the current VIN and the emissions clear"))
				return
			}
			if err := ecu.ValidateVINChange(*in.ExpectedVIN, in.VIN); err != nil {
				failure(w, 400, err)
				return
			}
		}
		link, err := b.connect(in.Transport, strings.TrimPrefix(r.URL.Path, "/api/"))
		if err != nil {
			failure(w, 400, err)
			return
		}
		defer link.Close()
		if write {
			if err := ecu.WriteVIN(r.Context(), link, *in.ExpectedVIN, in.VIN); err != nil {
				failure(w, 502, err)
				return
			}
			reply(w, 200, event{"vin": in.VIN})
			return
		}
		vin, err := ecu.ReadVIN(r.Context(), link)
		if err != nil {
			failure(w, 502, err)
			return
		}
		reply(w, 200, event{"vin": vin})
	case "/api/diagnostics/live":
		b.liveDiagnostics(w, r, in.Transport, in.Target)
	case "/api/diagnostics/health":
		b.readPowertrainFaults(w, r, in.Transport)
	case "/api/diagnostics/snapshot":
		b.readDiagnosticSnapshot(w, r, in.Transport)
	case "/api/diagnostics/freeze":
		b.readFreezeFrames(w, r, in.Transport)
	case "/api/diagnostics/scan":
		b.scanDiagnostics(w, r, in.Transport)
	case "/api/diagnostics/configuration-scan":
		b.scanDiagnosticConfiguration(w, r, in.Transport, in.ConfigurationKey)
	case "/api/dtc/read", "/api/dtc/clear":
		var clear [][3]byte
		if r.URL.Path == "/api/dtc/clear" && !in.All {
			if len(in.Codes) == 0 {
				failure(w, 400, errors.New("select codes or clear all"))
				return
			}
			for _, code := range in.Codes {
				d, err := ecu.ParseDTCID(code)
				if err != nil {
					failure(w, 400, err)
					return
				}
				clear = append(clear, d)
			}
		}
		link, err := b.connect(in.Transport, strings.ReplaceAll(strings.TrimPrefix(r.URL.Path, "/api/"), "/", " "))
		if err != nil {
			failure(w, 400, err)
			return
		}
		defer link.Close()
		if r.URL.Path == "/api/dtc/clear" {
			how, err := ecu.ClearDTCs(r.Context(), link, clear)
			if err != nil {
				failure(w, 502, err)
				return
			}
			reply(w, 200, event{"ok": true, "method": how})
			return
		}
		dtcs, err := ecu.ReadDTCs(r.Context(), link)
		if err != nil {
			failure(w, 502, err)
			return
		}
		list := make([]event, 0, len(dtcs))
		for _, d := range dtcs {
			obd := d.OBD
			if obd == nil {
				obd = []string{}
			}
			list = append(list, dtcEvent(d, obd))
		}
		reply(w, 200, event{"dtcs": list})
	case "/api/readiness":
		link, err := b.connect(in.Transport, "readiness")
		if err != nil {
			failure(w, 400, err)
			return
		}
		defer link.Close()
		ready, err := ecu.ReadReadiness(r.Context(), link)
		if err != nil {
			failure(w, 502, err)
			return
		}
		if ready.Monitors == nil {
			ready.Monitors = []ecu.Monitor{}
		}
		reply(w, 200, ready)
	case "/api/learning/reset":
		b.serveLearningReset(w, r, in.Transport, in.Module)
	case "/api/identify", "/api/send":
		link, err := b.connect(in.Transport, strings.TrimPrefix(r.URL.Path, "/api/"))
		if err != nil {
			failure(w, 400, err)
			return
		}
		defer link.Close()
		if r.URL.Path == "/api/identify" {
			ids, car, lock, err := identifyWithReadLock(r.Context(), link)
			if err != nil {
				failure(w, 502, err)
				return
			}
			out := event{"fields": ids, "readLock": lock.event()}
			if car.Known() {
				out["vehicle"] = vehicleEvent(car)
			}
			reply(w, 200, out)
			return
		}
		data, err := hex.DecodeString(strings.Join(strings.Fields(in.Hex), ""))
		if err != nil {
			failure(w, 400, err)
			return
		}
		target := in.Target
		if target == "" {
			target = "engine"
		}
		result, err := ecu.RequestTo(r.Context(), link, target, data)
		if err != nil {
			failure(w, 400, err)
			return
		}
		reply(w, 200, event{"frames": []event{{"hex": hex.EncodeToString(result), "negative": result[0] == 0x7f}}})
	default:
		http.NotFound(w, r)
	}
}

// connect opens the adapter for one operation and shows its traffic on the console.
func (b *backend) connect(transport, purpose string) (ecu.Link, error) {
	link, err := b.open(transport)
	if err != nil {
		return nil, err
	}
	return b.traffic.tap(link, purpose+" · "+transport), nil
}

// busyError explains a refused request while the adapter is held.
func (b *backend) busyError() error {
	if op := b.operation(); op != "" {
		return fmt.Errorf("the adapter is busy: a %s is running", op)
	}
	return errors.New("an ECU operation is in progress")
}

// attach sends data as a downloaded text file.
func attach(w http.ResponseWriter, name string, data []byte) {
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Write(data)
}

// readStatus is GET /api/read/status: the read a reloaded page reattaches
// to, running or ended since no page saw its end.
func (b *backend) readStatus() event {
	b.mu.Lock()
	job := b.latest
	b.mu.Unlock()
	if job == nil {
		return event{}
	}
	job.mu.Lock()
	defer job.mu.Unlock()
	if job.done && job.delivered {
		return event{}
	}
	active := event{"job": job.id, "done": job.done}
	for k, v := range job.about {
		active[k] = v
	}
	return event{"active": active}
}

// operation names the read, write, recovery or bus monitor holding the adapter, or "".
func (b *backend) operation() string {
	b.bus.mu.Lock()
	monitoring := b.bus.running
	b.bus.mu.Unlock()
	if monitoring {
		return "bus monitor"
	}
	b.mu.Lock()
	read, write := b.latest, b.writer
	readLockSearch := false
	for _, job := range b.readLockSearches {
		if job != nil && !job.finished() {
			readLockSearch = true
			break
		}
	}
	b.mu.Unlock()
	if readLockSearch {
		return "read-lock checksum search"
	}
	if read != nil && !read.finished() {
		return "read"
	}
	if write != nil && !write.finished() {
		if write.recover {
			return "recovery"
		}
		return "write"
	}
	return ""
}

func replyDevices(w http.ResponseWriter, devices []ecu.Device) {
	if devices == nil {
		devices = []ecu.Device{}
	}
	reply(w, 200, event{"devices": devices, "j2534": runtime.GOOS == "windows"})
}

// runRead dumps one module's flash: the engine ECM's or the transmission
// controller's.
func (b *backend) runRead(ctx context.Context, job *readJob, transport string, size int, module ecu.Module) {
	defer b.adapter.Unlock()
	defer job.cancel()
	job.publish(event{"type": "log", "msg": "Connecting to " + transport}, false, nil)
	if module.Name != ecu.Engine.Name {
		job.publish(event{"type": "log", "msg": "Reading the " + module.Label()}, false, nil)
	}
	link, err := b.connect(transport, "read")
	var result []byte
	var name string
	if err == nil {
		if size == 0 {
			size, err = ecu.DetectModuleSize(ctx, link, module)
			if err == nil {
				job.publish(event{"type": "log", "msg": fmt.Sprintf("Detected flash size: %d bytes", size)}, false, nil)
			}
		}
		if err == nil {
			var shown throttle
			result, err = ecu.DumpModule(ctx, link, module, 0, size, 250, func(done, total int, rate float64) {
				if shown.due(done, total) {
					job.publish(event{"type": "progress", "done": done, "total": total,
						"pct": math.Round(float64(done)*1000/float64(total)) / 10, "rate": math.Round(rate*10) / 10}, false, nil)
				}
			})
		}
		if err == nil {
			name = dumpName(calibrationIDsOf(ctx, link, module.Name), partNumber(result), time.Now())
		}
		link.Close()
	}
	switch {
	case errors.Is(err, context.Canceled):
		job.publish(event{"type": "cancelled"}, true, nil)
	case err != nil:
		// The UI always auto-detects the size, so point at the CLI for a fixed size.
		msg := strings.ReplaceAll(err.Error(), "select an explicit flash size", "read with the CLI's -size flag")
		job.publish(event{"type": "error", "msg": msg}, true, nil)
	default:
		job.completeRead(name, result, module.Name)
	}
}

// dumpName follows PCMflash's read filename, <calibration IDs>_<part number>-<date>-<time>.bin,
// for example 8966304B3100_89663-04B31-20261107-154003.bin. Missing parts are left out.
func dumpName(cal, part string, at time.Time) string {
	var ids []string
	for _, s := range []string{cal, part} {
		if s != "" {
			ids = append(ids, s)
		}
	}
	if len(ids) == 0 {
		ids = []string{"ecu_dump"}
	}
	return strings.Join(ids, "_") + "-" + at.Format("20060102-150405") + ".bin"
}

func isAlnum(r rune) bool {
	return r >= '0' && r <= '9' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z'
}

// calibrationIDs reads DID F181, the calibration IDs PCMflash shows as the
// first half of "Software" (62 F1 81 01 "8966304B3100" on the 04B31 truck).
// Several IDs are joined with "_". It returns "" if the ECU does not answer.
func calibrationIDs(ctx context.Context, link ecu.Link) string {
	return calibrationIDsOf(ctx, link, "engine")
}

// calibrationIDsOf is calibrationIDs for a module ("engine" or "transmission").
func calibrationIDsOf(ctx context.Context, link ecu.Link, target string) string {
	if r, err := ecu.RequestTo(ctx, link, target, []byte{0x10, 3}); err != nil || len(r) == 0 || r[0] != 0x50 {
		return ""
	}
	defer ecu.RequestTo(context.Background(), link, target, []byte{0x10, 1})
	r, err := ecu.RequestTo(ctx, link, target, []byte{0x22, 0xf1, 0x81})
	if err != nil {
		return ""
	}
	return parseCalibrationIDs(r)
}

func parseCalibrationIDs(r []byte) string {
	if len(r) < 4 || r[0] != 0x62 || r[1] != 0xf1 || r[2] != 0x81 {
		return ""
	}
	var ids []string
	for _, id := range strings.FieldsFunc(string(r[3:]), func(c rune) bool { return !isAlnum(c) }) {
		if len(id) >= 8 { // skips the count byte and padding
			ids = append(ids, id)
		}
	}
	return strings.Join(ids, "_")
}

// partNumber is the calibration part number in a dump's ROM metadata at 0x1000.
func partNumber(image []byte) string {
	if len(image) < 0x1024 {
		return ""
	}
	return ecu.PartNumber(image[0x1000:0x1024])
}

func stream(w http.ResponseWriter, r *http.Request, job *readJob) {
	w.Header().Set("Content-Type", "text/event-stream")
	flusher := http.NewResponseController(w)
	index := 0
	for {
		job.mu.Lock()
		events := append([]event(nil), job.events[index:]...)
		done, changes := job.done, job.changes
		job.mu.Unlock()
		for _, ev := range events {
			payload, _ := json.Marshal(ev)
			if _, err := fmt.Fprintf(w, "data: %s\n\n", payload); err != nil {
				return
			}
			index++
		}
		if err := flusher.Flush(); err != nil {
			return
		}
		if done {
			job.mu.Lock()
			job.delivered = true
			job.mu.Unlock()
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-changes:
		case <-time.After(10 * time.Second):
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
		}
	}
}

// identify reads what PCMflash's Identification shows (VIN, CVN, flash size,
// "Software" = calibration ID + part number) plus the hardware ID. The ECM
// answers no other identification DIDs. Every request is read-only.
func identify(ctx context.Context, link ecu.Link) ([]event, vehicle.Info, error) {
	fields, car, _, err := identifyWithReadLock(ctx, link)
	return fields, car, err
}

// identifyWithReadLock also records the result of the metadata memory-read
// probe. A positive 0x23 response means reads are available; an explicit UDS
// negative response to 0x23 means the application is responding but has
// denied flash reads (the characteristic symptom of a read-locked tune).
func identifyWithReadLock(ctx context.Context, link ecu.Link) ([]event, vehicle.Info, readLockState, error) {
	lock := readLockState{Status: "unknown", Detail: "The ECU did not provide a conclusive memory-read result."}
	entered, err := ecu.Request(ctx, link, []byte{0x10, 3})
	if err != nil {
		return nil, vehicle.Info{}, lock, err
	}
	if entered[0] != 0x50 {
		return nil, vehicle.Info{}, lock, fmt.Errorf("extended session refused: % X", entered)
	}
	read := func(did uint16) []byte {
		data, err := ecu.Request(ctx, link, []byte{0x22, byte(did >> 8), byte(did)})
		if err != nil || len(data) < 3 || data[0] != 0x62 {
			return nil
		}
		return data
	}
	cal := parseCalibrationIDs(read(0xf181))
	var part string
	meta, metaErr := ecu.Request(ctx, link, []byte{0x23, 0x15, 1, 0, 0, 0x10, 0, 0x24})
	switch {
	case metaErr == nil && len(meta) == 0x25 && meta[0] == 0x63:
		lock = readLockState{Status: "not_detected", Detail: "The ECU returned the metadata block to the read-only probe."}
		part = ecu.PartNumber(meta[1:])
	case metaErr == nil && len(meta) >= 3 && meta[0] == 0x7f && meta[1] == 0x23:
		lock = readLockState{Status: "detected", NRC: meta[2], Detail: fmt.Sprintf("The ECU refused ReadMemoryByAddress (7F 23 %02X).", meta[2])}
	default:
		if metaErr != nil {
			lock.Detail = "The metadata memory-read probe failed: " + metaErr.Error()
		}
	}
	var hardware string
	if data := read(0x0105); data != nil {
		hardware = asciiValue(data[3:])
	}
	vin, vinSeen := "", false
	if data := read(0xf190); data != nil {
		vin, vinSeen = asciiValue(data[3:]), true
	}
	ecu.Request(context.Background(), link, []byte{0x10, 1})

	// OBD mode 09 needs no session. An ECM that does not answer it costs one timeout.
	cvn := ""
	if data, err := ecu.VehicleInfo(ctx, link, 0x06); err == nil && len(data) >= 5 {
		cvn = fmt.Sprintf("%X", data[1:5])
		if blank(vin) {
			if data, err := ecu.VehicleInfo(ctx, link, 0x02); err == nil && len(data) > 1 {
				vin, vinSeen = asciiValue(data[1:]), true
			}
		}
	}
	switch {
	case !vinSeen:
		vin = "Not reported"
	case blank(vin):
		vin = "Not programmed" // a blank spare ECM
	}
	calibration := part
	if calibration == "" {
		calibration = cal
	}
	car := vehicle.Decode(vin, calibration) // "Not reported" and "Not programmed" decode as no VIN

	var fields []event
	add := func(name, value, source string) {
		if value != "" {
			fields = append(fields, event{"name": name, "value": value, "source": source})
		}
	}
	add("VIN", vin, "22 F190 · OBD 09 02")
	switch {
	case cal != "" && part != "":
		add("Software", cal+"_"+part, "22 F181 · ROM 0x100C")
	default:
		add("Calibration ID", cal, "22 F181")
		add("Part number", part, "ROM 0x100C")
	}
	add("Hardware", hardware, "22 0105")
	add("CVN", cvn, "OBD 09 06")
	if size, err := ecu.DetectFlashSize(ctx, link); err == nil {
		add("Flash", fmt.Sprintf("%d KB", size/1024), "ROM signature")
	}
	kind, gatewayErr := ecu.DetectGateway(ctx, link)
	gateway := event{"name": "Gateway", "value": "Unknown", "source": "750/758 · 5F · 3E / 3E 00"}
	switch {
	case gatewayErr != nil:
		gateway["detail"] = "Gateway probe failed: " + gatewayErr.Error()
	case kind == ecu.GatewayNotDetected:
		gateway["value"] = "Not detected"
		gateway["detail"] = "Neither gateway probe answered on this connection."
	case kind == ecu.GatewayLegacy:
		gateway["value"] = "Detected"
		gateway["detail"] = "Legacy Toyota gateway responded."
	case kind == ecu.GatewayP5:
		gateway["value"] = "Detected (unsupported)"
		gateway["detail"] = "Newer gateway responded; its programming authentication is not supported."
	}
	fields = append(fields, gateway)
	lockField := event{"name": "Read lock", "value": lock.label(), "source": "23 15 01 · metadata probe", "detail": lock.Detail}
	fields = append(fields, lockField)
	return fields, car, lock, nil
}

// vehicleImage matches the bundled vehicle pictures, static/vehicles/*.webp.
func vehicleImage(path string) string {
	name, ok := strings.CutPrefix(path, "/static/vehicles/")
	if ok && strings.HasSuffix(name, ".webp") && !strings.Contains(name, "/") {
		return path
	}
	return ""
}

// vehicleEvent is the decoded vehicle for the page, with the bundled picture's
// URL when YotaFlash ships one for it.
func vehicleEvent(car vehicle.Info) event {
	out := event{"year": car.Year, "make": car.Make, "model": car.Model, "generation": car.Generation,
		"country": car.Country, "vin": car.VIN, "valid": car.Valid, "checkDigit": car.CheckDigit}
	if car.Image != "" {
		if _, err := assets.Open("static/vehicles/" + car.Image + ".webp"); err == nil {
			out["image"] = "/static/vehicles/" + car.Image + ".webp"
		}
	}
	return out
}

// asciiValue keeps the printable ASCII of an identification value.
func asciiValue(raw []byte) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r >= 32 && r < 127 {
			return r
		}
		return -1
	}, string(raw)))
}

// blank reports an unset VIN (empty, or a fill of zeros, spaces or 0xFF bytes).
func blank(vin string) bool {
	return strings.Trim(vin, "0 ") == ""
}
