package ecu

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bachajon/YotaFlash/internal/firmware"
	"github.com/bachajon/YotaFlash/internal/stockcuw"
)

func TestParseInstalledCalibration(t *testing.T) {
	for _, tc := range []struct {
		cid    string
		module Module
		want   string
	}{
		{"8966304B3300", Engine, "89663-04B33-"}, {"8966304B0400", Engine, "89663-04B04-"}, {"896650401400", Transmission, "89665-04014-"},
	} {
		for padding := 1; padding <= 4; padding++ {
			reply := append(append([]byte{0x62, 0xf1, 0x81, 1}, tc.cid...), make([]byte, padding)...)
			if got, err := ParseInstalledCalibration(reply, tc.module); err != nil || got != tc.want {
				t.Fatalf("%q: %q %v", reply, got, err)
			}
		}
	}
	valid := append(append([]byte{0x62, 0xf1, 0x81, 1}, "8966304B3300"...), 0)
	for _, kind := range []string{"empty", "short", "service", "did", "count0", "count2", "lowercase", "suffix", "space", "nonzero", "extraid", "padding", "module", "unknownmodule"} {
		t.Run(kind, func(t *testing.T) {
			r, m := bytes.Clone(valid), Engine
			switch kind {
			case "empty":
				r = nil
			case "short":
				r = r[:16]
			case "service":
				r[0] = 0x63
			case "did":
				r[2] = 0x82
			case "count0":
				r[3] = 0
			case "count2":
				r[3] = 2
			case "lowercase":
				r[11] = 'b'
			case "suffix":
				r[15] = '1'
			case "space":
				r[12] = ' '
			case "nonzero":
				r[16] = 'x'
			case "extraid":
				r = append(r, "8966304B8200\x00"...)
			case "padding":
				r = append(r, 0, 0, 0, 0)
			case "module":
				m = Transmission
			case "unknownmodule":
				m = Module{Name: "bad"}
			}
			if _, err := ParseInstalledCalibration(r, m); err == nil {
				t.Fatal("accepted ambiguous or malformed identity")
			}
		})
	}
}

// syntheticStock decodes a generated CUW, with a real package digest. The
// resolver seam is intentional: registry authentication has separate tests in
// stockcuw using a private catalog, never modified production registry data.
func syntheticStock(t *testing.T, data []byte, m Module) stockcuw.Resolver {
	t.Helper()
	cal := firmware.Calibration(data)
	payload, err := firmware.EncodeCUWPayload(data)
	if err != nil {
		t.Fatal(err)
	}
	cid := strings.ReplaceAll(cal[:11], "-", "") + "00"
	manifest := fmt.Sprintf("[Vehicle]\nContactType=P5-CAN\n[CPU01]\nNewCID=%s\nCPUType=%s\nNumberOfTargets=0\n", cid, cuwCPU[len(data)])
	pkg, err := firmware.BuildCUW(firmware.CUW{Metadata: []byte(manifest), Attachments: []firmware.Attachment{{Name: m.Image() + ".txt", Payload: payload}}})
	if err != nil {
		t.Fatal(err)
	}
	images, err := firmware.DecodeImages(pkg, "synthetic-stock.cuw")
	if err != nil || len(images) != 1 {
		t.Fatalf("synthetic CUW: %v", err)
	}
	match := stockcuw.Match{Data: images[0].Data, File: "synthetic-stock.cuw", SHA256: fmt.Sprintf("%x", sha256.Sum256(pkg))}
	return func(calibration, module string, size int) (stockcuw.Match, error) {
		if calibration != cal || module != m.Name || size != len(data) {
			return stockcuw.Match{}, fmt.Errorf("no stock for exact identity %s %s %#x", calibration, module, size)
		}
		return match, nil
	}
}

type metadataFaultAdapter struct {
	virtualISOAdapter
	fault            string
	pending          []byte
	pendingErr       error
	reads, passwords int
}

