package diagnostics

import (
	"context"
	"errors"
	"os"
	"testing"
)

func TestDiagnosticDiscoveryDistinguishesEvidence(t *testing.T) {
	for _, tc := range []struct {
		name  string
		reply []byte
		err   error
		state string
	}{
		{"positive", []byte{0x7e, 0}, nil, "responding"},
		{"negative", []byte{0x7f, 0x3e, 0x11}, nil, "rejected"},
		{"wrong echo", []byte{0x7e, 1}, nil, "unexpected"},
		{"silence", nil, os.ErrDeadlineExceeded, "no_response"},
		{"transport", nil, errors.New("adapter disconnected"), "error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			s, err := Discover(context.Background(), func(_ context.Context, target string, req []byte) ([]byte, error) {
				calls++
				if target != "engine" && target != "transmission" {
					t.Fatalf("unexpected target %s", target)
				}
				if len(req) != 2 || req[0] != 0x3e || req[1] != 0 {
					t.Fatalf("non-probe request: % X", req)
				}
				return tc.reply, tc.err
			})
			if err != nil || calls != 2 || len(s.Observations) != 2 {
				t.Fatalf("scan %v calls %d: %v", s, calls, err)
			}
			for _, o := range s.Observations {
				if o.State != tc.state {
					t.Fatalf("state %s, want %s", o.State, tc.state)
				}
			}
			if s.Finished.Before(s.Started) {
				t.Fatal("invalid timestamps")
			}
		})
	}
}

func TestDiagnosticDiscoveryCancellationStopsNextProbe(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	_, err := Discover(ctx, func(context.Context, string, []byte) ([]byte, error) { calls++; cancel(); return []byte{0x7e, 0}, nil })
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
}
