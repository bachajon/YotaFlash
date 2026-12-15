package wicanjob

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"math/bits"
	"strconv"
	"strings"

	"github.com/bachajon/YotaFlash/internal/ecu"
	"github.com/bachajon/YotaFlash/internal/firmware"
	"github.com/bachajon/YotaFlash/internal/stockcuw"
)

func stockReadBlocked(nrc byte) bool { return nrc == 0x11 || nrc == 0x31 || nrc == 0x33 }

// validateStockApproval binds inferred metadata to a strictly parsed live CID
// and records where the metadata came from. It never substitutes the target's
// password for the installed calibration's password.
func validateStockApproval(m ecu.Module, header []byte, cid, file, digest string) error {
	if len(header) != 36 || len(cid) != 12 {
		return fmt.Errorf("%s stock fallback lacks its installed header or exact CID", m.Label())
	}
	r := append(append([]byte{0x62, 0xf1, 0x81, 1}, []byte(cid)...), 0)
	cal, err := ecu.ParseInstalledCalibration(r, m)
	if err != nil {
		return err
	}
	if string(bytes.TrimRight(header[12:29], " ")) != cal {
		return fmt.Errorf("%s stock metadata contradicts live calibration %s", m.Label(), cid)
	}
	hash, err := hex.DecodeString(digest)
	if file == "" || err != nil || len(hash) != 32 {
		return fmt.Errorf("%s stock fallback lacks CUW filename/SHA256 provenance", m.Label())
	}
	return nil
}

func (id Identity) check(m ecu.Module) error {
	if len(id.Header) != 36 || len(id.Aux) != 2 {
		return fmt.Errorf("%s: incomplete identity", m.Label())
	}
	if !id.StockFallback {
		if !id.Mirrored {
			return fmt.Errorf("%s: the identity block at 0x1000 (%q) differs from its copy at the end of flash: not a stock image YotaFlash can check", m.Label(), strings.TrimSpace(string(id.Header[12:29])))
		}
		return nil
	}
	if id.Module != m.Name || !stockReadBlocked(id.BlockedNRC) || id.Mirrored {
		return fmt.Errorf("%s: invalid stock fallback evidence", m.Label())
	}
	if err := validateStockApproval(m, id.Header, id.InstalledID, id.StockFile, id.StockSHA256); err != nil {
		return err
	}
	if _, err := ecu.ParseInstalledCalibration(id.IDs, m); err != nil {
		return err
	}
	if string(id.IDs[4:16]) != id.InstalledID {
		return fmt.Errorf("%s: stock approval differs from live F181", m.Label())
	}
	if len(id.LiveBlocks) != 3 {
		return fmt.Errorf("%s: stock approval lacks indexed live block evidence", m.Label())
	}
	for i, expected := range [][]byte{id.Header, id.Header, id.Aux} {
		if id.LiveBlocks[i] != nil && !bytes.Equal(id.LiveBlocks[i], expected) {
			return fmt.Errorf("%s: live metadata block %d contradicts stock CUW", m.Label(), i)
		}
	}
	return nil
}

func (p *Part) useStock(id Identity) {
	p.StockFallback, p.InstalledID = id.StockFallback, id.InstalledID
	p.StockFile, p.StockSHA256 = id.StockFile, id.StockSHA256
}

type blockedIdentity struct {
	nrc  byte
	ids  []byte
	mask int
}

// identityCollector keeps each partial read separate: device log lines are
// bounded, so a single JSON record containing all three blocks would truncate.
// Presence masks and duplicate checks prevent incomplete log evidence being accepted.
type identityCollector struct {
	found   map[string]Identity
	blocked map[string]blockedIdentity
	partial map[string]map[int][]byte
	err     error
}

func newIdentityCollector() *identityCollector {
	return &identityCollector{found: map[string]Identity{}, blocked: map[string]blockedIdentity{}, partial: map[string]map[int][]byte{}}
}

