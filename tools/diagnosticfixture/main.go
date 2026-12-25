// diagnosticfixture presents a small synthetic P5 data list to an external
// diagnostic tool. No firmware files or physical CAN adapter are opened.
package main

import (
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/bachajon/YotaFlash/internal/ecu"
	"github.com/bachajon/YotaFlash/internal/vecu"
)

func main() {
	bind := flag.String("bind", "127.0.0.1", "specific local IPv4 address for the test client")
	port := flag.Int("port", 6809, "WiCAN J2534 TCP port")
	capture := flag.String("capture", "", "new capture file path (required)")
	scenario := flag.String("scenario", "six-values", "six-values, transmission-live, health-status, health-empty, support-on, support-off, enum-known, enum-unknown, sensor-pack, dtc-known, dtc-empty, freeze-known, freeze-empty, freeze-fallback, freeze-numbered, freeze-numbered-fallback, freeze-extended-on, or freeze-extended-off")
	flag.Parse()
	if *capture == "" {
		log.Fatal("-capture is required")
	}
	if _, err := os.Stat(*capture); !os.IsNotExist(err) {
		log.Fatal("capture must name a new file")
	}
	values := map[uint16][]byte{
		0x1f05: {100},        // coolant: default conversion predicts 60 C
		0x1f0c: {0x0f, 0xa0}, // engine speed: predicts 1000 rpm
		0x1f0d: {0},          // vehicle speed: predicts 0 km/h
		0x1f0f: {65},         // intake temperature: predicts 25 C
		0x1f10: {1, 94},      // MAF: formatting to be checked against native UI
		0x1f42: {0x34, 0xbc}, // supply voltage: formatting to be checked
	}
	var faults *ecu.VirtualFaults
	var freeze *ecu.VirtualFreezeFrames
	var transmissionData *ecu.VirtualDataList
	switch *scenario {
	case "transmission-live":
		var err error
		transmissionData, err = ecu.NewVirtualDataList(map[uint16][]byte{
			0x1f0c: {0x27, 0x10}, 0x1f0d: {64},
			0x1627: {0x78, 0}, 0x1628: {0x80, 0},
			0x161a: {0x09, 0x29}, 0x161b: {0x04, 0xd2},
			0x1620: {1}, 0x1621: {4},
		})
		if err != nil {
			log.Fatal(err)
		}
	case "freeze-known", "freeze-empty", "freeze-fallback", "freeze-numbered", "freeze-numbered-fallback", "freeze-extended-on", "freeze-extended-off":
		var records []ecu.VirtualFreezeRecord
		var codes []string
		if *scenario != "freeze-empty" {
			codes = []string{"P0171-00"}
			records = []ecu.VirtualFreezeRecord{{DTC: [3]byte{1, 0x71, 0}, Status: 0xaf, Number: 1, Values: []ecu.VirtualFreezeValue{
				{ID: 0x3f05, Data: []byte{125}},        // historical coolant 85 C, live 60 C
				{ID: 0x3f0c, Data: []byte{0x2e, 0xe0}}, // 3000 rpm, live 1000 rpm
				{ID: 0x3f0d, Data: []byte{72}},
				{ID: 0x3f0f, Data: []byte{70}},
				{ID: 0x3f10, Data: []byte{0x04, 0xd2}},
				{ID: 0x3f42, Data: []byte{0x38, 0xa4}},
			}}}
		}
		if *scenario == "freeze-extended-on" || *scenario == "freeze-extended-off" {
			// These IDs are separate snapshot joins, not adjusted live IDs.
			extra := []ecu.VirtualFreezeValue{
				{ID: 0x0403, Data: []byte{2, 0, 0x30, 0x39}},
				{ID: 0x365f, Data: []byte{1, 1}},
				{ID: 0x3f6d, Data: []byte{0x1b, 0, 100, 0, 90, 0, 0, 30, 0, 25}},
				{ID: 0x3004, Data: []byte{2}},
				{ID: 0x3005, Data: []byte{1, 1}},
				{ID: 0x3057, Data: []byte{32, 64, 96, 128, 160, 192}},
				{ID: 0x3059, Data: []byte{48, 80, 16, 24, 0x20, 0, 7}},
				{ID: 0x3f0e, Data: []byte{100}},
			}
			if *scenario == "freeze-extended-off" {
				for _, i := range []int{1, 2, 4} {
					extra[i].Data[0] = 0
				}
			}
			records[0].Values = append(records[0].Values, extra...)
		}

		var err error
		options := ecu.VirtualFreezeOptions{}
		if *scenario == "freeze-fallback" || *scenario == "freeze-numbered-fallback" {
			options.AllRecordsNRC = 0x31
		}
		if *scenario == "freeze-numbered" || *scenario == "freeze-numbered-fallback" {
			options.NumberedRecords, records = records, nil
		}
		freeze, err = ecu.NewVirtualFreezeFramesWithOptions(records, options)
		if err != nil {
			log.Fatal(err)
		}
		faults, err = ecu.NewVirtualFaultsFor(codes, nil)
		if err != nil {
			log.Fatal(err)
		}
	case "health-status", "health-empty":
		var engine, transmission []ecu.VirtualFaultStatus
		if *scenario == "health-status" {
			engine = []ecu.VirtualFaultStatus{{Code: "P0010-13", Status: 1}, {Code: "P0171-00", Status: 4},
				{Code: "P2120-14", Status: 8}, {Code: "P2120-1F", Status: 13}, {Code: "U0155-87", Status: 32},
				{Code: "P3FFF-99", Status: 128}, {Code: "P0300-00", Status: 80}, {Code: "P0420-00", Status: 0}}
			transmission = []ecu.VirtualFaultStatus{{Code: "P0715-14", Status: 8}, {Code: "P0740-15", Status: 4},
				{Code: "P0745-13", Status: 1}, {Code: "P0705-13", Status: 13}, {Code: "P0560-14", Status: 32}}
		}
		var err error
		faults, err = ecu.NewVirtualFaultsWithStatuses(engine, transmission)
		if err != nil {
			log.Fatal(err)
		}

	case "six-values":
	case "dtc-known", "dtc-empty":
		var codes []string
		if *scenario == "dtc-known" {
			// Include two failure types of one base code and an unknown code.
			// A catalog must not merge them or invent an unknown description.
			codes = []string{"P0010-13", "P0171-00", "P2120-14", "P2120-1F", "U0155-87", "P3FFF-99"}
		}
		var err error
		faults, err = ecu.NewVirtualFaultsFor(codes, nil)
		if err != nil {
			log.Fatal(err)
		}
	case "sensor-pack":
		// Distinct byte values expose field-order mistakes in shared replies.
		// These are synthetic inputs for native display validation, not commands.
		values[0x1057] = []byte{32, 64, 96, 128, 160, 192}
		values[0x1059] = []byte{48, 80, 16, 24, 0x20, 0x00, 7}
		values[0x1f0e] = []byte{100}
	case "support-on", "support-off":
		// Paired fixtures keep numeric bytes constant while changing only
		// support flags. They are artificial oracle inputs, not vehicle data.
		values[0x0103] = []byte{1, 0, 0x30, 0x39}
		values[0x165f] = []byte{1, 1}
		values[0x1f6d] = []byte{0x1b, 0, 100, 0, 90, 0, 0, 30, 0, 25}
		if *scenario == "support-off" {
			values[0x0103][0] = 0
			values[0x165f][0] = 0
			values[0x1f6d][0] = 0
		}
	case "enum-known", "enum-unknown":
		values[0x0103] = []byte{2, 0, 0x30, 0x39} // raw distance and separate mile selector
		values[0x1004] = []byte{2}                // Drive Mode Status: table value 2
		values[0x1005] = []byte{1, 1}             // supported Snow/2nd Start status, on
		if *scenario == "enum-unknown" {
			values[0x0103][0] = 255
			values[0x1004][0] = 255
			values[0x1005][1] = 0 // still supported, explicitly off
		}
	default:
		log.Fatal("unknown synthetic scenario")
	}
	data, err := ecu.NewVirtualDataList(values)
	if err != nil {
		log.Fatal(err)
	}
	// A deterministic reader fixture, deliberately not a real calibration.
	image := ecu.VirtualImage(0x200000)
	copy(image[0x100c:0x101d], []byte("89663-04B31-     "))
	bench, err := ecu.NewVirtualBench(ecu.BenchConfig{
		Engine:               image,
		Identity:             ecu.VirtualIdentity{VIN: "3TMCZ5ANXKM000002", Hardware: "SIM01", TCM: true},
		EngineDataList:       data,
		TransmissionDataList: transmissionData,
		EngineFreezeFrames:   freeze,
		Faults:               faults,
		Write:                false,
	})
	if err != nil {
		log.Fatal(err)
	}
	var listener vecu.Listener
	if err := listener.Start(vecu.ListenerConfig{Mode: vecu.ModeJ2534, Bind: *bind, Port: *port, Capture: *capture, Profile: "synthetic-P5-" + *scenario}, bench); err != nil {
		log.Fatal(err)
	}
	log.Printf("Synthetic P5 fixture at %s:%d; firmware writes disabled; capture %s", *bind, *port, *capture)
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(stop)
	done := make(chan struct{})
	go func() { listener.Wait(); close(done) }()
	select {
	case <-stop:
		listener.Stop()
	case <-done:
	}
}
