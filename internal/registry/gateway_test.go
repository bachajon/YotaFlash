package registry

import (
	"encoding/hex"
	"encoding/json"
	"testing"
)

func TestGatewayRegistryJoins(t *testing.T) {
	if err := Err(); err != nil {
		t.Fatal(err)
	}
	sha := Calibration("89663-04B33-").CUWs[0].SHA256
	for module, want := range map[string]string{"engine": "0P5-CAN86", "transmission": "0P5-CAN89"} {
		p := GatewayProfileForCUW(sha, module)
		if p == nil || p.ID != want || p.CycleBetweenCores || len(p.Preparation) != 2 {
			t.Fatalf("%s: %+v", module, p)
		}
	}
	sha15 := Calibration("89663-04B04-").CUWs[0].SHA256
	if p := GatewayProfileForCUW(sha15, "engine"); p == nil || p.ID != "0P5-CAN87" {
		t.Fatalf("1.5 MiB profile: %+v", p)
	}
	for _, q := range [][2]string{{"unknown", "engine"}, {sha, "abs"}} {
		if GatewayProfileForCUW(q[0], q[1]) != nil {
			t.Fatal("guessed unknown profile")
		}
	}
	o := GatewayObservations("04L01", "89663-04B31-")
	if len(o) != 1 || o[0].Environment != "vehicle" || o[0].Gateway5F != "seed-observed" || o[0].IgnitionE9 != "unknown" {
		t.Fatalf("%+v", o)
	}
	if len(GatewayObservations("04L03", "89663-04B31-")) != 0 || len(GatewayObservations("04L01", "89663-04B83-")) != 0 {
		t.Fatal("inferred hardware/calibration observation")
	}
	// Mutating a caller's result cannot change future preparation metadata.
	p := GatewayProfileNamed("0P5-CAN86")
	p.Preparation[0] = "skip"
	if GatewayProfileNamed(p.ID).Preparation[0] == "skip" {
		t.Fatal("mutable profile escaped")
	}
	o[0].Calibrations[0] = "bad"
	if len(GatewayObservations("04L01", "89663-04B31-")) != 1 {
		t.Fatal("mutable observation escaped")
	}
}

func TestGatewayRegistryValidation(t *testing.T) {
	var original gatewayCatalogue
	if err := json.Unmarshal(gatewayJSON, &original); err != nil {
		t.Fatal(err)
	}
	if h, err := hex.DecodeString(original.Source.ExecutableSHA256); err != nil || len(h) != 32 || original.Source.CUWVersion == "" {
		t.Fatal("missing binary provenance")
	}
	for _, kind := range []string{"version", "duplicate", "dangling profile", "environment", "status", "unknown package"} {
		t.Run(kind, func(t *testing.T) {
			var c gatewayCatalogue
			_ = json.Unmarshal(gatewayJSON, &c)
			entries := []Entry{{ID: "test", CUWs: []CUWRef{{SHA256: c.Observations[0].CUWSHA256, ProgrammingProfile: "0P5-CAN86"}}}}
			switch kind {
			case "version":
				c.Version = 2
			case "duplicate":
				c.Profiles = append(c.Profiles, c.Profiles[0])
			case "dangling profile":
				entries[0].CUWs[0].ProgrammingProfile = "missing"
			case "environment":
				c.Observations[0].Environment = "all vehicles"
			case "status":
				c.Observations[0].Gateway5F = "assumed"
			case "unknown package":
				c.Observations[0].CUWSHA256 = "unknown"
			}
			if err := validateGatewayCatalogue(c, entries); err == nil {
				t.Fatal("invalid catalogue accepted")
			}
		})
	}
}
