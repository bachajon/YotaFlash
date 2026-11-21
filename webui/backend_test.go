package webui

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bachajon/YotaFlash/internal/ecu"
)

func call(t *testing.T, h *backend, method, path, body, token string, status int) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "http://"+h.host+path, strings.NewReader(body))
	req.Header.Set("X-YF-Token", token)
	ctx, cancel := context.WithTimeout(req.Context(), 5*time.Second)
	defer cancel()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req.WithContext(ctx))
	if rec.Code != status {
		t.Fatalf("%s %s: HTTP %d, want %d, body %.200s", method, path, rec.Code, status, rec.Body.Bytes())
	}
	return rec
}

func testBackend() *backend {
	return NewHandler("127.0.0.1:8765", "sim://").(*backend)
}

func startVirtualRead(t *testing.T, h *backend) string {
	t.Helper()
	rec := call(t, h, "POST", "/api/read", `{"transport":"sim://","size":"Auto"}`, h.token, 202)
	var job struct{ Job string }
	if err := json.Unmarshal(rec.Body.Bytes(), &job); err != nil || job.Job == "" {
		t.Fatalf("read job: %v, %s", err, rec.Body.Bytes())
	}
	return "?job=" + url.QueryEscape(job.Job) + "&token=" + url.QueryEscape(h.token)
}

func TestIntegrationVirtualBrowserWorkflow(t *testing.T) {
	h := testBackend()
	page := call(t, h, "GET", "/", "", "", 200).Body.String()
	if !strings.Contains(page, h.token) || strings.Contains(page, "{{TOKEN}}") {
		t.Fatal("page token missing")
	}
	call(t, h, "GET", "/static/app.js", "", "", 200)
	call(t, h, "POST", "/api/selftest", "", "", 403)
	call(t, h, "POST", "/api/read", `{"size":"bogus"}`, h.token, 400)
	identify := call(t, h, "POST", "/api/identify", `{"transport":"sim://"}`, h.token, 200).Body.String()
	if !strings.Contains(identify, "SIMULATEDECU00001") {
		t.Fatalf("unexpected identification: %s", identify)
	}
	call(t, h, "POST", "/api/send", `{"transport":"sim://","hex":"10 02"}`, h.token, 400)
	query := startVirtualRead(t, h)
	sse := call(t, h, "GET", "/api/read/stream"+query, "", "", 200).Body.String()
	image := ecu.VirtualFlashImage(0x200000)
	if !strings.Contains(sse, "Detected flash size: 2097152 bytes") || !strings.Contains(sse, `"type":"progress"`) || !strings.Contains(sse, `"type":"done"`) ||
		!strings.Contains(sse, fmt.Sprintf("%x", sha256.Sum256(image))) {
		t.Fatal("missing progress or verified completion")
	}
	result := call(t, h, "GET", "/api/read/download"+query+"&name=bench.bin", "", "", 200)
	if !bytes.Equal(result.Body.Bytes(), image) || !strings.Contains(result.Header().Get("Content-Disposition"), "bench.bin") {
		t.Fatal("download bytes or filename differ")
	}
}

func TestIntegrationBusyAndCancelledRead(t *testing.T) {
	h := testBackend()
	ready, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	releaseOpen := func() { once.Do(func() { close(release) }) }
	defer releaseOpen()
	h.open = func(string) (ecu.Link, error) {
		close(ready)
		<-release
		return ecu.NewVirtual(ecu.VirtualFlashImage(0x200000)), nil
	}
	query := startVirtualRead(t, h)
	select {
	case <-ready:
	case <-time.After(time.Second):
		t.Fatal("read did not start")
	}
	call(t, h, "POST", "/api/identify", `{"transport":"sim://"}`, h.token, 409)
	call(t, h, "POST", "/api/read", `{"transport":"sim://","size":"Auto"}`, h.token, 409)
	call(t, h, "GET", "/api/read/download"+query, "", "", 409)
	call(t, h, "POST", "/api/read/cancel"+query, "", h.token, 200)
	releaseOpen()
	rec := call(t, h, "GET", "/api/read/stream"+query, "", "", 200)
	data, _ := io.ReadAll(rec.Body)
	if !strings.Contains(string(data), `"type":"cancelled"`) {
		t.Fatalf("missing cancellation: %s", data)
	}
	call(t, h, "GET", "/api/read/download"+query, "", "", 409)
}

func TestHostAndOrigin(t *testing.T) {
	h := testBackend()
	for _, host := range []string{"example.org", "localhost:8765"} {
		req := httptest.NewRequest(http.MethodGet, "http://"+host+"/", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != 403 || strings.Contains(rec.Body.String(), h.token) {
			t.Fatalf("bad Host accepted: %s", host)
		}
	}
	req := httptest.NewRequest(http.MethodPost, "http://"+h.host+"/api/selftest", nil)
	req.Header.Set("Origin", "https://example.org")
	req.Header.Set("X-YF-Token", h.token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Fatal("cross-origin request accepted")
	}
}
