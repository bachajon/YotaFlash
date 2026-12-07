package registry

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"
)

// GatewayProfile records CUW configuration, not the presence of vehicle
// modules. Runtime E9/5F replies remain authoritative even on known hardware.
type GatewayProfile struct {
	ID                string   `json:"id"`
	Protocol          string   `json:"protocol"`
	CPUType           string   `json:"cpu_type"`
	Writer            string   `json:"writer"`
	Preparation       []string `json:"preparation"`
	CycleBetweenCores bool     `json:"cycle_between_cores"`
}

// GatewayObservation separates a capture's environment and outcome from the
// programming strategy. A seed observed is not a completed authentication.
type GatewayObservation struct {
	Hardware     string   `json:"hardware,omitempty"` // live engine DID 0105, never a gateway part number
	Calibrations []string `json:"calibrations"`
	CUWSHA256    string   `json:"cuw_sha256,omitempty"`
	Environment  string   `json:"environment"` // vehicle or bench
	IgnitionE9   string   `json:"ignition_e9"` // unknown, silent, acknowledged
	Gateway5F    string   `json:"gateway_5f"`  // unknown, silent, seed-observed, authenticated
	Evidence     string   `json:"evidence"`    // shareable provenance; no VIN or local path
}

type gatewayCatalogue struct {
	Version int `json:"version"`
	Source  struct {
		CUWVersion       string `json:"cuw_version"`
		ExecutableSHA256 string `json:"executable_sha256"`
		Evidence         string `json:"evidence"`
	} `json:"source"`
	Profiles     []GatewayProfile     `json:"profiles"`
	Observations []GatewayObservation `json:"observations"`
}

//go:embed gateway_profiles.json
var gatewayJSON []byte
var gateways gatewayCatalogue

func loadGatewayProfiles() error {
	if err := json.Unmarshal(gatewayJSON, &gateways); err != nil {
		return err
	}
	return validateGatewayCatalogue(gateways, calibrations)
}

func validateGatewayCatalogue(c gatewayCatalogue, entries []Entry) error {
	if c.Version != 1 {
		return fmt.Errorf("unsupported gateway registry version %d", c.Version)
	}
	profiles := map[string]bool{}
	for _, p := range c.Profiles {
		if p.ID == "" || profiles[p.ID] || p.Protocol == "" || p.CPUType == "" || p.Writer == "" || len(p.Preparation) == 0 {
			return fmt.Errorf("invalid or duplicate gateway profile %q", p.ID)
		}
		profiles[p.ID] = true
	}
	packages := map[string]bool{}
	for _, e := range entries {
		for _, ref := range e.CUWs {
			packages[ref.SHA256] = true
			if ref.ProgrammingProfile != "" && !profiles[ref.ProgrammingProfile] {
				return fmt.Errorf("%s refers to missing gateway profile %q", e.ID, ref.ProgrammingProfile)
			}
		}
	}
	for _, o := range c.Observations {
		if o.Environment != "bench" && o.Environment != "vehicle" {
			return fmt.Errorf("invalid gateway environment %q", o.Environment)
		}
		if !slices.Contains([]string{"unknown", "silent", "acknowledged"}, o.IgnitionE9) ||
			!slices.Contains([]string{"unknown", "silent", "seed-observed", "authenticated"}, o.Gateway5F) || len(o.Calibrations) == 0 || o.Evidence == "" {
			return fmt.Errorf("incomplete gateway observation for %q", o.Hardware)
		}
		if o.CUWSHA256 != "" && !packages[o.CUWSHA256] {
			return fmt.Errorf("unknown observed CUW %q", o.CUWSHA256)
		}
	}
	return nil
}

// GatewayProfileNamed returns the recovered CUW profile. A missing profile is
// unknown; it never means gateway-free or permits skipping preparation.
func GatewayProfileNamed(id string) *GatewayProfile {
	load()
	for _, p := range gateways.Profiles {
		if p.ID == id {
			p.Preparation = slices.Clone(p.Preparation)
			return &p
		}
	}
	return nil
}

// GatewayProfileForCUW joins a verified package hash and module (engine or
// transmission) to its CUW profile. It does not guess from an ECU's flash size.
func GatewayProfileForCUW(sha, module string) *GatewayProfile {
	load()
	for _, e := range byCUW[sha] {
		for _, r := range e.CUWs {
			if r.SHA256 == sha && r.Attachment == module {
				return GatewayProfileNamed(r.ProgrammingProfile)
			}
		}
	}
	return nil
}

// GatewayObservations returns only evidence matching BOTH the engine hardware
// ID and installed calibration. Empty results mean unknown, not absent.
func GatewayObservations(hardware, calibration string) []GatewayObservation {
	load()
	var out []GatewayObservation
	for _, o := range gateways.Observations {
		if o.Hardware == hardware && slices.Contains(o.Calibrations, calibration) {
			o.Calibrations = slices.Clone(o.Calibrations)
			out = append(out, o)
		}
	}
	return out
}
