package ecu

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/bachajon/YotaFlash/internal/firmware"
)

// Keep the expected geometry independent of the writer and simulator helpers.
// These are open_flasher.py's erase_commands and target_write_blocker mappings.
var dynamicSizeCases = []struct {
	name, calibration, cpu string
	size                   int
	last                   byte
}{
	{"1.5MiB", "89663-04B04-", "87", 0x180000, 0x7f},
	{"2MiB", "89663-04B82-", "86", 0x200000, 0xff},
}

func dynamicSizeFixture(t *testing.T, size int, calibration string) []byte {
	t.Helper()
	image := make([]byte, size)
	copy(image[0x1000:], VirtualMetadata(calibration))
	copy(image[size-36:], image[0x1000:0x1024])
	// Exercise multiple-piece records, including a nonempty final flash page.
	copy(image[0x40000:], VirtualImage(4096))
	copy(image[size-4096:size-36], VirtualImage(4096))
	profile, err := firmware.Lookup(image)
	if err != nil {
		t.Fatal(err)
	}
	image, err = firmware.Fix(image, profile)
	if err != nil {
		t.Fatal(err)
	}
	return image
}

func dynamicSize04B04(t *testing.T) CUWUpdate {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "cuw", "T-0034-18 - 04B04.cuw"))
	if err != nil {
		t.Skip("the repository ships no CUW packages; this needs one in cuw/")
	}
	update, err := CheckCUW(data)
	if err == nil {
		update, err = update.Select("engine") // these cases exercise the 1.5 MiB engine
	}
	if err != nil {
		t.Fatal(err)
	}
	// Golden values from Tacoma's independently decoded stock attachment.
	if enginePart(update).Plan.Calibration != "89663-04B04-" || enginePart(update).Plan.Bytes != 0x180000 ||
		enginePart(update).Plan.SHA256 != "aee0f288b9ba36fc8d2048832748df6deb97f2cb226a75a963935daf73350adb" ||
		enginePart(update).Plan.Finalizer != [5]byte{0x55, 0x63, 0xa0, 0x6f, 0xb8} ||
		enginePart(update).Image.Target.CPUType != "87" || len(enginePart(update).Image.Data) != 0x180000 || len(enginePart(update).Image.Records) != 384 {
		t.Fatalf("04B04 differs from Tacoma reference: plan=%+v, CPU=%s, bytes=%d, records=%d",
			enginePart(update).Plan, enginePart(update).Image.Target.CPUType, len(enginePart(update).Image.Data), len(enginePart(update).Image.Records))
	}
	return update
}

// dynamicSizeTap records the actual erase commands and code-flash stream so a
// shared hardcoded endpoint in writer and simulator cannot make a test pass.
type dynamicSizeTap struct {
	*VirtualProgram
	erases  [][]byte
	stream  []byte
	partial []byte
	total   int
}

func (v *dynamicSizeTap) Unwrap() Link { return v.VirtualProgram }

func (v *dynamicSizeTap) Send(frame Frame) error {
	if frame.ID == 1 && len(frame.Data) == 8 {
		d := frame.Data
		var p []byte
		switch d[0] >> 4 {
		case 0:
			p = d[1 : 1+int(d[0]&15)]
		case 1:
			v.total = int(d[0]&15)<<8 | int(d[1])
			v.partial = append(v.partial[:0], d[2:]...)
		case 2:
			v.partial = append(v.partial, d[1:]...)
			if v.total > 0 && len(v.partial) >= v.total {
				p, v.total = v.partial[:v.total], 0
			}
		}
		if len(p) == 6 && p[0] == 0x42 {
			v.erases = append(v.erases, bytes.Clone(p))
		}
		if v.stage == 5 && len(p) > 1 {
			v.stream = append(v.stream, p...)
		}
	}
	return v.VirtualProgram.Send(frame)
}

func dynamicSizeReadback(t *testing.T, v *VirtualProgram, path string, target []byte) {
	t.Helper()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("completed write retained recovery journal: %v", err)
	}
	v.PowerCycle()
	readback, err := Dump(context.Background(), v, 0, len(target), nil)
	if err != nil || !bytes.Equal(readback, target) {
		t.Fatalf("full %#x-byte readback differs from target: %v", len(target), err)
	}
}

