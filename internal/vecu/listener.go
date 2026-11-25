package vecu

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/bachajon/YotaFlash/internal/ecu"
)

// Listener modes and their default ports (the WiCAN's).
const (
	ModeJ2534 = "j2534"
	ModeSLCAN = "slcan"
)

// DefaultPort is the WiCAN's port for a mode: 6809 for its J2534 server, 3333 for SLCAN.
func DefaultPort(mode string) int {
	if mode == ModeSLCAN {
		return 3333
	}
	return 6809
}

// ListenerConfig is where the listener listens and what it records.
type ListenerConfig struct {
	Mode    string `json:"mode"`    // j2534 (default) or slcan
	Bind    string `json:"bind"`    // an IPv4 address; 0.0.0.0 listens on every interface
	Port    int    `json:"port"`    // 0 picks the mode's default
	Capture string `json:"capture"` // the capture file; "" keeps the capture in memory only
	Profile string `json:"profile"` // the profile's name, for the capture
}

func (c *ListenerConfig) normalize() error {
	if c.Mode == "" {
		c.Mode = ModeJ2534
	}
	if c.Mode != ModeJ2534 && c.Mode != ModeSLCAN {
		return fmt.Errorf("the listener mode is j2534 or slcan, not %q", c.Mode)
	}
	if c.Bind == "" {
		c.Bind = "0.0.0.0"
	}
	if ip := net.ParseIP(c.Bind); ip == nil || ip.To4() == nil {
		return fmt.Errorf("bind to an IPv4 address such as 0.0.0.0 or 127.0.0.1, not %q", c.Bind)
	}
	if c.Port == 0 {
		c.Port = DefaultPort(c.Mode)
	}
	if c.Port < 1 || c.Port > 65535 {
		return fmt.Errorf("the port is 1 to 65535")
	}
	return nil
}

// Listener serves a virtual bench to tools on the network until stopped.
type Listener struct {
	mu      sync.Mutex
	running bool
	cfg     ListenerConfig
	addr    string
	bench   *ecu.VirtualBench
	capture *Capture
	cancel  context.CancelFunc
	done    chan struct{}
	started time.Time
	err     string
}

// Start listens and serves bench. The capture of the previous session stays
// readable until then.
func (l *Listener) Start(cfg ListenerConfig, bench *ecu.VirtualBench) error {
	if err := cfg.normalize(); err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.running {
		return errors.New("the listener is already running")
	}
	socket, err := net.Listen("tcp4", net.JoinHostPort(cfg.Bind, strconv.Itoa(cfg.Port)))
	if err != nil {
		return err
	}
	name := map[string]string{ModeJ2534: "WiCAN J2534 over TCP", ModeSLCAN: "SLCAN over TCP"}[cfg.Mode]
	capture, err := NewCapture(cfg.Capture, fmt.Sprintf("YotaFlash Virtual ECU listener, %s on %s, profile %q", name, socket.Addr(), cfg.Profile))
	if err != nil {
		socket.Close()
		return err
	}
	bench.SetObserver(capture)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	l.running, l.cfg, l.addr, l.bench, l.capture = true, cfg, socket.Addr().String(), bench, capture
	l.cancel, l.done, l.started, l.err = cancel, done, time.Now(), ""
	serve := ecu.ServeJ2534
	if cfg.Mode == ModeSLCAN {
		serve = ecu.ServeSLCAN
	}
	go func() {
		defer close(done)
		err := serve(ctx, socket, bench)
		bench.SetObserver(nil)
		capture.Note("listener stopped")
		capture.Close()
		l.mu.Lock()
		l.running = false
		if err != nil {
			l.err = err.Error()
		}
		l.mu.Unlock()
	}()
	return nil
}

// Stop closes the listener and every tool connection.
func (l *Listener) Stop() {
	l.mu.Lock()
	cancel, done := l.cancel, l.done
	l.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	<-done
}

// Wait blocks until the listener stops.
func (l *Listener) Wait() {
	l.mu.Lock()
	done := l.done
	l.mu.Unlock()
	if done != nil {
		<-done
	}
}

// Running reports whether the listener serves tools.
func (l *Listener) Running() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.running
}

// Capture is the current or last session's capture, or nil.
func (l *Listener) Capture() *Capture {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.capture
}

// Bench is the running session's virtual bench, or nil.
func (l *Listener) Bench() *ecu.VirtualBench {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.running {
		return nil
	}
	return l.bench
}

// Status is the listener's state for the page.
type Status struct {
	Running bool             `json:"running"`
	Mode    string           `json:"mode,omitempty"`
	Bind    string           `json:"bind,omitempty"`
	Port    int              `json:"port,omitempty"`
	Addr    string           `json:"addr,omitempty"`    // the bound address
	Targets []string         `json:"targets,omitempty"` // host:port to point the tool at
	Profile string           `json:"profile,omitempty"`
	Started string           `json:"started,omitempty"`
	Capture string           `json:"capture,omitempty"` // the capture file
	Error   string           `json:"error,omitempty"`
	Bench   *ecu.BenchStatus `json:"bench,omitempty"`
}

func (l *Listener) Status() Status {
	l.mu.Lock()
	s := Status{Running: l.running, Error: l.err}
	if l.capture != nil {
		s.Capture = l.capture.Path()
		if err := l.capture.Err(); err != nil && s.Error == "" {
			s.Error = "capture file: " + err.Error()
		}
	}
	running, bench := l.running, l.bench
	if running {
		s.Mode, s.Bind, s.Port, s.Addr, s.Profile = l.cfg.Mode, l.cfg.Bind, l.cfg.Port, l.addr, l.cfg.Profile
		s.Started = l.started.Format(time.RFC3339)
		s.Targets = Targets(l.cfg.Bind, l.cfg.Port)
	}
	l.mu.Unlock()
	if running {
		status := bench.Status()
		s.Bench = &status
	}
	return s
}

// Targets are the addresses a tool on this machine or the network can reach
// a listener on: every up IPv4 interface for 0.0.0.0, else the bound address.
func Targets(bind string, port int) []string {
	p := strconv.Itoa(port)
	if bind != "0.0.0.0" {
		return []string{net.JoinHostPort(bind, p)}
	}
	var out, loopback []string
	interfaces, _ := net.Interfaces()
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, _ := iface.Addrs()
		for _, a := range addrs {
			ipnet, ok := a.(*net.IPNet)
			if !ok || ipnet.IP.To4() == nil || ipnet.IP.IsLinkLocalUnicast() {
				continue
			}
			if ipnet.IP.IsLoopback() {
				loopback = append(loopback, net.JoinHostPort(ipnet.IP.String(), p))
			} else {
				out = append(out, net.JoinHostPort(ipnet.IP.String(), p))
			}
		}
	}
	if len(loopback) == 0 {
		loopback = []string{net.JoinHostPort("127.0.0.1", p)}
	}
	return append(out, loopback...)
}
