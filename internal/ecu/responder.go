package ecu

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"
)

// The server side of the WiCAN J2534-over-TCP wire protocol (j2534tcp.go is
// the client), as the Tacoma research repository's fake_wican.py serves it to
// the WiCAN PassThru DLL: a 12-byte header (magic 4A35, version 1, type,
// sequence, channel, length, little-endian) and the PassThru message layout
// of six 32-bit words (protocol, RX status, TX flags, timestamp, extra data
// index, data size) before the data, whose first four bytes are the CAN ID.
const (
	wireStartFilter = 0x11
	wireStopFilter  = 0x12
	wireIOCTL       = 0x15
	passthruISO     = 6 // ISO 15765: the adapter assembles messages

	isoExtended   = 0x80 // TX flag and RX status: ISO 15765 extended addressing
	isoFirstFrame = 0x02 // RX status: a long reply has started
	txIndication  = 0x09 // RX status: TX_MSG_TYPE | TX_INDICATION
	maxWireBody   = 1 << 20
	deviceName    = "WiCAN J2534 1.5"
)

// ServeJ2534 accepts tools on a WiCAN-compatible J2534-over-TCP endpoint and
// connects each to the bench, concurrently (PCMflash holds one connection
// while it opens another). Raw CAN channels (protocol 5) get the ECU side of
// ISO-TP from the bench; ISO 15765 channels (protocol 6) carry messages the
// tool's DLL assembled, with extended addressing by the 0x80 TX flag. It
// returns when ctx ends, closing every connection.
func ServeJ2534(ctx context.Context, listener net.Listener, bench *VirtualBench) error {
	return serveBench(ctx, listener, bench, serveJ2534Conn)
}

// ServeSLCAN accepts tools that speak SLCAN over TCP (as a WiCAN does on
// port 3333): t frames go to the bench, which answers with t frames.
func ServeSLCAN(ctx context.Context, listener net.Listener, bench *VirtualBench) error {
	return serveBench(ctx, listener, bench, serveSLCANConn)
}

func serveBench(ctx context.Context, listener net.Listener, bench *VirtualBench, handle func(net.Conn, *BenchPort) error) error {
	var mu sync.Mutex
	var wg sync.WaitGroup
	conns := map[net.Conn]bool{}
	closing := false
	stopped := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
		case <-stopped:
		}
		listener.Close()
		mu.Lock()
		closing = true
		for c := range conns {
			c.Close()
		}
		mu.Unlock()
	}()
	defer func() {
		close(stopped)
		wg.Wait()
	}()
	for {
		conn, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			var temporary interface{ Timeout() bool }
			if errors.As(err, &temporary) && temporary.Timeout() {
				continue
			}
			return err
		}
		mu.Lock()
		if closing {
			mu.Unlock()
			conn.Close()
			return nil
		}
		conns[conn] = true
		mu.Unlock()
		port := bench.Connect()
		port.Note(fmt.Sprintf("tool connected from %s", conn.RemoteAddr()))
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := handle(conn, port)
			if err != nil && ctx.Err() == nil && !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
				port.Note("connection ended: " + err.Error())
			}
			conn.Close()
			mu.Lock()
			delete(conns, conn)
			mu.Unlock()
			port.Note("tool disconnected")
			port.Close()
		}()
	}
}

type j2534Server struct {
	port     *BenchPort
	w        *bufio.Writer
	channels map[uint16]uint32 // channel ID to protocol
	filters  uint32
	start    time.Time
}

func serveJ2534Conn(conn net.Conn, port *BenchPort) error {
	if tcp, ok := conn.(*net.TCPConn); ok {
		tcp.SetNoDelay(true)
	}
	r := bufio.NewReaderSize(conn, 64<<10)
	s := &j2534Server{port: port, w: bufio.NewWriterSize(conn, 64<<10), channels: map[uint16]uint32{}, start: time.Now()}
	header := make([]byte, 12)
	for {
		if _, err := io.ReadFull(r, header); err != nil {
			return err
		}
		if binary.LittleEndian.Uint16(header) != 0x4a35 {
			return fmt.Errorf("not the WiCAN J2534 wire protocol (header % X)", header)
		}
		kind, seq, channel := header[3], binary.LittleEndian.Uint16(header[4:]), binary.LittleEndian.Uint16(header[6:])
		length := binary.LittleEndian.Uint32(header[8:])
		if length > maxWireBody {
			return fmt.Errorf("oversized J2534 wire request (%d bytes)", length)
		}
		body := make([]byte, length)
		if _, err := io.ReadFull(r, body); err != nil {
			return err
		}
		closed := s.handle(kind, seq, channel, body)
		if err := s.w.Flush(); err != nil || closed {
			return err
		}
	}
}

func (s *j2534Server) packet(kind byte, seq, channel uint16, body []byte) {
	header := []byte{0x35, 0x4a, 1, kind}
	header = binary.LittleEndian.AppendUint16(header, seq)
	header = binary.LittleEndian.AppendUint16(header, channel)
	header = binary.LittleEndian.AppendUint32(header, uint32(len(body)))
	s.w.Write(header)
	s.w.Write(body)
}

