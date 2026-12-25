package diagnostics

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"time"
)

type RouteObservation struct {
	Probe      PlannedProbe `json:"probe"`
	State      string       `json:"state"`
	Reply      string       `json:"reply,omitempty"`
	Detail     string       `json:"detail"`
	DurationMS int64        `json:"duration_ms"`
}

type ConfigurationScan struct {
	ConfigurationKey int                `json:"configuration_key"`
	Started          time.Time          `json:"started"`
	Finished         time.Time          `json:"finished"`
	Observations     []RouteObservation `json:"observations"`
	Skipped          []SkippedCandidate `json:"skipped"`
}

type RouteExchange func(context.Context, RouteReference, []byte) ([]byte, error)

// DiscoverConfiguration probes reviewed initialization routes once each. It is
// not a Techstream health check: capability masks, connection frames beyond
// initialization, and higher-level retry rules are separate work. Legacy
// candidates remain explicitly skipped. Observers can stop the scan (for
// example, when a streaming client disconnects).
func DiscoverConfiguration(ctx context.Context, key int, exchange RouteExchange, observe func(RouteObservation) error) (ConfigurationScan, error) {
	s := ConfigurationScan{ConfigurationKey: key, Started: time.Now().UTC(), Observations: []RouteObservation{}}
	plan, err := PlanConfiguration(key)
	if err != nil {
		return s, err
	}
	s.Skipped = plan.Skipped
	err = func() error {
		for _, p := range plan.Probes {
			if err := ctx.Err(); err != nil {
				return err
			}
			request, _ := hex.DecodeString(p.Route.Initialization.Frame.Request)
			start := time.Now()
			probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			r, err := exchange(probeCtx, p.Route, request)
			cancel()
			if ctx.Err() != nil {
				return ctx.Err()
			}
			o := RouteObservation{Probe: p, Reply: fmt.Sprintf("% X", r), DurationMS: time.Since(start).Milliseconds()}
			switch {
			case errors.Is(err, os.ErrDeadlineExceeded), errors.Is(err, context.DeadlineExceeded):
				o.State, o.Detail = "no_response", "No reply in this one-second check; presence remains unconfirmed."
			case err != nil:
				o.State, o.Detail = "error", err.Error()
			case len(r) > 0 && r[0] == 0x7e:
				o.State, o.Detail = "responding", "Route replied. Listed functions and fitted equipment are not individually confirmed."
			case len(r) == 3 && r[0] == 0x7f && r[1] == 0x3e && r[2] == 0x78:
				o.State, o.Detail = "pending", "Route replied pending but did not finish within the check interval."
			case len(r) == 3 && r[0] == 0x7f && r[1] == 0x3e:
				o.State, o.Detail = "rejected", fmt.Sprintf("Route replied with negative response %02X; request not accepted.", r[2])
			default:
				o.State, o.Detail = "unexpected", "Reply did not match the reviewed initialization check."
			}
			s.Observations = append(s.Observations, o)
			if observe != nil {
				if err := observe(o); err != nil {
					return err
				}
			}
			if o.State == "error" {
				return fmt.Errorf("scan stopped after communication error: %w", err)
			}
		}
		return nil
	}()
	s.Finished = time.Now().UTC()
	return s, err
}