func (c *identityCollector) add(line string) {
	if c.err != nil {
		return
	}
	f := strings.Fields(line)
	if len(f) == 0 {
		return
	}
	bad := func() { c.err = fmt.Errorf("identify: malformed or duplicate evidence: %s", line) }
	switch f[0] {
	case "identity":
		id, ok := ParseIdentity(line)
		if !ok {
			bad()
			return
		}
		if _, exists := c.found[id.Module]; exists {
			bad()
			return
		}
		c.found[id.Module] = id
	case "identity-blocked":
		if len(f) != 5 {
			bad()
			return
		}
		nrc, e1 := hex.DecodeString(f[2])
		ids, e2 := hex.DecodeString(f[3])
		mask, e3 := strconv.Atoi(f[4])
		_, exists := c.blocked[f[1]]
		if e1 != nil || len(nrc) != 1 || !stockReadBlocked(nrc[0]) || e2 != nil || e3 != nil || mask < 0 || mask > 6 || exists {
			bad()
			return
		}
		c.blocked[f[1]] = blockedIdentity{nrc[0], ids, mask}
	case "identity-partial":
		if len(f) != 4 {
			bad()
			return
		}
		i, e1 := strconv.Atoi(f[2])
		block, e2 := hex.DecodeString(f[3])
		if e1 != nil || i < 0 || i > 2 || e2 != nil || (i < 2 && len(block) != 36) || (i == 2 && len(block) != 2) {
			bad()
			return
		}
		if c.partial[f[1]] == nil {
			c.partial[f[1]] = map[int][]byte{}
		}
		if c.partial[f[1]][i] != nil {
			bad()
			return
		}
		c.partial[f[1]][i] = block
	}
}

func (c *identityCollector) resolve(cores []Part, resolve stockcuw.Resolver) (map[string]Identity, error) {
	if c.err != nil {
		return nil, c.err
	}
	for _, p := range cores {
		name := p.Module.Name
		live, readable := c.found[name]
		blocked, denied := c.blocked[name]
		if readable {
			if denied || len(c.partial[name]) != 0 {
				return nil, fmt.Errorf("%s: conflicting identity evidence", name)
			}
			c.found[name] = live
			continue
		}
		if !denied {
			return nil, fmt.Errorf("identify: no identity for the %s", p.Module.Label())
		}
		if len(c.partial[name]) != bits.OnesCount(uint(blocked.mask)) {
			return nil, fmt.Errorf("%s: incomplete partial metadata evidence", name)
		}
		cal, err := ecu.ParseInstalledCalibration(blocked.ids, p.Module)
		if err != nil {
			return nil, fmt.Errorf("%s blocked metadata: %w", name, err)
		}
		match, err := resolve(cal, name, p.Size)
		if err != nil {
			return nil, fmt.Errorf("%s installed %s stock CUW fallback: %w", name, cal, err)
		}
		data := match.Data
		m, err := ecu.ModuleOf(data)
		if err != nil || m.Name != name || len(data) != p.Size || firmware.Calibration(data) != cal {
			return nil, fmt.Errorf("%s stock CUW does not match installed CID/module/size", name)
		}
		header, footer, aux := data[0x1000:0x1024], data[len(data)-36:], data[0x3082:0x3084]
		if !bytes.Equal(header, footer) {
			return nil, fmt.Errorf("%s stock CUW metadata is not mirrored", name)
		}
		if _, err := ecu.CheckBINInstalled(header, aux, data); err != nil {
			return nil, err
		}
		if _, err := firmware.SelfCheck(data); err != nil {
			return nil, fmt.Errorf("%s stock CUW self-check: %w", name, err)
		}
		id := Identity{Module: name, Header: bytes.Clone(header), Aux: bytes.Clone(aux), StockFallback: true,
			InstalledID: string(blocked.ids[4:16]), IDs: bytes.Clone(blocked.ids), BlockedNRC: blocked.nrc,
			StockFile: match.File, StockSHA256: match.SHA256, LiveBlocks: make([][]byte, 3)}
		for i, expected := range [][]byte{header, footer, aux} {
			b := c.partial[name][i]
			if (b != nil) != (blocked.mask&(1<<i) != 0) {
				return nil, fmt.Errorf("%s: partial metadata mask differs from evidence", name)
			}
			if b != nil && !bytes.Equal(b, expected) {
				return nil, fmt.Errorf("%s live metadata block %d contradicts stock CUW", name, i)
			}
			id.LiveBlocks[i] = bytes.Clone(b)
		}
		if err := id.check(p.Module); err != nil {
			return nil, err
		}
		c.found[name] = id
	}
	return c.found, nil
}
