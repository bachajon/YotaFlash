package ecu

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bachajon/YotaFlash/internal/firmware"
)

type preverifyTap struct {
	*VirtualProgram
	commands    []byte
	fault       string
	sawMismatch bool
}

func (p *preverifyTap) Unwrap() Link { return p.VirtualProgram }
func (p *preverifyTap) Send(f Frame) error {
	if f.ID == 1 && len(f.Data) > 1 && f.Data[0]>>4 == 0 {
		cmd := f.Data[1]
		p.commands = append(p.commands, cmd)
		if cmd == 0x17 && p.fault == "transfer" {
			return os.ErrDeadlineExceeded
		}
		if cmd == 0x50 && p.stage == 20 && p.fault == "early mismatch" {
			p.final = 2
			p.busy = 0
		}
	}
	return p.VirtualProgram.Send(f)
}
func (p *preverifyTap) Receive(d time.Time) (Frame, error) {
	if p.sawMismatch && p.fault == "missing closing ACK" {
		return Frame{}, os.ErrDeadlineExceeded
	}
	f, e := p.VirtualProgram.Receive(d)
	if f.ID == 2 && len(f.Data) >= 2 && f.Data[0] == 1 && f.Data[1] == 2 {
		p.sawMismatch = true
	}
	return f, e
}

func TestPreverifyBINOrderAndFailures(t *testing.T) {
	for _, tc := range []struct {
		name              string
		mismatch, enabled bool
		fault             string
	}{
		{name: "matching", enabled: true}, {name: "different tune", mismatch: true, enabled: true},
		{name: "explicit skip"}, {name: "transfer fails", enabled: true, fault: "transfer"},
		{name: "early mismatch", enabled: true, fault: "early mismatch"},
		{name: "missing closing ACK", enabled: true, mismatch: true, fault: "missing closing ACK"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := writeFixture(t, true)
			installed := bytes.Clone(target)
			if tc.mismatch {
				installed[0x40000] ^= 1
			}
			v, e := NewVirtualProgram(installed, target)
			if e != nil {
				t.Fatal(e)
			}
			tap := &preverifyTap{VirtualProgram: v, fault: tc.fault}
			journal := filepath.Join(t.TempDir(), "write.json")
			var phases []string
			e = ProgramBIN(context.Background(), tap, "sim", journal, target, false, func(firmware.Plan, string) error { return nil }, func(s string) { phases = append(phases, s) }, nil, ProgramOptions{Preverify: tc.enabled})
			if tc.fault != "" {
				if e == nil || slices.Contains(tap.commands, 0x42) || !bytes.Equal(v.Engine(), installed) {
					t.Fatalf("failed verification reached erase: %v", e)
				}
				if _, err := os.Stat(journal); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("journal created before erase: %v", err)
				}
				return
			}
			if e != nil {
				t.Fatal(e)
			}
			verify, erase := slices.Index(tap.commands, 0x17), slices.Index(tap.commands, 0x42)
			if tc.enabled && (verify < 0 || erase < verify) {
				t.Fatal("verify did not precede erase")
			}
			if !tc.enabled && verify >= 0 {
				t.Fatal("opt out ignored")
			}
			if tc.enabled {
				want := "preverify_match"
				if tc.mismatch {
					want = "preverify_mismatch"
				}
				if !slices.Contains(phases, want) {
					t.Fatal(phases)
				}
			}
			if !bytes.Equal(v.Engine(), target) {
				t.Fatal("wrong final image")
			}
		})
	}
}

func TestPreverifyCUWAllowsDifferentCalibrationButPostWriteIsStrict(t *testing.T) {
	for _, badWrite := range []bool{false, true} {
		target := writeFixture(t, true)
		u, e := CheckCUW(cuwFixture(t, target, "86"))
		if e != nil {
			t.Fatal(e)
		}
		v, e := NewVirtualProgram(sourceFixture(target, "89663-04B81-"), target)
		if e != nil {
			t.Fatal(e)
		}
		if badWrite {
			v.VerifyMismatches = 1
		}
		tap := &preverifyTap{VirtualProgram: v}
		var phases []string
		e = ProgramCUW(context.Background(), tap, "sim", filepath.Join(t.TempDir(), "write.json"), u, func([]Change) error { return nil }, nil, func(s string) { phases = append(phases, s) }, nil, ProgramOptions{Preverify: true})
		if !slices.Contains(phases, "preverify_mismatch") {
			t.Fatal("different calibration was not compared")
		}
		if badWrite {
			if e == nil || !strings.Contains(e.Error(), "status 02") {
				t.Fatalf("post-write mismatch ignored: %v", e)
			}
		} else if e != nil {
			t.Fatal(e)
		}
		if slices.Index(tap.commands, 0x17) > slices.Index(tap.commands, 0x42) {
			t.Fatal("erase preceded verify")
		}
	}
}

func TestPreverifyCUWBothCores(t *testing.T) {
	u, v, engine, tcm := twoPartBench(t, "89665-04013-")
	var phases []string
	err := ProgramCUW(context.Background(), v, "sim", filepath.Join(t.TempDir(), "write.json"), u, func([]Change) error { return nil }, nil, func(s string) { phases = append(phases, s) }, nil, ProgramOptions{Preverify: true})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(v.Engine(), engine) || !bytes.Equal(v.Gearbox(), tcm) {
		t.Fatal("incorrect final image")
	}
	n := 0
	for _, s := range phases {
		if s == "preverify_mismatch" {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("expected separate mismatch check for both cores: %v", phases)
	}
}

func TestPreverifyAdapterManagedTCM(t *testing.T) {
	target := tcmTarget(t, "89665-04014-")
	installed := bytes.Clone(target)
	installed[0x40000] ^= 1
	v := tcmBench(t, installed, target)
	a := &virtualISOAdapter{Link: v}
	var phases []string
	err := ProgramBIN(context.Background(), a, "virtual", filepath.Join(t.TempDir(), "write.json"), target, false, approve, func(s string) { phases = append(phases, s) }, nil, ProgramOptions{Preverify: true})
	if err != nil {
		t.Fatal(err)
	}
	if a.largest != 1024 || !slices.Contains(phases, "preverify_mismatch") || !bytes.Equal(v.Gearbox(), target) {
		t.Fatalf("adapter preverify/write incomplete: %v", phases)
	}
}
