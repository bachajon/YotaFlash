package ecu

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"time"
)

const (
	wireHello      = 1
	wireOpen       = 2
	wireClose      = 3
	wireConnect    = 4
	wireDisconnect = 5
	wireWrite      = 0x10
	wireACK        = 0x80
	wireRX         = 0x81
)

type j2534TCP struct {
	socket       net.Conn
	reader       *bufio.Reader
	lease        *os.File
	seq, channel uint16
	pending      []Frame
}

func openJ2534TCP(endpoint string) (Link, error) {
	lease, err := acquireAdapter("j2534:" + endpoint)
	if err != nil {
		return nil, err
	}
	socket, err := net.DialTimeout("tcp", endpoint, 5*time.Second)
	if err != nil {
		lease.Close()
		return nil, err
	}
	link := &j2534TCP{socket: socket, reader: bufio.NewReaderSize(socket, 8192), lease: lease}
	for _, operation := range []byte{wireHello, wireOpen} {
		if _, err = link.call(operation, nil, 5*time.Second); err != nil {
			socket.Close()
			lease.Close()
			return nil, err
		}
	}
	payload := make([]byte, 12)
	binary.LittleEndian.PutUint32(payload, passthruCAN)
	binary.LittleEndian.PutUint32(payload[8:], 500000)
	channel, err := link.call(wireConnect, payload, 5*time.Second)
	if err != nil || channel > 65535 {
		socket.Close()
		lease.Close()
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("invalid J2534 channel %d", channel)
	}
	link.channel = uint16(channel)
	return link, nil
}

// readPacket peeks at the whole frame before consuming it. A read deadline
// partway through a TCP packet leaves the prefix intact for the next call.
func (l *j2534TCP) readPacket(deadline time.Time) (byte, uint16, []byte, error) {
	if err := l.socket.SetReadDeadline(deadline); err != nil {
		return 0, 0, nil, err
	}
	header, err := l.reader.Peek(12)
	if err != nil {
		return 0, 0, nil, err
	}
	length := binary.LittleEndian.Uint32(header[8:])
	if binary.LittleEndian.Uint16(header) != 0x4a35 || header[2] != 1 || length > 8192-12 {
		return 0, 0, nil, fmt.Errorf("invalid J2534 wire packet")
	}
	packet := make([]byte, 12+int(length))
	if _, err = l.reader.Peek(len(packet)); err != nil {
		return 0, 0, nil, err
	}
	if _, err = io.ReadFull(l.reader, packet); err != nil {
		return 0, 0, nil, err
	}
	return packet[3], binary.LittleEndian.Uint16(packet[4:]), packet[12:], nil
}

func wireFrame(payload []byte) (Frame, bool) {
	if len(payload) < 24 {
		return Frame{}, false
	}
	length := binary.LittleEndian.Uint32(payload[20:24])
	if uint64(length) > uint64(len(payload)-24) {
		return Frame{}, false
	}
	return unpackCAN(binary.LittleEndian.Uint32(payload), binary.LittleEndian.Uint32(payload[4:]), payload[24:24+int(length)])
}

func (l *j2534TCP) call(operation byte, payload []byte, timeout time.Duration) (uint32, error) {
	l.seq++
	if l.seq == 0 {
		l.seq = 1
	}
	header := []byte{0x35, 0x4a, 1, operation}
	header = binary.LittleEndian.AppendUint16(header, l.seq)
	channel := l.channel
	if operation != wireWrite && operation != wireDisconnect {
		channel = 0
	}
	header = binary.LittleEndian.AppendUint16(header, channel)
	header = binary.LittleEndian.AppendUint32(header, uint32(len(payload)))
	deadline := time.Now().Add(timeout)
	if err := l.socket.SetWriteDeadline(deadline); err != nil {
		return 0, err
	}
	if _, err := l.socket.Write(append(header, payload...)); err != nil {
		return 0, err
	}
	for {
		if !time.Now().Before(deadline) {
			return 0, os.ErrDeadlineExceeded
		}
		kind, seq, body, err := l.readPacket(deadline)
		if err != nil {
			return 0, err
		}
		if kind == wireRX {
			if frame, ok := wireFrame(body); ok {
				if len(l.pending) >= 4096 {
					return 0, fmt.Errorf("J2534 receive queue overflow")
				}
				l.pending = append(l.pending, frame)
			}
			continue
		}
		if kind != wireACK || seq != l.seq {
			continue
		}
		if len(body) < 4 {
			return 0, fmt.Errorf("truncated J2534 acknowledgement")
		}
		if status := binary.LittleEndian.Uint32(body); status != 0 {
			return 0, fmt.Errorf("J2534 operation %#02x returned status %#02x", operation, status)
		}
		if len(body) >= 8 {
			return binary.LittleEndian.Uint32(body[4:]), nil
		}
		if operation == wireConnect {
			return 0, fmt.Errorf("J2534 CONNECT acknowledgement missing channel")
		}
		return 0, nil
	}
}

func (l *j2534TCP) Send(frame Frame) error {
	data, err := packCAN(frame)
	if err != nil {
		return err
	}
	payload := make([]byte, 28)
	binary.LittleEndian.PutUint32(payload, 1)
	binary.LittleEndian.PutUint32(payload[4:], passthruCAN)
	binary.LittleEndian.PutUint32(payload[24:], uint32(len(data)))
	_, err = l.call(wireWrite, append(payload, data...), 5*time.Second)
	return err
}

func (l *j2534TCP) Receive(deadline time.Time) (Frame, error) {
	if len(l.pending) > 0 {
		frame := l.pending[0]
		l.pending[0] = Frame{}
		l.pending = l.pending[1:]
		return frame, nil
	}
	for time.Now().Before(deadline) {
		kind, _, body, err := l.readPacket(deadline)
		if err != nil {
			return Frame{}, err
		}
		if kind == wireRX {
			if frame, ok := wireFrame(body); ok {
				return frame, nil
			}
		}
	}
	return Frame{}, os.ErrDeadlineExceeded
}

func (l *j2534TCP) Close() error {
	if l.channel != 0 {
		_, _ = l.call(wireDisconnect, nil, 2*time.Second)
	}
	_, _ = l.call(wireClose, nil, 2*time.Second)
	err := l.socket.Close()
	l.lease.Close()
	return err
}
