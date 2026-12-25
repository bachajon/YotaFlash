package ecu

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"testing"
)

func TestJ2534ChannelReuseAndCapacity(t *testing.T) {
	b, err := NewVirtualBench(BenchConfig{Engine: make([]byte, 0x200000), Identity: DemoIdentity})
	if err != nil {
		t.Fatal(err)
	}
	p := b.Connect()
	defer p.Close()
	var output bytes.Buffer
	s := j2534Server{port: p, w: bufio.NewWriter(&output), channels: map[uint16]uint32{}}
	call := func(kind byte, channel uint16, body []byte) (uint32, uint32) {
		t.Helper()
		output.Reset()
		s.handle(kind, 1, channel, body)
		if err := s.w.Flush(); err != nil {
			t.Fatal(err)
		}
		frame := output.Bytes()
		if len(frame) != 20 || frame[3] != wireACK {
			t.Fatalf("unexpected response %X", frame)
		}
		return binary.LittleEndian.Uint32(frame[12:]), binary.LittleEndian.Uint32(frame[16:])
	}
	connect := make([]byte, 12)
	binary.LittleEndian.PutUint32(connect, passthruISO)
	binary.LittleEndian.PutUint32(connect[8:], 500000)
	for i := 0; i < 100; i++ {
		status, id := call(wireConnect, 0, connect)
		if status != 0 || id != 1 {
			t.Fatalf("cycle %d: status %X, id %d", i, status, id)
		}
		if status, _ := call(wireDisconnect, uint16(id), nil); status != 0 {
			t.Fatalf("disconnect %X", status)
		}
	}
	for id := uint32(1); id <= virtualJ2534MaxChannels; id++ {
		if status, got := call(wireConnect, 0, connect); status != 0 || got != id {
			t.Fatalf("open %d: %X/%d", id, status, got)
		}
	}
	if status, id := call(wireConnect, 0, connect); status != 0x0c || id != 0 {
		t.Fatalf("capacity %X/%d", status, id)
	}
	if status, _ := call(wireDisconnect, 4, nil); status != 0 {
		t.Fatal(status)
	}
	if status, id := call(wireConnect, 0, connect); status != 0 || id != 4 {
		t.Fatalf("hole reuse %X/%d", status, id)
	}
	if status, _ := call(wireDisconnect, 9, nil); status != 2 {
		t.Fatalf("invalid disconnect %X", status)
	}
	if status, _ := call(wireWrite, 9, nil); status != 2 {
		t.Fatalf("invalid write %X", status)
	}
}
