package diagnostics

import "testing"

func TestReplyPatternMaskedPrefix(t *testing.T) {
	p, err := NewReplyPattern("FFF000FF", "61000001")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		reply []byte
		want  bool
	}{
		{"masked bits", []byte{0x61, 0x0a, 0xff, 1}, true},
		{"following data", []byte{0x61, 0, 0, 1, 0x80}, true},
		{"short", []byte{0x61, 0, 0}, false},
		{"wrong service", []byte{0x62, 0, 0, 1}, false},
		{"significant masked bit", []byte{0x61, 0x10, 0, 1}, false},
		{"negative response", []byte{0x7f, 0x21, 0x11}, false},
		{"empty", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := p.Matches(tc.reply); got != tc.want {
				t.Fatalf("match = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestReplyPatternRejectsUnspecifiedOrImpossibleRules(t *testing.T) {
	for _, pair := range [][2]string{{"", ""}, {"FF", ""}, {"F", "1"}, {"GG", "61"}, {"00", "01"}} {
		if _, err := NewReplyPattern(pair[0], pair[1]); err == nil {
			t.Fatalf("accepted invalid rule %q", pair)
		}
	}
	if (ReplyPattern{}).Matches([]byte{0x7e, 0}) {
		t.Fatal("unspecified protocol-default rule matched a reply")
	}
}

func TestTacomaConnectionReferencesPreserveProtocolDefaults(t *testing.T) {
	catalog, err := Configurations()
	if err != nil {
		t.Fatal(err)
	}
	defaults, explicit := 0, 0
	for _, c := range catalog.Configurations {
		if c.Key != 12044 {
			continue
		}
		for _, g := range c.Groups {
			for _, e := range g.Candidates {
				r := e.Connection
				if r.Mode == "protocol_default" {
					defaults++
					if r.FrameKey != 0 || r.SettingsKey != 9 || r.Frame.Request != "" {
						t.Fatalf("unexpected default: %+v", r)
					}
				} else {
					explicit++
					if e.Number != 59 || r.Frame.Request != "2100" || r.Frame.ReceiveMask != "FFFF" || r.Frame.ReceiveCheck != "6100" {
						t.Fatalf("unexpected explicit check: %+v", e)
					}
				}
				r.Settings.RetryCount++
				if r.validate() == nil {
					t.Fatal("accepted settings inconsistent with raw source")
				}
			}
		}
	}
	if defaults != 28 || explicit != 1 {
		t.Fatalf("default=%d explicit=%d", defaults, explicit)
	}
}
