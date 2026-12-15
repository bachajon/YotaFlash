package webui

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/bachajon/YotaFlash/internal/ecu"
	"github.com/bachajon/YotaFlash/internal/firmware"
	"github.com/bachajon/YotaFlash/internal/stockcuw"
)

// The read-lock field was identified on the Gen-2 2 MiB engine images used in
// the bench investigation. It lives in native record 0x052. The checksum
// fields live in record 0x003, so both records must be treated as one change.
const (
	readLockOffset = 0x529c4
	readLockPage   = readLockOffset / firmware.PageSize
	checksumPage   = 0x3080 / firmware.PageSize
	readLockPhrase = "UNLOCK READ ACCESS"
)

var (
	readLockOld = []byte{0xff, 0xff, 0xff, 0xff}
	readLockNew = []byte{0x00, 0x00, 0x00, 0x00}
)

type readLockState struct {
	Status string
	NRC    byte
	Detail string
}

func (s readLockState) label() string {
	switch s.Status {
	case "detected":
		return "Locked"
	case "not_detected":
		return "Unlocked"
	default:
		return "Unknown"
	}
}

func (s readLockState) event() event {
	out := event{"status": s.Status, "label": s.label(), "detail": s.Detail, "unlockable": s.Status == "detected"}
	if s.NRC != 0 {
		out["nrc"] = fmt.Sprintf("%02X", s.NRC)
	}
	return out
}

type readLockProposal struct {
	ID        string
	Created   time.Time
	Transport string
	// Identity is the authenticated full stock image used only for loader
	// login and installed-metadata fallback. Source is the exact two-record
	// preimage that will be compared and, after approval, patched.
	Identity []byte
	Source   []byte
	Patched  []byte
	Details  event
	// BruteForce means the live 0x23 checksum read was refused. Source then
	// contains the stock two-record template with the OBD CVN filled in and
	// 0x3080 set to the first search value; no write is allowed until the
	// read-only search finds the exact balancing word.
	BruteForce  bool
	ChecksumCVN uint32
}

