package vecu

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/bachajon/YotaFlash/internal/ecu"
)

// Listener modes and their default ports (the WiCAN's).
const (
	ModeJ2534   = "j2534"
	ModeSLCAN   = "slcan"
	ModeAdapter = "adapter"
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
	Transport string `json:"transport,omitempty"` // SLCAN carrier for an isolated bench
	Mirror    string `json:"mirror,omitempty"`    // optional read-only view of the same bus
	Mode      string `json:"mode"`                // j2534 (default), slcan or adapter
	Bind      string `json:"bind"`                // an IPv4 address; 0.0.0.0 listens on every interface
	Port      int    `json:"port"`                // 0 picks the mode's default
	Capture   string `json:"capture"`             // the capture file; "" keeps the capture in memory only
	Profile   string `json:"profile"`             // the profile's name, for the capture
}

func (c *ListenerConfig) normalize() error {
	if c.Mode == "" {
		c.Mode = ModeJ2534
	}
	if c.Mode == ModeAdapter {
		if c.Port != 0 || c.Bind != "" {
			return errors.New("adapter mode uses a transport address; omit bind and port")
		}
		if err := validateAdapter(c.Transport); err != nil {
			return err
		}
		if c.Mirror != "" {
			if err := validateAdapter(c.Mirror); err != nil {
				return fmt.Errorf("receive mirror: %w", err)
			}
			if c.Mirror == c.Transport {
				return errors.New("the receive mirror must be a separate view of the same CAN bus")
			}
		}
		return nil
	}
	if c.Transport != "" || c.Mirror != "" {
		return errors.New("transport and receive mirror require adapter mode")
	}
	if c.Mode != ModeJ2534 && c.Mode != ModeSLCAN {
		return fmt.Errorf("unknown listener mode %q (choose j2534, slcan or adapter)", c.Mode)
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

func validateAdapter(address string) error {
	u, err := url.Parse(address)
	if err == nil && u.User == nil {
		switch u.Scheme {
		case "serial":
			if u.Path != "" || u.Host != "" {
				return nil
			}
		case "slcan", "tcp":
			if u.Hostname() != "" && u.Path == "" {
				return nil
			}
		}
	}
	return fmt.Errorf("expected a serial:// device or tcp:// SLCAN endpoint, got %q", address)
}

// openCarrier opens exactly one reply path and, optionally, a read-only mirror.
// discard closes the carrier if capture setup fails.
func (c ListenerConfig) openCarrier() (addr string, serve func(context.Context, *ecu.VirtualBench) error, discard func(), err error) {
	if c.Mode == ModeAdapter {
		primary, err := ecu.Open(c.Transport)
		if err != nil {
			return "", nil, nil, err
		}
		var mirror ecu.Link
		if c.Mirror != "" {
			mirror, err = ecu.Open(c.Mirror)
			if err != nil {
				primary.Close()
				return "", nil, nil, err
			}
		}
		return c.Transport, func(ctx context.Context, b *ecu.VirtualBench) error { return ecu.ServeAdapter(ctx, primary, mirror, b) }, func() {
			primary.Close()
			if mirror != nil {
				mirror.Close()
			}
		}, nil
	}
	socket, err := net.Listen("tcp4", net.JoinHostPort(c.Bind, strconv.Itoa(c.Port)))
	if err != nil {
		return "", nil, nil, err
	}
	run := ecu.ServeJ2534
	if c.Mode == ModeSLCAN {
		run = ecu.ServeSLCAN
	}
	return socket.Addr().String(), func(ctx context.Context, b *ecu.VirtualBench) error { return run(ctx, socket, b) }, func() { socket.Close() }, nil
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
	addr, serve, closeCarrier, err := cfg.openCarrier()
	if err != nil {
		return err
	}
	name := map[string]string{ModeJ2534: "WiCAN J2534 over TCP", ModeSLCAN: "SLCAN over TCP", ModeAdapter: "SLCAN bench adapter"}[cfg.Mode]
	capture, err := NewCapture(cfg.Capture, fmt.Sprintf("YotaFlash Virtual ECU listener, %s on %s, profile %q", name, addr, cfg.Profile))
	if err != nil {
		closeCarrier()
		return err
	}
	bench.SetObserver(capture)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	l.running, l.cfg, l.addr, l.bench, l.capture = true, cfg, addr, bench, capture
	l.cancel, l.done, l.started, l.err = cancel, done, time.Now(), ""
	go func() {
		defer close(done)
		err := serve(ctx, bench)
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
	Mirror  string           `json:"mirror,omitempty"`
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
		s.Mirror = l.cfg.Mirror
		if l.cfg.Mode != ModeAdapter {
			s.Targets = Targets(l.cfg.Bind, l.cfg.Port)
		}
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
