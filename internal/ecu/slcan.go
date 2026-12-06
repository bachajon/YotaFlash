package ecu

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type serialPort interface {
	io.ReadWriteCloser
	SetReadTimeout(time.Duration) error
	ResetInputBuffer() error
}

type slcan struct {
	io.ReadWriteCloser
	timeout func(time.Duration) error
	pending []byte
	lease   *os.File
	// gap spaces the consecutive frames of a programming transfer (0:
	// defaultFrameGap).
	gap time.Duration
}

// frameSpacing is the consecutive-frame spacing chosen for this adapter.
func (s *slcan) frameSpacing() time.Duration { return s.gap }

// frameGapOption reads a transport address's ?gap= (for example 1ms or
// 300us), which overrides the spacing of consecutive programming frames.
func frameGapOption(u *url.URL, fallback time.Duration) (time.Duration, error) {
	value := u.Query().Get("gap")
	if value == "" {
		return fallback, nil
	}
	gap, err := time.ParseDuration(value)
	if err != nil || gap < 100*time.Microsecond || gap > 10*time.Millisecond {
		return 0, fmt.Errorf("invalid frame gap %q (100us to 10ms, for example 1ms)", value)
	}
	return gap, nil
}

func Open(address string) (Link, error) {
	if name, ok := strings.CutPrefix(address, "j2534dll://"); ok {
		decoded, err := url.PathUnescape(name)
		if err != nil {
			return nil, err
		}
		return openJ2534DLL(decoded)
	}
	if strings.HasPrefix(address, "/dev/") || strings.HasPrefix(strings.ToUpper(address), "COM") {
		address = "serial://" + address
	}
	u, err := url.Parse(address)
	if err != nil {
		return nil, err
	}
	switch u.Scheme {
	case "sim":
		return NewVirtual(VirtualFlashImage(0x200000)), nil
	case "serial":
		port := u.Path
		if port == "" {
			port = u.Host
		}
		baud := 2000000
		if value := u.Query().Get("baud"); value != "" {
			baud, err = strconv.Atoi(value)
			if err != nil || baud <= 0 {
				return nil, fmt.Errorf("invalid serial baud rate")
			}
		}
		gap, err := frameGapOption(u, serialFrameGap)
		if err != nil {
			return nil, err
		}
		lease, err := acquireAdapter("serial:" + port)
		if err != nil {
			return nil, err
		}
		device, err := openSerial(port, baud)
		if err != nil {
			lease.Close()
			return nil, err
		}
		if err = device.ResetInputBuffer(); err != nil {
			device.Close()
			lease.Close()
			return nil, err
		}
		return &slcan{ReadWriteCloser: device, timeout: device.SetReadTimeout, lease: lease, gap: gap}, nil
	case "j2534":
		port := u.Port()
		if port == "" {
			port = "6809"
		}
		return openJ2534TCP(net.JoinHostPort(strings.ToLower(u.Hostname()), port))
	case "tcp", "slcan":
		port := u.Port()
		if port == "" {
			port = "3333"
		}
		endpoint := net.JoinHostPort(strings.ToLower(u.Hostname()), port)
		gap, err := frameGapOption(u, 0)
		if err != nil {
			return nil, err
		}
		lease, err := acquireAdapter("tcp:" + endpoint)
		if err != nil {
			return nil, err
		}
		socket, err := net.DialTimeout("tcp", endpoint, 5*time.Second)
		if err != nil {
			lease.Close()
			return nil, err
		}
		return &slcan{lease: lease, ReadWriteCloser: socket, gap: gap, timeout: func(d time.Duration) error { return socket.SetReadDeadline(time.Now().Add(d)) }}, nil
	default:
		return nil, fmt.Errorf("unsupported CAN transport scheme %q", u.Scheme)
	}
}

func acquireAdapter(key string) (*os.File, error) {
	name := fmt.Sprintf("yotaflash-adapter-%x.lock", sha256.Sum256([]byte(key)))
	file, err := os.OpenFile(filepath.Join(os.TempDir(), name), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = lockAdapter(file); err != nil {
		file.Close()
		return nil, fmt.Errorf("cannot acquire adapter %s: %w", key, err)
	}
	return file, nil
}

func (s *slcan) Close() error {
	err := s.ReadWriteCloser.Close()
	if s.lease != nil {
		err = errors.Join(err, s.lease.Close())
	}
	return err
}

func (s *slcan) Send(f Frame) error {
	if f.ID > 0x7ff || len(f.Data) > 8 {
		return fmt.Errorf("invalid classic CAN frame")
	}
	line := fmt.Sprintf("t%03X%d%s\r", f.ID, len(f.Data), strings.ToUpper(hex.EncodeToString(f.Data)))
	for len(line) > 0 {
		n, err := io.WriteString(s.ReadWriteCloser, line)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		line = line[n:]
	}
	return nil
}

func parseFrame(line []byte) (Frame, bool) {
	if len(line) < 5 || line[0] != 't' || line[4] < '0' || line[4] > '8' {
		return Frame{}, false
	}
	size := int(line[4] - '0')
	if len(line) != 5+size*2 && len(line) != 9+size*2 {
		return Frame{}, false
	}
	id, err := strconv.ParseUint(string(line[1:4]), 16, 11)
	if err != nil {
		return Frame{}, false
	}
	data, err := hex.DecodeString(string(line[5 : 5+size*2]))
	return Frame{uint16(id), data}, err == nil
}

func (s *slcan) Receive(deadline time.Time) (Frame, error) {
	var buffer [4096]byte
	for {
		for {
			index := bytes.IndexAny(s.pending, "\r\n\a")
			if index < 0 {
				break
			}
			frame, ok := parseFrame(s.pending[:index])
			s.pending = s.pending[index+1:]
			if ok {
				return frame, nil
			}
		}
		if len(s.pending) > 128 {
			s.pending = nil
		}
		left := time.Until(deadline)
		if left <= 0 {
			return Frame{}, os.ErrDeadlineExceeded
		}
		if err := s.timeout(left); err != nil {
			return Frame{}, err
		}
		n, err := s.Read(buffer[:])
		if n > 0 {
			s.pending = append(s.pending, buffer[:n]...)
			continue
		}
		if err != nil {
			return Frame{}, err
		}
	}
}
