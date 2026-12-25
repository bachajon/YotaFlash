package diagnostics

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
)

func TestPowertrainStatusProfileAndParser(t *testing.T) {
	for _, module := range []string{"engine", "transmission"} {
		p, err := P5FaultProfile(module)
		if err != nil || p.RequestMask != 13 || len(p.Rules) != 3 {
			t.Fatalf("%+v %v", p, err)
		}
		available, faults, err := parseP5FaultReport(freezeHex("5902FF00101301017100042120140821201F0D"), module, p)
		if err != nil || available != 255 || len(faults) != 4 {
			t.Fatalf("%+v %v", faults, err)
		}
		for i, want := range [][]string{{"set", "clear", "clear"}, {"clear", "set", "clear"}, {"clear", "clear", "set"}, {"set", "set", "set"}} {
			for j, s := range faults[i].Status {
				if s.State != want[j] {
					t.Fatal(faults)
				}
			}
			if faults[i].Description != nil && faults[i].Description.Module != module {
				t.Fatal("description crossed modules")
			}
		}
		_, faults, err = parseP5FaultReport(freezeHex("59020801710008"), module, p)
		if err != nil || faults[0].Status[0].State != "unavailable" || faults[0].Status[1].State != "unavailable" || faults[0].Status[2].State != "set" {
			t.Fatalf("%+v %v", faults, err)
		}
		for _, bad := range []string{"", "5903FF", "5902FF01", "5902FF00101301FF", "5902FF0010130100101301", "59020800101301", "5902FF00101320"} {
			if _, _, err := parseP5FaultReport(freezeHex(bad), module, p); err == nil {
				t.Fatalf("accepted %s", bad)
			}
		}
	}
	if _, err := P5FaultProfile("body"); err == nil {
		t.Fatal("unreviewed module accepted")
	}
}

func TestP5BodyFaultProfilesRetainNativeStatusMasks(t *testing.T) {
	for _, module := range []string{"abs", "a_b_can", "a_c", "brk_bst", "centralgw", "epb", "jbunity", "meter", "psc"} {
		profile, err := P5FaultProfile(module)
		if err != nil {
			t.Fatalf("%s: %v", module, err)
		}
		if profile.RequestMask != 0x19 || len(profile.Rules) != 3 {
			t.Fatalf("%s profile = %+v", module, profile)
		}
		available, faults, err := parseP5FaultReport(freezeHex("5902FF00101301"), module, profile)
		if err != nil || available != 0xff || len(faults) != 1 || len(faults[0].Status) != 3 {
			t.Fatalf("%s parsed body reply = available %02X faults %+v err %v", module, available, faults, err)
		}
		if faults[0].Status[0].State != "set" || faults[0].Status[1].State != "clear" || faults[0].Status[2].State != "clear" {
			t.Fatalf("%s body status = %+v", module, faults[0].Status)
		}
	}
}

func TestParseBodyFaultReportUsesModuleProfileOffline(t *testing.T) {
	reply := []byte{0x59, 0x02, 0x19, 0x01, 0x71, 0x00, 0x01}
	available, faults, err := ParseP5FaultReport(reply, "abs")
	if err != nil || available != 0x19 || len(faults) != 1 {
		t.Fatalf("body response parse = available %02X faults %+v err %v", available, faults, err)
	}
	if faults[0].ID != "P0171-00" || len(faults[0].Status) != 3 {
		t.Fatalf("unexpected body fault: %+v", faults[0])
	}
	if _, _, err := ParseP5FaultReport(reply, "not-a-module"); err == nil {
		t.Fatal("unknown module accepted by offline parser")
	}
}

