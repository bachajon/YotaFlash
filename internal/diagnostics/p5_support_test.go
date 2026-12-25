package diagnostics

import "testing"

func TestP5SupportFlagAndConditionalFields(t *testing.T) {
	// Identical values, with only availability bits changed. The descriptor
	// fields come from the reviewed shared Engine P5 records.
	for _, enabled := range []bool{false, true} {
		flags := byte(0)
		want := P5Unsupported
		if enabled {
			flags, want = 0x1b, P5Supported
		}
		snapshot := P5SupportSnapshot{
			Advertised: map[uint16]bool{0x165f: true, 0x1f6d: true},
			Bodies: map[uint16][]byte{
				0x165f: {flags & 1, 1},
				0x1f6d: {flags, 0, 100, 0, 90, 0, 0, 30, 0, 25},
			},
		}
		rules := []P5SupportRule{{DataID: 0x165f, Mode: 1, FirstBit: 15, LastBit: 15}}
		for _, field := range [][3]uint16{{8, 23, 7}, {24, 39, 6}, {48, 63, 4}, {64, 79, 3}} {
			rules = append(rules, P5SupportRule{DataID: 0x1f6d, Mode: 2, FirstBit: field[0], LastBit: field[1], Condition: &P5BitCondition{DataID: 0x1f6d, FirstBit: field[2], LastBit: field[2]}})
		}
		for _, rule := range rules {
			got, err := EvaluateP5Support(rule, snapshot)
			if err != nil || got != want {
				t.Fatalf("enabled=%v rule=%+v: %s %v; want %s", enabled, rule, got, err, want)
			}
		}
	}
}

func TestP5SupportRequiresEvidenceAndBounds(t *testing.T) {
	rule := P5SupportRule{DataID: 0x1234, Mode: 0, FirstBit: 0, LastBit: 15}
	for _, test := range []struct {
		name     string
		snapshot P5SupportSnapshot
		want     P5SupportState
	}{
		{"unknown advertisement", P5SupportSnapshot{}, P5Unknown},
		{"not advertised", P5SupportSnapshot{Advertised: map[uint16]bool{0x1234: false}}, P5Unsupported},
		{"no reply", P5SupportSnapshot{Advertised: map[uint16]bool{0x1234: true}}, P5Unknown},
		{"short reply", P5SupportSnapshot{Advertised: map[uint16]bool{0x1234: true}, Bodies: map[uint16][]byte{0x1234: {1}}}, P5Unsupported},
		{"complete zero value", P5SupportSnapshot{Advertised: map[uint16]bool{0x1234: true}, Bodies: map[uint16][]byte{0x1234: {0, 0}}}, P5Supported},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := EvaluateP5Support(rule, test.snapshot)
			if err != nil || got != test.want {
				t.Fatalf("%s %v; want %s", got, err, test.want)
			}
		})
	}
	snapshot := P5SupportSnapshot{Advertised: map[uint16]bool{0x1234: true}, Bodies: map[uint16][]byte{0x1234: {0, 0}}}
	rule.Condition = &P5BitCondition{DataID: 0x2345, FirstBit: 7, LastBit: 9}
	if got, err := EvaluateP5Support(rule, snapshot); got != P5Unknown || err != nil {
		t.Fatalf("missing prerequisite: %s %v", got, err)
	}
	snapshot.Bodies[0x2345] = []byte{1}
	if got, err := EvaluateP5Support(rule, snapshot); got != P5Unknown || err == nil {
		t.Fatalf("short prerequisite: %s %v", got, err)
	}
	snapshot.Bodies[0x2345] = []byte{0, 0x40}
	if got, err := EvaluateP5Support(rule, snapshot); got != P5Supported || err != nil {
		t.Fatalf("cross-byte prerequisite: %s %v", got, err)
	}
	snapshot.Bodies[0x2345] = []byte{0, 0}
	if got, err := EvaluateP5Support(rule, snapshot); got != P5Unsupported || err != nil {
		t.Fatalf("absent prerequisite: %s %v", got, err)
	}
}

func TestP5SupportRejectsUnreviewedRules(t *testing.T) {
	for _, rule := range []P5SupportRule{
		{}, {DataID: 1, Mode: 3}, {DataID: 1, FirstBit: 8, LastBit: 7},
		{DataID: 1, LastBit: 32}, {DataID: 1, Mode: 1, LastBit: 7},
		{DataID: 1, Condition: &P5BitCondition{DataID: 2, FirstBit: 8, LastBit: 7}},
		{DataID: 1, Condition: &P5BitCondition{DataID: 2, LastBit: 32}},
	} {
		if got, err := EvaluateP5Support(rule, P5SupportSnapshot{}); got != P5Unknown || err == nil {
			t.Fatalf("invalid rule %+v: %s %v", rule, got, err)
		}
	}
}
