package wicanjob

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"

	"github.com/bachajon/YotaFlash/internal/ecu"
	"github.com/bachajon/YotaFlash/wican"
)

// Modes the script runs.
const (
	ModeIdentify = "identify"
	ModeVerify   = "verify"
	ModeWrite    = "write"
	ModeRecover  = "recover"
	ModeRead     = "read"
)

// DryRunReady is the script's authorization prompt, never an ordinary prompt
// the web UI may answer without its server-enforced write confirmation.
const DryRunReady = "dry-run-ready"

const DryRunCancelled = "Dry run complete; writing declined; nothing erased"

// Part is one core a job programs or checks.
type Part struct {
	Module      ecu.Module
	Size        int      // the core's flash size
	Records     [][]byte // the loader records, one per 4 KiB page (not needed to identify)
	Transformed bool     // the records are transformed ZV (an OEM CUW's)
	// Installed is the 36-byte identity block at 0x1000 an identify run read
	// and the gates approved, and Aux the 0x3082 field: the script refuses an
	// ECU that holds anything else.
	Installed, Aux []byte
	// StockFallback authorizes inference only after a fresh explicit 23 denial
	// and matching live F181. These fields retain its approved provenance.
	StockFallback          bool
	InstalledID            string // exact 12-character wire CID
	StockFile, StockSHA256 string
	// Target is the destination's identity block (optional): a recovery also
	// accepts a loader that names it.
	Target []byte
	// Header and Finalizer make the part a BIN write (ProgramBIN's sequence):
	// 05, the header record over the last page, the flash records, then the
	// finalizer (55 ...). Nil for a CUW update's part.
	Header, Finalizer []byte
}

// BIN reports a BIN write's part.
func (p Part) BIN() bool { return p.Header != nil }

// Job is one run of the script.
type Job struct {
	DryRunFirst bool // ModeWrite: compare all cores, retain final loader, then ask write/cancel
	Preverify   bool // compare all records before each part's first erase; mismatch is allowed
	// DetailBlocks makes a standalone verify emit one compact status map per
	// native 4 KiB record. It is intentionally restricted to verify mode; a
	// write's preverify remains the fast aggregate comparison.
	DetailBlocks bool
	Mode         string
	Parts        []Part // the transmission before the engine, as Toyota programs them
	Dir          string // the job's folder on the SD card, /sd/...
	GapUS        int    // frame spacing on the loaders; 0: the script's 300 µs
	// Verify is what verify mode accepts: "match" (every record equal) or
	// "any" (status 02 still proves the transfer). "" is "match".
	Verify string
}

// ScriptPath is where the job puts the script.
func (j Job) ScriptPath() string { return j.Dir + "/toyota_gen2.be" }

// RecordsPath is where the job puts a part's records.
func (j Job) RecordsPath(p Part) string { return j.Dir + "/" + p.Module.Name + ".yfr" }

// ReadPath is where a read puts the part's image.
func (j Job) ReadPath(p Part) string { return j.Dir + "/" + p.Module.Name + "-read.bin" }