func (a *metadataFaultAdapter) sendPDU(ctx context.Context, tx, rx uint16, p []byte, timeout time.Duration) error {
	if tx == 1 && len(p) == 4 {
		a.passwords++
	}
	if tx == 0x700 {
		if bytes.Equal(p, []byte{0x10, 3}) && a.fault == "entry" {
			a.pending = []byte{0x7f, 0x10, 0x22}
			return nil
		}
		if bytes.Equal(p, []byte{0x10, 1}) && a.fault == "exit" {
			a.pending = []byte{0x7f, 0x10, 0x22}
			return nil
		}
		if bytes.Equal(p, []byte{0x22, 0xf1, 0x81}) {
			switch a.fault {
			case "idmissing":
				a.pending = []byte{0x7f, 0x22, 0x31}
				return nil
			case "idmodule":
				a.pending = append(append([]byte{0x62, 0xf1, 0x81, 1}, "896650401400"...), 0)
				return nil
			case "idwrong":
				a.pending = append(append([]byte{0x62, 0xf1, 0x81, 1}, "8966304B8100"...), 0)
				return nil
			case "idcount":
				a.pending = append(append([]byte{0x62, 0xf1, 0x81, 2}, "8966304B3300"...), 0)
				return nil
			}
		}
		if p[0] == 0x23 {
			a.reads++
			switch a.fault {
			case "timeout":
				a.pendingErr = os.ErrDeadlineExceeded
				return nil
			case "short":
				a.pending = []byte{0x63, 0}
				return nil
			case "malformedNRC":
				a.pending = []byte{0x7f, 0x23, 0x33, 0}
				return nil
			case "partial", "contradiction", "livebadmirror", "partialbadmirror":
				if a.reads <= 2 {
					v := a.Link.(*sessionTap).VirtualProgram
					offset := int(p[4])<<16 | int(p[5])<<8 | int(p[6])
					a.pending = append([]byte{0x63}, v.image[offset:offset+int(p[7])]...)
					if a.fault == "contradiction" || a.reads == 2 && a.fault != "partial" {
						a.pending[5] ^= 1
					}
					return nil
				}
			case "lateTimeout":
				if a.reads == 2 {
					a.pendingErr = os.ErrDeadlineExceeded
					return nil
				}
			}
		}
	}
	return a.virtualISOAdapter.sendPDU(ctx, tx, rx, p, timeout)
}
func (a *metadataFaultAdapter) receivePDU(ctx context.Context, tx, rx uint16, d time.Time) ([]byte, error) {
	if a.pendingErr != nil {
		err := a.pendingErr
		a.pendingErr = nil
		return nil, err
	}
	if a.pending != nil {
		p := a.pending
		a.pending = nil
		return p, nil
	}
	p, err := a.virtualISOAdapter.receivePDU(ctx, tx, rx, d)
	if tx == 1 && len(p) == 16 && a.fault == "loaderid" {
		p = []byte("89663-04B81-    ")
	}
	return p, err
}

