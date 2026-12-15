package ecu

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

const spareTestVIN = "3TMCZ5ANXHM000042"

func TestVINValidation(t *testing.T) {
	for _, bad := range []string{"", "1", strings.Repeat("0", 17), "3TMCZ5AN0HM000042", "3TMCZ5ANIHM000042", strings.ToLower(spareTestVIN)} {
		if err := ValidateVINChange(DemoIdentity.VIN, bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	if err := ValidateVINChange("", spareTestVIN); err != nil {
		t.Fatal(err)
	}
	if err := ValidateVINChange(spareTestVIN, spareTestVIN); err == nil {
		t.Fatal("same VIN accepted")
	}
}

// Intercept assembled responses at the CAN boundary while the engine still
// applies each request. This lets us model an acknowledgement lost after commit.
type vinTestLink struct {
	*Virtual
	starts, clears, polls int
	fault                 string
}

func (l *vinTestLink) Send(f Frame) error {
	if f.ID == toyota.tx && bytes.HasPrefix(f.Data, []byte{0x10, 21, 0x31, 1}) {
		l.starts++
	}
	if f.ID == obd.tx && bytes.HasPrefix(f.Data, []byte{1, 4}) {
		l.clears++
	}
	if f.ID == toyota.tx && bytes.HasPrefix(f.Data, []byte{4, 0x31, 3}) {
		l.polls++
	}
	return l.Virtual.Send(f)
}

func (l *vinTestLink) Receive(deadline time.Time) (Frame, error) {
	f, err := l.Virtual.Receive(deadline)
	if err != nil {
		return f, err
	}
	switch {
	case bytes.HasPrefix(f.Data, []byte{4, 0x71, 1}):
		switch l.fault {
		case "lost ack":
			return Frame{}, errors.New("link dropped")
		case "pending":
			l.fault = ""
			l.queue = append([]Frame{f}, l.queue...)
			return frame(3, 0x7f, 0x31, 0x78), nil
		case "refused":
			return frame(3, 0x7f, 0x31, 0x22), nil
		}
	case bytes.HasPrefix(f.Data, []byte{1, 0x44}) && l.fault == "clear failed":
		return Frame{obd.rx, []byte{3, 0x7f, 4, 0x22}}, nil
	case bytes.HasPrefix(f.Data, []byte{5, 0x71, 3}):
		switch l.fault {
		case "busy":
			if l.polls == 1 {
				f.Data[5] = 1
			}
		case "mismatch":
			l.id.VIN = DemoIdentity.VIN
		case "bad status":
			f.Data[5] = 9
		}
	}
	return f, nil
}

func TestVINWriteOutcomes(t *testing.T) {
	for _, tc := range []struct {
		fault, want           string
		starts, clears, polls int
	}{
		{"", "", 1, 1, 1}, {"pending", "", 1, 1, 1}, {"busy", "", 1, 1, 2},
		{"stale", "current VIN changed", 0, 0, 0}, {"lost ack", "outcome unknown", 1, 0, 0},
		{"refused", "rejected", 1, 0, 0}, {"clear failed", "clear failed", 1, 1, 0},
		{"bad status", "status 09", 1, 1, 1}, {"mismatch", "readback mismatch", 1, 1, 1},
	} {
		t.Run(tc.fault, func(t *testing.T) {
			link := &vinTestLink{Virtual: NewVirtual(nil), fault: tc.fault}
			old := DemoIdentity.VIN
			if tc.fault == "stale" {
				old = ""
			}
			err := WriteVIN(context.Background(), link, old, spareTestVIN)
			if (err == nil) != (tc.want == "") || err != nil && !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("write returned %v, want %q", err, tc.want)
			}
			if link.starts != tc.starts || link.clears != tc.clears || link.polls != tc.polls {
				t.Fatalf("starts/clears/polls = %d/%d/%d", link.starts, link.clears, link.polls)
			}
		})
	}
}

func TestIntegrationVINOnBlankECMSurvivesVirtualColdBoot(t *testing.T) {
	b, _ := newBench(t, BenchConfig{Engine: VirtualFlashImage(0x200000)})
	// Run the writer over a TCP SLCAN adapter, then switch adapters after the
	// power cycle and use the WiCAN J2534 client to verify and write a second VIN.
	slcan, err := Open("tcp://" + serveBenchFor(t, ServeSLCAN, b))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	err = WriteVIN(ctx, slcan, "", spareTestVIN)
	slcan.Close()
	if err != nil {
		t.Fatal(err)
	}
	b.PowerCycle()
	link, err := Open("j2534://" + serveBenchFor(t, ServeJ2534, b))
	if err != nil {
		t.Fatal(err)
	}
	defer link.Close()
	got, err := ReadVIN(ctx, link)
	if err != nil || got != spareTestVIN {
		t.Fatalf("cold-boot readback %q, %v", got, err)
	}
	if err := WriteVIN(ctx, link, spareTestVIN, DemoIdentity.VIN); err != nil {
		t.Fatal(err)
	}
}