// Stage returns the files the job uploads (SD path to content) and the run's params.
func (j Job) Stage() (map[string][]byte, map[string]any, error) {
	switch j.Mode {
	case ModeIdentify, ModeVerify, ModeWrite, ModeRecover, ModeRead:
	default:
		return nil, nil, fmt.Errorf("unknown mode %q", j.Mode)
	}
	if !strings.HasPrefix(j.Dir, "/sd/") || strings.Contains(j.Dir, "..") || len(j.Dir) > 96 {
		return nil, nil, fmt.Errorf("job folder %q must be a short path under /sd/", j.Dir)
	}
	if len(j.Parts) == 0 || len(j.Parts) > 2 {
		return nil, nil, fmt.Errorf("a job has one or two parts, not %d", len(j.Parts))
	}
	if len(j.Parts) == 2 && (j.Parts[0].Module.Name != ecu.Transmission.Name || j.Parts[1].Module.Name != ecu.Engine.Name) {
		return nil, nil, fmt.Errorf("two parts go transmission first, then engine")
	}
	if j.Mode == ModeRecover && len(j.Parts) != 1 {
		return nil, nil, fmt.Errorf("recover one part at a time")
	}
	if j.Mode == ModeRead && len(j.Parts) != 1 {
		return nil, nil, fmt.Errorf("read one part at a time")
	}
	if j.DryRunFirst && j.Mode != ModeWrite {
		return nil, nil, fmt.Errorf("DryRunFirst requires write mode")
	}
	if j.DetailBlocks && j.Mode != ModeVerify {
		return nil, nil, fmt.Errorf("DetailBlocks requires verify mode")
	}
	if len(j.Parts) > 1 && (j.Parts[0].BIN() || j.Parts[1].BIN()) {
		return nil, nil, fmt.Errorf("a BIN programs one core: a job of its own")
	}
	files := map[string][]byte{j.ScriptPath(): wican.ToyotaGen2}
	var names []string
	params := map[string]any{"mode": j.Mode}
	if j.DryRunFirst {
		params["dry_run_first"] = 1
	}
	if j.Mode == ModeWrite && j.Preverify {
		params["preverify"] = 1
	}
	if j.DetailBlocks {
		params["detail_blocks"] = 1
	}
	if j.GapUS != 0 {
		params["gap_us"] = j.GapUS
	}
	for _, p := range j.Parts {
		name := p.Module.Name
		names = append(names, name)
		if j.Mode == ModeRead {
			// size 0: the script finds it, as YotaFlash's read does
			if p.Size != 0 && !p.Module.Sized(p.Size) {
				return nil, nil, fmt.Errorf("%#x bytes is not a %s flash size", p.Size, p.Module.Label())
			}
			if p.Size != 0 {
				params[name+"_size"] = p.Size
			}
			params["read_path"] = j.ReadPath(p)
			continue
		}
		if !p.Module.Sized(p.Size) {
			return nil, nil, fmt.Errorf("%#x bytes is not a %s flash size", p.Size, p.Module.Label())
		}
		params[name+"_size"] = p.Size
		if j.Mode == ModeIdentify {
			continue
		}
		if len(p.Records) != p.Size/pageSize {
			return nil, nil, fmt.Errorf("the %s part has %d records for %d pages", name, len(p.Records), p.Size/pageSize)
		}
		if len(p.Installed) != 36 || len(p.Aux) != 2 {
			return nil, nil, fmt.Errorf("the %s part has no approved identity block", name)
		}
		if p.BIN() && (len(p.Finalizer) != 5 || p.Finalizer[0] != 0x55 || len(p.Target) != 36) {
			return nil, nil, fmt.Errorf("the %s BIN part needs its 55 finalizer and destination identity", name)
		}
		file, _, err := EncodeRecordsWithHeader(p.Header, p.Records, p.Transformed)
		if err != nil {
			return nil, nil, fmt.Errorf("%s records: %w", name, err)
		}
		if p.BIN() {
			params[name+"_kind"] = "bin"
			params[name+"_finalizer"] = strings.ToUpper(hex.EncodeToString(p.Finalizer))
		}
		// Upload reads every staged file back, so the script checks none
		files[j.RecordsPath(p)] = file
		params[name+"_records"] = j.RecordsPath(p)
		params[name+"_installed"] = strings.ToUpper(hex.EncodeToString(p.Installed))
		params[name+"_aux"] = strings.ToUpper(hex.EncodeToString(p.Aux))
		if p.StockFallback {
			if err := validateStockApproval(p.Module, p.Installed, p.InstalledID, p.StockFile, p.StockSHA256); err != nil {
				return nil, nil, err
			}
			params[name+"_stock_fallback"] = 1
			params[name+"_installed_id"] = p.InstalledID
			params[name+"_stock_file"] = p.StockFile
			params[name+"_stock_sha256"] = p.StockSHA256
		}
		if len(p.Target) == 36 {
			params[name+"_target"] = strings.ToUpper(hex.EncodeToString(p.Target))
		}
		if j.Mode == ModeVerify && j.Verify != "" {
			params[name+"_verify"] = j.Verify
		}
	}
	params["parts"] = strings.Join(names, ",")
	return files, params, nil
}

// Identity is one core's identity as an identify run logged it.
type Identity struct {
	Module   string
	Header   []byte // the 36-byte block at 0x1000
	Aux      []byte // the 0x3082 field
	Mirrored bool   // the block at the end of flash is the same
	// Stock-derived Header/Aux are not reported as a live mirror match.
	StockFallback          bool
	InstalledID            string
	StockFile, StockSHA256 string
	IDs                    []byte // live F181 reply, including count and padding
	BlockedNRC             byte
	LiveBlocks             [][]byte // indexed header/footer/aux; nil where denied
}

