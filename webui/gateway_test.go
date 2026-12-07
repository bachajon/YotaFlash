package webui

import (
	"bytes"
	"errors"
	"testing"

	"github.com/bachajon/YotaFlash/internal/ecu"
)

type failedGatewayLink struct{ ecu.Link }

func (l failedGatewayLink) Send(f ecu.Frame) error {
	if f.ID == 0x750 {
		return errors.New("adapter disconnected during gateway probe")
	}
	return l.Link.Send(f)
}
func (l failedGatewayLink) Unwrap() ecu.Link { return l.Link }

func TestIdentifyShowsGatewayAndPreservesOtherIDsOnProbeFailure(t *testing.T) {
	for _, mode := range []string{"present", "absent", "failed"} {
		t.Run(mode, func(t *testing.T) {
			h := testBackend()
			h.open = func(string) (ecu.Link, error) {
				v := ecu.NewVirtual(virtualFlash())
				v.Gateway = mode == "present"
				if mode == "failed" {
					return failedGatewayLink{v}, nil
				}
				return v, nil
			}
			fields := identifyFields(t, h, "sim://")
			want := map[string]string{"present": "Detected", "absent": "Not detected", "failed": "Unknown"}[mode]
			if fields["Gateway"] != want || fields["VIN"] == "" || fields["Flash"] != "2048 KB" {
				t.Fatalf("identity fields: %+v", fields)
			}
			if mode == "present" && !bytes.Contains(h.traffic.download(), []byte("5F 01 3E")) {
				t.Fatal("missing gateway probe in CAN log")
			}
		})
	}
}