// ack answers a request: a status (0 is STATUS_NOERROR), a result and any extra bytes.
func (s *j2534Server) ack(seq, channel uint16, status, result uint32, tail ...byte) {
	body := binary.LittleEndian.AppendUint32(nil, status)
	body = binary.LittleEndian.AppendUint32(body, result)
	s.packet(wireACK, seq, channel, append(body, tail...))
}

// rx sends a received message: data is the 4-byte CAN ID and the payload.
func (s *j2534Server) rx(channel uint16, protocol, status uint32, id uint16, payload []byte) {
	data := append(binary.BigEndian.AppendUint32(nil, uint32(id)), payload...)
	body := make([]byte, 24, 24+len(data))
	binary.LittleEndian.PutUint32(body, protocol)
	binary.LittleEndian.PutUint32(body[4:], status)
	binary.LittleEndian.PutUint32(body[12:], uint32(time.Since(s.start).Microseconds()))
	// No extra bytes follow the received CAN/ISO-TP data. J2534 represents
	// this with ExtraDataIndex == DataSize, not zero (all data marked extra).
	binary.LittleEndian.PutUint32(body[16:], uint32(len(data)))
	binary.LittleEndian.PutUint32(body[20:], uint32(len(data)))
	s.packet(wireRX, 0, channel, append(body, data...))
}

var protocolNames = map[uint32]string{5: "CAN", 6: "ISO 15765"}

// The WiCAN DLL uses channel IDs as indexes into eight receive queues. Reuse
// released IDs: monotonically increasing IDs break clients after eight opens,
// even when only one channel is active at a time.
const virtualJ2534MaxChannels = 8

// handle answers one wire request; it reports whether the tool closed the device.
func (s *j2534Server) handle(kind byte, seq, channel uint16, body []byte) bool {
	word := func(i int) uint32 {
		if len(body) < 4*(i+1) {
			return 0
		}
		return binary.LittleEndian.Uint32(body[4*i:])
	}
	switch kind {
	case wireHello:
		s.ack(seq, channel, 0, 1) // wire version 1
	case wireOpen:
		s.ack(seq, channel, 0, 1, append([]byte(deviceName), 0)...)
		s.port.Note("J2534 PassThruOpen")
	case wireClose:
		s.ack(seq, channel, 0, 0)
		s.port.Note("J2534 PassThruClose")
		return true
	case wireConnect:
		protocol := word(0)
		var id uint16
		for candidate := uint16(1); candidate <= virtualJ2534MaxChannels; candidate++ {
			if _, used := s.channels[candidate]; !used {
				id = candidate
				break
			}
		}
		if id == 0 {
			s.ack(seq, channel, 0x0c, 0) // ERR_EXCEEDED_LIMIT
			return false
		}
		s.channels[id] = protocol
		s.ack(seq, id, 0, uint32(id))
		name := protocolNames[protocol]
		if name == "" {
			name = "unknown"
		}
		s.port.Note(fmt.Sprintf("J2534 PassThruConnect protocol %d (%s), flags %#x, %d baud: channel %d", protocol, name, word(1), word(2), id))
	case wireDisconnect:
		if _, exists := s.channels[channel]; !exists {
			s.ack(seq, channel, 2, 0) // ERR_INVALID_CHANNEL_ID
			return false
		}
		delete(s.channels, channel)
		s.ack(seq, channel, 0, 0)
		s.port.Note(fmt.Sprintf("J2534 PassThruDisconnect channel %d", channel))
	case wireStartFilter:
		s.filters++
		s.ack(seq, channel, 0, s.filters)
		s.port.Note(fmt.Sprintf("J2534 PassThruStartMsgFilter channel %d: filter %d (% X)", channel, s.filters, body))
	case wireStopFilter:
		s.ack(seq, channel, 0, 0)
		s.port.Note(fmt.Sprintf("J2534 PassThruStopMsgFilter channel %d (% X)", channel, body))
	case wireIOCTL:
		s.ioctl(seq, channel, word(0), body)
	case wireWrite:
		s.write(seq, channel, body)
	default:
		s.ack(seq, channel, 1, 0) // ERR_NOT_SUPPORTED
		s.port.Note(fmt.Sprintf("unsupported J2534 wire request %#02x (% X)", kind, body))
	}
	return false
}

func (s *j2534Server) ioctl(seq, channel uint16, id uint32, body []byte) {
	switch id {
	case 2: // SET_CONFIG: after the ID, a byte count, a pair count, then (parameter, value) pairs
		var pairs []string
		if len(body) >= 12 {
			count := binary.LittleEndian.Uint32(body[8:])
			for i := 0; i < int(count) && 12+8*i+8 <= len(body); i++ {
				pairs = append(pairs, fmt.Sprintf("%#x=%d", binary.LittleEndian.Uint32(body[12+8*i:]), binary.LittleEndian.Uint32(body[16+8*i:])))
			}
		}
		s.ack(seq, channel, 0, 0)
		s.port.Note(fmt.Sprintf("J2534 SET_CONFIG channel %d %s", channel, strings.Join(pairs, " ")))
	case 3: // READ_VBATT, in millivolts
		s.ack(seq, channel, 0, 13500)
	case 1, 7, 8, 9, 10, 11, 12, 13: // GET_CONFIG, the buffer, filter and lookup-table clears
		s.ack(seq, channel, 0, 0)
	default:
		s.ack(seq, channel, 1, 0)
		s.port.Note(fmt.Sprintf("unsupported J2534 IOCTL %#x on channel %d", id, channel))
	}
}