func dynamicSizeJournal(t *testing.T, path string) recoveryRecord {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var record recoveryRecord
	if err := json.Unmarshal(data, &record); err != nil {
		t.Fatal(err)
	}
	return record
}

func TestDynamicSizeCheckCUW(t *testing.T) {
	t.Run("stock 04B04", func(t *testing.T) {
		update := dynamicSize04B04(t)
		want := []string{"89663-04B03-", "89663-04B02-", "89663-04B01-", "89663-04B00-"}
		if !reflect.DeepEqual(enginePart(update).Sources(), want) {
			t.Fatalf("04B04 sources = %v, want %v", enginePart(update).Sources(), want)
		}
		plan, err := CheckProgrammable(enginePart(update).Image.Data)
		if err != nil || plan != enginePart(update).Plan {
			t.Fatalf("decoded CUW is not a recoverable BIN: %+v, %v", plan, err)
		}
	})
	for _, tc := range dynamicSizeCases {
		t.Run(tc.name, func(t *testing.T) {
			image := dynamicSizeFixture(t, tc.size, tc.calibration)
			for _, cpu := range []string{"73", "86", "87", "89"} {
				t.Run("CPU"+cpu, func(t *testing.T) {
					update, err := CheckCUW(cuwFixture(t, image, cpu))
					if cpu != tc.cpu {
						if err == nil {
							t.Fatalf("accepted CPU %s with %#x-byte engine", cpu, tc.size)
						}
						return
					}
					if err != nil {
						t.Fatal(err)
					}
					if enginePart(update).Plan.Bytes != tc.size || len(enginePart(update).Image.Records) != tc.size/4096 || !bytes.Equal(enginePart(update).Image.Data, image) {
						t.Fatalf("CUW geometry or decoded bytes changed: %+v", enginePart(update).Plan)
					}
				})
			}
		})
	}
}

