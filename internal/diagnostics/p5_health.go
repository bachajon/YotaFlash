package diagnostics

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/bachajon/YotaFlash/internal/ecu"
)

type FaultStatusRule struct {
	Name      string `json:"name"`
	Mask      byte   `json:"mask"`
	Value     byte   `json:"value"`
	SourceRow int    `json:"source_row"`
}

type FaultProfile struct {
	SourceSHA256 string            `json:"source_sha256"`
	RequestMask  byte              `json:"request_mask"`
	Rules        []FaultStatusRule `json:"rules"`
}

// P5FaultProfile joins the three native fault-display categories to the
// module's own status-mask records. Other categories/variants are not inferred.
func P5FaultProfile(module string) (FaultProfile, error) {
	indexes, err := dtcCatalogs()
	if err != nil {
		return FaultProfile{}, err
	}
	c := indexes[module]
	if c == nil {
		return FaultProfile{}, fmt.Errorf("no reviewed P5 fault profile for %q", module)
	}
	p := FaultProfile{SourceSHA256: c.reference.SourceSHA256}
	categories := []struct {
		key  uint32
		name string
	}{
		{1, "test_failed"}, {4, "pending"}, {2, "confirmed"},
	}
	// Body P5 databases use a different native status category set. Preserve
	// their exact mask values with neutral names until the native UI labels and
	// request sequence are independently traced.
	if module != "engine" && module != "transmission" {
		categories = []struct {
			key  uint32
			name string
		}{{1, "status_mask_01"}, {2, "status_mask_08"}, {16, "status_mask_10"}}
	}
	for _, category := range categories {
		var matches []dtcMaskReference
		for _, row := range c.reference.StatusMasks {
			if row.Key == category.key {
				matches = append(matches, row)
			}
		}
		if len(matches) != 1 {
			return p, errors.New("ambiguous DTC status category")
		}
		r := matches[0]
		if r.ExceptionID != 0 || r.ExceptionFlag != 0 || r.SecondaryKey != 1 || r.MatchMask == 0 || r.MatchValue == 0 || r.MatchValue&^r.MatchMask != 0 {
			return p, errors.New("unreviewed DTC status predicate")
		}
		p.Rules = append(p.Rules, FaultStatusRule{category.name, r.MatchMask, r.MatchValue, r.SourceRow})
		p.RequestMask |= r.MatchValue
	}
	if (module == "engine" || module == "transmission") && p.RequestMask != 0x0d {
		return p, errors.New("DTC request differs from the reviewed native sequence")
	}
	return p, nil
}

type FaultStatus struct {
	Name  string `json:"name"`
	State string `json:"state"` // set, clear, unavailable
}

type ReportedFault struct {
	ID          string          `json:"id"`
	RawStatus   byte            `json:"raw_status"`
	Status      []FaultStatus   `json:"status"`
	Description *DTCDescription `json:"description,omitempty"`
}

type ModuleFaultReport struct {
	Module       Module          `json:"module"`
	Profile      FaultProfile    `json:"profile"`
	State        string          `json:"state"`
	Detail       string          `json:"detail"`
	Availability *byte           `json:"availability,omitempty"`
	Faults       []ReportedFault `json:"faults"`
	Cleanup      string          `json:"cleanup"`
	Started      time.Time       `json:"started"`
	Finished     time.Time       `json:"finished"`
}

type PowertrainReport struct {
	SchemaVersion int                 `json:"schema_version"`
	Scope         string              `json:"scope"`
	State         string              `json:"state"`
	Detail        string              `json:"detail"`
	Started       time.Time           `json:"started"`
	Finished      time.Time           `json:"finished"`
	Modules       []ModuleFaultReport `json:"modules"`
}

func parseP5FaultReport(reply []byte, module string, profile FaultProfile) (byte, []ReportedFault, error) {
	if len(reply) < 3 || reply[0] != 0x59 || reply[1] != 2 || (len(reply)-3)%4 != 0 || (len(reply)-3)/4 > 1024 {
		return 0, nil, errors.New("invalid P5 DTC response header or record length")
	}
	available := reply[2]
	faults := []ReportedFault{}
	seen := map[[3]byte]bool{}
	for pos := 3; pos < len(reply); pos += 4 {
		d := [3]byte{reply[pos], reply[pos+1], reply[pos+2]}
		status := reply[pos+3]
		if seen[d] || status&profile.RequestMask&available == 0 || status&^available != 0 {
			return 0, nil, errors.New("duplicate DTC or status inconsistent with the request/availability mask")
		}
		seen[d] = true
		f := ReportedFault{ID: fmt.Sprintf("%s-%02X", ecu.DTCCode(d[0], d[1]), d[2]), RawStatus: status, Status: []FaultStatus{}}
		for _, rule := range profile.Rules {
			state := "unavailable"
			if available&rule.Mask == rule.Mask {
				state = "clear"
				if status&rule.Mask == rule.Value {
					state = "set"
				}
			}
			f.Status = append(f.Status, FaultStatus{rule.Name, state})
		}
		if description, ok := DescribeP5DTC(module, d); ok {
			f.Description = &description
		}
		faults = append(faults, f)
	}
	return available, faults, nil
}

