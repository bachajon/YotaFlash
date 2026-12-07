package ecu

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"
)

// serveBenchFor starts a server on loopback and stops it when the test ends.
func serveBenchFor(t *testing.T, serve func(context.Context, net.Listener, *VirtualBench) error, b *VirtualBench) string {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serve(ctx, listener, b) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("server: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("server did not stop")
		}
	})
	return listener.Addr().String()
}

// identifyAndRead is what YotaFlash's Read IDs and Read ECU do, cut to a range.
func identifyAndRead(t *testing.T, link Link, image []byte) {
	t.Helper()
	ctx := context.Background()
	if r, err := Request(ctx, link, []byte{0x22, 0xf1, 0x90}); err != nil || string(r[3:]) != DemoIdentity.VIN {
		t.Fatalf("VIN % X, %v", r, err)
	}
	if r, err := Request(ctx, link, []byte{0x22, 0xf1, 0x81}); err != nil || !bytes.Contains(r, []byte("8966304B8200")) {
		t.Fatalf("F181 % X, %v", r, err)
	}
	if size, err := DetectFlashSize(ctx, link); err != nil || size != len(image) {
		t.Fatalf("flash size %#x, %v", size, err)
	}
	got, err := Dump(ctx, link, 0x1000, 0x1000+0x800, nil)
	if err != nil || !bytes.Equal(got, image[0x1000:0x1800]) {
		t.Fatalf("range read: %v", err)
	}
}