func TestIntegrationDynamicSizeProgramBINAndRecover(t *testing.T) {
	for _, tc := range dynamicSizeCases {
		t.Run(tc.name, func(t *testing.T) {
			target := dynamicSizeFixture(t, tc.size, tc.calibration)
			if tc.size == 0x180000 {
				target = enginePart(dynamicSize04B04(t)).Image.Data
			}
			for _, transformed := range []bool{true, false} {
				for _, interrupt := range []bool{false, true} {
					t.Run(fmt.Sprintf("transformed=%t/interrupted=%t", transformed, interrupt), func(t *testing.T) {
						installed := bytes.Clone(target)
						installed[0x40000] ^= 1 // A real payload change, with identical identity blocks.
						v, err := NewVirtualProgram(installed, target)
						if err != nil {
							t.Fatal(err)
						}
						info := []byte{0, 0, 0, byte((tc.size - 1) >> 16), 0xff, 0xff, 4, 0x97, 1}
						if !transformed {
							copy(info[6:], []byte{0, 0x17, 0})
						}
						if err := v.SetMemoryInfo(info); err != nil {
							t.Fatal(err)
						}
						link := &dynamicSizeTap{VirtualProgram: v}
						path := filepath.Join(t.TempDir(), "recovery.json")
						plan, err := firmware.PlanWrite(target)
						if err != nil {
							t.Fatal(err)
						}
						var phases []string
						progress := func(phase string) {
							r := dynamicSizeJournal(t, path)
							if r.Version != 3 || r.Phase != phase || r.Target != plan || !bytes.Equal(r.MemoryInfo, info) || !bytes.Equal(r.Source, installed[0x1000:0x1024]) {
								t.Fatalf("phase %q lacks a matching durable v3 journal: %+v", phase, r)
							}
							phases = append(phases, phase)
						}
						ctx, cancel := context.WithCancel(context.Background())
						defer cancel()
						last := 0
						cancelWrite := interrupt
						programmed := func(done, total int) {
							if total != tc.size || done <= last || done > total {
								t.Fatalf("invalid byte progress (%d, %d), previous %d", done, total, last)
							}
							last = done
							if cancelWrite {
								cancel()
							}
						}
						err = ProgramBIN(ctx, link, "virtual", path, target, false, approve, progress, programmed)
						if interrupt {
							if !errors.Is(err, context.Canceled) || !v.blank || last <= 0 || last >= tc.size {
								t.Fatalf("expected interruption during erased flash write, got %v, blank=%t, progress=%d", err, v.blank, last)
							}
							if got := dynamicSizeJournal(t, path).Phase; got != "flash_started" {
								t.Fatalf("interrupted journal phase = %q", got)
							}
							v.PowerCycle()
							link = &dynamicSizeTap{VirtualProgram: v}
							phases, last, cancelWrite = nil, 0, false
							err = ProgramBIN(context.Background(), link, "virtual", path, target, true, approve, progress, programmed)
						}
						if err != nil {
							t.Fatal(err)
						}
						wantPhases := []string{"header_started", "header_committed", "flash_started", "flash_committed", "finalizing"}
						wantErases := [][]byte{{0x42, 1, tc.last, 1, tc.last, 0xff}, {0x42, 0, 0, 1, tc.last, 0xff}}
						if last != tc.size || !reflect.DeepEqual(phases, wantPhases) || !reflect.DeepEqual(link.erases, wantErases) {
							t.Fatalf("progress=%d, phases=%v, erases=% X; want %#x, %v, % X", last, phases, link.erases, tc.size, wantPhases, wantErases)
						}
						if transformed {
							decoded, err := firmware.DecodeNativeImage(link.stream)
							if err != nil || !bytes.Equal(decoded, target) {
								t.Fatalf("transmitted code-flash stream does not decode to full target: %v", err)
							}
						} else {
							_, records := firmware.NativeRecords(target, false)
							if !bytes.Equal(link.stream, bytes.Join(records, nil)) {
								t.Fatal("plaintext loader received a different code-flash stream")
							}
						}
						dynamicSizeReadback(t, v, path, target)
					})
				}
			}
		})
	}
}

func TestIntegrationDynamicSizeRecoveryMemoryBinding(t *testing.T) {
	for _, tc := range dynamicSizeCases {
		for _, version := range []int{1, 2, 3} {
			for _, changed := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/v%d/changed-trailer=%t", tc.name, version, changed), func(t *testing.T) {
					target := dynamicSizeFixture(t, tc.size, tc.calibration)
					v, err := NewVirtualProgram(target, target)
					if err != nil {
						t.Fatal(err)
					}
					path := filepath.Join(t.TempDir(), "recovery.json")
					ctx, cancel := context.WithCancel(context.Background())
					defer cancel()
					err = ProgramBIN(ctx, v, "virtual", path, target, false, approve, nil, func(int, int) { cancel() })
					if !errors.Is(err, context.Canceled) || !v.blank {
						t.Fatalf("failed to interrupt after erase: %v, blank=%t", err, v.blank)
					}
					r := dynamicSizeJournal(t, path)
					if r.Version != 3 || r.Phase != "flash_started" {
						t.Fatalf("unexpected interrupted journal: %+v", r)
					}
					if version < 3 {
						r.Version, r.MemoryInfo = version, nil
						if version == 1 {
							r.Source = nil
						}
						if err := saveRecovery(path, r, false); err != nil {
							t.Fatal(err)
						}
					}
					before, err := os.ReadFile(path)
					if err != nil {
						t.Fatal(err)
					}
					v.PowerCycle()
					if changed {
						// Preserve size and transform mode: bind ALL trailer bytes,
						// not just geometry and the format bit.
						v.memoryInfo = bytes.Clone(v.memoryInfo)
						v.memoryInfo[8] ^= 1
					}
					link := &dynamicSizeTap{VirtualProgram: v}
					err = ProgramBIN(context.Background(), link, "virtual", path, target, true, approve, nil, nil)
					if changed || version < 3 && tc.size != 0x200000 {
						if err == nil || len(link.erases) != 0 || !v.blank {
							t.Fatalf("unsafe recovery returned %v, erases=% X, blank=%t", err, link.erases, v.blank)
						}
						after, readErr := os.ReadFile(path)
						if readErr != nil || !bytes.Equal(after, before) {
							t.Fatalf("refused recovery changed its journal: %v", readErr)
						}
						return
					}
					if err != nil {
						t.Fatal(err)
					}
					dynamicSizeReadback(t, v, path, target)
				})
			}
		}
	}
}

