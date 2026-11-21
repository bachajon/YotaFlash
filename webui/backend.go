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
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/bachajon/YotaFlash/internal/ecu"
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
}

func (j *readJob) publish(e event, done bool, result []byte) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.events = append(j.events, e)
	j.done, j.result = done, result
	close(j.changes)
	j.changes = make(chan struct{})
}

type backend struct {
	host, token, transport string
	adapter                sync.Mutex
	mu                     sync.Mutex
	latest                 *readJob
	open                   func(string) (ecu.Link, error)
}

type input struct {
	Transport string
	Size      string
	Hex       string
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
	return &backend{host: host, token: randomID(), transport: transport, open: ecu.Open}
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
		case "/static/app.js", "/static/style.css":
			http.FileServer(http.FS(assets)).ServeHTTP(w, r)
		case "/api/info":
			reply(w, 200, event{"name": "YotaFlash", "version": "Go", "sizes": []string{"Auto", "1.28M", "1.5M", "2M"},
				"default_size": "2M", "default_transport": b.transport})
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
			result := job.result
			job.mu.Unlock()
			if result == nil {
				failure(w, 409, errors.New("read is incomplete"))
				return
			}
			name := filepath.Base(strings.ReplaceAll(query.Get("name"), "\\", "/"))
			if name == "." || name == ".." || name == "/" {
				name = "ecu_dump.bin"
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
		failure(w, 409, errors.New("an ECU operation is in progress"))
		return
	}
	if r.URL.Path == "/api/read" {
		size, ok := sizes[in.Size]
		if !ok {
			b.adapter.Unlock()
			failure(w, 400, errors.New("unknown flash size"))
			return
		}
		ctx, cancel := context.WithCancel(context.Background())
		job := &readJob{id: randomID(), cancel: cancel, changes: make(chan struct{})}
		b.mu.Lock()
		b.latest = job
		b.mu.Unlock()
		go b.runRead(ctx, job, in.Transport, size)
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
	case "/api/identify", "/api/send":
		link, err := b.open(in.Transport)
		if err != nil {
			failure(w, 400, err)
			return
		}
		defer link.Close()
		if r.URL.Path == "/api/identify" {
			ids, err := identify(r.Context(), link)
			if err != nil {
				failure(w, 502, err)
				return
			}
			reply(w, 200, event{"dids": ids})
			return
		}
		data, err := hex.DecodeString(strings.Join(strings.Fields(in.Hex), ""))
		if err != nil {
			failure(w, 400, err)
			return
		}
		result, err := ecu.Request(r.Context(), link, data)
		if err != nil {
			failure(w, 400, err)
			return
		}
		reply(w, 200, event{"frames": []event{{"hex": hex.EncodeToString(result), "negative": result[0] == 0x7f}}})
	default:
		http.NotFound(w, r)
	}
}

func (b *backend) runRead(ctx context.Context, job *readJob, transport string, size int) {
	defer b.adapter.Unlock()
	defer job.cancel()
	job.publish(event{"type": "log", "msg": "Connecting to " + transport}, false, nil)
	link, err := b.open(transport)
	var result []byte
	if err == nil {
		if size == 0 {
			size, err = ecu.DetectFlashSize(ctx, link)
			if err == nil {
				job.publish(event{"type": "log", "msg": fmt.Sprintf("Detected flash size: %d bytes", size)}, false, nil)
			}
		}
		if err == nil {
			result, err = ecu.Dump(ctx, link, 0, size, func(done, total int, rate float64) {
				job.publish(event{"type": "progress", "done": done, "total": total,
					"pct": math.Round(float64(done)*1000/float64(total)) / 10, "rate": math.Round(rate*10) / 10}, false, nil)
			})
		}
		link.Close()
	}
	switch {
	case errors.Is(err, context.Canceled):
		job.publish(event{"type": "cancelled"}, true, nil)
	case err != nil:
		job.publish(event{"type": "error", "msg": err.Error()}, true, nil)
	default:
		job.publish(event{"type": "done", "bytes": len(result), "sha256": fmt.Sprintf("%x", sha256.Sum256(result))}, true, result)
	}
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
		if err := flusher.Flush(); err != nil || done {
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

func identify(ctx context.Context, link ecu.Link) (map[string]event, error) {
	entered, err := ecu.Request(ctx, link, []byte{0x10, 3})
	if err != nil {
		return nil, err
	}
	if entered[0] != 0x50 {
		return nil, fmt.Errorf("extended session refused: % X", entered)
	}
	defer ecu.Request(context.Background(), link, []byte{0x10, 1})
	fields := []struct {
		did  uint16
		name string
	}{
		{0xf190, "VIN"}, {0xf187, "Part number"}, {0xf18c, "ECU serial"},
		{0xf194, "Software version"}, {0xf195, "Software calibration"},
		{0xf191, "Hardware version"}, {0xf181, "Active calibration"},
	}
	ids := make(map[string]event)
	for _, field := range fields {
		data, err := ecu.Request(ctx, link, []byte{0x22, byte(field.did >> 8), byte(field.did)})
		if err != nil || len(data) < 3 || data[0] != 0x62 {
			continue
		}
		raw := data[3:]
		ascii := strings.Map(func(r rune) rune {
			if r >= 32 && r < 127 {
				return r
			}
			return -1
		}, string(raw))
		ids[fmt.Sprintf("%04X", field.did)] = event{"name": field.name, "hex": hex.EncodeToString(raw), "ascii": ascii}
	}
	return ids, nil
}
