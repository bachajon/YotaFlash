package diagnostics

import (
	"bytes"
	_ "embed"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
)

//go:embed data/tacoma-discovery-routes.json
var routesJSON []byte

type InitializationReference struct {
	FunctionID        int             `json:"function_id"`
	FunctionSourceRow int             `json:"function_source_row"`
	FrameKey          int             `json:"frame_key"`
	Frame             ConnectionFrame `json:"frame"`
	ReplyRule         string          `json:"reply_rule"`
}

type RouteReference struct {
	ECUNumber        int                      `json:"ecu_number"`
	BusID            int                      `json:"bus_id"`
	ProtocolCode     int                      `json:"category_protocol_code"`
	SourceRow        int                      `json:"protocol_source_row"`
	Raw              string                   `json:"protocol_raw"`
	Address          uint16                   `json:"ecu_address"`
	Addressing       string                   `json:"addressing"`
	ResponseID       *uint16                  `json:"response_id"`
	AddressExtension *uint8                   `json:"address_extension"`
	Initialization   *InitializationReference `json:"initialization"`
}

type RouteCatalog struct {
	SchemaVersion int              `json:"schema_version"`
	Executable    bool             `json:"executable"`
	SourceSHA256  string           `json:"source_sha256"`
	Evidence      string           `json:"evidence"`
	Routes        []RouteReference `json:"routes"`
}

// Routes returns provenance-bearing references. Only the constrained plan
// builder below may select their reviewed TesterPresent initialization fields.
func Routes() (*RouteCatalog, error) {
	var c RouteCatalog
	d := json.NewDecoder(bytes.NewReader(routesJSON))
	d.DisallowUnknownFields()
	if err := d.Decode(&c); err != nil {
		return nil, err
	}
	if c.SchemaVersion != 1 || c.Executable || c.Evidence == "" {
		return nil, errors.New("invalid route catalog")
	}
	seen := map[[2]int]bool{}
	for _, r := range c.Routes {
		key := [2]int{r.ECUNumber, r.BusID}
		if seen[key] {
			return nil, fmt.Errorf("duplicate route %v", key)
		}
		seen[key] = true
		if err := r.validate(); err != nil {
			return nil, fmt.Errorf("route %v: %w", key, err)
		}
	}
	return &c, nil
}

func (r RouteReference) validate() error {
	raw, err := hex.DecodeString(r.Raw)
	if err != nil || len(raw) != 28 || int(binary.LittleEndian.Uint16(raw)) != r.ECUNumber ||
		int(raw[24]) != r.BusID || binary.LittleEndian.Uint16(raw[8:10]) != r.Address {
		return errors.New("route disagrees with protocol source")
	}
	if r.Addressing == "unresolved" {
		if r.Initialization != nil || r.ResponseID != nil || r.AddressExtension != nil {
			return errors.New("unresolved route claims a CAN probe")
		}
		return nil
	}
	if r.ProtocolCode != 4 && r.ProtocolCode != 20 {
		return errors.New("unreviewed protocol category")
	}
	if r.Address == 0 || r.Address > 0x7ff || r.Address&8 != 0 || r.ResponseID == nil || *r.ResponseID != r.Address|8 {
		return errors.New("invalid physical CAN route")
	}
	switch r.Addressing {
	case "normal_can":
		if r.BusID != 0x12 || r.AddressExtension != nil {
			return errors.New("invalid normal addressing")
		}
	case "extended_can":
		if r.BusID != 0x22 || r.AddressExtension == nil || uint16(*r.AddressExtension) != binary.LittleEndian.Uint16(raw[10:12]) {
			return errors.New("invalid extended addressing")
		}
	default:
		return errors.New("unknown addressing")
	}
	i := r.Initialization
	if i == nil || i.FunctionID != 0x67 || i.ReplyRule != "positive_service" ||
		(i.Frame.Request != "3E" && i.Frame.Request != "3E00") || i.Frame.ReceiveCheck != "7E" || i.Frame.ReceiveMask != "" {
		return errors.New("unreviewed initialization check")
	}
	return nil
}

type CandidateIdentity struct {
	Number int    `json:"ecu_number"`
	Name   string `json:"name"`
	Group  string `json:"group"`
}

type PlannedProbe struct {
	Route      RouteReference      `json:"route"`
	Candidates []CandidateIdentity `json:"candidates"`
}

type SkippedCandidate struct {
	Candidate CandidateIdentity `json:"candidate"`
	Reason    string            `json:"reason"`
}

type ConfigurationPlan struct {
	ConfigurationKey int                `json:"configuration_key"`
	Probes           []PlannedProbe     `json:"probes"`
	Skipped          []SkippedCandidate `json:"skipped"`
}

// PlanConfiguration deduplicates physical checks, not logical ECU functions.
// Multiple candidates on one responding route still need capability discovery.
func PlanConfiguration(key int) (ConfigurationPlan, error) {
	plans, err := ConfigurationPlans()
	if err != nil {
		return ConfigurationPlan{}, err
	}
	plan, ok := plans[key]
	if !ok {
		return ConfigurationPlan{}, fmt.Errorf("unknown configuration %d", key)
	}
	return plan, nil
}

// ConfigurationPlans resolves the catalog once per call. Plans describe routes;
// returning one does not authorize or execute a vehicle operation.
func ConfigurationPlans() (map[int]ConfigurationPlan, error) {
	c, err := Configurations()
	if err != nil {
		return nil, err
	}
	routes, err := Routes()
	if err != nil {
		return nil, err
	}
	if routes.SourceSHA256 != c.SourceSHA256 {
		return nil, errors.New("configuration/route source mismatch")
	}
	byECU := map[[2]int]RouteReference{}
	for _, r := range routes.Routes {
		byECU[[2]int{r.ECUNumber, r.BusID}] = r
	}
	plans := make(map[int]ConfigurationPlan, len(c.Configurations))
	for _, configuration := range c.Configurations {
		plan, err := planConfiguration(configuration, byECU)
		if err != nil {
			return nil, err
		}
		plans[configuration.Key] = plan
	}
	return plans, nil
}

func planConfiguration(configuration Configuration, byECU map[[2]int]RouteReference) (ConfigurationPlan, error) {
	plan := ConfigurationPlan{ConfigurationKey: configuration.Key, Probes: []PlannedProbe{}, Skipped: []SkippedCandidate{}}
	byRoute := map[string]int{}
	for _, group := range configuration.Groups {
		for _, ecu := range group.Candidates {
			member := CandidateIdentity{Number: ecu.Number, Name: ecu.Name, Group: group.Name}
			r, ok := byECU[[2]int{ecu.Number, ecu.Connection.BusID}]
			if !ok || r.ProtocolCode != ecu.ProtocolCode {
				return plan, fmt.Errorf("missing or inconsistent route for ECU %d", ecu.Number)
			}
			if r.Addressing == "unresolved" {
				plan.Skipped = append(plan.Skipped, SkippedCandidate{member, "Legacy protocol route is not implemented; not probed."})
				continue
			}
			ae := -1
			if r.AddressExtension != nil {
				ae = int(*r.AddressExtension)
			}
			id := fmt.Sprintf("%X/%X/%d/%s/%d", r.Address, *r.ResponseID, ae, r.Initialization.Frame.Request, r.ProtocolCode)
			if i, ok := byRoute[id]; ok {
				plan.Probes[i].Candidates = append(plan.Probes[i].Candidates, member)
				continue
			}
			byRoute[id] = len(plan.Probes)
			plan.Probes = append(plan.Probes, PlannedProbe{Route: r, Candidates: []CandidateIdentity{member}})
		}
	}
	return plan, nil
}
