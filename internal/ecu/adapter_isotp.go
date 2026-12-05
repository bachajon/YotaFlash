package ecu

import (
	"bytes"
	"context"
	"time"
)

// adapterISOTP carries complete payloads, without PCI bytes. The adapter owns
// segmentation, flow control and STmin. Raw CAN remains available for gateway
// traffic and the application-broadcast guard. Link operations are sequential.
type adapterISOTP interface {
	supportsPDU(tx, rx uint16) bool
	sendPDU(context.Context, uint16, uint16, []byte, time.Duration) error
	receivePDU(context.Context, uint16, uint16, time.Time) ([]byte, error)
}

// PDU observers let logging wrappers retain complete messages when raw-frame
// Send/Receive are bypassed by an adapter. Payloads are copies, without PCI.
type pduObserver interface {
	ObservePDU(tx bool, id uint16, payload []byte)
}
type observedAdapter struct {
	adapterISOTP
	observers []pduObserver
}

func (a observedAdapter) sendPDU(ctx context.Context, tx, rx uint16, p []byte, d time.Duration) error {
	err := a.adapterISOTP.sendPDU(ctx, tx, rx, p, d)
	if err == nil {
		for _, o := range a.observers {
			o.ObservePDU(true, tx, bytes.Clone(p))
		}
	}
	return err
}
func (a observedAdapter) receivePDU(ctx context.Context, tx, rx uint16, d time.Time) ([]byte, error) {
	p, err := a.adapterISOTP.receivePDU(ctx, tx, rx, d)
	if err == nil {
		for _, o := range a.observers {
			o.ObservePDU(false, rx, bytes.Clone(p))
		}
	}
	return p, err
}

func adapterFor(link Link, tx, rx uint16) adapterISOTP {
	var observers []pduObserver
	for {
		if o, ok := link.(pduObserver); ok {
			observers = append(observers, o)
		}
		if a, ok := link.(adapterISOTP); ok && a.supportsPDU(tx, rx) {
			if len(observers) > 0 {
				return observedAdapter{a, observers}
			}
			return a
		}
		w, ok := link.(interface{ Unwrap() Link })
		if !ok {
			return nil
		}
		link = w.Unwrap()
	}
}

// These are normal-addressed physical Toyota pairs. Functional OBD and the
// extended-address gateway retain their existing raw-CAN handling.
func nativePair(tx, rx uint16) bool {
	return (tx == 1 && rx == 2) || (tx == 3 && rx == 4) ||
		(tx == 0x700 && rx == 0x708) || (tx == 0x701 && rx == 0x709)
}
