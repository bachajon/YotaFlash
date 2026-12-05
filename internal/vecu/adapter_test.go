package vecu

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAdapterAddresses(t *testing.T) {
	for _, c := range []ListenerConfig{
		{Mode: ModeAdapter}, {Mode: ModeAdapter, Transport: "sim://"},
		{Mode: ModeAdapter, Transport: "tcp:///missing-host"},
		{Mode: ModeAdapter, Transport: "serial://COM4", Mirror: "serial://COM4"},
		{Mode: ModeAdapter, Transport: "serial://COM4", Bind: "127.0.0.1"},
		{Mode: ModeSLCAN, Transport: "tcp://localhost"},
	} {
		if c.normalize() == nil {
			t.Errorf("accepted %+v", c)
		}
	}
	for _, addr := range []string{"serial://COM4", "serial:///dev/example", "tcp://localhost:3333"} {
		c := ListenerConfig{Mode: ModeAdapter, Transport: addr}
		if err := c.normalize(); err != nil {
			t.Error(err)
		}
	}
}

func TestIntegrationBenchAdapterListener(t *testing.T) {
	endpoint := func() net.Listener {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
		return l
	}
	primary, mirror := endpoint(), endpoint()
	v, err := Resolve(Builtins()[0])
	if err != nil {
		t.Fatal(err)
	}
	b, err := v.Bench(v.Engine, v.Gearbox, v.Faults())
	if err != nil {
		t.Fatal(err)
	}
	l := new(Listener)
	cfg := ListenerConfig{Mode: ModeAdapter, Transport: "tcp://" + primary.Addr().String(), Mirror: "tcp://" + mirror.Addr().String(), Capture: filepath.Join(t.TempDir(), "bench.log")}
	if err := l.Start(cfg, b); err != nil {
		t.Fatal(err)
	}
	defer l.Stop()
	if s := l.Status(); s.Mirror != cfg.Mirror || s.Addr != cfg.Transport || len(s.Targets) != 0 {
		t.Fatalf("adapter status %+v", s)
	}
	p, err := primary.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	m, err := mirror.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	p.SetDeadline(time.Now().Add(time.Second))
	m.SetDeadline(time.Now().Add(time.Second))
	req := "t70080210030000000000\r"
	for _, c := range []net.Conn{m, p} {
		if _, err := io.WriteString(c, req); err != nil {
			t.Fatal(err)
		}
	}
	r := bufio.NewReader(p)
	line, err := r.ReadString('\r')
	if err != nil || !strings.HasPrefix(line, "t7088") || !strings.Contains(line, "5003") {
		t.Fatalf("reply %q, %v", line, err)
	}
	for _, c := range []net.Conn{p, m} {
		c.SetReadDeadline(time.Now().Add(30 * time.Millisecond))
		var one [1]byte
		if n, err := c.Read(one[:]); n != 0 || err == nil {
			t.Fatalf("unexpected extra reply %x, %v", one, err)
		}
	}
	var log bytes.Buffer
	if _, err := l.Capture().WriteTo(&log); err != nil || !strings.Contains(log.String(), "tx 700#") {
		t.Fatalf("live capture %s, %v", &log, err)
	}
	l.Stop()
	if l.Running() || l.Status().Error != "" {
		t.Fatal(l.Status())
	}
}

type blockedCapture struct {
	started chan struct{}
	resume  chan struct{}
	bytes.Buffer
}

func (b *blockedCapture) Write(p []byte) (int, error) {
	select {
	case <-b.started:
	default:
		close(b.started)
	}
	<-b.resume
	return b.Buffer.Write(p)
}
func (*blockedCapture) Close() error { return nil }

func TestBlockedCaptureDoesNotHoldProducer(t *testing.T) {
	b := &blockedCapture{started: make(chan struct{}), resume: make(chan struct{})}
	s := newCaptureSink(b, 256)
	defer func() { close(b.resume); s.close() }()
	s.append([]byte("first\n"))
	select {
	case <-b.started:
	case <-time.After(time.Second):
		t.Fatal("worker never wrote")
	}
	done := make(chan struct{})
	go func() { s.append([]byte("second\n")); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("disk blocked capture producer")
	}
	s.append(make([]byte, 257))
	if s.firstError() == nil {
		t.Fatal("capture overflow was silent")
	}
}

type failedCapture struct{}

func (failedCapture) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }
func (failedCapture) Close() error              { return nil }

func TestCaptureReportsFileError(t *testing.T) {
	s := newCaptureSink(failedCapture{}, 256)
	s.append([]byte("one"))
	_, err := s.boundary()
	if !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.close(); !errors.Is(err, io.ErrClosedPipe) {
			t.Fatal(err)
		}
	}
}
