package diagnostics

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

//go:embed p5_preview.json
var p5PreviewJSON []byte

//go:embed data/p5-transmission-preview.json
var p5TransmissionPreviewJSON []byte

type LiveParameter struct {
	ID             string            `json:"id"`
	Name           string            `json:"name"`
	Unit           string            `json:"unit"`
	BodyBytes      int               `json:"body_bytes"`
	FirstBit       uint16            `json:"first_bit"`
	LastBit        uint16            `json:"last_bit"`
	Conversion     IntegerConversion `json:"conversion"`
	DecimalPlaces  int               `json:"decimal_places"`
	SourceRow      int               `json:"source_row"`
	SignalKey      int               `json:"signal_key"`
	SupportMode    uint8             `json:"support_mode"`
	Condition      *P5BitCondition   `json:"condition,omitempty"`
	UnitLookup     *P5UnitLookup     `json:"unit_lookup,omitempty"`
	DisplayPattern *DisplayPattern   `json:"display_pattern,omitempty"`
}

// P5UnitLookup labels raw values without inventing a unit when the separate
// selector is absent or unreviewed. Labels are explicit catalog facts.
type P5UnitLookup struct {
	FirstBit          uint16            `json:"first_bit"`
	LastBit           uint16            `json:"last_bit"`
	Labels            map[uint32]string `json:"labels"`
	SourceRow         int               `json:"source_row"`
	DisplayPatternKey int               `json:"display_pattern_key"`
}
type LiveCatalog struct {
	SchemaVersion         int             `json:"schema_version"`
	Profile               string          `json:"profile"`
	Validation            string          `json:"validation"`
	SourceSHA256          string          `json:"source_sha256"`
	VariablesSourceSHA256 string          `json:"variables_source_sha256"`
	Parameters            []LiveParameter `json:"parameters"`
}

// PreviewCatalog returns a fresh copy of the reviewed subset. It does not
// advertise the rest of the database as implemented or as present on a vehicle.
func PreviewCatalog() (LiveCatalog, error) {
	return PreviewCatalogFor("engine")
}

// PreviewCatalogFor selects a reviewed module-specific catalog. Matching names
// or data IDs across modules do not authorize reusing another module's schema.
func PreviewCatalogFor(module string) (LiveCatalog, error) {
	data, count := p5PreviewJSON, 27
	switch module {
	case "engine":
	case "transmission":
		data, count = p5TransmissionPreviewJSON, 8
	default:
		return LiveCatalog{}, fmt.Errorf("no reviewed live-data profile for %q", module)
	}
	var c LiveCatalog
	if err := json.Unmarshal(data, &c); err != nil {
		return c, err
	}
	seen := map[string]bool{}
	for _, p := range c.Parameters {
		id, err := hex.DecodeString(p.ID)
		key := fmt.Sprintf("%s:%d", p.ID, p.SignalKey)
		if err != nil || len(id) != 2 || id[0] >= 0xf0 || id[1] == 0 || seen[key] || p.SignalKey <= 0 || p.BodyBytes < 1 || p.BodyBytes > 4092 || int(p.LastBit) >= p.BodyBytes*8 || p.LastBit < p.FirstBit || p.Conversion.Width != uint8(p.LastBit-p.FirstBit+1) || p.DecimalPlaces < 0 || p.DecimalPlaces > 6 {
			return c, fmt.Errorf("invalid preview parameter %q", p.ID)
		}
		if _, err := EvaluateP5Support(p.supportRule(), P5SupportSnapshot{}); err != nil {
			return c, err
		}
		if _, err := p.Conversion.Convert(0); err != nil {
			return c, err
		}
		if pattern := p.DisplayPattern; pattern != nil {
			// Only identity-scaled raw enums have been reviewed. Do not infer
			// whether a nontrivial conversion belongs before or after lookup.
			if p.Conversion.SignMode != 0 || p.Conversion.Multiplier != 1 || p.Conversion.Divisor != 1 || p.Conversion.Offset != 0 || p.DecimalPlaces != 0 {
				return c, fmt.Errorf("unreviewed enum conversion for %s", p.ID)
			}
			if err := pattern.Validate(p.Conversion.Width); err != nil {
				return c, err
			}
		}
		if u := p.UnitLookup; u != nil {
			if u.LastBit < u.FirstBit || u.LastBit-u.FirstBit >= 32 || int(u.LastBit)/8 >= p.BodyBytes || len(u.Labels) == 0 {
				return c, fmt.Errorf("invalid unit lookup for %s", p.ID)
			}
			for value, label := range u.Labels {
				if label == "" || uint64(value) >= uint64(1)<<(u.LastBit-u.FirstBit+1) {
					return c, fmt.Errorf("invalid unit label for %s", p.ID)
				}
			}
		}
		seen[key] = true
	}
	if c.SchemaVersion != 1 || len(c.Parameters) != count {
		return c, errors.New("invalid preview catalog")
	}
	return c, nil
}

