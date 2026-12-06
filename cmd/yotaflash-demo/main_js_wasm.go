// Command yotaflash-demo runs a virtual ECU inside a browser worker.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"syscall/js"

	"github.com/bachajon/YotaFlash/internal/ecu"
	"github.com/bachajon/YotaFlash/internal/vehicle"
)

const flashSize = 2 << 20

func main() {
	image := ecu.VirtualFlashImage(flashSize)
	// A fictional Tacoma calibration in both copies of the identification header.
	for _, offset := range []int{0x1000, len(image) - 36} {
		copy(image[offset+12:], "89663-04SIM-     ")
	}
	controller := ecu.NewVirtual(image)
	faults, err := ecu.NewVirtualFaultsFor([]string{"P0113", "P0500"}, nil)
	if err != nil {
		panic(err)
	}
	controller.Faults = faults
	handle := js.FuncOf(func(_ js.Value, args []js.Value) any {
		action := args[0].Get("data").String()
		reply, err := run(controller, action)
		if err != nil {
			js.Global().Call("postMessage", map[string]any{"type": "error", "message": err.Error()})
		} else if data, ok := reply["image"].(js.Value); ok {
			js.Global().Call("postMessage", reply, []any{data.Get("buffer")})
		} else {
			js.Global().Call("postMessage", reply)
		}
		return nil
	})
	js.Global().Set("onmessage", handle)
	js.Global().Call("postMessage", map[string]any{"type": "ready"})
	select {}
}

func run(controller *ecu.Virtual, action string) (map[string]any, error) {
	ctx := context.Background()
	result := map[string]any{"type": action}
	switch action {
	case "identify":
		fields := []struct {
			name string
			pid  byte
		}{{"vin", 2}, {"calibration", 4}, {"cvn", 6}}
		for _, field := range fields {
			data, err := ecu.VehicleInfo(ctx, controller, field.pid)
			if err != nil {
				return nil, err
			}
			if len(data) < 2 || data[0] != 1 {
				return nil, fmt.Errorf("invalid virtual ECU response for %s", field.name)
			}
			value := data[1:]
			if field.name == "cvn" {
				result[field.name] = fmt.Sprintf("%X", value)
			} else {
				result[field.name] = string(bytes.TrimRight(value, "\x00 "))
			}
		}
		info := vehicle.Decode(result["vin"].(string), result["calibration"].(string))
		result["vehicle"] = fmt.Sprintf("%d %s %s", info.Year, info.Make, info.Model)
	case "scan", "clear":
		if action == "clear" {
			if _, err := ecu.ClearDTCs(ctx, controller, nil); err != nil {
				return nil, err
			}
		}
		faults, err := ecu.ReadDTCs(ctx, controller)
		if err != nil {
			return nil, err
		}
		codes := make([]any, 0, len(faults))
		for _, fault := range faults {
			codes = append(codes, fault.Code)
		}
		result["codes"] = codes
	case "read":
		lastPercent := 0
		report := func(done, total int, _ float64) {
			percent := done * 100 / total
			if percent >= lastPercent+5 {
				js.Global().Call("postMessage", map[string]any{"type": "progress", "percent": percent})
				lastPercent = percent
			}
		}
		image, err := ecu.Dump(ctx, controller, 0, flashSize, report)
		if err != nil {
			return nil, err
		}
		data := js.Global().Get("Uint8Array").New(len(image))
		js.CopyBytesToJS(data, image)
		result["image"] = data
		result["digest"] = fmt.Sprintf("%x", sha256.Sum256(image))
	default:
		return nil, fmt.Errorf("unknown demo action %q", action)
	}
	return result, nil
}