// write takes PassThruWriteMsgs: a count, then each message. The ACK goes
// first, then the TX indications and replies, as the WiCAN sends them.
func (s *j2534Server) write(seq, channel uint16, body []byte) {
	protocol, known := s.channels[channel]
	if !known {
		s.ack(seq, channel, 2, 0) // ERR_INVALID_CHANNEL_ID
		return
	}
	type rxMessage struct {
		protocol, status uint32
		id               uint16
		payload          []byte
	}
	var out []rxMessage
	count := 0
	if len(body) >= 4 {
		count = int(binary.LittleEndian.Uint32(body))
	}
	for off, i := 4, 0; i < count && off+24 <= len(body); i++ {
		flags, size := binary.LittleEndian.Uint32(body[off+8:]), int(binary.LittleEndian.Uint32(body[off+20:]))
		off += 24
		if size > len(body)-off {
			break
		}
		data := body[off : off+size]
		off += size
		if len(data) < 4 {
			continue
		}
		raw := binary.BigEndian.Uint32(data) & 0x1fffffff
		if raw > 0x7ff {
			s.port.Note(fmt.Sprintf("29-bit CAN ID %08X ignored", raw))
			continue
		}
		id, payload := uint16(raw), data[4:]
		if protocol != passthruISO {
			if len(payload) > 8 {
				continue
			}
			s.port.Send(Frame{id, bytes.Clone(payload)})
			for {
				f, err := s.port.Receive(time.Time{})
				if err != nil {
					break
				}
				out = append(out, rxMessage{protocol, 0, f.ID, f.Data})
			}
			continue
		}
		ae, prefix, status := -1, []byte(nil), uint32(txIndication)
		if flags&isoExtended != 0 {
			if len(payload) == 0 {
				continue
			}
			ae, prefix, payload, status = int(payload[0]), payload[:1], payload[1:], txIndication|isoExtended
		}
		out = append(out, rxMessage{protocol, status, id, bytes.Clone(prefix)})
		for _, r := range s.port.Request(id, ae, payload) {
			var pre []byte
			room, status := 7, uint32(0)
			if r.AE >= 0 {
				pre, room, status = []byte{byte(r.AE)}, 6, isoExtended
			}
			if len(r.Data) > room {
				out = append(out, rxMessage{protocol, status | isoFirstFrame, r.ID, pre})
			}
			out = append(out, rxMessage{protocol, status, r.ID, append(pre, r.Data...)})
		}
	}
	s.ack(seq, channel, 0, 0)
	for _, m := range out {
		s.rx(channel, m.protocol, m.status, m.id, m.payload)
	}
}

func serveSLCANConn(conn net.Conn, port *BenchPort) error {
	r := bufio.NewReader(conn)
	w := bufio.NewWriter(conn)
	var line []byte
	for {
		c, err := r.ReadByte()
		if err != nil {
			return err
		}
		if c != '\r' && c != '\n' {
			if len(line) < 64 {
				line = append(line, c)
			}
			continue
		}
		if len(line) == 0 {
			continue
		}
		slcanCommand(w, port, line)
		line = line[:0]
		if r.Buffered() == 0 {
			if err := w.Flush(); err != nil {
				return err
			}
		}
	}
}

// slcanCommand answers one SLCAN line the way a Lawicel adapter does: z after
// a transmitted frame, \r after setup commands and \a for what it cannot parse.
func slcanCommand(w *bufio.Writer, port *BenchPort, line []byte) {
	switch line[0] {
	case 't':
		f, ok := parseFrame(line)
		if !ok {
			w.WriteString("\a")
			return
		}
		port.Send(f)
		w.WriteString("z\r")
		for {
			f, err := port.Receive(time.Time{})
			if err != nil {
				return
			}
			fmt.Fprintf(w, "t%03X%d%s\r", f.ID, len(f.Data), strings.ToUpper(fmt.Sprintf("%x", f.Data)))
		}
	case 'T':
		w.WriteString("Z\r")
		port.Note("29-bit SLCAN frame ignored: " + string(line))
	case 'r':
		w.WriteString("z\r")
	case 'R':
		w.WriteString("Z\r")
	case 'V':
		w.WriteString("V1013\r")
	case 'N':
		w.WriteString("NYFVE\r")
	case 'F':
		w.WriteString("F00\r")
	case 'S', 's', 'O', 'L', 'C', 'Z', 'M', 'm', 'X', 'W', 'Q', 'A', 'E':
		w.WriteString("\r")
		port.Note("SLCAN " + string(line))
	default:
		w.WriteString("\a")
	}
}
