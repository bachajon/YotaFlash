package diagnostics

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"
)

//go:embed data/p5-freeze-preview.json
var p5FreezeJSON []byte

// A single snapshot DID may contain several independently supported signals.
// IDs and predicates are snapshot-specific; only reviewed conversions are shared
// with the live catalog. Never carry a live predicate into a stored event.
type freezeParameterMap map[uint16][]LiveParameter

func freezeParameters() (freezeParameterMap, error) {
	live, err := PreviewCatalog()
	if err != nil {
		return nil, err
	}
	return decodeFreezeCatalog(p5FreezeJSON, live)
}

func decodeFreezeCatalog(raw []byte, live LiveCatalog) (freezeParameterMap, error) {
	var catalog struct {
		SchemaVersion         int    `json:"schema_version"`
		SourceSHA256          string `json:"source_sha256"`
		VariablesSourceSHA256 string `json:"variables_source_sha256"`
		Parameters            []struct {
			ID           string          `json:"id"`
			SignalKey    int             `json:"signal_key"`
			SourceRow    int             `json:"source_row"`
			SupportMode  int             `json:"support_mode"`
			ConditionKey int             `json:"condition_key"`
			Condition    *P5BitCondition `json:"condition,omitempty"`
		} `json:"parameters"`
	}
	if err := json.Unmarshal(raw, &catalog); err != nil {
		return nil, err
	}
	if catalog.SchemaVersion != 2 || catalog.SourceSHA256 != live.SourceSHA256 ||
		catalog.VariablesSourceSHA256 != live.VariablesSourceSHA256 || len(catalog.Parameters) != len(live.Parameters) {
		return nil, errors.New("invalid snapshot preview catalog")
	}
	result := freezeParameterMap{}
	seen := map[int]bool{}
	for _, entry := range catalog.Parameters {
		id, err := strconv.ParseUint(entry.ID, 16, 16)
		if err != nil || id == 0 || len(entry.ID) != 4 || entry.SupportMode < 0 || entry.SupportMode > 2 ||
			entry.ConditionKey < 0 || (entry.ConditionKey == 0) != (entry.Condition == nil) || seen[entry.SignalKey] {
			return nil, errors.New("unreviewed or duplicate snapshot parameter")
		}
		found := false
		for _, p := range live.Parameters {
			if p.SignalKey != entry.SignalKey || p.SourceRow != entry.SourceRow {
				continue
			}
			p.ID, p.SupportMode, p.Condition = entry.ID, uint8(entry.SupportMode), entry.Condition
			if _, err := EvaluateP5Support(p.supportRule(), P5SupportSnapshot{}); err != nil {
				return nil, err
			}
			result[uint16(id)] = append(result[uint16(id)], p)
			found = true
			break
		}
		if !found {
			return nil, errors.New("missing snapshot conversion")
		}
		seen[entry.SignalKey] = true
	}
	return result, nil
}

type FreezeValue struct {
	SignalKey int    `json:"signal_key,omitempty"`
	ID        string `json:"id"`
	Raw       string `json:"raw"`
	Name      string `json:"name,omitempty"`
	Value     string `json:"value,omitempty"`
	Unit      string `json:"unit,omitempty"`
	State     string `json:"state"`
	Detail    string `json:"detail,omitempty"`
}

type FreezeRecord struct {
	Source string        `json:"source"`
	DTC    string        `json:"dtc"`
	Number byte          `json:"number"`
	Status byte          `json:"status"`
	Values []FreezeValue `json:"values"`
}

type FreezePath struct {
	Name   string `json:"name"`
	State  string `json:"state"`
	Detail string `json:"detail"`
}

type FreezeReport struct {
	Paths   []FreezePath   `json:"paths"`
	State   string         `json:"state"`
	Detail  string         `json:"detail"`
	ReadAt  time.Time      `json:"read_at"`
	Records []FreezeRecord `json:"records"`
}

type freezeKey struct {
	dtc    [3]byte
	number byte
}

func freezeDTC(d [3]byte) string {
	return fmt.Sprintf("%c%d%X%02X-%02X", "PCBU"[d[0]>>6], (d[0]>>4)&3, d[0]&15, d[1], d[2])
}

