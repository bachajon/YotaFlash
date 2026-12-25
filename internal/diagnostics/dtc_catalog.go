package diagnostics

import (
	"bytes"
	"cmp"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"sync"

	"github.com/bachajon/YotaFlash/internal/ecu"
)

//go:embed data/p5-*-dtc-reference.json
var dtcFiles embed.FS

type dtcReference struct {
	SchemaVersion int                `json:"schema_version"`
	Executable    bool               `json:"executable"`
	Module        string             `json:"module"`
	SourceSHA256  string             `json:"source_sha256"`
	StringsSHA256 string             `json:"expanded_strings_sha256"`
	Scope         string             `json:"scope"`
	Limitations   []string           `json:"limitations"`
	Records       []dtcRecord        `json:"records"`
	StatusMasks   []dtcMaskReference `json:"status_masks"`
}

type dtcRecord struct {
	SourceRow      int       `json:"source_row"`
	ID             string    `json:"id"`
	Key            uint32    `json:"key"`
	Name           string    `json:"name"`
	FailureType    string    `json:"failure_type"`
	Comment        string    `json:"comment"`
	LabelIDs       [3]uint32 `json:"label_ids"`
	DisplayEnabled bool      `json:"display_enabled"`
	ExceptionID    uint16    `json:"exception_id"`
	ExceptionFlag  byte      `json:"exception_flag"`
	MetadataBytes  string    `json:"raw_bytes_62_65"`
	RawRecord      string    `json:"raw_record"`
}

type dtcMaskReference struct {
	SourceRow     int    `json:"source_row"`
	Key           uint32 `json:"key"`
	SecondaryKey  uint16 `json:"secondary_key"`
	ExceptionID   uint16 `json:"exception_id"`
	ExceptionFlag byte   `json:"exception_flag"`
	MatchMask     byte   `json:"match_mask"`
	MatchValue    byte   `json:"match_value"`
	RawRecord     string `json:"raw_record"`
}

// DTCDescription is a reference attached only to an exact reported UDS code.
// It does not imply that a fault applies to a vehicle or that a snapshot exists.
type DTCDescription struct {
	Name         string `json:"name"`
	FailureType  string `json:"failure_type,omitempty"`
	Comment      string `json:"comment,omitempty"`
	Module       string `json:"module"`
	SourceSHA256 string `json:"source_sha256"`
	SourceRow    int    `json:"source_row"`
}

type dtcIndex struct {
	reference dtcReference
	byKey     map[uint32][]dtcRecord
}

// DTCReferenceSummary exposes provenance and coverage without exposing raw
// rows as executable operations.
type DTCReferenceSummary struct {
	Module        string `json:"module"`
	Records       int    `json:"records"`
	DistinctCodes int    `json:"distinct_codes"`
	SourceSHA256  string `json:"source_sha256"`
	StringsSHA256 string `json:"expanded_strings_sha256"`
	Executable    bool   `json:"executable"`
	Scope         string `json:"scope"`
}

func loadDTCReference(r io.Reader, module string) (*dtcIndex, error) {
	d := json.NewDecoder(r)
	d.DisallowUnknownFields()
	var ref dtcReference
	if err := d.Decode(&ref); err != nil {
		return nil, err
	}
	var trailing any
	if err := d.Decode(&trailing); err != io.EOF {
		return nil, fmt.Errorf("DTC catalog has trailing data")
	}
	if ref.SchemaVersion != 1 || ref.Executable || ref.Module != module || !validDTCModule(module) {
		return nil, fmt.Errorf("unsupported DTC reference scope")
	}
	for _, hash := range []string{ref.SourceSHA256, ref.StringsSHA256} {
		if b, err := hex.DecodeString(hash); err != nil || len(b) != 32 {
			return nil, fmt.Errorf("invalid DTC source hash")
		}
	}
	c := &dtcIndex{reference: ref, byKey: make(map[uint32][]dtcRecord)}
	for i, row := range ref.Records {
		id := fmt.Sprintf("%s-%02X", ecu.DTCCode(byte(row.Key>>16), byte(row.Key>>8)), byte(row.Key))
		if row.SourceRow != i || row.Key > 0xffffff || row.ID != id {
			return nil, fmt.Errorf("invalid DTC row %d", i)
		}
		if raw, err := hex.DecodeString(row.RawRecord); err != nil || len(raw) != 68 {
			return nil, fmt.Errorf("invalid DTC raw record %d", i)
		}
		c.byKey[row.Key] = append(c.byKey[row.Key], row)
	}
	return c, nil
}

