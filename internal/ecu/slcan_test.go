package ecu

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"testing"
	"time"
)

func TestIntegrationTCPReadWithVirtualECU(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	image := VirtualImage(8193)
	serverErr := make(chan error, 1)
	go func() {
		socket, err := listener.Accept()
		if err != nil {
			serverErr <- err
			return
		}
		defer socket.Close()
		socket.SetDeadline(time.Now().Add(5 * time.Second))
		virtual := NewVirtual(image)
		reader := bufio.NewReader(socket)
		for {
			line, err := reader.ReadBytes('\r')
			if err == io.EOF {
				serverErr <- nil
				return
			}
			if err != nil {
				serverErr <- err
				return
			}
			frame, ok := parseFrame(bytes.TrimSuffix(line, []byte{'\r'}))
			if !ok {
				serverErr <- fmt.Errorf("bad client frame %q", line)
				return
			}
			if err := virtual.Send(frame); err != nil {
				serverErr <- err
				return
			}
			if _, err := io.WriteString(socket, "z\rT00000708100\rt123100\r"); err != nil {
				serverErr <- err
				return
			}
			for len(virtual.queue) > 0 {
				frame, _ := virtual.Receive(time.Time{})
				encoded := fmt.Sprintf("t%03X%d%X\r", frame.ID, len(frame.Data), frame.Data)
				for _, fragment := range []string{encoded[:4], encoded[4:]} {
					if _, err := io.WriteString(socket, fragment); err != nil {
						serverErr <- err
						return
					}
				}
			}
		}
	}()
	link, err := Open("tcp://" + listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer link.Close()
	got, err := Dump(context.Background(), link, 0, len(image), nil)
	if err != nil || !bytes.Equal(got, image) {
		t.Fatalf("TCP dump length=%d error=%v", len(got), err)
	}
	if err := link.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-serverErr:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("server did not exit after client closed")
	}
}