func (p LiveParameter) supportRule() P5SupportRule {
	id, _ := strconv.ParseUint(p.ID, 16, 16)
	return P5SupportRule{DataID: uint16(id), Mode: p.SupportMode, FirstBit: p.FirstBit, LastBit: p.LastBit, Condition: p.Condition}
}

func (p LiveParameter) DecodeUnit(body []byte) (string, error) {
	if p.UnitLookup == nil {
		return p.Unit, nil
	}
	value, err := ExtractMSBField(body, p.UnitLookup.FirstBit, p.UnitLookup.LastBit)
	if err != nil {
		return "", err
	}
	if label, ok := p.UnitLookup.Labels[value]; ok {
		return label, nil
	}
	return p.Unit, nil
}

// Decode requires the exact reviewed standalone-DID body length. Runtime
// layouts, dynamic DIDs and specialized conversions are not inferred here.
func (p LiveParameter) Decode(body []byte) (string, error) {
	if len(body) != p.BodyBytes {
		return "", fmt.Errorf("%s: expected %d data bytes, received %d", p.ID, p.BodyBytes, len(body))
	}
	raw, err := ExtractMSBField(body, p.FirstBit, p.LastBit)
	if err != nil {
		return "", err
	}
	if p.DisplayPattern != nil {
		if label, known := p.DisplayPattern.Lookup(raw); known {
			return label, nil
		}
		return fmt.Sprintf("Unknown (%d)", raw), nil
	}
	v, err := p.Conversion.Convert(raw)
	if err != nil {
		return "", err
	}
	if v.Overflow {
		return "", errors.New("measurement conversion overflow")
	}
	n := int64(v.Value)
	prefix := ""
	if n < 0 {
		prefix = "-"
		n = -n
	}
	s := strconv.FormatInt(n, 10)
	if p.DecimalPlaces > 0 {
		if len(s) <= p.DecimalPlaces {
			s = strings.Repeat("0", p.DecimalPlaces+1-len(s)) + s
		}
		pos := len(s) - p.DecimalPlaces
		s = s[:pos] + "." + s[pos:]
	}
	return prefix + s, nil
}

type LiveEvent struct {
	Type      string         `json:"type"`
	At        time.Time      `json:"at"`
	Parameter *LiveParameter `json:"parameter,omitempty"`
	State     string         `json:"state,omitempty"`
	Value     string         `json:"value,omitempty"`
	Unit      string         `json:"unit,omitempty"`
	Detail    string         `json:"detail,omitempty"`
}
type DiagnosticRequest func(context.Context, []byte) ([]byte, error)

// RunP5Preview owns one bounded caller context and a diagnostic session. It
// queries capabilities before polling this reviewed subset; no security,
// dynamic-DID, routine, write or clear command is sent. Each exchange is bounded
// and cleanup gets its own bounded context even after cancellation.
func RunP5Preview(ctx context.Context, request DiagnosticRequest, emit func(LiveEvent) error) (err error) {
	return RunP5PreviewFor(ctx, "engine", request, emit)
}

