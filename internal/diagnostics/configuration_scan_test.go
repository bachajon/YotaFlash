package diagnostics

import (
	"context"
	"errors"
	"os"
	"testing"
)

func TestConfigurationScanClassifiesRepliesAndGroupsAliases(t *testing.T) {
	calls, updates := 0, 0
	s, err := DiscoverConfiguration(context.Background(), 12044, func(ctx context.Context, r RouteReference, req []byte) ([]byte, error) {
		calls++
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("unbounded probe")
		}
		if len(req) < 1 || len(req) > 2 || req[0] != 0x3e {
			t.Fatalf("unexpected request % X", req)
		}
		switch calls {
		case 1:
			return []byte{0x7e}, nil // Native initialization compares service, not universal length/echo.
		case 2:
			return []byte{0x7f, 0x3e, 0x11}, nil
		case 3:
			return []byte{0x7f, 0x3e, 0x78}, nil
		case 4:
			return []byte{0x61, 0}, nil
		default:
			return nil, os.ErrDeadlineExceeded
		}
	}, func(o RouteObservation) error { updates++; return nil })
	if err != nil || calls != 27 || updates != 27 || len(s.Skipped) != 1 || len(s.Observations[0].Probe.Candidates) != 2 {
		t.Fatalf("calls %d updates %d scan %+v err %v", calls, updates, s, err)
	}
	for i, want := range []string{"responding", "rejected", "pending", "unexpected", "no_response"} {
		if s.Observations[i].State != want {
			t.Fatalf("%d: %s", i, s.Observations[i].State)
		}
	}
}

func TestConfigurationScanStopsOnCancellationTransportAndObserverFailure(t *testing.T) {
	for _, mode := range []string{"cancel", "transport", "observer"} {
		ctx, cancel := context.WithCancel(context.Background())
		calls := 0
		_, err := DiscoverConfiguration(ctx, 12044, func(context.Context, RouteReference, []byte) ([]byte, error) {
			calls++
			if mode == "cancel" {
				cancel()
			}
			if mode == "transport" {
				return nil, errors.New("cable disconnected")
			}
			return []byte{0x7e}, nil
		}, func(RouteObservation) error {
			if mode == "observer" {
				return errors.New("client disconnected")
			}
			return nil
		})
		cancel()
		if err == nil || calls != 1 {
			t.Fatalf("%s: calls %d err %v", mode, calls, err)
		}
	}
	calls := 0
	if _, err := DiscoverConfiguration(context.Background(), 0, func(context.Context, RouteReference, []byte) ([]byte, error) { calls++; return nil, nil }, nil); err == nil || calls != 0 {
		t.Fatal("unknown configuration probed")
	}
}
