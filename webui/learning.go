package webui

import (
	"errors"
	"net/http"
	"strings"

	"github.com/bachajon/YotaFlash/internal/ecu"
)

// serveLearningReset clears one module's learned values as Techstream does:
// POST /api/learning/reset {"transport": ..., "module": "engine" | "transmission"}.
// The caller holds the adapter.
func (b *backend) serveLearningReset(w http.ResponseWriter, r *http.Request, transport, module string) {
	if strings.TrimSpace(module) == "" {
		failure(w, 400, errors.New("choose the engine or the transmission"))
		return
	}
	m, err := ecu.ModuleNamed(module)
	if err != nil {
		failure(w, 400, err)
		return
	}
	link, err := b.connect(transport, "reset learning")
	if err != nil {
		failure(w, 400, err)
		return
	}
	defer link.Close()
	var notes []string
	if err := ecu.ResetLearning(r.Context(), link, m, func(note string) { notes = append(notes, note) }); err != nil {
		failure(w, 502, err)
		return
	}
	reply(w, 200, event{"ok": true, "module": m.Name, "notes": notes})
}
