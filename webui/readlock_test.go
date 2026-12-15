package webui

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/bachajon/YotaFlash/internal/ecu"
	"github.com/bachajon/YotaFlash/internal/firmware"
)

func lockedEngineFixture(t *testing.T) []byte {
	t.Helper()
	image := engineFixture(t, "89663-04B33-")
	copy(image[readLockOffset:readLockOffset+len(readLockOld)], readLockOld)
	profile, err := firmware.Lookup(image)
	if err != nil {
		t.Fatal(err)
	}
	fixed, err := firmware.Fix(image, profile)
	if err != nil {
		t.Fatal(err)
	}
	return fixed
}

func TestReadLockIdentifyProposalAndUnlockAgainstVirtualBench(t *testing.T) {
	locked := lockedEngineFixture(t)
	bench, err := ecu.NewVirtualBench(ecu.BenchConfig{
		Engine: locked,
		Identity: ecu.VirtualIdentity{
			VIN:           "3TMCZ5ANXKM000002",
			Hardware:      "04L01",
			MemoryReadNRC: 0x33,
		},
		Gateway: true,
		Write:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	h := writeBackend(t)
	h.open = func(string) (ecu.Link, error) { return bench.Connect(), nil }

	var ids struct {
		Fields   []struct{ Name, Value string }
		ReadLock struct {
			Status string
			Label  string
		}
	}
	body := call(t, h, "POST", "/api/identify", `{"transport":"bench://"}`, h.token, 200).Body.Bytes()
	if err := json.Unmarshal(body, &ids); err != nil {
		t.Fatal(err)
	}
	if ids.ReadLock.Status != "detected" || ids.ReadLock.Label != "Locked" {
		t.Fatalf("read lock identity: %s", body)
	}

	proposalBody := call(t, h, "POST", "/api/readlock/proposal?transport=bench%3A%2F%2F", string(locked), h.token, 200).Body.Bytes()
	var proposal struct {
		Proposal string
		Patches  []struct{ Offset, Old, New string }
		Records  []string
	}
	if err := json.Unmarshal(proposalBody, &proposal); err != nil {
		t.Fatal(err)
	}
	if proposal.Proposal == "" || len(proposal.Patches) != 3 || len(proposal.Records) != 2 ||
		proposal.Patches[0].Offset != "0x529C4" || proposal.Patches[0].Old != "FFFFFFFF" || proposal.Patches[0].New != "00000000" {
		t.Fatalf("proposal: %s", proposalBody)
	}

	unlock := `{"proposal":"` + proposal.Proposal + `","confirm":"UNLOCK READ ACCESS"}`
	call(t, h, "POST", "/api/readlock/unlock", unlock, h.token, 200)
	got := bench.Image("engine")
	if !bytes.Equal(got[readLockOffset:readLockOffset+4], readLockNew) {
		t.Fatalf("lock field after unlock: %X", got[readLockOffset:readLockOffset+4])
	}
	if _, err := firmware.SelfCheck(got); err != nil {
		t.Fatalf("unlocked image checksum: %v", err)
	}
}

func TestReadLockRequiresExplicitConfirmation(t *testing.T) {
	locked := lockedEngineFixture(t)
	bench, err := ecu.NewVirtualBench(ecu.BenchConfig{Engine: locked, Identity: ecu.VirtualIdentity{MemoryReadNRC: 0x33}, Write: true})
	if err != nil {
		t.Fatal(err)
	}
	h := writeBackend(t)
	h.open = func(string) (ecu.Link, error) { return bench.Connect(), nil }
	var proposal struct{ Proposal string }
	json.Unmarshal(call(t, h, "POST", "/api/readlock/proposal?transport=bench%3A%2F%2F", string(locked), h.token, 200).Body.Bytes(), &proposal)
	call(t, h, "POST", "/api/readlock/unlock", `{"proposal":"`+proposal.Proposal+`","confirm":"no"}`, h.token, 400)
	if !bytes.Equal(bench.Image("engine"), locked) {
		t.Fatal("unconfirmed unlock changed the virtual ECM")
	}
}

func TestReadLockSearchCanBeCancelled(t *testing.T) {
	h := writeBackend(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	job := &readJob{id: "checksum-search", cancel: cancel, changes: make(chan struct{})}
	h.mu.Lock()
	h.readLockSearches[job.id] = job
	h.mu.Unlock()

	call(t, h, "POST", "/api/readlock/cancel?job=checksum-search", "{}", h.token, 202)
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("read-lock checksum search was not cancelled")
	}
}

func TestReadLockStockTemplateReconstructsStableRecords(t *testing.T) {
	stock := engineFixture(t, "89663-04B33-")
	locked := bytes.Clone(stock)
	copy(locked[readLockOffset:readLockOffset+len(readLockOld)], readLockOld)
	profile, err := firmware.Rule(locked)
	if err != nil {
		t.Fatal(err)
	}
	locked, err = firmware.Fix(locked, profile)
	if err != nil {
		t.Fatal(err)
	}

	source, err := reconstructReadLockSource(stock, locked[0x3080:0x3088])
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(source[checksumPage*firmware.PageSize:(checksumPage+1)*firmware.PageSize], locked[checksumPage*firmware.PageSize:(checksumPage+1)*firmware.PageSize]) {
		t.Fatal("reconstructed checksum record differs from the installed record")
	}
	if !bytes.Equal(source[readLockPage*firmware.PageSize:(readLockPage+1)*firmware.PageSize], locked[readLockPage*firmware.PageSize:(readLockPage+1)*firmware.PageSize]) {
		t.Fatal("reconstructed read-lock record differs from the installed record")
	}

	patched, _, err := makeReadLockPatchMode(source, true)
	if err != nil {
		t.Fatal(err)
	}
	expected := bytes.Clone(locked)
	copy(expected[readLockOffset:readLockOffset+len(readLockNew)], readLockNew)
	expected, err = firmware.Fix(expected, profile)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(patched[checksumPage*firmware.PageSize:(checksumPage+1)*firmware.PageSize], expected[checksumPage*firmware.PageSize:(checksumPage+1)*firmware.PageSize]) ||
		!bytes.Equal(patched[readLockPage*firmware.PageSize:(readLockPage+1)*firmware.PageSize], expected[readLockPage*firmware.PageSize:(readLockPage+1)*firmware.PageSize]) {
		t.Fatal("template patch did not produce the expected two native records")
	}
}

func TestInstalledCalibrationUsesRegistryCanonicalID(t *testing.T) {
	fields := []event{event{"name": "Software", "value": "89663-04B33"}}
	got, err := installedCalibration(fields)
	if err != nil {
		t.Fatal(err)
	}
	if got != "89663-04B33-" {
		t.Fatalf("canonical calibration: got %q", got)
	}
}