func parseFreezeIdentification(r []byte) ([]freezeKey, error) {
	if len(r) < 2 || r[0] != 0x59 || r[1] != 3 || (len(r)-2)%4 != 0 {
		return nil, fmt.Errorf("invalid snapshot identification: % X", r)
	}
	// Bound work before sending any per-code request; never silently truncate.
	if (len(r)-2)/4 > 64 {
		return nil, errors.New("snapshot count exceeds the 64-record preview limit")
	}
	keys := []freezeKey{}
	seen := map[freezeKey]bool{}
	for i := 2; i < len(r); i += 4 {
		k := freezeKey{[3]byte{r[i], r[i+1], r[i+2]}, r[i+3]}
		if k.number == 0 || k.number == 255 {
			return nil, errors.New("reserved snapshot record number in identification")
		}
		if !seen[k] {
			keys = append(keys, k)
			seen[k] = true
		}
	}
	return keys, nil
}

// P5 stores DID, one-byte body length, body for each item. Do not use this
// decoder for generic UDS snapshots, whose layout may be different.
func parseP5Freeze(r []byte, dtc [3]byte, allowed map[byte]bool, parameters freezeParameterMap) ([]FreezeRecord, error) {
	if len(r) < 8 || r[0] != 0x59 || r[1] != 4 || !bytes.Equal(r[2:5], dtc[:]) {
		return nil, errors.New("invalid snapshot response header or DTC echo")
	}
	var records []FreezeRecord
	seen := map[byte]bool{}
	for pos := 6; pos < len(r); {
		if len(r)-pos < 2 {
			return nil, errors.New("truncated snapshot header")
		}
		number, count := r[pos], int(r[pos+1])
		pos += 2
		if !allowed[number] || seen[number] {
			return nil, errors.New("unadvertised or duplicate snapshot record")
		}
		seen[number] = true
		record := FreezeRecord{DTC: freezeDTC(dtc), Number: number, Status: r[5], Values: []FreezeValue{}}
		var err error
		record.Source = "dtc-linked"
		record.Values, pos, err = parseFreezeValues(r, pos, count, parameters)
		if err != nil {
			return nil, err
		}

		records = append(records, record)
	}
	if len(seen) != len(allowed) {
		return nil, errors.New("snapshot response omitted an advertised record")
	}
	return records, nil
}

// parseFreezeValues consumes all fields before evaluating support predicates:
// a prerequisite can follow its dependent field in the same event. The scope is
// exactly one record; other events and current live replies cannot fill gaps.
func parseFreezeValues(r []byte, pos, count int, parameters freezeParameterMap) ([]FreezeValue, int, error) {
	values := []FreezeValue{}
	ids := []uint16{}
	snapshot := P5SupportSnapshot{Advertised: map[uint16]bool{}, Bodies: map[uint16][]byte{}}
	for range count {
		if len(r)-pos < 3 {
			return nil, pos, errors.New("truncated snapshot value header")
		}
		id, n := uint16(r[pos])<<8|uint16(r[pos+1]), int(r[pos+2])
		pos += 3
		if n == 0 || n > len(r)-pos || snapshot.Advertised[id] {
			return nil, pos, errors.New("invalid snapshot value length or duplicate DID")
		}
		ids = append(ids, id)
		snapshot.Advertised[id], snapshot.Bodies[id] = true, r[pos:pos+n]
		pos += n
	}
	for _, id := range ids {
		body := snapshot.Bodies[id]
		base := FreezeValue{ID: fmt.Sprintf("%04X", id), Raw: hex.EncodeToString(body), State: "raw", Detail: "No reviewed snapshot decoder for this field."}
		fields := parameters[id]
		if len(fields) == 0 {
			values = append(values, base)
			continue
		}
		for _, p := range fields {
			v := base
			v.Name, v.SignalKey = p.Name, p.SignalKey
			state, err := EvaluateP5Support(p.supportRule(), snapshot)
			switch {
			case err != nil:
				v.State, v.Detail = "unknown", "Snapshot availability cannot be established: "+err.Error()
			case state == P5Unknown:
				v.State, v.Detail = "unknown", "The availability prerequisite is missing from this snapshot."
			case state == P5Unsupported:
				v.State, v.Detail = "unsupported", "This snapshot does not support the field or its availability flag is clear."
			default:
				decoded, err := p.Decode(body)
				unit, unitErr := p.DecodeUnit(body)
				if err == nil {
					err = unitErr
				}
				if err != nil {
					v.State, v.Detail = "error", err.Error()
				} else {
					v.Value, v.Unit, v.State, v.Detail = decoded, unit, "decoded", ""
				}
			}
			values = append(values, v)
		}
	}
	return values, pos, nil
}

