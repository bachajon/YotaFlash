package ecu

import (
	"context"
	"testing"
	"time"
)

type timedArmLink struct{ Link }

func (timedArmLink) coreArmInterval() time.Duration { return 30 * time.Millisecond }

type wrappedArmLink struct{ Link }

func (w wrappedArmLink) Unwrap() Link { return w.Link }

func TestCoreArmIntervalThroughTrafficTap(t *testing.T) {
	for _, test := range []struct {
		name string
		link Link
		want time.Duration
	}{
		{"driver behind traffic tap", wrappedArmLink{timedArmLink{}}, 30 * time.Millisecond},
		{"unconfigured link behind traffic tap", wrappedArmLink{nil}, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := armInterval(test.link); got != test.want {
				t.Fatalf("got %v, want %v", got, test.want)
			}
		})
	}
}

func TestProbeSelectedEngine(t *testing.T) {
	target := tcmTarget(t, "89665-04014-")
	v := tcmBench(t, target, target)
	reports, err := ProbeLoaders(context.Background(), v, nil, Engine)
	if err != nil || len(reports) != 1 || reports[0].Module != "engine" || reports[0].Error != "" || reports[0].Loader != reports[0].Installed || v.blank || v.tcm.blank {
		t.Fatalf("engine-only probe: %+v, %v", reports, err)
	}
}
