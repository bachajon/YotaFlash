// Command gen4bench observes Gen4 ECU discovery by a diagnostic client on an isolated CAN bus.
// The session timing comes from an accepted surrogate response. No Gen4
// hardware response or firmware image is assumed.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"time"

	"github.com/bachajon/YotaFlash/internal/ecu"
)

type simulator struct{ programming bool }

func (s *simulator) receive(f ecu.Frame) ([]byte, string) {
	if f.ID != 0x700 && f.ID != 0x777 {
		return nil, ""
	}
	d := f.Data
	if len(d) < 2 || len(d) > 8 || d[0] == 0 || d[0] > 7 || int(d[0]) >= len(d) {
		return nil, "outside single-frame model"
	}
	q := d[1 : 1+int(d[0])]
	if f.ID == 0x777 {
		if len(q) == 2 && q[0] == 0x3e && q[1] == 0x80 {
			return nil, "functional TesterPresent; response suppressed"
		}
		return nil, "unmodeled functional request"
	}
	switch q[0] {
	case 0x10:
		if len(q) != 2 {
			return []byte{0x7f, 0x10, 0x13}, "invalid session request length"
		}
		if q[1] != 1 && q[1] != 2 {
			return nil, "unmodeled session"
		}
		s.programming = q[1] == 2
		return []byte{0x50, q[1], 0x00, 0x32, 0x01, 0xf4}, "surrogate session timing"
	case 0x27:
		if len(q) == 2 && q[1] == 1 && s.programming {
			return []byte{0x7f, 0x27, 0x22}, "synthetic conditionsNotCorrect; security remains locked"
		}
	}
	return nil, "unmodeled physical request"
}

func serve(ctx context.Context, link ecu.Link) error {
	var model simulator
	log.Print("READY Gen4 discovery fixture; synthetic responses labeled; waiting for tester")
	for ctx.Err() == nil {
		f, err := link.Receive(time.Now().Add(250 * time.Millisecond))
		if errors.Is(err, os.ErrDeadlineExceeded) {
			continue
		}
		if err != nil {
			return err
		}
		log.Printf("RX %03X#%X", f.ID, f.Data)
		reply, note := model.receive(f)
		if note != "" {
			log.Print("MODEL ", note)
		}
		if reply == nil {
			continue
		}
		frame := ecu.Frame{ID: 0x708, Data: make([]byte, 8)}
		frame.Data[0] = byte(len(reply))
		copy(frame.Data[1:], reply)
		if err := link.Send(frame); err != nil {
			return fmt.Errorf("sending reply: %w", err)
		}
		log.Printf("TX %03X#%X", frame.ID, frame.Data)
	}
	return nil
}
func run() error {
	address := flag.String("transport", "", "isolated bench CAN transport")
	flag.Parse()
	if *address == "" {
		return errors.New("supply -transport")
	}
	link, err := ecu.Open(*address)
	if err != nil {
		return err
	}
	defer link.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return serve(ctx, link)
}
func main() {
	log.SetFlags(log.Ldate | log.Ltime | log.Lmicroseconds)
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
