package wicanjob

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/bachajon/YotaFlash/internal/ecu"
	"github.com/bachajon/YotaFlash/internal/firmware"
	"github.com/bachajon/YotaFlash/internal/stockcuw"
	"github.com/bachajon/YotaFlash/wican"
)

func syntheticStock(u ecu.CUWUpdate) stockcuw.Resolver {
	return func(calibration, module string, size int) (stockcuw.Match, error) {
		p, ok := u.Part(module)
		if !ok || firmware.Calibration(p.Image.Data) != calibration || len(p.Image.Data) != size {
			return stockcuw.Match{}, errors.New("no exact synthetic stock CUW")
		}
		// This injected resolver is test-only. Production Lookup authenticates
		// the package hash in the registry; no registry fixture is modified.
		return stockcuw.Match{Data: bytes.Clone(p.Image.Data), File: "synthetic-stock.cuw",
			SHA256: fmt.Sprintf("%x", sha256.Sum256(p.Image.Data))}, nil
	}
}

func blockMemory(v *ecu.VirtualProgram, nrc byte) {
	v.SetIdentity(ecu.VirtualIdentity{MemoryReadNRC: nrc, TCM: true, Gearbox: v.Gearbox()})
}

func stockIDs(image []byte) []byte {
	cal := firmware.Calibration(image)
	return append(append([]byte{0x62, 0xf1, 0x81, 1}, []byte(strings.ReplaceAll(cal[:11], "-", "")+"00")...), 0)
}

// Exercise the HTTP Identify resolver, Gate, staging and actual Berry verify
// and write flows on both cores, not a synthesized host-only identity.
func TestStockFallbackWiCANBothCores(t *testing.T) {
	for _, tc := range []struct {
		mode string
		nrc  byte
	}{{ModeVerify, 0x11}, {ModeVerify, 0x31}, {ModeWrite, 0x33}} {
		t.Run(fmt.Sprintf("%s/%02x", tc.mode, tc.nrc), func(t *testing.T) {
			u := syntheticPreverifyUpdate(t)
			v := bench(t, u)
			blockMemory(v, tc.nrc)
			b := newBenchLink(v)
			_, c := virtualWiCAN(t, b)
			ctx := context.Background()
			src := Source{CUW: &u}
			calls := 0
			resolve := syntheticStock(u)
			ids, err := Identify(ctx, c, "/sd/stock", src.Cores(), nil, func(cal, module string, size int) (stockcuw.Match, error) {
				calls++
				return resolve(cal, module, size)
			})
			if err != nil || calls != 2 {
				t.Fatalf("identify: %v (%d resolutions)", err, calls)
			}
			for name, id := range ids {
				if !id.StockFallback || id.Mirrored || id.StockFile != "synthetic-stock.cuw" || id.StockSHA256 == "" || id.BlockedNRC != tc.nrc || len(id.LiveBlocks) != 3 {
					t.Fatalf("%s: lost provenance or claimed live mirroring: %+v", name, id)
				}
			}
			parts, _, err := src.Gate(ids)
			if err != nil {
				t.Fatal(err)
			}
			job := Job{Mode: tc.mode, Parts: parts, Dir: "/sd/stock", DryRunFirst: tc.mode == ModeWrite, Verify: "any"}
			files, params, err := job.Stage()
			if err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"transmission", "engine"} {
				if params[name+"_stock_fallback"] != 1 || params[name+"_installed_id"] != ids[name].InstalledID || params[name+"_stock_sha256"] != ids[name].StockSHA256 {
					t.Fatalf("missing staged fallback approval for %s", name)
				}
			}
			if err := Upload(ctx, c, job.Dir, files, nil); err != nil {
				t.Fatal(err)
			}
			engine, tcm := bytes.Clone(v.Engine()), bytes.Clone(v.Gearbox())
			run, since := start(t, c, job, params)
			prompts := 0
			res := follow(t, c, run, since, func(text, choices string) (string, error) {
				prompts++
				if text != DryRunReady || choices != "write,cancel" || b.count(1, 0x42) != 0 || b.count(3, 0x42) != 0 {
					t.Error("invalid prompt or pre-authorized erase")
				}
				return "write", nil
			})
			if !res.OK || !strings.Contains(resultLog(res), "metadata inferred from approved stock CUW") {
				t.Fatalf("run: %s\n%s", res.Error, resultLog(res))
			}
			if tc.mode == ModeVerify && (prompts != 0 || b.count(1, 0x42) != 0 || b.count(3, 0x42) != 0) || tc.mode == ModeWrite && (prompts != 1 || b.count(1, 0x42) != 1 || b.count(3, 0x42) != 1) {
				t.Fatal("wrong authorization or erase count")
			}
			b.mu.Lock()
			unchanged := bytes.Equal(v.Engine(), engine) && bytes.Equal(v.Gearbox(), tcm)
			b.mu.Unlock()
			if !unchanged {
				t.Fatal("unexpected flash contents")
			}
		})
	}
}