func (b *backend) serveReadLockPost(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/api/readlock/proposal":
		if r.URL.Query().Get("transport") == "" {
			failure(w, 400, fmt.Errorf("transport required"))
			return
		}
		image, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxImageBytes))
		if err != nil {
			failure(w, 400, err)
			return
		}
		if !b.adapter.TryLock() {
			failure(w, 409, b.busyError())
			return
		}
		defer b.adapter.Unlock()

		var candidate []byte
		selected := image
		automaticTemplate := len(image) == 0
		if !automaticTemplate {
			candidate, err = readLockCandidate(image)
			if err != nil {
				failure(w, 400, err)
				return
			}
		}
		link, err := b.connect(r.URL.Query().Get("transport"), "read-lock proposal")
		if err != nil {
			failure(w, 400, err)
			return
		}
		defer link.Close()
		fields, _, lock, err := identifyWithReadLock(r.Context(), link)
		if err != nil {
			failure(w, 502, err)
			return
		}
		if lock.Status != "detected" {
			failure(w, 409, fmt.Errorf("the ECU is not confirmed read-locked: %s", lock.label()))
			return
		}
		if automaticTemplate {
			calibration, calErr := installedCalibration(fields)
			if calErr != nil {
				failure(w, 409, fmt.Errorf("cannot choose a stock read-lock template: %w", calErr))
				return
			}
			match, lookupErr := stockcuw.Lookup(calibration, ecu.Engine.Name, 0x200000)
			if lookupErr != nil {
				failure(w, 409, fmt.Errorf("no matching authenticated stock CUW is available for %s; load that CUW or BIN, or import it into the registry: %w", calibration, lookupErr))
				return
			}
			candidate, err = readLockCandidate(match.Data)
			if err != nil {
				failure(w, 409, fmt.Errorf("registered stock template for %s is not usable: %w", calibration, err))
				return
			}
		}
		if err := matchingInstalledCalibration(fields, candidate); err != nil {
			failure(w, 409, err)
			return
		}
		identity, source, template, bruteForce, checksumCVN, err := readLockSource(r.Context(), link, candidate, selected, fields, automaticTemplate)
		if err != nil {
			failure(w, 409, err)
			return
		}
		var patched []byte
		var details event
		if bruteForce {
			details = makeReadLockSearchDetails(source, checksumCVN)
		} else {
			patched, details, err = makeReadLockPatchMode(source, template)
			if err != nil {
				failure(w, 400, err)
				return
			}
		}
		if template {
			details["template"] = "authenticated stock image; live 0x003 checksum record supplied by the installed ECU"
			details["sourceSHA256"] = fmt.Sprintf("%x", sha256.Sum256(identity))
			details["syntheticSHA256"] = fmt.Sprintf("%x", sha256.Sum256(source))
		}
		id := randomID()
		proposal := &readLockProposal{ID: id, Created: time.Now(), Transport: r.URL.Query().Get("transport"), Identity: identity, Source: source, Patched: patched, Details: details, BruteForce: bruteForce, ChecksumCVN: checksumCVN}
		b.readLockMu.Lock()
		b.readLockProposals[id] = proposal
		b.readLockMu.Unlock()
		out := cloneEvent(details)
		out["proposal"] = id
		out["readLock"] = lock.event()
		reply(w, 200, out)
	case "/api/readlock/unlock":
		var in struct {
			Proposal string `json:"proposal"`
			Confirm  string `json:"confirm"`
		}
		if err := jsonDecode(r, &in); err != nil {
			failure(w, 400, err)
			return
		}
		if in.Confirm != readLockPhrase {
			failure(w, 400, fmt.Errorf("type %q to confirm the experimental unlock", readLockPhrase))
			return
		}
		b.readLockMu.Lock()
		proposal := b.readLockProposals[in.Proposal]
		if proposal != nil && time.Since(proposal.Created) > 10*time.Minute {
			delete(b.readLockProposals, in.Proposal)
			proposal = nil
		}
		b.readLockMu.Unlock()
		if proposal == nil {
			failure(w, 409, fmt.Errorf("unlock proposal is missing or expired; read IDs and create a new one"))
			return
		}
		if proposal.BruteForce {
			b.startReadLockSearch(w, r, proposal)
			return
		}
		if !b.adapter.TryLock() {
			failure(w, 409, b.busyError())
			return
		}
		defer b.adapter.Unlock()
		link, err := b.connect(proposal.Transport, "read-lock unlock")
		if err != nil {
			failure(w, 400, err)
			return
		}
		defer link.Close()
		// The exact two native records are compared before any erase. A mismatch
		// means the supplied candidate is not the image currently installed.
		resolver := func(calibration, module string, size int) (stockcuw.Match, error) {
			if module == ecu.Engine.Name && size == len(proposal.Source) && calibration == firmware.Calibration(proposal.Source) {
				return stockcuw.Match{Data: proposal.Identity, File: "selected unlock identity"}, nil
			}
			return stockcuw.Match{}, fmt.Errorf("selected candidate does not cover %s %s (%#x bytes)", module, calibration, size)
		}
		report, err := ecu.VerifyPagesWithOptions(r.Context(), link, ecu.Engine, ecu.ThroughputSource{Data: proposal.Source}, []int{checksumPage, readLockPage}, nil, ecu.ProgramOptions{StockLookup: resolver})
		if err != nil {
			failure(w, 502, fmt.Errorf("read-lock preflight failed before erase: %w", err))
			return
		}
		for _, pass := range report.Passes {
			if pass.Mismatch {
				failure(w, 409, fmt.Errorf("read-lock preflight mismatch in native record %#x; nothing was erased", pass.First))
				return
			}
		}
		if err := ecu.PatchNativePages(r.Context(), link, ecu.Engine, ecu.ThroughputSource{Data: proposal.Patched}, []int{checksumPage, readLockPage}, nil); err != nil {
			failure(w, 502, err)
			return
		}
		b.readLockMu.Lock()
		delete(b.readLockProposals, in.Proposal)
		b.readLockMu.Unlock()
		reply(w, 200, event{"ok": true, "message": "The selected records were patched and verified. Power-cycle the ECM before reading it again."})
	default:
		http.NotFound(w, r)
	}
}

func (b *backend) cancelReadLockSearch(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("job")
	if id == "" {
		failure(w, http.StatusBadRequest, fmt.Errorf("read-lock search job required"))
		return
	}
	job := b.readLockJob(id)
	if job == nil {
		failure(w, http.StatusNotFound, fmt.Errorf("read-lock search not found"))
		return
	}
	if job.finished() {
		reply(w, http.StatusGone, event{"ok": false, "message": "read-lock search has already finished"})
		return
	}
	job.cancel()
	reply(w, http.StatusAccepted, event{"ok": true, "message": "read-lock checksum search cancellation requested"})
}

