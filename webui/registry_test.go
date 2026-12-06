package webui

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestRegistryReadSurvivesServerRestart(t *testing.T) {
	t.Setenv("YOTAFLASH_REGISTRY_DIR", t.TempDir())
	h := testBackend()
	job := startVirtualRead(t, h)
	sse := call(t, h, "GET", "/api/read/stream"+job, "", "", 200).Body.String()
	if !strings.Contains(sse, `"saved":true`) {
		t.Fatal("read was not saved")
	}
	restarted := testBackend()
	data := virtualFlash()
	sha := fmt.Sprintf("%x", sha256.Sum256(data))
	export := "/api/registry/download?source=virtual&sha256=" + sha
	call(t, restarted, "GET", "/api/registry", "", "", 403)
	call(t, restarted, "GET", export, "", "", 403)
	call(t, restarted, "GET", "/api/registry/download?source=virtual&sha256=invalid&token="+restarted.token, "", "", 400)
	call(t, restarted, "GET", "/api/registry/download?source=virtual&sha256="+strings.Repeat("0", 64)+"&token="+restarted.token, "", "", 404)
	rec := call(t, restarted, "GET", export+"&token="+restarted.token, "", "", 200)
	if !bytes.Equal(rec.Body.Bytes(), data) || !strings.HasPrefix(rec.Header().Get("Content-Disposition"), "attachment;") {
		t.Fatal("restarted registry download differs")
	}
}

func TestReadRemainsDownloadableWhenRegistrySaveFails(t *testing.T) {
	root := t.TempDir() + "/unavailable"
	if err := os.WriteFile(root, []byte("occupied"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("YOTAFLASH_REGISTRY_DIR", root)
	h := testBackend()
	job := startVirtualRead(t, h)
	sse := call(t, h, "GET", "/api/read/stream"+job, "", "", 200).Body.String()
	if !strings.Contains(sse, `"saved":false`) || !strings.Contains(sse, `"saveError":`) {
		t.Fatal("missing registry error")
	}
	rec := call(t, h, "GET", "/api/read/download"+job, "", "", 200)
	if !bytes.Equal(rec.Body.Bytes(), virtualFlash()) {
		t.Fatal("lost read on registry save failure")
	}
}
