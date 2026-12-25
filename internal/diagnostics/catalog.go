// Package diagnostics holds evidence-backed diagnostic catalogs. Reference
// records are deliberately separate from executable operations.
package diagnostics

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"sort"
)

//go:embed data/tacoma-bdc-reference.json
var referenceJSON []byte

type ECUSetting struct {
	Number            int     `json:"ECUNo"`
	Name              string  `json:"Name"`
	DatabaseFile      string  `json:"DatabaseFile"`
	LabelID           int     `json:"LabelID"`
	Address           string  `json:"Address"`
	FunctionalAddress *string `json:"FuncAddress"`
	Phase             int     `json:"Phase"`
	BlockSize         int     `json:"BS"`
	SeparationTime    int     `json:"STmin"`
	P2Max             int     `json:"P2_MAX"`
	PendingP2Max      int     `json:"PENDING_P2_MAX"`
}

type Setting struct {
	VINPattern     string `json:"VIN"`
	Number         int    `json:"SettingNo"`
	ECUNumber      int    `json:"ECUNo"`
	ConnectionType int    `json:"ConnectionType"`
	Value          string `json:"SettingValue"`
}

type Reference struct {
	SchemaVersion  int            `json:"schema_version"`
	Executable     bool           `json:"executable"`
	Source         string         `json:"source"`
	Method         string         `json:"method"`
	Selection      string         `json:"selection"`
	Scope          string         `json:"scope"`
	ExtractSHA256  string         `json:"source_extract_sha256"`
	Limitations    []string       `json:"limitations"`
	ECUs           []ECUSetting   `json:"ecu_settings"`
	Settings       []Setting      `json:"settings"`
	CategorySource CategorySource `json:"category_source"`
}

type CategorySource struct {
	File          string `json:"file"`
	SHA256        string `json:"sha256"`
	StringsSHA256 string `json:"expanded_strings_sha256"`
	Selector      string `json:"selector"`
}

// Catalog is immutable after construction. Its indexes contain only reference
// records: they never authorize a wire request.
type Catalog struct {
	reference Reference
	byECU     map[int][]Setting
}

func Load(r io.Reader) (*Catalog, error) {
	d := json.NewDecoder(r)
	d.DisallowUnknownFields()
	c := &Catalog{byECU: make(map[int][]Setting)}
	if err := d.Decode(&c.reference); err != nil {
		return nil, err
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("catalog contains trailing data")
	}
	if c.reference.SchemaVersion != 1 || c.reference.Executable {
		return nil, fmt.Errorf("unsupported reference catalog version or executable flag")
	}
	known := make(map[int]bool)
	for _, e := range c.reference.ECUs {
		if e.Number <= 0 || e.Address == "" || known[e.Number] {
			return nil, fmt.Errorf("invalid or duplicate ECU %d", e.Number)
		}
		known[e.Number] = true
	}
	seen := make(map[string]bool)
	for _, s := range c.reference.Settings {
		key := fmt.Sprintf("%s/%d/%d/%d", s.VINPattern, s.ECUNumber, s.Number, s.ConnectionType)
		if !known[s.ECUNumber] || s.Number <= 0 || s.VINPattern == "" || s.Value == "" || seen[key] {
			return nil, fmt.Errorf("invalid or duplicate setting %s", key)
		}
		seen[key] = true
		c.byECU[s.ECUNumber] = append(c.byECU[s.ECUNumber], s)
	}
	return c, nil
}

// Settings returns an independent copy so callers cannot change the catalog.
func (c *Catalog) Settings(ecu int) []Setting { return append([]Setting(nil), c.byECU[ecu]...) }

func (c *Catalog) ECUNumbers() []int {
	ids := make([]int, 0, len(c.reference.ECUs))
	for _, e := range c.reference.ECUs {
		ids = append(ids, e.Number)
	}
	sort.Ints(ids)
	return ids
}

func (c *Catalog) MarshalJSON() ([]byte, error) { return json.Marshal(c.reference) }

var Default, defaultError = Load(bytes.NewReader(referenceJSON))

// Err reports an invalid embedded catalog without silently enabling partial data.
func Err() error { return defaultError }