func RunP5PreviewFor(ctx context.Context, module string, request DiagnosticRequest, emit func(LiveEvent) error) (err error) {
	catalog, err := PreviewCatalogFor(module)
	if err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	exchange := func(parent context.Context, q []byte) ([]byte, error) {
		if err := parent.Err(); err != nil {
			return nil, err
		}
		c, cancel := context.WithTimeout(parent, 2*time.Second)
		defer cancel()
		return request(c, q)
	}
	session := func(parent context.Context, mode byte) error {
		r, e := exchange(parent, []byte{0x10, mode})
		if e != nil {
			return e
		}
		if len(r) < 2 || r[0] != 0x50 || r[1] != mode {
			return fmt.Errorf("session %02X refused: % X", mode, r)
		}
		return nil
	}
	// Register cleanup before the first session request: delivery can be uncertain.
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if e := session(c, 1); e != nil {
			err = errors.Join(err, fmt.Errorf("restore default session: %w", e))
		}
	}()
	if err = session(ctx, 1); err != nil {
		return err
	}
	if err = session(ctx, 3); err != nil {
		return err
	}
	read := func(id uint16) ([]byte, error) {
		q := []byte{0x22, byte(id >> 8), byte(id)}
		r, e := exchange(ctx, q)
		if e != nil {
			return nil, e
		}
		if len(r) < 3 || !bytes.Equal(r[:3], []byte{0x62, q[1], q[2]}) {
			return nil, fmt.Errorf("DID %04X rejected or uncorrelated: % X", id, r)
		}
		return r[3:], nil
	}
	body, err := read(0x0101)
	if err != nil {
		return err
	}
	groups, err := DecodeP5SupportGroups(body)
	if err != nil {
		return err
	}
	pages := map[uint16]SupportPage{}
	snapshot := P5SupportSnapshot{Advertised: map[uint16]bool{}, Bodies: map[uint16][]byte{}}
	for _, p := range catalog.Parameters {
		rule := p.supportRule()
		base := rule.DataID & 0xff00
		if int(base>>8) >= groups.CoveredGroups {
			continue
		}
		if !slices.Contains(groups.Groups, base) {
			snapshot.Advertised[rule.DataID] = false
			continue
		}
		page, known := pages[base]
		if !known {
			body, err = read(base)
			if err != nil {
				return err
			}
			page, err = DecodeP5SupportPage(base, body)
			if err != nil {
				return err
			}
			pages[base] = page
		}
		if int(rule.DataID&255) <= page.CoveredIDs {
			snapshot.Advertised[rule.DataID] = slices.Contains(page.Supported, rule.DataID)
		}
	}
	// Share a reply between fields in the same DID within one polling round.
	// Do not carry that body into the next round or a subsequent connection.
	readOnce := func(id uint16) ([]byte, error) {
		if body, known := snapshot.Bodies[id]; known {
			return body, nil
		}
		body, e := read(id)
		if e == nil {
			snapshot.Bodies[id] = body
		}
		return body, e
	}
	check := func(p LiveParameter) (P5SupportState, error) {
		if err := ctx.Err(); err != nil {
			return P5Unknown, err
		}
		rule := p.supportRule()
		if snapshot.Advertised[rule.DataID] {
			body, e := readOnce(rule.DataID)
			if e != nil {
				return P5Unknown, e
			}
			if len(body) != p.BodyBytes {
				return P5Unknown, fmt.Errorf("%s: unreviewed data layout (%d bytes)", p.ID, len(body))
			}
			if rule.Condition != nil {
				if _, e = readOnce(rule.Condition.DataID); e != nil {
					return P5Unknown, e
				}
			}
		}
		return EvaluateP5Support(rule, snapshot)
	}
	var active []LiveParameter
	for _, p := range catalog.Parameters {
		state, e := check(p)
		if e != nil {
			return e
		}
		label := string(state)
		if advertised, known := snapshot.Advertised[p.supportRule().DataID]; known && !advertised {
			label = "not_advertised"
		}
		if state == P5Supported {
			active = append(active, p)
		}
		if err = emit(LiveEvent{Type: "parameter", At: time.Now().UTC(), Parameter: &p, State: label}); err != nil {
			return err
		}
	}
	if len(active) == 0 {
		return nil
	}
	for {
		if err = ctx.Err(); err != nil {
			return err
		}
		// Discard initialization/cached values; every displayed sample is fresh.
		snapshot.Bodies = map[uint16][]byte{}
		for _, p := range active {
			state, e := check(p)
			if e != nil {
				return e
			}
			if state != P5Supported {
				if err = emit(LiveEvent{Type: "availability", At: time.Now().UTC(), Parameter: &p, State: string(state)}); err != nil {
					return err
				}
				continue
			}
			value, e := p.Decode(snapshot.Bodies[p.supportRule().DataID])
			if e != nil {
				return e
			}
			unit, e := p.DecodeUnit(snapshot.Bodies[p.supportRule().DataID])
			if e != nil {
				return e
			}
			if err = emit(LiveEvent{Type: "sample", At: time.Now().UTC(), Parameter: &p, State: "live", Value: value, Unit: unit}); err != nil {
				return err
			}
		}

		timer := time.NewTimer(250 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}
