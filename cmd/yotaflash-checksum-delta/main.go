// Command yotaflash-checksum-delta calculates new Gen-2 checksum fields from
// known byte edits without reading or writing an ECU. It is intended for
// offline recovery analysis, not as a flash command.
package main

import (
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/bachajon/YotaFlash/internal/firmware"
)

type patchList []firmware.DeltaPatch

func (p *patchList) String() string { return fmt.Sprintf("%d patch(es)", len(*p)) }

func (p *patchList) Set(value string) error {
	parts := strings.Split(value, ":")
	if len(parts) != 3 {
		return errors.New("expected OFFSET:OLDHEX:NEWHEX")
	}
	offset, err := parseNumber(parts[0], 64)
	if err != nil {
		return fmt.Errorf("offset: %w", err)
	}
	oldBytes, err := hex.DecodeString(parts[1])
	if err != nil {
		return fmt.Errorf("old bytes: %w", err)
	}
	newBytes, err := hex.DecodeString(parts[2])
	if err != nil {
		return fmt.Errorf("new bytes: %w", err)
	}
	if len(oldBytes) == 0 || len(oldBytes) != len(newBytes) {
		return errors.New("old and new byte strings must be non-empty and the same length")
	}
	if offset > uint64(^uint(0)>>1) {
		return errors.New("offset is too large")
	}
	*p = append(*p, firmware.DeltaPatch{Offset: int(offset), Old: oldBytes, New: newBytes})
	return nil
}

func parseNumber(value string, bits int) (uint64, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, errors.New("value is empty")
	}
	return strconv.ParseUint(value, 0, bits)
}

func run(args []string) error {
	flags := flag.NewFlagSet("yotaflash-checksum-delta", flag.ContinueOnError)
	flags.SetOutput(flag.CommandLine.Output())
	sizeText := flags.String("size", "", "complete image size in bytes, decimal or 0x-prefixed")
	profileText := flags.String("profile", "engine", "checksum profile: engine or tcm")
	u16Text := flags.String("u16", "", "original engine balancing word, e.g. 0x8e11")
	u32Text := flags.String("adler", "", "original Adler-32/CVN field, e.g. 0x81e10495")
	var patches patchList
	flags.Var(&patches, "patch", "known edit OFFSET:OLDHEX:NEWHEX; repeat for sparse edits")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *sizeText == "" || *u32Text == "" {
		return errors.New("-size and -adler are required")
	}
	size, err := parseNumber(*sizeText, 32)
	if err != nil || size == 0 {
		if err == nil {
			return errors.New("size must be greater than zero")
		}
		return fmt.Errorf("size: %w", err)
	}
	u32, err := parseNumber(*u32Text, 32)
	if err != nil {
		return fmt.Errorf("adler: %w", err)
	}
	profile := firmware.Profile{Size: int(size)}
	switch strings.ToLower(*profileText) {
	case "engine":
		profile.UsesU16 = true
	case "tcm", "gearbox":
	case "":
		return errors.New("profile must be engine or tcm")
	default:
		return fmt.Errorf("unknown profile %q: use engine or tcm", *profileText)
	}
	var u16 uint64
	if *u16Text != "" {
		u16, err = parseNumber(*u16Text, 16)
		if err != nil {
			return fmt.Errorf("u16: %w", err)
		}
	} else if profile.UsesU16 {
		return errors.New("-u16 is required for an engine profile")
	}
	checksums, err := firmware.CalculateDelta(int(size), profile, firmware.Checksums{U16: uint16(u16), U32: uint32(u32)}, patches)
	if err != nil {
		return err
	}
	fmt.Printf("new u16: %04X  (little-endian bytes %02X %02X)\n", checksums.U16, byte(checksums.U16), byte(checksums.U16>>8))
	fmt.Printf("new adler: %08X (little-endian bytes %02X %02X %02X %02X)\n", checksums.U32,
		byte(checksums.U32), byte(checksums.U32>>8), byte(checksums.U32>>16), byte(checksums.U32>>24))
	return nil
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Println("error:", err)
		fmt.Println("usage: yotaflash-checksum-delta -size SIZE -profile engine -u16 OLD -adler OLD -patch OFFSET:OLDHEX:NEWHEX")
		panic(err)
	}
}
