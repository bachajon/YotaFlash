package ecu

import (
	"bytes"
	"context"
	"errors"
	"testing"
)

func TestGatewayDetectionClassifiesWithoutAuthentication(t *testing.T) {
	for _, tc := range []struct {
		name     string
		replies  []string
		kind     GatewayKind
		fail     bool
		requests int
	}{
		{"legacy", []string{"5f017eaaaaaaaaaa"}, GatewayLegacy, false, 1},
		{"absent", nil, GatewayNotDetected, false, 2},
		{"newer", []string{"5f037f3e13aaaaaa", "5f027e00aaaaaaaa"}, GatewayP5, false, 2},
		{"refused then silent", []string{"5f037f3e13aaaaaa"}, GatewayUnknown, true, 2},
		{"both refused", []string{"5f037f3e13aaaaaa", "5f037f3e11aaaaaa"}, GatewayUnknown, true, 2},
		{"pending then silent", []string{"5f037f3e78aaaaaa"}, GatewayUnknown, true, 1},
		{"malformed", []string{"5f007eaaaaaaaaaa"}, GatewayUnknown, true, 1},
		{"wrong address", []string{"e9017eaaaaaaaaaa"}, GatewayNotDetected, false, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := &gatewayQueue{}
			for _, raw := range tc.replies {
				l.queue = append(l.queue, Frame{0x758, gatewayHex(raw)})
			}
			b := programmingBus{ctx: context.Background(), link: l, fast: true}
			kind, err := b.detectGateway()
			if kind != tc.kind || (err != nil) != tc.fail {
				t.Fatalf("got %q, %v", kind, err)
			}
			if len(l.sent) != tc.requests {
				t.Fatalf("requests: %v", l.sent)
			}
			for i, f := range l.sent {
				want := gatewayHex("5f013eaaaaaaaaaa")
				if i == 1 {
					want = gatewayHex("5f023e00aaaaaaaa")
				}
				if f.ID != 0x750 || !bytes.Equal(f.Data, want) {
					t.Fatalf("non-probe frame: %+v", f)
				}
			}
		})
	}
}

func TestDetectGatewayDoesNotPrepareIgnitionOrArm(t *testing.T) {
	image := writeFixture(t, false)
	v, err := NewVirtualProgram(image, image)
	if err != nil {
		t.Fatal(err)
	}
	v.Gateway = true
	v.SetIgnition(VirtualIgnitionConfig{Settings: [2]byte{0x40, 0}})
	kind, err := DetectGateway(context.Background(), v)
	if err != nil || kind != GatewayLegacy {
		t.Fatalf("%q: %v", kind, err)
	}
	if v.gatewayState.challenged || v.gatewayOpen || v.ignition.ready() || v.loader || v.blank {
		t.Fatal("detection changed ignition, security, loader or flash state")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := DetectGateway(ctx, v); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
