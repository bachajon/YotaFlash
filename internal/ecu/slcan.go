package ecu

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"go.bug.st/serial"
)

type slcan struct {
	io.ReadWriteCloser
	timeout func(time.Duration) error
	pending []byte
}

func Open(address string) (Link, error) {
	u, err := url.Parse(address)
	if err != nil {
		return nil, err
	}
	switch u.Scheme {
	case "sim":
		return NewVirtual(VirtualImage(0x200000)), nil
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
		device, err := serial.Open(port, &serial.Mode{BaudRate: baud})
		if err != nil {
			return nil, err
		}
		if err = device.ResetInputBuffer(); err != nil {
			device.Close()
			return nil, err
		}
		return &slcan{ReadWriteCloser: device, timeout: device.SetReadTimeout}, nil
	case "tcp", "slcan":
		port := u.Port()
		if port == "" {
			port = "3333"
		}
		socket, err := net.DialTimeout("tcp", net.JoinHostPort(u.Hostname(), port), 5*time.Second)
		if err != nil {
			return nil, err
		}
		return &slcan{ReadWriteCloser: socket, timeout: func(d time.Duration) error { return socket.SetReadDeadline(time.Now().Add(d)) }}, nil
	default:
		return nil, fmt.Errorf("Go backend supports USB and TCP SLCAN, got %q", u.Scheme)
	}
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
			return Frame{}, fmt.Errorf("CAN receive timeout")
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