func TestStockMetadataFallbackGates(t *testing.T) {
	for _, test := range []string{"live", "11", "31", "33", "partial", "22", "timeout", "lateTimeout", "entry", "exit", "short", "malformedNRC", "livebadmirror", "partialbadmirror", "contradiction", "idmissing", "idmodule", "idwrong", "idcount", "missing", "password", "loaderid", "memory"} {
		t.Run(test, func(t *testing.T) {
			v, targets := sessionBench(t, 0x180000)
			target := targets[1]
			original := bytes.Clone(v.Engine())
			v.id.MemoryReadNRC = 0x33
			switch test {
			case "live", "livebadmirror":
				v.id.MemoryReadNRC = 0
			case "11":
				v.id.MemoryReadNRC = 0x11
			case "31":
				v.id.MemoryReadNRC = 0x31
			case "22":
				v.id.MemoryReadNRC = 0x22
			case "password":
				v.password = []byte{0, 0, 0, 0}
			case "memory":
				v.memoryInfo[3] = 0x1f
			}
			link := &metadataFaultAdapter{virtualISOAdapter: virtualISOAdapter{Link: v}, fault: test}
			resolve := syntheticStock(t, target.Source.Data, Engine)
			lookups := 0
			options := ProgramOptions{StockLookup: func(cal, module string, size int) (stockcuw.Match, error) {
				lookups++
				if test == "missing" {
					return stockcuw.Match{}, os.ErrNotExist
				}
				return resolve(cal, module, size)
			}}
			journal := filepath.Join(t.TempDir(), "write.json")
			var notes []string
			confirmed := false
			err := ProgramBIN(context.Background(), link, "sim", journal, target.Source.Data, false, func(firmware.Plan, string) error { confirmed = true; return nil }, func(s string) { notes = append(notes, s) }, nil, options)
			success := test == "live" || test == "11" || test == "31" || test == "33" || test == "partial"
			if success {
				if err != nil || !confirmed || v.erases != 2 {
					t.Fatalf("fallback failed: %v events %v", err, v.events)
				}
			} else {
				if err == nil || v.erases != 0 || !bytes.Equal(v.Engine(), original) {
					t.Fatalf("unsafe fallback: %v events %v", err, v.events)
				}
				if _, err := os.Stat(journal); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("created journal before safe erase: %v", err)
				}
			}
			wantLookup := test == "11" || test == "31" || test == "33" || test == "partial" || test == "contradiction" || test == "idwrong" || test == "missing" || test == "password" || test == "loaderid" || test == "memory"
			if (lookups == 1) != wantLookup || lookups > 1 {
				t.Fatalf("lookup calls %d, want lookup %v", lookups, wantLookup)
			}
			if test == "password" && link.passwords != 1 {
				t.Fatalf("retried stock password: %d attempts", link.passwords)
			}
			if success && test != "live" {
				joined := strings.Join(notes, "\n")
				if !strings.Contains(joined, "synthetic-stock.cuw") || !strings.Contains(joined, "live mirror not verified") || !strings.Contains(joined, "SHA256") {
					t.Fatal("missing stock provenance", notes)
				}
				if strings.Contains(joined, fmt.Sprintf("% X", original[0x1004:0x1008])) {
					t.Fatal("password leaked in notes")
				}
			}
		})
	}
}

func TestStockFallbackDryRunAndRestoreAllGeometries(t *testing.T) {
	for _, tc := range []struct {
		module Module
		size   int
		cal    string
	}{
		{Engine, 0x180000, "89663-04B04-"}, {Engine, 0x200000, "89663-04B33-"}, {Transmission, 0x140000, "89665-04014-"},
	} {
		for _, mode := range []string{"dry", "BIN", "CUW"} {
			t.Run(tc.cal+"/"+mode, func(t *testing.T) {
				stock := dynamicSizeFixture(t, tc.size, tc.cal)
				installed := bytes.Clone(stock)
				installed[0x40000] ^= 1 // installed tune; exact stock metadata and password
				var v *VirtualProgram
				var err error
				if tc.module.Name == "engine" {
					v, err = NewVirtualProgram(installed, stock)
				} else {
					v = tcmBench(t, installed, stock)
				}
				if err != nil {
					t.Fatal(err)
				}
				v.id.MemoryReadNRC = 0x33
				engine, tcm := bytes.Clone(v.Engine()), bytes.Clone(v.Gearbox())
				var session VerifySession
				options := ProgramOptions{StockLookup: syntheticStock(t, stock, tc.module), Session: &session}
				source := ThroughputSource{Data: stock, AllowMismatch: true}
				if mode == "CUW" {
					_, source.Records = firmware.NativeRecords(stock, true)
				}
				verify := func() error {
					reports, err := VerifyAll(context.Background(), v, []VerifyTarget{{tc.module, source}}, &session, nil, options)
					if err != nil {
						return err
					}
					if len(reports) != 1 || !reports[0].Passes[0].Mismatch || reports[0].Passes[0].Last != tc.size/4096-1 {
						t.Fatalf("incomplete dry check: %+v", reports)
					}
					if !bytes.Equal(v.Engine(), engine) || !bytes.Equal(v.Gearbox(), tcm) {
						t.Fatal("dry check changed flash")
					}
					return nil
				}
				journal := filepath.Join(t.TempDir(), "write.json")
				switch mode {
				case "dry":
					err = verify()
				case "BIN":
					err = ProgramBIN(context.Background(), v, "sim", journal, stock, false, func(firmware.Plan, string) error { return verify() }, nil, nil, options)
				case "CUW":
					plan, e := CheckProgrammable(stock)
					if e != nil {
						t.Fatal(e)
					}
					update := CUWUpdate{Parts: []CUWPart{{Module: tc.module, Plan: plan, Image: firmware.Image{Data: stock, Records: source.Records}}}}
					err = ProgramCUW(context.Background(), v, "sim", journal, update, func([]Change) error { return verify() }, nil, nil, nil, options)
				}
				if err != nil {
					t.Fatal(err)
				}
				if mode != "dry" {
					flash := v.Engine()
					if tc.module.Name == "transmission" {
						flash = v.Gearbox()
					}
					if !bytes.Equal(flash, stock) {
						t.Fatal("restore differs from stock")
					}
				}
			})
		}
	}
}

