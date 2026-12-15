package ecu

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"testing"
	"time"
)

func TestIntegrationWiCANWireTransport(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	result := make(chan error, 1)
	go func() { result <- serveWireFixture(listener) }()
	link, err := Open("j2534://" + listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if link != nil {
			link.Close()
		}
	}()
	if err := link.Send(Frame{0x700, []byte{2, 0x10, 3}}); err != nil {
		t.Fatal(err)
	}
	reply, err := link.Receive(time.Now().Add(time.Second))
	if err != nil || reply.ID != 0x708 || !bytes.Equal(reply.Data, []byte{2, 0x50, 3}) {
		t.Fatalf("wire reply %+v, %v", reply, err)
	}
	if err := link.Close(); err != nil {
		t.Fatal(err)
	}
	link = nil
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("wire fixture did not finish")
	}
}

func serveWireFixture(listener net.Listener) error {
	socket, err := listener.Accept()
	if err != nil {
		return err
	}
	defer socket.Close()
	if err := socket.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}
	for i, kind := range []byte{1, 2, 4, 0x10, 5, 3} {
		var header [12]byte
		if _, err := io.ReadFull(socket, header[:]); err != nil {
			return err
		}
		channel := uint16(0)
		if kind == 0x10 || kind == 5 {
			channel = 42
		}
		if !bytes.Equal(header[:4], []byte{0x35, 0x4a, 1, kind}) ||
			binary.LittleEndian.Uint16(header[4:6]) != uint16(i+1) ||
			binary.LittleEndian.Uint16(header[6:8]) != channel {
			return fmt.Errorf("invalid wire request header % X", header)
		}
		size := binary.LittleEndian.Uint32(header[8:])
		if size > 64 {
			return fmt.Errorf("oversized request in wire test")
		}
		body := make([]byte, size)
		if _, err := io.ReadFull(socket, body); err != nil {
			return err
		}
		ack := make([]byte, 4)
		switch kind {
		case 4:
			if !bytes.Equal(body, []byte{5, 0, 0, 0, 0, 0, 0, 0, 0x20, 0xa1, 7, 0}) {
				return fmt.Errorf("wrong CAN connect payload % X", body)
			}
			ack = binary.LittleEndian.AppendUint32(ack, 42)
		case 0x10:
			if len(body) != 35 || binary.LittleEndian.Uint32(body) != 1 || binary.LittleEndian.Uint32(body[4:]) != 5 ||
				binary.LittleEndian.Uint32(body[24:]) != 7 || !bytes.Equal(body[28:], []byte{0, 0, 7, 0, 2, 0x10, 3}) {
				return fmt.Errorf("wrong CAN write payload % X", body)
			}
			// An unsolicited receive message can arrive before the ACK, as can a TX echo.
			for _, status := range []byte{8, 0} {
				rx := make([]byte, 24)
				rx[0], rx[4], rx[20] = 5, status, 7
				rx = append(rx, 0, 0, 7, 8, 2, 0x50, 3)
				if err := writeWireFixture(socket, 0x81, 0, rx); err != nil {
					return err
				}
			}
		default:
			if len(body) != 0 {
				return fmt.Errorf("unexpected wire payload for %x", kind)
			}
		}
		if err := writeWireFixture(socket, 0x80, byte(i+1), ack); err != nil {
			return err
		}
	}
	return nil
}

func writeWireFixture(socket net.Conn, kind, seq byte, body []byte) error {
	_, err := socket.Write([]byte{0x35, 0x4a, 1, kind, seq, 0})
	if err != nil {
		return err
	}
	_, err = socket.Write(append([]byte{0, 0, byte(len(body)), 0, 0, 0}, body...))
	return err
}