func TestIntegrationDynamicSizeStockCUWAndRecovery(t *testing.T) {
	update := dynamicSize04B04(t)
	for _, interrupt := range []bool{false, true} {
		t.Run(fmt.Sprintf("interrupted=%t", interrupt), func(t *testing.T) {
			installed := bytes.Clone(enginePart(update).Image.Data)
			// A listed source, with its own password and the stock loader layout.
			copy(installed[0x1004:0x1008], []byte("TEST"))
			copy(installed[0x100c:0x101d], []byte("89663-04B03-      "))
			copy(installed[len(installed)-36:], installed[0x1000:0x1024])
			v, err := NewVirtualProgram(installed, enginePart(update).Image.Data)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "recovery.json")
			var link Link = v
			if interrupt {
				link = &failDuringVerify{v}
			}
			err = ProgramCUW(context.Background(), link, "virtual", path, update, func(changes []Change) error {
				if len(changes) != 1 || changes[0].Installed != "89663-04B03-" || changes[0].Plan != enginePart(update).Plan {
					t.Fatalf("wrong source/target confirmation: %+v", changes)
				}
				return nil
			}, nil, func(phase string) {
				if strings.HasPrefix(phase, "module_") {
					return
				}
				r := dynamicSizeJournal(t, path)
				if r.Version != 3 || r.Phase != phase || r.Target != enginePart(update).Plan ||
					!bytes.Equal(r.MemoryInfo, []byte{0, 0, 0, 0x17, 0xff, 0xff, 4, 0x97, 1}) ||
					!bytes.Equal(r.Source, installed[0x1000:0x1024]) {
					t.Fatalf("CUW phase %q lacks the matching v3 journal: %+v", phase, r)
				}
			}, nil)
			if interrupt {
				if !errors.Is(err, errCable) || !v.blank || dynamicSizeJournal(t, path).Phase != "verifying" {
					t.Fatalf("expected CUW verification interruption: %v, blank=%t", err, v.blank)
				}
				v.PowerCycle()
				err = ProgramBIN(context.Background(), v, "virtual", path, enginePart(update).Image.Data, true, approve, nil, nil)
			}
			if err != nil {
				t.Fatal(err)
			}
			dynamicSizeReadback(t, v, path, enginePart(update).Image.Data)
		})
	}
}

func TestDynamicSizeLoaderGeometryRejectedBeforeErase(t *testing.T) {
	for _, tc := range dynamicSizeCases {
		for _, malformed := range []string{"nonzero start", "other supported size", "short map"} {
			t.Run(tc.name+"/"+malformed, func(t *testing.T) {
				target := dynamicSizeFixture(t, tc.size, tc.calibration)
				v, err := NewVirtualProgram(target, target)
				if err != nil {
					t.Fatal(err)
				}
				// Fault injection bypasses SetMemoryInfo's configuration guard.
				v.memoryInfo = bytes.Clone(v.memoryInfo)
				switch malformed {
				case "nonzero start":
					v.memoryInfo[2] = 1
				case "other supported size":
					v.memoryInfo[3] ^= 8 // 17FFFF <-> 1FFFFF
				case "short map":
					v.memoryInfo = v.memoryInfo[:8]
				}
				link := &dynamicSizeTap{VirtualProgram: v}
				path := filepath.Join(t.TempDir(), "recovery.json")
				err = ProgramBIN(context.Background(), link, "virtual", path, target, false, approve, nil, nil)
				if err == nil || len(link.erases) != 0 || v.blank || !bytes.Equal(v.image, target) {
					t.Fatalf("bad loader map was not rejected before erase: %v, erases=% X", err, link.erases)
				}
				if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("bad loader map created a journal: %v", err)
				}
			})
		}
	}
}