// ParseP5FaultReport decodes a captured P5 59 02 response with the reviewed
// status-mask catalog for module. It is an offline parser and never opens a
// transport or sends a diagnostic request.
func ParseP5FaultReport(reply []byte, module string) (byte, []ReportedFault, error) {
	profile, err := P5FaultProfile(module)
	if err != nil {
		return 0, nil, err
	}
	return parseP5FaultReport(reply, module, profile)
}

// ReadPowertrainFaults obtains independent UDS results for the two reviewed P5
// routes. It is not a whole-vehicle health check or a combined OBD report. No
// erase, clear, security access or routine request is sent. Each module owns
// its session lifecycle and restores default session with a bounded context.
func ReadPowertrainFaults(ctx context.Context, exchange Exchange) (report PowertrainReport, err error) {
	catalog, err := Probes()
	report = PowertrainReport{SchemaVersion: 1, Scope: "Toyota P5 engine and transmission DTCs only; no OBD, readiness, snapshots or other modules.", State: "partial", Started: time.Now().UTC(), Modules: []ModuleFaultReport{}}
	defer func() { report.Finished = time.Now().UTC() }()
	if err != nil {
		report.State, report.Detail = "error", err.Error()
		return report, err
	}
	for _, module := range catalog.Modules {
		profile, e := P5FaultProfile(module.ID)
		if e != nil {
			report.State, report.Detail = "error", e.Error()
			return report, e
		}
		report.Modules = append(report.Modules, ModuleFaultReport{Module: module, Profile: profile, State: "not_checked", Detail: "Not checked.", Faults: []ReportedFault{}, Cleanup: "not_needed"})
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var failures []error
	for i := range report.Modules {
		if e := ctx.Err(); e != nil {
			failures = append(failures, e)
			break
		}
		m, e := readModuleFaults(ctx, report.Modules[i], exchange)
		report.Modules[i] = m
		if e != nil {
			failures = append(failures, fmt.Errorf("%s: %w", m.Module.Name, e))
		}
	}
	if len(failures) == 0 {
		report.State, report.Detail = "complete", "Both module reads completed. An empty result means no DTC matched the supported requested statuses; it is not a whole-vehicle health result."
	} else {
		err = errors.Join(failures...)
		report.Detail = "Read incomplete. Each module retains its own result; unread or failed modules are not reported as fault-free."
		if ctx.Err() != nil {
			report.State = "cancelled"
		}
	}
	return report, err
}

func readModuleFaults(ctx context.Context, m ModuleFaultReport, exchange Exchange) (result ModuleFaultReport, err error) {
	result = m
	result.Started = time.Now().UTC()
	result.Cleanup = "unconfirmed"
	request := func(parent context.Context, q []byte) ([]byte, error) {
		if e := parent.Err(); e != nil {
			return nil, e
		}
		c, cancel := context.WithTimeout(parent, 2*time.Second)
		defer cancel()
		return exchange(c, m.Module.ID, q)
	}
	// Cleanup uses a fresh timeout, even after cancellation or an ambiguous reply.
	defer func() {
		r, e := request(context.Background(), []byte{0x10, 1})
		if e == nil && len(r) >= 2 && r[0] == 0x50 && r[1] == 1 {
			result.Cleanup = "default_session"
		} else {
			if e == nil {
				e = fmt.Errorf("default session reply % X", r)
			}
			err = errors.Join(err, fmt.Errorf("session cleanup failed: %w", e))
			result.Detail += " Default-session restoration was not confirmed."
			if result.State == "complete" {
				result.State = "error"
			}
		}
		result.Finished = time.Now().UTC()
	}()
	fail := func(stage string, r []byte, e error) {
		result.State = "error"
		if e != nil {
			if errors.Is(e, context.DeadlineExceeded) || errors.Is(e, os.ErrDeadlineExceeded) {
				result.State = "no_response"
			}
			result.Detail = stage + ": " + e.Error()
			err = e
		} else {
			if len(r) == 3 && r[0] == 0x7f {
				result.State = "refused"
			}
			err = fmt.Errorf("%s: unexpected/refused reply % X", stage, r)
			result.Detail = err.Error()
		}
	}
	for _, session := range []byte{1, 3} {
		r, e := request(ctx, []byte{0x10, session})
		if e != nil || len(r) < 2 || r[0] != 0x50 || r[1] != session {
			fail(fmt.Sprintf("session %02X", session), r, e)
			return result, err
		}
	}
	r, e := request(ctx, []byte{0x19, 2, m.Profile.RequestMask})
	if e != nil || len(r) > 0 && r[0] == 0x7f {
		fail("DTC read", r, e)
		return result, err
	}
	available, faults, e := parseP5FaultReport(r, m.Module.ID, m.Profile)
	if e != nil {
		fail("DTC decode", nil, e)
		return result, err
	}
	result.Availability, result.Faults = &available, faults
	if available&m.Profile.RequestMask == 0 {
		result.State, result.Detail = "unsupported", "The ECU advertises none of the requested DTC status bits."
		return result, errors.New(result.Detail)
	}
	result.State, result.Detail = "complete", fmt.Sprintf("%d DTCs matched the supported requested statuses.", len(faults))
	return result, nil
}
