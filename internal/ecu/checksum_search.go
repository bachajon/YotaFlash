package ecu

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"

	"github.com/bachajon/YotaFlash/internal/firmware"
)

const engineChecksumPage = 0x003

// ChecksumSearchResult is the result of a read-only search for the engine's
// 16-bit balancing word. The Adler/CVN field is supplied by the caller from
// the read-only OBD 09 06 response, so only 65,536 u16 values are searched.
type ChecksumSearchResult struct {
	U16        uint16 `json:"u16"`
	U32        uint32 `json:"u32"`
	Attempts   int    `json:"attempts"`
	Total      int    `json:"total"`
	MemoryInfo []byte `json:"memoryInfo"`
}

// BruteForceEngineChecksum probes one native checksum record at a time with
// 0x17. It arms and logs into the engine loader once, then leaves that loader
// session open when it returns. No erase, write, finalizer, or power-cycle
// command is sent by this function.
//
// The caller supplies the exact image body for the candidate and the raw
// little-endian u32 value reported by OBD mode 09 PID 06. The search varies
// only the engine u16 balancing word at 0x3080. Optional pages are compared
// after a checksum match, still before this function returns and still without
// changing flash.
func BruteForceEngineChecksum(ctx context.Context, link Link, image, identity []byte, u32 uint32, start, end uint32, verifyPages []int, progress func(done, total int)) (ChecksumSearchResult, error) {
	var result ChecksumSearchResult
	if link == nil {
		return result, fmt.Errorf("checksum search requires a transport")
	}
	if len(image) != 0x180000 && len(image) != 0x200000 {
		return result, fmt.Errorf("checksum search requires a 1.5 or 2 MiB engine image")
	}
	if len(identity) < 0x1024 || len(identity) != len(image) {
		return result, fmt.Errorf("checksum search identity does not match the engine image size")
	}
	if start > 0xffff || end > 0xffff || start > end {
		return result, fmt.Errorf("checksum search range must be within 0000-FFFF")
	}
	for _, page := range verifyPages {
		if page < 0 || page >= len(image)/firmware.PageSize {
			return result, fmt.Errorf("checksum search verification page %#x is outside the image", page)
		}
	}

	installed := metadataOf(identity)
	if installed.layout() == nil || installed.calibration() == "" {
		return result, fmt.Errorf("checksum search identity has no usable loader metadata")
	}
	b := programmingBus{ctx: ctx, link: link, module: Engine, fast: simulated(link)}
	if err := b.arm(); err != nil {
		return result, fmt.Errorf("arm loader: %w", err)
	}
	if err := b.login(installed.password(), []string{installed.calibration()}); err != nil {
		return result, fmt.Errorf("loader login: %w", err)
	}
	info, err := b.comparisonMemory(len(image))
	if err != nil {
		return result, fmt.Errorf("read loader memory map: %w", err)
	}
	result.MemoryInfo = bytes.Clone(info)
	transformed := info[7]&0x80 != 0
	total := int(end-start) + 1
	result.Total = total

	for candidate := start; candidate <= end; candidate++ {
		guess := bytes.Clone(image)
		binary.LittleEndian.PutUint16(guess[0x3080:0x3082], uint16(candidate))
		binary.LittleEndian.PutUint32(guess[0x3084:0x3088], u32)
		record, err := firmware.NativeRecordAt(guess, engineChecksumPage, transformed)
		if err != nil {
			return result, fmt.Errorf("encode checksum record %#x: %w", candidate, err)
		}
		records := make([][]byte, engineChecksumPage+1)
		records[engineChecksumPage] = record
		source := ThroughputSource{AllowMismatch: true, Data: guess, Records: records}
		pass, err := b.measureVerify(&countingLink{Link: link}, source, records, 0, engineChecksumPage, engineChecksumPage)
		result.Attempts++
		if progress != nil {
			progress(result.Attempts, total)
		}
		if err != nil {
			return result, fmt.Errorf("checksum candidate %04X: %w", candidate, err)
		}
		if pass.Mismatch {
			if candidate == 0xffff {
				break
			}
			continue
		}

		result.U16 = uint16(candidate)
		result.U32 = u32
		// Confirm any requested stable records using the same logged-in loader
		// session. This remains a comparison-only operation.
		for _, page := range verifyPages {
			if page == engineChecksumPage {
				continue
			}
			verifyGuess := bytes.Clone(guess)
			verifyRecord, err := firmware.NativeRecordAt(verifyGuess, page, transformed)
			if err != nil {
				return result, fmt.Errorf("encode verification record %#x: %w", page, err)
			}
			verifyRecords := make([][]byte, page+1)
			verifyRecords[page] = verifyRecord
			verifySource := ThroughputSource{AllowMismatch: true, Data: verifyGuess, Records: verifyRecords}
			verify, err := b.measureVerify(&countingLink{Link: link}, verifySource, verifyRecords, 0, page, page)
			if err != nil {
				return result, fmt.Errorf("verification record %#x: %w", page, err)
			}
			if verify.Mismatch {
				return result, fmt.Errorf("checksum %04X matched but verification record %#x differed", result.U16, page)
			}
		}
		return result, nil
	}
	return result, fmt.Errorf("no checksum balancing word matched after %d read-only attempts", result.Attempts)
}