// Produce an approval through the script, then rerun identification before
// arming with a changed condition. The job must not trust its cached approval
// in place of fresh evidence.
func stockJob(t *testing.T, v *ecu.VirtualProgram, u ecu.CUWUpdate, sd string) Job {
	t.Helper()
	src := Source{CUW: &u}
	idJob := Job{Mode: ModeIdentify, Parts: src.Cores(), Dir: "/sd/stock"}
	res := runSim(t, &tap{Link: v}, sd, stage(t, sd, idJob), simHooks{})
	if !res.ok {
		t.Fatalf("identify: %s\n%v", res.text, res.log)
	}
	evidence := newIdentityCollector()
	for _, line := range res.log {
		evidence.add(line)
	}
	ids, err := evidence.resolve(src.Cores(), syntheticStock(u))
	if err != nil {
		t.Fatal(err)
	}
	parts, _, err := src.Gate(ids)
	if err != nil {
		t.Fatal(err)
	}
	return Job{Mode: ModeWrite, Parts: parts, Dir: "/sd/stock", DryRunFirst: true}
}

func TestStockFallbackRechecksBeforeArm(t *testing.T) {
	for _, fault := range []string{"no approval", "wrong CID", "footer contradiction", "aux contradiction", "readable contradiction", "timeout", "other NRC", "session refusal", "short reply", "wrong password", "wrong loader ID"} {
		t.Run(fault, func(t *testing.T) {
			u := syntheticPreverifyUpdate(t)
			v := bench(t, u)
			blockMemory(v, 0x33)
			sd := t.TempDir()
			job := stockJob(t, v, u, sd)
			params := stage(t, sd, job)
			if fault == "no approval" {
				delete(params, "engine_stock_fallback")
			}
			if fault == "wrong CID" {
				params["engine_installed_id"] = "8966304B3100"
			}
			if fault == "wrong password" {
				h := bytes.Clone(job.Parts[1].Installed)
				h[4] ^= 1
				params["engine_installed"] = fmt.Sprintf("%X", h)
			}
			if fault == "footer contradiction" {
				v.Engine()[len(v.Engine())-36] ^= 1
			}
			if fault == "aux contradiction" {
				v.Engine()[0x3082] ^= 1
			}
			if fault == "readable contradiction" {
				v.Engine()[0x1000] ^= 1
				blockMemory(v, 0)
			}
			if fault == "other NRC" {
				blockMemory(v, 0x22)
			}
			engine, tcm := bytes.Clone(v.Engine()), bytes.Clone(v.Gearbox())
			link := &tap{Link: v}
			reads := map[uint16]int{}
			shortNext := false
			res := runSim(t, link, sd, params, simHooks{
				send: func(f ecu.Frame) error {
					if (f.ID == 0x700 || f.ID == 0x701) && len(f.Data) == 8 && f.Data[0] == 0x10 && f.Data[2] == 0x23 {
						i := reads[f.ID]
						reads[f.ID]++
						if fault == "footer contradiction" || fault == "aux contradiction" {
							nrc := byte(0x33)
							if i%3 != 0 {
								nrc = 0
							} // header blocked; footer AND aux still read
							blockMemory(v, nrc)
						}
						if fault == "short reply" {
							shortNext = true
						}
					}
					return v.Send(f)
				},
				recv: func(f ecu.Frame) (ecu.Frame, bool) {
					if (f.ID == 0x708 || f.ID == 0x709) && len(f.Data) >= 4 {
						if fault == "timeout" && f.Data[0] == 3 && f.Data[1] == 0x7f && f.Data[2] == 0x23 {
							return f, false
						}
						if fault == "session refusal" && f.Data[1] == 0x50 {
							f.Data = []byte{3, 0x7f, 0x10, 0x33, 0, 0, 0, 0}
						}
						if shortNext && f.Data[0] == 3 && f.Data[1] == 0x7f && f.Data[2] == 0x23 {
							f.Data = []byte{2, 0x63, 0, 0, 0, 0, 0, 0}
							shortNext = false
						}
					}
					if fault == "wrong loader ID" && f.ID == 2 && len(f.Data) == 8 && f.Data[0] == 0x21 {
						f.Data = bytes.Clone(f.Data)
						f.Data[4] ^= 1
					}
					return f, true
				},
				answer: func(text, choices string) string { t.Error("failed authentication reached hold"); return "write" },
			})
			wantReason := map[string]string{
				"no approval": "no approved stock CUW", "wrong CID": "live F181 changed",
				"footer contradiction": "contradicts approved stock CUW", "aux contradiction": "contradicts approved stock CUW",
				"readable contradiction": "not mirrored", "timeout": "no reply", "other NRC": "refused with",
				"session refusal": "refused with", "short reply": "short read", "wrong password": "loader login", "wrong loader ID": "loader identity",
			}[fault]
			if !logHas(res, wantReason) {
				t.Fatalf("wrong refusal for %s: %s", fault, res.text)
			}
			if res.ok || hasEvent(res, "commit") || toolSent(link.sent, 1, 0x42) != 0 || toolSent(link.sent, 3, 0x42) != 0 || !bytes.Equal(engine, v.Engine()) || !bytes.Equal(tcm, v.Gearbox()) {
				t.Fatalf("failed approval allowed write: %v %s", res.ok, res.text)
			}
			if fault != "wrong password" && fault != "wrong loader ID" && toolSent(link.sent, 0x700, 0x31) != 0 {
				t.Fatal("bad live identity reached arm")
			}
			if (fault == "footer contradiction" || fault == "aux contradiction") && !logHas(res, "contradicts approved stock CUW") {
				t.Fatalf("contradiction was not detected: %s", res.text)
			}
		})
	}
}