// jsonDecode is intentionally small and bounded for the unlock confirmation.
func jsonDecode(r *http.Request, dst any) error {
	return json.NewDecoder(io.LimitReader(r.Body, 4097)).Decode(dst)
}

func cloneEvent(src event) event {
	dst := make(event, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func readLockCandidate(data []byte) ([]byte, error) {
	if firmware.IsCUW(data) {
		update, err := ecu.CheckCUW(data)
		if err != nil {
			return nil, err
		}
		part, ok := update.Part("engine")
		if !ok {
			return nil, fmt.Errorf("the selected CUW has no engine ECM calibration")
		}
		data = part.Image.Data
	}
	image := bytes.Clone(data)
	m, err := ecu.ModuleOf(image)
	if err != nil {
		return nil, err
	}
	if m.Name != ecu.Engine.Name || len(image) != 0x200000 {
		return nil, fmt.Errorf("read-lock unlock currently supports only a 2 MiB engine BIN")
	}
	if _, err := ecu.CheckProgrammable(image); err != nil {
		return nil, fmt.Errorf("candidate image is not checksum-valid: %w", err)
	}
	return image, nil
}

// readLockSource returns the exact image used for the two-record comparison.
// A locked BIN is already an exact source. When the user supplied a matching
// factory CUW/BIN instead, the authenticated stock image supplies the stable
// body of records 0x003 and 0x052, while the live ECU supplies its current
// checksum fields. The loader comparison remains the final authority: no
// candidate is written merely because it resembles stock.
func readLockSource(ctx context.Context, link ecu.Link, candidate, selected []byte, fields []event, forceTemplate bool) (identity, source []byte, template, bruteForce bool, checksumCVN uint32, err error) {
	if !forceTemplate && bytes.Equal(candidate[readLockOffset:readLockOffset+len(readLockOld)], readLockOld) {
		return bytes.Clone(candidate), bytes.Clone(candidate), false, false, 0, nil
	}
	// Prefer the selected package itself when it is a registry-authenticated
	// stock CUW, even if the user selected it from Downloads rather than the
	// configured CUW directory. For a BIN, PreferCUW falls through to the
	// authenticated local registry lookup; an arbitrary BIN is never trusted as
	// stock identity.
	lookup := stockcuw.PreferCUW(selected, nil)
	match, err := lookup(firmware.Calibration(candidate), ecu.Engine.Name, len(candidate))
	if err != nil {
		return nil, nil, false, false, 0, fmt.Errorf("candidate does not contain the known read-lock bytes at 0x%X, and no authenticated stock template was found: %w", readLockOffset, err)
	}
	if !bytes.Equal(match.Data, candidate) {
		return nil, nil, false, false, 0, fmt.Errorf("candidate does not contain the known read-lock bytes at 0x%X; unlock requires the exact authenticated stock CUW/BIN as a template, not a different image", readLockOffset)
	}
	checksum, err := readInstalledChecksumFields(ctx, link)
	if err != nil {
		if checksumCVN, cvnErr := identifyCVN(fields); cvnErr == nil && strings.Contains(err.Error(), "ReadMemoryByAddress refused") {
			source := bytes.Clone(match.Data)
			copy(source[readLockOffset:readLockOffset+len(readLockOld)], readLockOld)
			binary.LittleEndian.PutUint16(source[0x3080:0x3082], 0)
			binary.LittleEndian.PutUint32(source[0x3084:0x3088], checksumCVN)
			return bytes.Clone(match.Data), source, true, true, checksumCVN, nil
		}
		return nil, nil, false, false, 0, fmt.Errorf("candidate is a stock template, but the installed checksum record could not be read: %w", err)
	}
	source, err = reconstructReadLockSource(match.Data, checksum)
	if err != nil {
		return nil, nil, false, false, 0, err
	}
	return bytes.Clone(match.Data), source, true, false, 0, nil
}

func makeReadLockSearchDetails(source []byte, cvn uint32) event {
	return event{
		"calibration": firmware.Calibration(source),
		"size":        len(source),
		"records":     []string{"0x003 (0x03000–0x03FFF)", "0x052 (0x52000–0x52FFF)"},
		"brute_force": true,
		"search":      "0x3080 u16 balancing word, ascending from 0000 through FFFF",
		"cvn":         fmt.Sprintf("%08X", cvn),
		"estimated":   "Read-only search: at the observed USB SLCAN rate, reaching 0x9098 is about 3 hours; a complete 0000–FFFF sweep is about 5.2 hours. No erase or write occurs during the search.",
		"algorithm":   "Keep the installed CVN from OBD 09 06 at 0x3084, vary only the engine u16 balancing word at 0x3080, and compare the complete native checksum record with 0x17. The known read-lock record is compared after a checksum match.",
		"preflight":   "Power-cycle the ECM before starting so the normal application is no longer running. Every candidate is read-only. After a match, YotaFlash closes the search session and requires a fresh review and explicit confirmation before any selective erase/write.",
		"risks": []string{
			"The checksum search sends only 0x17 comparisons; it does not erase, program, finalize, or change ECU flash.",
			"Keep the ECM and adapter powered for the duration of the search. A transport interruption stops the search without writing.",
			"A successful checksum match proves the two selected native records, not the rest of the tune. The complete-record preflight remains mandatory before erase.",
		},
	}
}

func (b *backend) startReadLockSearch(w http.ResponseWriter, r *http.Request, proposal *readLockProposal) {
	if !b.adapter.TryLock() {
		failure(w, 409, b.busyError())
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	job := &readJob{id: randomID(), cancel: cancel, changes: make(chan struct{})}
	b.mu.Lock()
	if b.readLockSearches == nil {
		b.readLockSearches = make(map[string]*readJob)
	}
	b.readLockSearches[job.id] = job
	b.mu.Unlock()
	go b.runReadLockSearch(ctx, job, proposal)
	reply(w, http.StatusAccepted, event{"job": job.id, "read_only": true, "message": "Read-only checksum search started. No erase or write will occur during the search."})
}

func (b *backend) runReadLockSearch(ctx context.Context, job *readJob, proposal *readLockProposal) {
	defer b.adapter.Unlock()
	defer job.cancel()
	job.publish(event{"type": "log", "msg": "Connecting for a read-only checksum search; no erase or write"}, false, nil)
	link, err := b.connect(proposal.Transport, "read-lock checksum search")
	if err == nil {
		link = b.traffic.tap(link, "read-lock checksum search · "+proposal.Transport)
		defer b.closeAdapter(link)
	}
	if err != nil {
		job.publish(event{"type": "error", "msg": readLockSearchError(err)}, true, nil)
		return
	}
	var last time.Time
	progress := func(done, total int) {
		if done != total && !last.IsZero() && time.Since(last) < progressEvery {
			return
		}
		last = time.Now()
		job.publish(event{"type": "progress", "done": done, "total": total, "pct": float64(done) * 100 / float64(total), "read_only": true}, false, nil)
	}
	result, err := ecu.BruteForceEngineChecksum(ctx, link, proposal.Source, proposal.Identity, proposal.ChecksumCVN, 0, 0xffff, []int{readLockPage}, progress)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			job.publish(event{"type": "cancelled", "msg": "Read-only checksum search cancelled. Nothing was erased or written."}, true, nil)
		} else {
			job.publish(event{"type": "error", "msg": readLockSearchError(err)}, true, nil)
		}
		return
	}
	source := bytes.Clone(proposal.Source)
	binary.LittleEndian.PutUint16(source[0x3080:0x3082], result.U16)
	binary.LittleEndian.PutUint32(source[0x3084:0x3088], result.U32)
	patched, details, err := makeReadLockPatchMode(source, true)
	if err != nil {
		job.publish(event{"type": "error", "msg": "Checksum was found, but the selective patch could not be prepared: " + err.Error() + ". Nothing was erased or written."}, true, nil)
		return
	}
	details["brute_force"] = false
	details["template"] = true
	details["search_complete"] = true
	details["found_u16"] = fmt.Sprintf("%04X", result.U16)
	details["found_u32"] = fmt.Sprintf("%08X", result.U32)
	details["search_attempts"] = result.Attempts
	details["algorithm"] = fmt.Sprintf("Read-only search found u16 0x%04X after %d complete-record 0x17 attempts, using CVN 0x%08X at 0x3084. No erase or write occurred.", result.U16, result.Attempts, result.U32)
	b.readLockMu.Lock()
	proposal.Source = source
	proposal.Patched = patched
	proposal.Details = details
	proposal.BruteForce = false
	b.readLockMu.Unlock()
	out := cloneEvent(details)
	out["type"] = "done"
	out["read_only"] = true
	out["proposal"] = proposal.ID
	out["message"] = fmt.Sprintf("Checksum found at 0x3080 = %04X after %d read-only attempts. No erase or write occurred. Power-cycle the ECM, then review and confirm the selective unlock.", result.U16, result.Attempts)
	job.publish(out, true, nil)
}

func readLockSearchError(err error) string {
	if strings.Contains(err.Error(), "running application detected") {
		return "Read-only checksum search stopped: the normal ECM application stayed running. Power-cycle the ECM and start a new checksum search. Nothing was erased or written."
	}
	return "Read-only checksum search stopped: " + err.Error() + ". Nothing was erased or written."
}

func identifyCVN(fields []event) (uint32, error) {
	for _, field := range fields {
		name, _ := field["name"].(string)
		if name != "CVN" {
			continue
		}
		value, _ := field["value"].(string)
		parsed, err := strconv.ParseUint(strings.TrimSpace(value), 16, 32)
		if err != nil || len(strings.TrimSpace(value)) != 8 {
			return 0, fmt.Errorf("invalid installed CVN %q", value)
		}
		return uint32(parsed), nil
	}
	return 0, fmt.Errorf("installed CVN was not reported")
}

// reconstructReadLockSource makes a comparison preimage from stock's stable
// native records and the installed image's checksum fields. It intentionally
// does not claim the rest of the selected stock image is the installed tune;
// VerifyPagesWithOptions will compare both complete records before erase.
func reconstructReadLockSource(stock, checksum []byte) ([]byte, error) {
	if len(stock) != 0x200000 {
		return nil, fmt.Errorf("stock read-lock template must be a 2 MiB engine image, got %#x bytes", len(stock))
	}
	if len(checksum) != 8 {
		return nil, fmt.Errorf("installed checksum record must contain 8 bytes, got %d", len(checksum))
	}
	if _, err := ecu.CheckProgrammable(stock); err != nil {
		return nil, fmt.Errorf("stock read-lock template is not programmable: %w", err)
	}
	source := bytes.Clone(stock)
	copy(source[0x3080:0x3088], checksum)
	copy(source[readLockOffset:readLockOffset+len(readLockOld)], readLockOld)
	return source, nil
}

// readInstalledChecksumFields is deliberately a read-only application probe.
// A read-locked application may refuse it; in that case we stop rather than
// guessing the engine's balancing word. The session is always closed.
func readInstalledChecksumFields(ctx context.Context, link ecu.Link) ([]byte, error) {
	entered, err := ecu.Request(ctx, link, []byte{0x10, 3})
	if err != nil {
		return nil, err
	}
	if len(entered) < 1 || entered[0] != 0x50 {
		return nil, fmt.Errorf("extended session refused: % X", entered)
	}
	defer ecu.Request(context.Background(), link, []byte{0x10, 1})
	reply, err := ecu.Request(ctx, link, []byte{0x23, 0x15, 1, 0, 0, 0x30, 0x80, 8})
	if err != nil {
		return nil, err
	}
	if len(reply) >= 3 && reply[0] == 0x7f && reply[1] == 0x23 {
		return nil, fmt.Errorf("ReadMemoryByAddress refused at 0x3080 (7F 23 %02X)", reply[2])
	}
	if len(reply) != 9 || reply[0] != 0x63 {
		return nil, fmt.Errorf("malformed checksum memory response: % X", reply)
	}
	return bytes.Clone(reply[1:]), nil
}

func matchingInstalledCalibration(fields []event, image []byte) error {
	installed, err := installedCalibration(fields)
	if err != nil {
		return err
	}
	if normalizeCalibration(installed) != normalizeCalibration(firmware.Calibration(image)) {
		return fmt.Errorf("candidate calibration %s does not match the installed calibration %s", firmware.Calibration(image), installed)
	}
	return nil
}

func installedCalibration(fields []event) (string, error) {
	var installed string
	for _, f := range fields {
		name, _ := f["name"].(string)
		if name == "Software" {
			value, _ := f["value"].(string)
			installed = value
			if i := strings.LastIndexByte(value, '_'); i >= 0 {
				installed = value[i+1:]
			}
		}
		if installed == "" && name == "Calibration ID" {
			installed, _ = f["value"].(string)
		}
	}
	if installed == "" {
		return "", fmt.Errorf("installed engine calibration was not reported")
	}
	installed = normalizeCalibration(installed)
	// The ECU's identification commonly omits the trailing separator, while
	// firmware.Calibration and the authenticated registry use it as part of the
	// canonical ID (for example, 89663-04B33-).
	if !strings.HasSuffix(installed, "-") {
		installed += "-"
	}
	return installed, nil
}

func normalizeCalibration(value string) string {
	value = strings.TrimSpace(value)
	if len(value) == 12 && strings.Count(value, "-") == 0 && strings.HasPrefix(value, "8966") {
		return strings.TrimSuffix(value[:5]+"-"+value[5:10]+"-", "-")
	}
	return strings.TrimSuffix(value, "-")
}

func makeReadLockPatch(image []byte) ([]byte, event, error) {
	return makeReadLockPatchMode(image, false)
}

func makeReadLockPatchMode(image []byte, reconstructed bool) ([]byte, event, error) {
	if len(image) <= readLockOffset+len(readLockOld) {
		return nil, nil, fmt.Errorf("candidate image is too short for the known read-lock field")
	}
	if !bytes.Equal(image[readLockOffset:readLockOffset+len(readLockOld)], readLockOld) {
		return nil, nil, fmt.Errorf("candidate does not contain the known read-lock bytes at 0x%X", readLockOffset)
	}
	profile, err := firmware.Rule(image)
	if err != nil {
		return nil, nil, err
	}
	old, err := firmware.Stored(image)
	if err != nil {
		return nil, nil, err
	}
	checksums, err := firmware.CalculateDelta(len(image), profile, old, []firmware.DeltaPatch{{Offset: readLockOffset, Old: readLockOld, New: readLockNew}})
	if err != nil {
		return nil, nil, err
	}
	patched := bytes.Clone(image)
	binary.LittleEndian.PutUint16(patched[0x3080:], checksums.U16)
	binary.LittleEndian.PutUint32(patched[0x3084:], checksums.U32)
	copy(patched[readLockOffset:], readLockNew)
	if !reconstructed {
		if _, err := ecu.CheckProgrammable(patched); err != nil {
			return nil, nil, fmt.Errorf("calculated target failed its checksum validation: %w", err)
		}
	}
	patches := []event{
		{"offset": fmt.Sprintf("0x%X", readLockOffset), "old": fmt.Sprintf("%X", readLockOld), "new": fmt.Sprintf("%X", readLockNew), "purpose": "disable the known application read-lock field"},
		{"offset": "0x3080", "old": fmt.Sprintf("%04X", old.U16), "new": fmt.Sprintf("%04X", checksums.U16), "purpose": "rebalanced engine word-sum field"},
		{"offset": "0x3084", "old": fmt.Sprintf("%08X", old.U32), "new": fmt.Sprintf("%08X", checksums.U32), "purpose": "updated Adler-32 field"},
	}
	details := event{
		"calibration":  firmware.Calibration(image),
		"size":         len(image),
		"sourceSHA256": fmt.Sprintf("%x", sha256.Sum256(image)),
		"targetSHA256": fmt.Sprintf("%x", sha256.Sum256(patched)),
		"records":      []string{"0x003 (0x03000–0x03FFF)", "0x052 (0x52000–0x52FFF)"},
		"patches":      patches,
		"algorithm":    "Change only 0x529C4–0x529C7 from FF FF FF FF to 00 00 00 00, then recompute the engine u16 word-sum field at 0x3080 and Adler-32 field at 0x3084 using the installed image's current fields as the baseline. No other bytes are proposed.",
		"preflight":    "Before erase, YotaFlash will compare both complete native records with the installed ECM. A mismatch aborts without erasing.",
		"risks": []string{
			"This is an experimental, selective loader write—not a full-image recovery and not a supported vehicle-side operation.",
			"Only native records 0x003 and 0x052 are erased and rewritten. If power or transport fails during either record, that record may need recovery.",
			"The calculation is valid only when the supplied image is the exact installed calibration and the known four-byte lock field is the only intended edit.",
			"Afterward, power-cycle the ECM before Read IDs. Read access may return without making the engine startable or changing immobilizer state.",
		},
	}
	if reconstructed {
		details["algorithm"] = "The stock template supplies the unchanged bytes of native records 0x003 and 0x052; the installed ECU supplies its current 0x3080–0x3087 checksum fields. The proposed edit changes only 0x529C4–0x529C7 and recalculates both checksum fields. Complete-record 0x17 preflight is mandatory."
		details["risks"] = []string{
			"This is an experimental, selective loader write—not a full-image recovery and not a supported vehicle-side operation.",
			"Only native records 0x003 and 0x052 are erased and rewritten. If power or transport fails during either record, that record may need recovery.",
			"The stock template is used only for the two records and is not proof that the rest of the tune matches. The loader's complete-record preflight must match before any erase.",
			"Afterward, power-cycle the ECM before Read IDs. Read access may return without making the engine startable or changing immobilizer state.",
		}
	}
	return patched, details, nil
}
