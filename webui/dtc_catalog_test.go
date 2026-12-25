package webui

import (
	"github.com/bachajon/YotaFlash/internal/ecu"
	"testing"
)

func TestDTCCatalogOnlyEnrichesExactUDSReports(t *testing.T) {
	d := ecu.DTC{Code: "P0171", Bytes: [3]byte{1, 0x71, 0}, UDS: true}
	if dtcEvent(d, nil)["description"] == nil {
		t.Fatal("exact UDS description missing")
	}
	d.UDS = false
	if dtcEvent(d, []string{"permanent"})["description"] != nil {
		t.Fatal("OBD base code received UDS description")
	}
	d.UDS, d.Bytes[2] = true, 255
	if dtcEvent(d, nil)["description"] != nil {
		t.Fatal("unknown failure type received base-code fallback")
	}
}