func TestDynamicSizeCUWRejectsPlaintextBeforeErase(t *testing.T) {
	for _, tc := range dynamicSizeCases {
		t.Run(tc.name, func(t *testing.T) {
			target := dynamicSizeFixture(t, tc.size, tc.calibration)
			update, err := CheckCUW(cuwFixture(t, target, tc.cpu))
			if err != nil {
				t.Fatal(err)
			}
			v, err := NewVirtualProgram(target, target)
			if err != nil {
				t.Fatal(err)
			}
			info := []byte{0, 0, 0, byte((tc.size - 1) >> 16), 0xff, 0xff, 0, 0x17, 0}
			if err := v.SetMemoryInfo(info); err != nil {
				t.Fatal(err)
			}
			link := &dynamicSizeTap{VirtualProgram: v}
			path := filepath.Join(t.TempDir(), "recovery.json")
			err = ProgramCUW(context.Background(), link, "virtual", path, update, approveChanges, nil, nil, nil)
			if err == nil || len(link.erases) != 0 || v.blank || !bytes.Equal(v.image, target) {
				t.Fatalf("OEM CUW records reached a plaintext loader: %v, erases=% X", err, link.erases)
			}
			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("incompatible CUW created a journal: %v", err)
			}
		})
	}
}

func TestDynamicSizeRejectsInstalledGeometryBeforeErase(t *testing.T) {
	small := dynamicSizeFixture(t, 0x180000, "89663-04B04-")
	large := dynamicSizeFixture(t, 0x200000, "89663-04B82-")
	for _, tc := range []struct{ installed, target []byte }{{small, large}, {large, small}} {
		t.Run(fmt.Sprintf("%x-to-%x", len(tc.installed), len(tc.target)), func(t *testing.T) {
			if _, err := NewVirtualProgram(tc.installed, tc.target); err == nil {
				t.Fatal("virtual programmer accepted mismatched image sizes")
			}
			v, err := NewVirtualProgram(tc.installed, tc.installed)
			if err != nil {
				t.Fatal(err)
			}
			link := &dynamicSizeTap{VirtualProgram: v}
			path := filepath.Join(t.TempDir(), "recovery.json")
			err = ProgramBIN(context.Background(), link, "virtual", path, tc.target, false, func(firmware.Plan, string) error {
				t.Fatal("wrong installed geometry reached operator confirmation")
				return nil
			}, nil, nil)
			if err == nil || v.loader || v.blank || len(link.erases) != 0 || !bytes.Equal(v.image, tc.installed) {
				t.Fatalf("size mismatch must leave the running ECU unchanged: %v, erases=% X", err, link.erases)
			}
			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("size mismatch created a journal: %v", err)
			}
		})
	}
}

func TestDynamicSizeRejectsInvalidTargetsBeforeTraffic(t *testing.T) {
	for _, tc := range dynamicSizeCases {
		target := dynamicSizeFixture(t, tc.size, tc.calibration)
		for _, size := range []int{0, 0x1000, 0x140000, tc.size - 4096, tc.size + 4096} {
			t.Run(fmt.Sprintf("%s/%x", tc.name, size), func(t *testing.T) {
				bad := make([]byte, size)
				copy(bad, target)
				if size >= 0x1024 {
					copy(bad[size-36:], target[0x1000:0x1024])
				}
				link := &scripted{t: t}
				path := filepath.Join(t.TempDir(), "recovery.json")
				err := ProgramBIN(context.Background(), link, "virtual", path, bad, false, func(firmware.Plan, string) error {
					t.Fatal("invalid target reached confirmation")
					return nil
				}, nil, nil)
				if err == nil || link.sent != 0 {
					t.Fatalf("invalid target returned %v after %d frames", err, link.sent)
				}
				if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("invalid target created a journal: %v", err)
				}
			})
		}
	}
}
