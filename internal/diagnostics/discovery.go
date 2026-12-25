package diagnostics

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"
)

//go:embed data/p5-core-probes.json
var probesJSON []byte

type Module struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	RequestID  string `json:"request_id"`
	ResponseID string `json:"response_id"`
	Request    string `json:"request"`
	Response   string `json:"response"`
	Evidence   string `json:"evidence"`
}

type ProbeCatalog struct {
	SchemaVersion int      `json:"schema_version"`
	Scope         string   `json:"scope"`
	Modules       []Module `json:"modules"`
}

// Probes returns a new copy of the shipped, constrained read-only probes.
func Probes() (ProbeCatalog, error) {
	var c ProbeCatalog
	if err := json.Unmarshal(probesJSON, &c); err != nil {
		return c, err
	}
	if c.SchemaVersion != 1 {
		return c, errors.New("unsupported probe catalog")
	}
	seen := make(map[string]bool)
	for _, m := range c.Modules {
		// New targets require a reviewed transport route. Reference DB records
		// cannot turn into arbitrary addresses or arbitrary commands here.
		validRoute := m.ID == "engine" && m.RequestID == "700" && m.ResponseID == "708" ||
			m.ID == "transmission" && m.RequestID == "701" && m.ResponseID == "709"
		if !validRoute || m.Request != "3E00" || m.Response != "7E00" || m.Evidence == "" || seen[m.ID] {
			return c, fmt.Errorf("unvalidated diagnostic probe %q", m.ID)
		}
		seen[m.ID] = true
	}
	return c, nil
}

type Observation struct {
	Module     Module `json:"module"`
	State      string `json:"state"`
	Reply      string `json:"reply,omitempty"`
	Detail     string `json:"detail"`
	DurationMS int64  `json:"duration_ms"`
}

type Scan struct {
	Started      time.Time     `json:"started"`
	Finished     time.Time     `json:"finished"`
	Scope        string        `json:"scope"`
	Observations []Observation `json:"observations"`
}

type Exchange func(context.Context, string, []byte) ([]byte, error)

// Discover performs fresh probes. It does not infer absence from silence, infer
// capabilities from TesterPresent, or reuse results from another connection.
func Discover(ctx context.Context, exchange Exchange) (Scan, error) {
	c, err := Probes()
	s := Scan{Started: time.Now().UTC(), Scope: c.Scope, Observations: make([]Observation, 0, len(c.Modules))}
	if err != nil {
		return s, err
	}
	for _, m := range c.Modules {
		if err := ctx.Err(); err != nil {
			s.Finished = time.Now().UTC()
			return s, err
		}
		req, _ := hex.DecodeString(m.Request)
		want, _ := hex.DecodeString(m.Response)
		start := time.Now()
		r, err := exchange(ctx, m.ID, req)
		o := Observation{Module: m, Reply: fmt.Sprintf("% X", r), DurationMS: time.Since(start).Milliseconds()}
		if ctx.Err() != nil {
			s.Finished = time.Now().UTC()
			return s, ctx.Err()
		}
		switch {
		case errors.Is(err, os.ErrDeadlineExceeded) || errors.Is(err, context.DeadlineExceeded):
			o.State = "no_response"
			o.Detail = "No response; installation and connection remain unconfirmed."
		case err != nil:
			o.State = "error"
			o.Detail = err.Error()
		case bytes.Equal(r, want):
			o.State = "responding"
			o.Detail = "Diagnostic reply confirmed. Supported functions have not been queried."
		case len(r) == 3 && r[0] == 0x7f && r[1] == req[0]:
			o.State = "rejected"
			o.Detail = fmt.Sprintf("ECU replied with negative response %02X; probe not accepted.", r[2])
		default:
			o.State = "unexpected"
			o.Detail = "Reply did not match the configured probe."
		}
		s.Observations = append(s.Observations, o)
	}
	s.Finished = time.Now().UTC()
	return s, nil
}