func TestStockFallbackEvidenceAndProvenance(t *testing.T) {
	u := syntheticPreverifyUpdate(t)
	engine, _ := u.Part("engine")
	core := []Part{{Module: ecu.Engine, Size: len(engine.Image.Data)}}
	for _, fault := range []string{"none", "missing stock", "wrong module", "wrong size", "wrong CID", "bad stock checksum", "bad provenance", "footer contradiction", "aux contradiction", "missing partial", "duplicate partial", "malformed partial", "mask contradiction", "other NRC", "invalid IDs", "readable"} {
		t.Run(fault, func(t *testing.T) {
			header, aux := bytes.Clone(engine.Image.Data[0x1000:0x1024]), bytes.Clone(engine.Image.Data[0x3082:0x3084])
			if fault == "footer contradiction" {
				header[0] ^= 1
			}
			if fault == "aux contradiction" {
				aux[0] ^= 1
			}
			lines := []string{fmt.Sprintf("identity-partial engine 1 %X", header), fmt.Sprintf("identity-partial engine 2 %X", aux), fmt.Sprintf("identity-blocked engine 33 %X 6", stockIDs(engine.Image.Data))}
			switch fault {
			case "missing partial":
				lines = lines[1:]
			case "duplicate partial":
				lines = append(lines, lines[0])
			case "malformed partial":
				lines[1] = "identity-partial engine 2 00"
			case "mask contradiction":
				lines[2] = fmt.Sprintf("identity-blocked engine 33 %X 3", stockIDs(engine.Image.Data))
			case "other NRC":
				lines[2] = fmt.Sprintf("identity-blocked engine 22 %X 6", stockIDs(engine.Image.Data))
			case "invalid IDs":
				lines[2] = "identity-blocked engine 33 62F181 6"
			case "readable":
				lines = []string{fmt.Sprintf("identity engine %X %X mirrored", header, aux)}
			}
			collector := newIdentityCollector()
			for _, line := range lines {
				collector.add(line)
			}
			calls := 0
			ids, err := collector.resolve(core, func(cal, module string, size int) (stockcuw.Match, error) {
				calls++
				if fault == "missing stock" {
					return stockcuw.Match{}, errors.New("missing authenticated stock")
				}
				m, err := syntheticStock(u)(cal, module, size)
				switch fault {
				case "wrong module":
					p, _ := u.Part("transmission")
					m.Data = p.Image.Data
				case "wrong size":
					m.Data = m.Data[:0x180000]
				case "wrong CID":
					m.Data[12+0x1000+8] = '1'
				case "bad stock checksum":
					m.Data[0x40000] ^= 1
				case "bad provenance":
					m.SHA256 = ""
				}
				return m, err
			})
			if fault != "none" && fault != "readable" {
				if err == nil {
					t.Fatalf("accepted %s: %+v", fault, ids)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			id := ids["engine"]
			if fault == "readable" {
				if calls != 0 || id.StockFallback || !id.Mirrored {
					t.Fatal("readable path consulted stock or changed provenance")
				}
				return
			}
			if calls != 1 || id.Mirrored || !id.StockFallback || id.StockFile != "synthetic-stock.cuw" || id.InstalledID != string(stockIDs(engine.Image.Data)[4:16]) || id.LiveBlocks[0] != nil || !bytes.Equal(id.LiveBlocks[1], header) || !bytes.Equal(id.LiveBlocks[2], aux) {
				t.Fatalf("inferred provenance/evidence: %+v", id)
			}
			// GateBIN must preserve the same explicit approval as CUW Gate.
			part, _, err := GateBIN(engine.Image.Data, id)
			if err != nil || !part.StockFallback || part.StockFile != id.StockFile || part.StockSHA256 != id.StockSHA256 || part.InstalledID != id.InstalledID {
				t.Fatalf("BIN gate lost approval: %+v, %v", part, err)
			}
		})
	}
}

// Exercise the real script's parser directly and compare its acceptance with
// the shared ECU parser, including exact length and zero-padding boundaries.
func TestStockFallbackBerryF181Strict(t *testing.T) {
	u := syntheticPreverifyUpdate(t)
	p, _ := u.Part("engine")
	valid := stockIDs(p.Image.Data)
	cases := map[string][]byte{"17 bytes": valid, "18 bytes": append(bytes.Clone(valid), 0), "19 bytes": append(bytes.Clone(valid), 0, 0), "20 bytes": append(bytes.Clone(valid), 0, 0, 0), "16 bytes": valid[:16], "21 bytes": append(bytes.Clone(valid), 0, 0, 0, 0)}
	for _, fault := range []string{"space padding", "extra data", "multiple IDs", "zero IDs", "wrong module", "lowercase", "nonzero suffix", "wrong DID"} {
		r := bytes.Clone(valid)
		switch fault {
		case "space padding":
			r[16] = ' '
		case "extra data":
			r[16] = '1'
		case "multiple IDs":
			r[3] = 2
		case "zero IDs":
			r[3] = 0
		case "wrong module":
			r[8] = '5'
		case "lowercase":
			r[11] = 'b'
		case "nonzero suffix":
			r[15] = '1'
		case "wrong DID":
			r[2] = 0x80
		}
		cases[fault] = r
	}
	for name, reply := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := ecu.ParseInstalledCalibration(reply, ecu.Engine)
			source := bytes.Replace(wican.ToyotaGen2, []byte("return run()"), []byte(fmt.Sprintf("return installed_id(bytes('%X'), {'m': MODULES['engine']})", reply)), 1)
			res := runSim(t, &tap{Link: ecu.NewVirtual(nil)}, t.TempDir(), nil, simHooks{source: source})
			if res.ok != (err == nil) {
				t.Fatalf("Berry accepted=%v, shared parser=%v: %s", res.ok, err, res.text)
			}
			if res.ok && res.text != string(reply[4:16]) {
				t.Fatalf("wrong installed ID %q", res.text)
			}
		})
	}
}