// 19 05 has a separate record namespace and puts the record number before the
// DTC/status. The DTC-linked 19 04 layout must not be applied to this response.
func parseNumberedFreeze(r []byte, requested byte, parameters freezeParameterMap) ([]FreezeRecord, error) {
	if len(r) < 2 || r[0] != 0x59 || r[1] != 5 {
		return nil, errors.New("invalid numbered snapshot response header")
	}
	records := []FreezeRecord{}
	seen := map[byte]bool{}
	for pos := 2; pos < len(r); {
		if len(r)-pos < 6 {
			return nil, errors.New("truncated numbered snapshot header")
		}
		number := r[pos]
		if number < 1 || number > 14 {
			return nil, fmt.Errorf("numbered snapshot %02X is outside the reviewed 01–0E range", number)
		}
		if seen[number] || (requested != 255 && number != requested) {
			return nil, errors.New("duplicate or mismatched numbered snapshot")
		}
		seen[number] = true
		record := FreezeRecord{Source: "record-number", Number: number, DTC: freezeDTC([3]byte{r[pos+1], r[pos+2], r[pos+3]}), Status: r[pos+4]}
		count := int(r[pos+5])
		pos += 6
		var err error
		record.Values, pos, err = parseFreezeValues(r, pos, count, parameters)
		if err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	if requested != 255 && len(records) != 1 {
		return nil, errors.New("numbered response omitted requested snapshot")
	}
	return records, nil
}

func snapshotNRC(r []byte, code byte) bool { return bytes.Equal(r, []byte{0x7f, 0x19, code}) }

// ReadP5FreezeFrames performs bounded, engine-only snapshot reads. It sends only
// sessions 01/03 and read-only DTC snapshot subfunctions 03/04/05.
func ReadP5FreezeFrames(ctx context.Context, request DiagnosticRequest) (report FreezeReport, err error) {
	report = FreezeReport{State: "error", Records: []FreezeRecord{}, Paths: []FreezePath{}}
	parameters, err := freezeParameters()
	if err != nil {
		return report, err
	}
	if err = ctx.Err(); err != nil {
		return report, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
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
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if e := session(c, 1); e != nil {
			err = errors.Join(err, fmt.Errorf("restore default session: %w", e))
		}
		report.ReadAt = time.Now()
		if err != nil {
			report.State, report.Detail = "error", err.Error()
		}
	}()
	if err = session(ctx, 1); err != nil {
		return report, err
	}
	if err = session(ctx, 3); err != nil {
		return report, err
	}

	linked, linkedErr := readLinkedFreeze(ctx, exchange, parameters)
	report.Paths = append(report.Paths, linked.path)
	report.Records = append(report.Records, linked.records...)
	if linkedErr != nil {
		return report, linkedErr
	}
	numbered, numberedErr := readNumberedFreeze(ctx, exchange, parameters)
	report.Paths = append(report.Paths, numbered.path)
	report.Records = append(report.Records, numbered.records...)
	if numberedErr != nil {
		return report, numberedErr
	}
	report.State = "complete"
	report.Detail = "Stored P5 snapshots read. Values describe the recorded event, not current conditions. OBD and extended record groups are outside this preview."
	if len(report.Records) == 0 {
		report.State = "empty"
		report.Detail = "No snapshots returned by the supported P5 paths. OBD and extended record groups have not been checked."
		if linked.path.State == "unsupported" && numbered.path.State == "unsupported" {
			report.State = "unsupported"
			report.Detail = "Both P5 snapshot paths are unsupported. This does not establish that the ECU has no freeze frames."
		}
	}
	return report, nil
}

type freezeExchange func(context.Context, []byte) ([]byte, error)
type freezePathResult struct {
	path    FreezePath
	records []FreezeRecord
}

func readLinkedFreeze(ctx context.Context, exchange freezeExchange, parameters freezeParameterMap) (result freezePathResult, err error) {
	result.path = FreezePath{Name: "dtc-linked", State: "error"}
	defer func() {
		if err != nil {
			result.path.Detail = err.Error()
		}
	}()
	r, err := exchange(ctx, []byte{0x19, 3})
	if err != nil {
		return result, err
	}
	if snapshotNRC(r, 0x11) || snapshotNRC(r, 0x12) {
		result.path.State, result.path.Detail = "unsupported", "DTC-linked snapshot discovery is unsupported."
		return result, nil
	}
	keys, err := parseFreezeIdentification(r)
	if err != nil {
		return result, err
	}
	seen := map[[3]byte]bool{}
	for _, k := range keys {
		if seen[k.dtc] {
			continue
		}
		seen[k.dtc] = true
		allowed := map[byte]bool{}
		for _, candidate := range keys {
			if candidate.dtc == k.dtc {
				allowed[candidate.number] = true
			}
		}
		q := []byte{0x19, 4, k.dtc[0], k.dtc[1], k.dtc[2], 255}
		r, e := exchange(ctx, q)
		if e != nil {
			return result, e
		}
		// Observed native fallback after NRC 31; timeout/malformed replies are
		// errors rather than a reason to keep issuing more requests.
		if snapshotNRC(r, 0x31) {
			for _, candidate := range keys {
				if candidate.dtc != k.dtc {
					continue
				}
				q[5] = candidate.number
				one, e := exchange(ctx, q)
				if e != nil {
					return result, e
				}
				parsed, e := parseP5Freeze(one, k.dtc, map[byte]bool{candidate.number: true}, parameters)
				if e != nil {
					return result, fmt.Errorf("%s snapshot %d: %w", freezeDTC(k.dtc), candidate.number, e)
				}
				result.records = append(result.records, parsed...)
			}
		} else {
			parsed, e := parseP5Freeze(r, k.dtc, allowed, parameters)
			if e != nil {
				return result, fmt.Errorf("%s: %w", freezeDTC(k.dtc), e)
			}
			result.records = append(result.records, parsed...)
		}
	}
	result.path.State, result.path.Detail = "complete", "DTC-linked snapshots read."
	if len(keys) == 0 {
		result.path.State, result.path.Detail = "empty", "No DTC-linked snapshots advertised."
	}
	return result, nil
}

func readNumberedFreeze(ctx context.Context, exchange freezeExchange, parameters freezeParameterMap) (result freezePathResult, err error) {
	result.path = FreezePath{Name: "record-number", State: "error"}
	defer func() {
		if err != nil {
			result.path.Detail = err.Error()
		}
	}()
	r, err := exchange(ctx, []byte{0x19, 5, 255})
	if err != nil {
		return result, err
	}
	// Native probes the bounded base-record set after these explicit refusals.
	if snapshotNRC(r, 0x31) || snapshotNRC(r, 0x12) {
		unsupported := 0
		for n := byte(1); n <= 14; n++ {
			one, e := exchange(ctx, []byte{0x19, 5, n})
			if e != nil {
				return result, e
			}
			if snapshotNRC(one, 0x31) {
				continue
			}
			if snapshotNRC(one, 0x12) {
				unsupported++
				continue
			}
			parsed, e := parseNumberedFreeze(one, n, parameters)
			if e != nil {
				return result, fmt.Errorf("numbered snapshot %d: %w", n, e)
			}
			result.records = append(result.records, parsed...)
		}
		if unsupported == 14 {
			result.path.State, result.path.Detail = "unsupported", "Numbered snapshots are unsupported."
			return result, nil
		}
		if unsupported != 0 {
			return result, errors.New("some numbered snapshots are unsupported; the read is incomplete")
		}
	} else if snapshotNRC(r, 0x11) {
		result.path.State, result.path.Detail = "unsupported", "Numbered snapshot service is unsupported."
		return result, nil
	} else {
		result.records, err = parseNumberedFreeze(r, 255, parameters)
		if err != nil {
			return result, err
		}
	}
	result.path.State, result.path.Detail = "complete", "Numbered snapshots read; extended record groups are not included."
	if len(result.records) == 0 {
		result.path.State, result.path.Detail = "empty", "No base numbered snapshots returned."
	}
	return result, nil
}
