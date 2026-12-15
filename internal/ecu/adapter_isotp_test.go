package ecu

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

// Emulates adapter segmentation at the Link boundary, connected to the full
// virtual ECM. The application's only native transmissions are whole PDUs.
type virtualISOAdapter struct {
	Link
	pdus, largest int
	fail          error
}

func (a *virtualISOAdapter) Unwrap() Link                   { return a.Link }
func (a *virtualISOAdapter) supportsPDU(tx, rx uint16) bool { return nativePair(tx, rx) }
func (a *virtualISOAdapter) Send(f Frame) error {
	for _, pair := range [][2]uint16{{1, 2}, {3, 4}, {0x700, 0x708}, {0x701, 0x709}} {
		if f.ID == pair[0] {
			return errors.New("application sent raw PCI on adapter-owned pair")
		}
	}
	return a.Link.Send(f)
}
func (a *virtualISOAdapter) sendPDU(ctx context.Context, tx, rx uint16, p []byte, timeout time.Duration) error {
	if a.fail != nil {
		return a.fail
	}
	a.pdus++
	a.largest = max(a.largest, len(p))
	return (programmingBus{ctx: ctx, link: a.Link, fast: true}).sendPDU(tx, rx, p, timeout)
}
func (a *virtualISOAdapter) receivePDU(ctx context.Context, tx, rx uint16, d time.Time) ([]byte, error) {
	return (programmingBus{ctx: ctx, link: a.Link, fast: true}).receivePDU(tx, rx, d)
}

func TestAdapterISOFullTCMVerifyAndRead(t *testing.T) {
	target := tcmTarget(t, "89665-04014-")
	v := tcmBench(t, target, target)
	before := bytes.Clone(v.Engine())
	a := &virtualISOAdapter{Link: v}
	got, err := DumpModule(context.Background(), a, Transmission, 0, 8192, 250, nil)
	if err != nil || !bytes.Equal(got, target[:8192]) {
		t.Fatalf("native read: %v", err)
	}
	report, err := MeasureThroughput(context.Background(), a, Transmission, ThroughputSource{Data: target}, []time.Duration{time.Millisecond, 5 * time.Millisecond}, 8, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Passes) != 1 {
		t.Fatalf("ineffective host gap sweep repeated: %+v", report.Passes)
	}
	p := report.Passes[0]
	if !p.AdapterISO || p.Frames != 0 || p.PDUs == 0 || p.First != 0 || p.Last != 319 || p.Gap != 0 || a.largest != 1024 {
		t.Fatalf("incorrect native accounting: %+v max %d", p, a.largest)
	}
	if !bytes.Equal(v.Engine(), before) || !bytes.Equal(v.Gearbox(), target) {
		t.Fatal("verify changed flash")
	}
}

func TestAdapterISOProgramAndRecover(t *testing.T) {
	original, target := writeFixture(t, false), writeFixture(t, true)
	for _, interrupt := range []bool{false, true} {
		v, err := NewVirtualProgram(original, target)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "recovery.json")
		a := &virtualISOAdapter{Link: v}
		if interrupt {
			a.Link = &failingWriteLink{VirtualProgram: v}
			err = ProgramBIN(context.Background(), a, "virtual", path, target, false, approve, nil, nil)
			if !errors.Is(err, errCable) || !v.blank {
				t.Fatalf("interruption: %v", err)
			}
			v.PowerCycle()
			a.Link = v
		}
		if err = ProgramBIN(context.Background(), a, "virtual", path, target, interrupt, approve, nil, nil); err != nil {
			t.Fatal(err)
		}
		assertProgrammed(t, v, path, target)
		if a.largest != 1024 {
			t.Fatal("writer didn't submit full chunks")
		}
	}
}

func TestAdapterISODoesNotFallbackAfterFailure(t *testing.T) {
	raw := &scripted{t: t}
	want := errors.New("adapter delivery uncertain")
	a := &virtualISOAdapter{Link: raw, fail: want}
	b := programmingBus{ctx: context.Background(), link: a}
	if err := b.sendPDU(1, 2, make([]byte, 1024), time.Second); !errors.Is(err, want) {
		t.Fatal(err)
	}
	if raw.sent != 0 {
		t.Fatal("failed PDU retried as raw frames")
	}
	if adapterFor(a, 0x750, 0x758) != nil || adapterFor(a, 0x7df, 0x7e8) != nil {
		t.Fatal("incorrectly claimed extended/functional addressing")
	}
}

type observingLink struct {
	Link
	messages []Frame
}

func (l *observingLink) Unwrap() Link { return l.Link }
func (l *observingLink) ObservePDU(tx bool, id uint16, p []byte) {
	l.messages = append(l.messages, Frame{id, p})
}
func TestAdapterISOObserverRetainsCompleteMessages(t *testing.T) {
	target := writeFixture(t, true)
	v, err := NewVirtualProgram(target, target)
	if err != nil {
		t.Fatal(err)
	}
	tap := &observingLink{Link: &virtualISOAdapter{Link: v}}
	got, err := Request(context.Background(), tap, []byte{0x22, 0xf1, 0x81})
	if err != nil {
		t.Fatal(err)
	}
	if len(tap.messages) != 2 || tap.messages[0].ID != 0x700 || tap.messages[1].ID != 0x708 || !bytes.Equal(tap.messages[0].Data, []byte{0x22, 0xf1, 0x81}) || !bytes.Equal(tap.messages[1].Data, got) {
		t.Fatalf("lost/altered log: %+v", tap.messages)
	}
	got[0] = 0
	if tap.messages[1].Data[0] != 0x62 {
		t.Fatal("log aliases response")
	}
}