func TestVirtualBenchBlockedMemoryKeepsIdentificationAndNativeAccess(t *testing.T) {
	image := dynamicSizeFixture(t, 0x180000, "89663-04B04-")
	tcm := tcmTarget(t, "89665-04014-")
	bench, err := NewVirtualBench(BenchConfig{Engine: image, Identity: VirtualIdentity{TCM: true, Gearbox: tcm, MemoryReadNRC: 0x33}, Write: true})
	if err != nil {
		t.Fatal(err)
	}
	link := bench.Connect()
	defer link.Close()
	for _, m := range []Module{Engine, Transmission} {
		replies := link.Request(m.diag.tx, -1, []byte{0x23, 0x15, 1, 0, 0, 0x10, 0, 36})
		if len(replies) != 1 || !bytes.Equal(replies[0].Data, []byte{0x7f, 0x23, 0x33}) {
			t.Fatalf("memory not blocked: %+v", replies)
		}
		replies = link.Request(m.diag.tx, -1, []byte{0x22, 0xf1, 0x81})
		if len(replies) != 1 {
			t.Fatal(replies)
		}
		if _, err := ParseInstalledCalibration(replies[0].Data, m); err != nil {
			t.Fatal(err)
		}
	}
	if err := ProgramBIN(context.Background(), link, "sim", filepath.Join(t.TempDir(), "write.json"), image, false, approve, nil, nil, ProgramOptions{StockLookup: syntheticStock(t, image, Engine)}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(bench.Image("engine"), image) || !bytes.Equal(bench.Image("transmission"), tcm) {
		t.Fatal("native write changed wrong flash")
	}
}

func TestProbeInstalledStockFallbackAndExitGate(t *testing.T) {
	for _, fault := range []string{"", "22", "exit", "short", "timeout"} {
		t.Run(fault, func(t *testing.T) {
			v, targets := sessionBench(t, 0x180000)
			v.id.MemoryReadNRC = 0x33
			if fault == "22" {
				v.id.MemoryReadNRC = 0x22
			}
			link := &metadataFaultAdapter{virtualISOAdapter: virtualISOAdapter{Link: v}, fault: fault}
			resolve := syntheticStock(t, targets[1].Source.Data, Engine)
			lookups := 0
			b := programmingBus{ctx: context.Background(), link: link, module: Engine, fast: true, stockLookup: func(cal, module string, size int) (stockcuw.Match, error) {
				lookups++
				return resolve(cal, module, size)
			}}
			size, installed, err := b.probeInstalled()
			if fault == "" {
				if err != nil || size != 0x180000 || installed.calibration() != "89663-04B04-" || installed.stockSource == "" || lookups != 1 {
					t.Fatalf("stock probe: size %#x, lookup %d, err %v", size, lookups, err)
				}
			} else if err == nil || lookups != 0 {
				t.Fatalf("unsafe probe fallback: calls %d, err %v", lookups, err)
			}
			if v.arms != 0 || v.erases != 0 {
				t.Fatal("metadata probe entered loader or erased")
			}
		})
	}
}