func TestPowertrainIndependentModulesAndLifecycle(t *testing.T) {
	var queries []string
	report, err := ReadPowertrainFaults(context.Background(), func(ctx context.Context, module string, q []byte) ([]byte, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("unbounded exchange")
		}
		key := fmt.Sprintf("%s:%X", module, q)
		queries = append(queries, key)
		if q[0] == 0x10 {
			return []byte{0x50, q[1]}, nil
		}
		if module == "engine" {
			return freezeHex("5902FF00101301"), nil
		}
		return freezeHex("5902FF07151408"), nil
	})
	if err != nil || report.State != "complete" || len(report.Modules) != 2 {
		t.Fatalf("%+v %v", report, err)
	}
	want := []string{"engine:1001", "engine:1003", "engine:19020D", "engine:1001", "transmission:1001", "transmission:1003", "transmission:19020D", "transmission:1001"}
	if !reflect.DeepEqual(queries, want) {
		t.Fatal(queries)
	}
	if report.Modules[0].Faults[0].ID != "P0010-13" || report.Modules[1].Faults[0].ID != "P0715-14" {
		t.Fatal(report)
	}
	for _, m := range report.Modules {
		if m.Cleanup != "default_session" || m.Finished.Before(m.Started) || m.Started.IsZero() {
			t.Fatal(m)
		}
	}
	if report.Finished.Before(report.Started) {
		t.Fatal("invalid report timestamps")
	}
}

func TestPowertrainFailureDoesNotBecomeCleanModule(t *testing.T) {
	for _, mode := range []string{"empty", "refusal", "timeout", "malformed", "bad-session", "cleanup", "unsupported", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			defaults := 0
			report, err := ReadPowertrainFaults(ctx, func(ctx context.Context, module string, q []byte) ([]byte, error) {
				if ctx.Err() != nil {
					t.Fatal("request sent with cancelled context")
				}
				if module == "transmission" {
					if q[0] == 0x10 {
						return []byte{0x50, q[1]}, nil
					}
					return freezeHex("5902FF07151408"), nil
				}
				if q[0] == 0x10 {
					if q[1] == 1 {
						defaults++
						if mode == "cleanup" && defaults == 2 {
							return nil, errors.New("disconnected")
						}
					}
					if q[1] == 3 && mode == "bad-session" {
						return freezeHex("7F1022"), nil
					}
					return []byte{0x50, q[1]}, nil
				}
				switch mode {
				case "refusal":
					return freezeHex("7F1912"), nil
				case "timeout":
					return nil, context.DeadlineExceeded
				case "malformed":
					return freezeHex("5902FF0010"), nil
				case "unsupported":
					return freezeHex("590200"), nil
				case "cancel":
					cancel()
					return nil, context.Canceled
				}
				return freezeHex("5902FF"), nil
			})
			first := report.Modules[0]
			if mode == "empty" {
				if err != nil || first.State != "complete" || len(first.Faults) != 0 {
					t.Fatal(report, err)
				}
			} else if err == nil || report.State == "complete" || first.State == "complete" {
				t.Fatal("failure reported clean", report, err)
			}
			if defaults != 2 {
				t.Fatalf("cleanup not attempted: %d", defaults)
			}
			if mode == "cleanup" {
				if first.Cleanup != "unconfirmed" {
					t.Fatal(first)
				}
			} else if first.Cleanup != "default_session" {
				t.Fatal(first)
			}
			if mode == "cancel" {
				if report.State != "cancelled" || report.Modules[1].State != "not_checked" {
					t.Fatal(report)
				}
			} else if report.Modules[1].State != "complete" || len(report.Modules[1].Faults) != 1 {
				t.Fatal("failure erased independent module", report)
			}
		})
	}
}

func TestPowertrainPrecancelDoesNotTouchTransport(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	report, err := ReadPowertrainFaults(ctx, func(context.Context, string, []byte) ([]byte, error) {
		t.Fatal("request after cancellation")
		return nil, nil
	})
	if !errors.Is(err, context.Canceled) || report.State != "cancelled" {
		t.Fatal(report, err)
	}
	for _, m := range report.Modules {
		if m.State != "not_checked" {
			t.Fatal(m)
		}
	}
}
