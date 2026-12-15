package webui

import (
	"errors"
	"net/http"

	"github.com/bachajon/YotaFlash/internal/ecu"
)

// NewBrowserDemo serves the desktop API against a virtual ECU in one tab.
func NewBrowserDemo(host, token string) http.Handler {
	handler := NewHandler(host, "sim://")
	b, ok := handler.(*backend)
	if !ok {
		return handler
	}
	b.token = token
	b.virtualOnly = true
	b.open = func(transport string) (ecu.Link, error) {
		if transport != "sim://" {
			return nil, errors.New("use the desktop app to connect an adapter")
		}
		return b.openLink(transport)
	}
	return b
}
