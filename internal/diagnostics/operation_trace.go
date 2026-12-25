package diagnostics

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"sort"
)

// OperationTrace is evidence, not a command description. A trace becomes
// eligible for review only after every lifecycle phase has been observed.
type OperationTrace struct {
	OperationKey string       `json:"operation_key"`
	Source       string       `json:"source"`
	Events       []TraceEvent `json:"events"`
}

type TraceEvent struct {
	Phase     string `json:"phase"`
	Direction string `json:"direction"`
	Request   string `json:"request,omitempty"`
	Response  string `json:"response,omitempty"`
	Outcome   string `json:"outcome"`
}

var requiredTracePhases = []string{"discover", "support", "start", "poll", "stop", "restore"}

func (t OperationTrace) Validate() error {
	if t.OperationKey == "" || t.Source == "" || len(t.Events) == 0 {
		return fmt.Errorf("operation trace requires an operation key, source and events")
	}
	seen := make(map[string]bool)
	for i, event := range t.Events {
		if event.Phase == "" || event.Direction == "" || event.Outcome == "" {
			return fmt.Errorf("trace event %d is incomplete", i)
		}
		if !contains(requiredTracePhases, event.Phase) {
			return fmt.Errorf("trace event %d has unknown phase %q", i, event.Phase)
		}
		for _, payload := range []string{event.Request, event.Response} {
			if payload != "" {
				if _, err := hex.DecodeString(payload); err != nil {
					return fmt.Errorf("trace event %d has invalid hexadecimal payload", i)
				}
			}
		}
		seen[event.Phase] = true
	}
	missing := make([]string, 0)
	for _, phase := range requiredTracePhases {
		if !seen[phase] {
			missing = append(missing, phase)
		}
	}
	if len(missing) != 0 {
		sort.Strings(missing)
		return fmt.Errorf("operation trace is incomplete; missing phases: %v", missing)
	}
	return nil
}

// ValidateAgainstOperation verifies that a complete capture belongs to a
// known reference operation. It never changes the operation's executable flag.
func (t OperationTrace) ValidateAgainstOperation(operation Operation) error {
	if err := t.Validate(); err != nil {
		return err
	}
	if operation.Key == "" || t.OperationKey != operation.Key {
		return fmt.Errorf("trace operation %q does not match registry operation %q", t.OperationKey, operation.Key)
	}
	if operation.Executable {
		return fmt.Errorf("trace cannot validate an executable operation")
	}
	return nil
}

// LoadOperationTrace parses a captured evidence file. Unknown JSON fields are
// rejected so a future capture cannot silently lose a safety-relevant field.
func LoadOperationTrace(r io.Reader) (OperationTrace, error) {
	var trace OperationTrace
	decoder := json.NewDecoder(r)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&trace); err != nil {
		return OperationTrace{}, err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return OperationTrace{}, fmt.Errorf("operation trace contains trailing data")
	}
	if err := trace.Validate(); err != nil {
		return OperationTrace{}, err
	}
	return trace, nil
}

func contains(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}