// ReadLine is what a read run logged at its end: "read <part> <size> <sums>",
// sums being WordSum's two sums of the bytes it received, s2 then s1, as 16
// hex digits.
type ReadLine struct {
	Module string
	Size   int
	Sums   uint64 // s2<<32 | s1
}

// ParseRead reads a read run's last line.
func ParseRead(line string) (ReadLine, bool) {
	f := strings.Fields(line)
	if len(f) != 4 || f[0] != "read" || len(f[3]) != 16 {
		return ReadLine{}, false
	}
	var r ReadLine
	if _, err := fmt.Sscanf(f[2]+" "+f[3], "%d %x", &r.Size, &r.Sums); err != nil || r.Size <= 0 {
		return ReadLine{}, false
	}
	r.Module = f[1]
	return r, true
}

// WordSum is the read script's check: Fletcher's two sums over the data's
// 32-bit little-endian words (a short tail padded with zeros), both mod 2^32,
// s1 += word, s2 += s1. It returns s2<<32 | s1.
func WordSum(data []byte) uint64 {
	var s1, s2 uint32
	for i := 0; i < len(data); i += 4 {
		var w [4]byte
		copy(w[:], data[i:])
		s1 += binary.LittleEndian.Uint32(w[:])
		s2 += s1
	}
	return uint64(s2)<<32 | uint64(s1)
}

// ParseReading reads a read run's first line, "reading <part> into <path>".
func ParseReading(line string) (module, path string, ok bool) {
	f := strings.Fields(line)
	if len(f) != 4 || f[0] != "reading" || f[2] != "into" || !strings.HasPrefix(f[3], "/sd/") {
		return "", "", false
	}
	return f[1], f[3], true
}

// ParseIDs reads a read run's "ids <part> <22 F1 81 reply>" line.
func ParseIDs(line string) (module string, reply []byte, ok bool) {
	f := strings.Fields(line)
	if len(f) != 3 || f[0] != "ids" {
		return "", nil, false
	}
	reply, err := hex.DecodeString(f[2])
	if err != nil || len(reply) < 3 {
		return "", nil, false
	}
	return f[1], reply, true
}

// ParseIdentity reads an identify run's log line:
// "identity <part> <0x1000 block> <0x3082 field> mirrored|unmirrored".
func ParseIdentity(line string) (Identity, bool) {
	f := strings.Fields(line)
	if len(f) != 5 || f[0] != "identity" || (f[4] != "mirrored" && f[4] != "unmirrored") {
		return Identity{}, false
	}
	header, err1 := hex.DecodeString(f[2])
	aux, err2 := hex.DecodeString(f[3])
	if err1 != nil || err2 != nil || len(header) != 36 || len(aux) != 2 {
		return Identity{}, false
	}
	return Identity{Module: f[1], Header: header, Aux: aux, Mirrored: f[4] == "mirrored"}, true
}

// ParseBlockTotal reads the WiCAN dry-run detail header:
// "blocktotal <module> <record-count>".
func ParseBlockTotal(line string) (module string, total int, ok bool) {
	f := strings.Fields(line)
	if len(f) != 3 || f[0] != "blocktotal" || (f[1] != ecu.Engine.Name && f[1] != ecu.Transmission.Name) {
		return "", 0, false
	}
	total, err := strconv.Atoi(f[2])
	if err != nil || total <= 0 {
		return "", 0, false
	}
	return f[1], total, true
}

// ParseBlockDiff reads one compact WiCAN dry-run detail line:
// "blockdiff <module> <first-record> MMD...". M, D and E mean match,
// different and error. A line carries a contiguous range of records.
func ParseBlockDiff(line string) (module string, first int, statuses string, ok bool) {
	f := strings.Fields(line)
	if len(f) != 4 || f[0] != "blockdiff" || (f[1] != ecu.Engine.Name && f[1] != ecu.Transmission.Name) {
		return "", 0, "", false
	}
	first, err := strconv.Atoi(f[2])
	if err != nil || first < 0 || f[3] == "" {
		return "", 0, "", false
	}
	for _, status := range f[3] {
		if status != 'M' && status != 'D' && status != 'E' {
			return "", 0, "", false
		}
	}
	return f[1], first, f[3], true
}
