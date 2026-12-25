package ecu

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"time"
)

// PresenceRoute is a physical, classic-CAN diagnostic route. Extended addressing
// uses the same address byte in the request and response. Functional probing is
// deliberately separate: a functional response cannot identify this route.
type PresenceRoute struct {
	RequestID, ResponseID uint16
	AddressExtension      *byte
}

// TesterPresent checks communication without entering another session, querying
// security access, running routines, or writing data. The reviewed Techstream
// initialization paths use 3E (P4) or 3E 00 (P5). Only a single request is sent.
// The caller's deadline bounds pending replies as well as silence.
func TesterPresent(ctx context.Context, link Link, route PresenceRoute, subfunction bool) ([]byte, error) {
	if route.RequestID == 0 || route.RequestID > 0x7ff || route.RequestID&8 != 0 || route.ResponseID != route.RequestID|8 {
		return nil, errors.New("invalid physical presence route")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Bound the complete exchange separately from the receive window. A
	// successful adapter write must not consume the reply's one-second budget.
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	request := []byte{0x3e}
	if subfunction {
		request = append(request, 0)
	}
	var adapter adapterISOTP
	if route.AddressExtension == nil {
		adapter = adapterFor(link, route.RequestID, route.ResponseID)
	}
	if adapter != nil {
		if err := adapter.sendPDU(ctx, route.RequestID, route.ResponseID, request, min(time.Second, time.Until(deadline))); err != nil {
			return nil, err // Delivery is uncertain: never retry through raw CAN.
		}
	} else {
		frame := bytes.Repeat([]byte{0}, 8)
		pci := 0
		if route.AddressExtension != nil {
			frame[0], pci = *route.AddressExtension, 1
		}
		frame[pci] = byte(len(request))
		copy(frame[pci+1:], request)
		if err := link.Send(Frame{route.RequestID, frame}); err != nil {
			return nil, err
		}
	}
	ctx, stopReceive := context.WithTimeout(ctx, time.Second)
	defer stopReceive()
	deadline, _ = ctx.Deadline()
	var pending []byte
	for {
		if err := ctx.Err(); err != nil {
			if errors.Is(err, context.DeadlineExceeded) && pending != nil {
				return pending, nil
			}
			return nil, err
		}
		slice := time.Now().Add(50 * time.Millisecond)
		if slice.After(deadline) {
			slice = deadline
		}
		var reply []byte
		var err error
		if adapter != nil {
			reply, err = adapter.receivePDU(ctx, route.RequestID, route.ResponseID, slice)
			if err == nil && (len(reply) == 0 || len(reply) > 7) {
				return nil, errors.New("invalid TesterPresent reply length")
			}
		} else {
			var frame Frame
			frame, err = link.Receive(slice)
			if err == nil {
				if frame.ID != route.ResponseID {
					continue
				}
				data := frame.Data
				if route.AddressExtension != nil {
					if len(data) == 0 || data[0] != *route.AddressExtension {
						continue
					}
					data = data[1:]
				}
				limit := 7
				if route.AddressExtension != nil {
					limit = 6
				}
				if len(data) < 2 || len(data) > limit+1 || data[0] == 0 || int(data[0]) > limit || int(data[0])+1 > len(data) {
					return nil, fmt.Errorf("invalid presence single frame on %03X", frame.ID)
				}
				reply = bytes.Clone(data[1 : 1+int(data[0])])
			}
		}
		if err != nil {
			if !errors.Is(err, os.ErrDeadlineExceeded) && !errors.Is(err, context.DeadlineExceeded) {
				return nil, err
			}
			// Some virtual/queued transports report an empty queue immediately.
			// Avoid spinning while retaining prompt cancellation.
			timer := time.NewTimer(max(0, time.Until(slice)))
			select {
			case <-ctx.Done():
				timer.Stop()
			case <-timer.C:
			}
			continue
		}
		if len(reply) == 3 && reply[0] == 0x7f && reply[1] == 0x3e && reply[2] == 0x78 {
			pending = bytes.Clone(reply)
			continue
		}
		if len(reply) > 0 && (reply[0] == 0x7e || len(reply) >= 2 && reply[0] == 0x7f && reply[1] == 0x3e) {
			return bytes.Clone(reply), nil
		}
		// Other services on the same route do not answer this probe.
	}
}