func validDTCModule(module string) bool {
	if module == "" {
		return false
	}
	for _, ch := range module {
		if (ch < 'a' || ch > 'z') && (ch < '0' || ch > '9') && ch != '_' && ch != '-' {
			return false
		}
	}
	return true
}

func (c *dtcIndex) lookup(key uint32) (DTCDescription, bool) {
	rows := c.byKey[key]
	// Even an unconditional row cannot override a second, conditional variant
	// until the applicability selector is established for the current vehicle.
	if len(rows) != 1 || rows[0].ExceptionID != 0 || rows[0].ExceptionFlag != 0 || !rows[0].DisplayEnabled || rows[0].Name == "" {
		return DTCDescription{}, false
	}
	r := rows[0]
	return DTCDescription{r.Name, r.FailureType, r.Comment, c.reference.Module, c.reference.SourceSHA256, r.SourceRow}, true
}

var dtcCatalogs = sync.OnceValues(func() (map[string]*dtcIndex, error) {
	indexes := make(map[string]*dtcIndex)
	for _, module := range []string{"engine", "transmission", "abs", "a_b_can", "a_c", "brk_bst", "centralgw", "epb", "jbunity", "meter", "psc"} {
		data, err := dtcFiles.ReadFile("data/p5-" + module + "-dtc-reference.json")
		if err != nil {
			return nil, err
		}
		indexes[module], err = loadDTCReference(bytes.NewReader(data), module)
		if err != nil {
			return nil, err
		}
	}
	return indexes, nil
})

// DescribeP5DTC uses an exact three-byte key in a caller-selected module catalog.
// Unknown modules, codes and unresolved variants remain undescribed. There is
// deliberately no base-code fallback across failure types or module catalogs.
func DescribeP5DTC(module string, code [3]byte) (DTCDescription, bool) {
	indexes, err := dtcCatalogs()
	if err != nil || indexes[module] == nil {
		return DTCDescription{}, false
	}
	return indexes[module].lookup(uint32(code[0])<<16 | uint32(code[1])<<8 | uint32(code[2]))
}

// DescribeP5DTCID performs an exact lookup of a rendered P5 identifier such as
// P0555-12. It is reference-only and never falls back to the base code.
func DescribeP5DTCID(module, id string) (DTCDescription, bool) {
	indexes, err := dtcCatalogs()
	if err != nil || indexes[module] == nil {
		return DTCDescription{}, false
	}
	for _, rows := range indexes[module].byKey {
		for _, row := range rows {
			if row.ID != id {
				continue
			}
			if row.ExceptionID != 0 || row.ExceptionFlag != 0 || !row.DisplayEnabled || row.Name == "" {
				return DTCDescription{}, false
			}
			return DTCDescription{row.Name, row.FailureType, row.Comment, indexes[module].reference.Module, indexes[module].reference.SourceSHA256, row.SourceRow}, true
		}
	}
	return DTCDescription{}, false
}

func DTCReferenceSummaries() ([]DTCReferenceSummary, error) {
	indexes, err := dtcCatalogs()
	if err != nil {
		return nil, err
	}
	result := make([]DTCReferenceSummary, 0, len(indexes))
	for _, index := range indexes {
		result = append(result, DTCReferenceSummary{
			Module: index.reference.Module, Records: len(index.reference.Records),
			DistinctCodes: len(index.byKey), SourceSHA256: index.reference.SourceSHA256,
			StringsSHA256: index.reference.StringsSHA256, Executable: index.reference.Executable,
			Scope: index.reference.Scope,
		})
	}
	slices.SortFunc(result, func(a, b DTCReferenceSummary) int { return cmp.Compare(a.Module, b.Module) })
	return result, nil
}