// YotaFlash's own J2534-over-TCP client identifies and reads through the
// listener on a raw CAN channel, and reaches the gateway with extended addressing.
func TestIntegrationListenerJ2534Loopback(t *testing.T) {
	image := engineFixture(t, "89663-04B82-", true)
	b, log := newBench(t, BenchConfig{Engine: image, Identity: DemoIdentity, Gateway: true, Write: true})
	addr := serveBenchFor(t, ServeJ2534, b)
	link, err := Open("j2534://" + addr)
	if err != nil {
		t.Fatal(err)
	}
	identifyAndRead(t, link, image)
	bus := programmingBus{ctx: context.Background(), link: link, fast: true}
	if err := bus.prepareGateway(); err != nil {
		t.Fatal(err)
	}
	if err := link.Close(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return b.Status().Connections == 0 })
	log.has(t, "tool connected from 127.0.0.1", "J2534 PassThruConnect protocol 5 (CAN), flags 0x0, 500000 baud: channel 1",
		"gateway authenticated and in programming mode", "ReadMemoryByAddress 0x001000, 250 bytes", "tool disconnected")
	if !b.Status().GatewayOpen {
		t.Fatal("the gateway did not unlock")
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); !ok(); {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// wireClient speaks the WiCAN wire protocol directly, for the ISO 15765
// channel a commercial tool's PassThru DLL opens.
type wireClient struct {
	t    *testing.T
	conn net.Conn
	seq  uint16
}

func (c *wireClient) send(kind byte, channel uint16, body []byte) {
	c.seq++
	h := []byte{0x35, 0x4a, 1, kind}
	h = binary.LittleEndian.AppendUint16(h, c.seq)
	h = binary.LittleEndian.AppendUint16(h, channel)
	h = binary.LittleEndian.AppendUint32(h, uint32(len(body)))
	if _, err := c.conn.Write(append(h, body...)); err != nil {
		c.t.Fatal(err)
	}
}

func (c *wireClient) read() (byte, []byte) {
	c.conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	h := make([]byte, 12)
	if _, err := io.ReadFull(c.conn, h); err != nil {
		c.t.Fatal(err)
	}
	body := make([]byte, binary.LittleEndian.Uint32(h[8:]))
	if _, err := io.ReadFull(c.conn, body); err != nil {
		c.t.Fatal(err)
	}
	return h[3], body
}

// rxs returns the RX messages after the ACK, as (status, data).
func (c *wireClient) write(channel uint16, flags uint32, data []byte, expect int) [][2][]byte {
	body := binary.LittleEndian.AppendUint32(nil, 1)
	msg := make([]byte, 24)
	binary.LittleEndian.PutUint32(msg, passthruISO)
	binary.LittleEndian.PutUint32(msg[8:], flags)
	binary.LittleEndian.PutUint32(msg[20:], uint32(len(data)))
	c.send(wireWrite, channel, append(append(body, msg...), data...))
	if kind, ack := c.read(); kind != wireACK || binary.LittleEndian.Uint32(ack) != 0 {
		c.t.Fatalf("write ACK %02X % X", kind, ack)
	}
	var out [][2][]byte
	for range expect {
		kind, rx := c.read()
		if kind != wireRX || binary.LittleEndian.Uint32(rx) != passthruISO {
			c.t.Fatalf("RX %02X % X", kind, rx)
		}
		if extra, size := binary.LittleEndian.Uint32(rx[16:]), binary.LittleEndian.Uint32(rx[20:]); extra != size || int(size) != len(rx)-24 {
			c.t.Fatalf("RX without extra data: ExtraDataIndex=%d, DataSize=%d, actual=%d", extra, size, len(rx)-24)
		}
		out = append(out, [2][]byte{binary.LittleEndian.AppendUint32(nil, binary.LittleEndian.Uint32(rx[4:])), rx[24:]})
	}
	return out
}

// On an ISO 15765 channel the DLL sends assembled messages; extended
// addressing rides in TX flag 0x80 with the address byte first, and each
// write gets a TX indication before the replies, as from the WiCAN.
func TestIntegrationListenerJ2534ISO15765(t *testing.T) {
	b, log := newBench(t, BenchConfig{Engine: engineFixture(t, "89663-04B82-", false), Identity: DemoIdentity, Gateway: true, Write: true})
	conn, err := net.Dial("tcp4", serveBenchFor(t, ServeJ2534, b))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	c := &wireClient{t: t, conn: conn}
	for _, kind := range []byte{wireHello, wireOpen} {
		c.send(kind, 0, nil)
		if got, _ := c.read(); got != wireACK {
			t.Fatalf("ACK %02X", got)
		}
	}
	connect := make([]byte, 12)
	binary.LittleEndian.PutUint32(connect, passthruISO)
	binary.LittleEndian.PutUint32(connect[8:], 500000)
	c.send(wireConnect, 0, connect)
	_, ack := c.read()
	channel := uint16(binary.LittleEndian.Uint32(ack[4:]))
	set := []byte{2, 0, 0, 0, 12, 0, 0, 0, 1, 0, 0, 0, 0x1e, 0, 0, 0, 1, 0, 0, 0} // SET_CONFIG ISO15765_BS = 1
	c.send(wireIOCTL, channel, set)
	if _, ack = c.read(); binary.LittleEndian.Uint32(ack) != 0 {
		t.Fatalf("SET_CONFIG % X", ack)
	}

	got := c.write(channel, 0xc0, []byte{0, 0, 7, 0x50, 0x5f, 0x3e}, 2)
	if !bytes.Equal(got[0][0], []byte{0x89, 0, 0, 0}) || !bytes.Equal(got[0][1], []byte{0, 0, 7, 0x50, 0x5f}) ||
		!bytes.Equal(got[1][0], []byte{0x80, 0, 0, 0}) || !bytes.Equal(got[1][1], []byte{0, 0, 7, 0x58, 0x5f, 0x7e}) {
		t.Fatalf("extended exchange %X", got)
	}
	got = c.write(channel, 0x40, []byte{0, 0, 7, 0, 0x22, 0xf1, 0x90}, 3)
	if !bytes.Equal(got[0][0], []byte{9, 0, 0, 0}) || !bytes.Equal(got[1][0], []byte{2, 0, 0, 0}) ||
		!bytes.Equal(got[2][1], append([]byte{0, 0, 7, 8, 0x62, 0xf1, 0x90}, DemoIdentity.VIN...)) {
		t.Fatalf("VIN exchange %X", got)
	}
	c.send(wireClose, 0, nil)
	c.read()
	log.has(t, "J2534 PassThruConnect protocol 6 (ISO 15765)", "J2534 SET_CONFIG channel 1 0x1e=1")
}

// These are the complete F181 responses in the real 04B31/04070 capture.
// CUW receives a count and a 16-byte zero-padded slot, not a C string.
func TestIntegrationListenerCUWCalibrationIDs(t *testing.T) {
	b, _ := newBench(t, BenchConfig{
		Engine:   engineFixture(t, "89663-04B31-", true),
		Identity: VirtualIdentity{TCM: true, Gearbox: tcmFixture("89665-04070-A")},
	})
	conn, err := net.Dial("tcp4", serveBenchFor(t, ServeJ2534, b))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	c := &wireClient{t: t, conn: conn}
	connect := make([]byte, 12)
	binary.LittleEndian.PutUint32(connect, passthruISO)
	binary.LittleEndian.PutUint32(connect[8:], 500000)
	c.send(wireConnect, 0, connect)
	_, ack := c.read()
	channel := uint16(binary.LittleEndian.Uint32(ack[4:]))
	for _, tc := range []struct{ request, response string }{
		{"0000070122F181", "0000070962F1810138393636353034303730303000000000"},
		{"0000070022F181", "0000070862F1810138393636333034423331303000000000"},
	} {
		got := c.write(channel, 0x40, unhex(tc.request), 3)
		if !bytes.Equal(got[0][0], []byte{9, 0, 0, 0}) || !bytes.Equal(got[1][0], []byte{2, 0, 0, 0}) ||
			!bytes.Equal(got[2][0], []byte{0, 0, 0, 0}) || !bytes.Equal(got[2][1], unhex(tc.response)) {
			t.Fatalf("F181 %s: %X", tc.request, got)
		}
	}
}

// CUW acknowledges the loader identity with 3C and then asks for memory
// information. The real ECU does not ACK that ACK. A spurious 3C left in
// the receive queue can be mistaken for the following memory-map payload.
func TestIntegrationListenerCUWLoaderIdentityACK(t *testing.T) {
	image := tcmFixture("89665-04070-A")
	b, _ := newBench(t, BenchConfig{Engine: engineFixture(t, "89663-04B31-", true),
		Identity: VirtualIdentity{TCM: true, Gearbox: image}, Write: true})
	p := b.Connect()
	defer p.Close()
	for _, req := range [][]byte{{0x10, 2}, {0x27, 1}, {0x27, 2, 0x22, 0xde, 0xd5, 0x6b}} {
		p.Request(0x701, -1, req)
	}
	for range 3 {
		p.Request(0x720, -1, []byte{0xa0, 0x27})
	}
	p.Request(0x701, -1, []byte{0x31, 1, 0x10, 3})
	if b.Status().Cores[1].Loader != "running" {
		t.Fatal("TCM loader did not start")
	}
	conn, err := net.Dial("tcp4", serveBenchFor(t, ServeJ2534, b))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	c := &wireClient{t: t, conn: conn}
	connect := make([]byte, 12)
	binary.LittleEndian.PutUint32(connect, passthruISO)
	binary.LittleEndian.PutUint32(connect[8:], 500000)
	c.send(wireConnect, 0, connect)
	_, ack := c.read()
	channel := uint16(binary.LittleEndian.Uint32(ack[4:]))
	for _, setup := range []string{"00", "00", "200703000400", "0100"} {
		c.write(channel, 0x40, append(unhex("00000003"), unhex(setup)...), 1)
	}
	got := c.write(channel, 0x40, append(unhex("00000003"), image[0x1004:0x1008]...), 4)
	if !bytes.Equal(got[1][1], unhex("000000043C")) || !bytes.Equal(got[3][1], append(unhex("00000004"), image[0x100c:0x101c]...)) {
		t.Fatalf("login reply %X", got)
	}
	got = c.write(channel, 0x40, unhex("000000033C"), 1)
	if !bytes.Equal(got[0][0], []byte{9, 0, 0, 0}) {
		t.Fatalf("expected only TX indication for identity ACK, got %X", got)
	}
	// c.write expects its wire ACK first; any unsolicited identity ACK from
	// the previous call fails here instead of being silently drained.
	got = c.write(channel, 0x40, unhex("0000000376"), 5)
	if !bytes.Equal(got[1][1], unhex("000000043C")) ||
		!bytes.Equal(got[3][1], unhex("0000000400000013FFFF049E01")) ||
		!bytes.Equal(got[4][1], unhex("000000043C")) {
		t.Fatalf("memory-info sequence %X", got)
	}
}

// YotaFlash's own SLCAN client identifies and reads through the listener.
func TestIntegrationListenerSLCANLoopback(t *testing.T) {
	image := engineFixture(t, "89663-04B82-", true)
	b, log := newBench(t, BenchConfig{Engine: image, Identity: DemoIdentity, Write: true})
	link, err := Open("tcp://" + serveBenchFor(t, ServeSLCAN, b))
	if err != nil {
		t.Fatal(err)
	}
	defer link.Close()
	identifyAndRead(t, link, image)
	log.has(t, `708 ReadDataByIdentifier F190 = "3TMCZ5AN6LM000001"`, "DiagnosticSessionControl 03 positive (extended session)")
}
