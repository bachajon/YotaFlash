package wicanjob

import (
	"bytes"
	"fmt"
	"github.com/bachajon/YotaFlash/internal/ecu"
	"github.com/bachajon/YotaFlash/internal/firmware"
	"strings"
	"testing"
)

// No proprietary images required: exercise the actual Berry script with generated records.
func syntheticPreverifyUpdate(t *testing.T) ecu.CUWUpdate {
	t.Helper()
	var attachments []firmware.Attachment
	manifest := "[Vehicle]\nContactType=P5-CAN\n"
	for i, spec := range []struct {
		cid, cpu string
		size     int
	}{{"89665-04014-", "89", 0x140000}, {"89663-04B33-", "86", 0x200000}} {
		image := make([]byte, spec.size)
		copy(image[0x1000:], ecu.VirtualMetadata(spec.cid))
		copy(image[len(image)-36:], image[0x1000:0x1024])
		copy(image[0x40000:], ecu.VirtualImage(4096))
		profile, e := firmware.Lookup(image)
		if e != nil {
			t.Fatal(e)
		}
		image, e = firmware.Fix(image, profile)
		if e != nil {
			t.Fatal(e)
		}
		payload, e := firmware.EncodeCUWPayload(image)
		if e != nil {
			t.Fatal(e)
		}
		attachments = append(attachments, firmware.Attachment{Name: fmt.Sprintf("part%d.txt", i), Payload: payload})
		cid := strings.ReplaceAll(spec.cid[:11], "-", "") + "00"
		manifest += fmt.Sprintf("[CPU%02d]\nNewCID=%s\nCPUType=%s\nNumberOfTargets=1\n1_TargetCalibration=%s\n", i+1, cid, spec.cpu, cid)
	}
	data, e := firmware.BuildCUW(firmware.CUW{Metadata: []byte(manifest), Attachments: attachments})
	if e != nil {
		t.Fatal(e)
	}
	u, e := ecu.CheckCUW(data)
	if e != nil {
		t.Fatal(e)
	}
	return u
}

// The pre-write pass precedes every erase, including when both cores change.
func TestScriptPreverifyBeforeWrite(t *testing.T) {
	for _, kind := range []string{"CUW both", "engine BIN"} {
		for _, enabled := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/%v", kind, enabled), func(t *testing.T) {
				u := syntheticPreverifyUpdate(t)
				v := bench(t, u)
				v.Engine()[0x40000] ^= 1 // complete pre-verify mismatch must permit programming
				sd := t.TempDir()
				var job Job
				if kind == "engine BIN" {
					sel, _ := u.Select("engine")
					job, _ = jobForSource(t, v, Source{BIN: sel.Parts[0].Image.Data}, ModeWrite, sd)
				} else {
					job, _ = jobFor(t, v, u, ModeWrite, sd)
				}
				job.Preverify = enabled
				link := &tap{Link: v}
				res := runSim(t, link, sd, stage(t, sd, job), simHooks{})
				if !res.ok {
					t.Fatalf("write: %s\n%s", res.text, strings.Join(res.log, "\n"))
				}
				if enabled && !logHas(res, "transfer verified before erase") {
					t.Fatal("missing preverify")
				}
				for _, p := range job.Parts {
					id := uint16(1)
					if p.Module.Name == "transmission" {
						id = 3
					}
					seen := false
					for _, sent := range link.sent {
						f := sent.f
						if f.ID != id || len(f.Data) < 2 || f.Data[0]>>4 != 0 {
							continue
						}
						if f.Data[1] == 0x17 {
							seen = true
						}
						if f.Data[1] == 0x42 {
							if seen != enabled {
								t.Fatalf("preverify before erase = %v, want %v", seen, enabled)
							}
							break
						}
					}
				}
			})
		}
	}
}

func TestScriptPreverifyFailureNeverErases(t *testing.T) {
	for _, fault := range []string{"timeout", "early mismatch", "bad status", "missing closing ACK"} {
		t.Run(fault, func(t *testing.T) {
			u := syntheticPreverifyUpdate(t)
			v := bench(t, u)
			sd := t.TempDir()
			sel, _ := u.Select("engine")
			job, _ := jobFor(t, v, sel, ModeWrite, sd)
			job.Preverify = true
			before := append([]byte(nil), v.Engine()...)
			if fault == "missing closing ACK" {
				v.Engine()[0x40000] ^= 1
				before = append([]byte(nil), v.Engine()...)
			}
			link := &tap{Link: v}
			comparing, changed, gotMismatch := false, false, false
			res := runSim(t, link, sd, stage(t, sd, job), simHooks{
				send: func(f ecu.Frame) error {
					if f.ID == 1 && len(f.Data) > 1 && f.Data[0]>>4 == 0 && f.Data[1] == 0x17 {
						comparing = true
					}
					return v.Send(f)
				},
				recv: func(f ecu.Frame) (ecu.Frame, bool) {
					if !comparing || f.ID != 2 || len(f.Data) < 2 {
						return f, true
					}
					if fault == "timeout" {
						return f, false
					}
					if gotMismatch && fault == "missing closing ACK" {
						return f, false
					}
					if f.Data[0] == 1 && f.Data[1] == 2 {
						gotMismatch = true
					}
					if !changed && f.Data[0] == 1 && f.Data[1] == 0 && (fault == "early mismatch" || fault == "bad status") {
						changed = true
						f.Data = append([]byte(nil), f.Data...)
						f.Data[1] = 0x77
						if fault == "early mismatch" {
							f.Data[1] = 2
						}
					}
					return f, true
				},
			})
			if res.ok || toolSent(link.sent, 1, 0x42) != 0 || hasEvent(res, "commit") || !bytes.Equal(v.Engine(), before) {
				t.Fatalf("%s reached erase: %v %s", fault, res.ok, res.text)
			}
		})
	}
}
