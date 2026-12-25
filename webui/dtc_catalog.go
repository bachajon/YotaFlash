package webui

import (
	"github.com/bachajon/YotaFlash/internal/diagnostics"
	"github.com/bachajon/YotaFlash/internal/ecu"
)

func dtcEvent(d ecu.DTC, obd []string) event {
	row := event{"id": d.ID(), "code": d.Code, "ftb": d.FTB, "status": d.Status, "uds": d.UDS, "obd": obd}
	// This endpoint reads the P5 engine route. Do not apply its descriptions
	// to OBD-only base codes or infer that another module shares this catalog.
	if d.UDS {
		if description, ok := diagnostics.DescribeP5DTC("engine", d.Bytes); ok {
			row["description"] = description
		}
	}
	return row
}
