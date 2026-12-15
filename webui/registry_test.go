package webui

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bachajon/YotaFlash/internal/registry"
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

func TestRegistryCUWImportAndPresenceByDigest(t *testing.T) {
	folder := t.TempDir()
	t.Setenv("YOTAFLASH_CUW_DIR", folder)
	t.Setenv("YOTAFLASH_REGISTRY_DIR", t.TempDir())
	h := testBackend()
	pkg := cuwFixture(t)
	digest := fmt.Sprintf("%x", sha256.Sum256(pkg))
	image := programFixture(t)
	imageHash := fmt.Sprintf("%x", sha256.Sum256(image))
	stockName := "T-0022-20 - 04B33.cuw"
	stockHash := "579c898a34e27b4b25ac5d233a4102a12f6eadb3f18e4e3bd1c95cf50c46b908"
	get := func(hash string) registry.Fingerprint {
		var body struct{ References []registry.Fingerprint }
		if err := json.Unmarshal(call(t, h, "GET", "/api/registry?token="+h.token, "", "", 200).Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		for _, r := range body.References {
			if r.SHA256 == hash {
				return r
			}
		}
		return registry.Fingerprint{}
	}
	const route = "/api/registry/import?name=renamed.archive"
	call(t, h, "POST", route, string(pkg), "", 403)
	call(t, h, "POST", route, "bad CUW", h.token, 400)
	call(t, h, "POST", route, string(pkg), h.token, 200)
	local := get(digest)
	if !slices.Equal(local.LocalFiles, []string{filepath.Join(folder, "renamed.archive.cuw")}) || len(local.Children) != 1 {
		t.Fatalf("imported %+v", local)
	}
	if err := os.Rename(local.LocalFiles[0], filepath.Join(folder, stockName)); err != nil {
		t.Fatal(err)
	}
	if len(get(stockHash).LocalFiles) != 0 || !slices.Contains(get(digest).LocalFiles, filepath.Join(folder, stockName)) {
		t.Fatal("matched a filename instead of its bytes")
	}
	if err := os.Rename(filepath.Join(folder, stockName), filepath.Join(folder, "backup")); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(get(digest).LocalFiles, filepath.Join(folder, "backup")) {
		t.Fatal("extensionless CUW not found")
	}
	again := call(t, h, "POST", route, string(pkg), h.token, 200)
	if !strings.Contains(again.Body.String(), `"alreadyPresent":true`) {
		t.Fatal("duplicate import")
	}
	files, err := os.ReadDir(folder)
	if err != nil || len(files) != 1 {
		t.Fatalf("duplicate copy: %v %v", files, err)
	}
	for hash, want := range map[string][]byte{digest: pkg, imageHash: image} {
		path := "/api/registry/file?sha256=" + hash
		call(t, h, "GET", path, "", "", 403)
		if !bytes.Equal(want, call(t, h, "GET", path+"&token="+h.token, "", "", 200).Body.Bytes()) {
			t.Fatal("wrong handoff bytes")
		}
	}
	if err := os.Remove(filepath.Join(folder, "backup")); err != nil {
		t.Fatal(err)
	}
	call(t, h, "GET", "/api/registry/file?sha256="+imageHash+"&token="+h.token, "", "", 404)
	if len(get(digest).LocalFiles) != 0 {
		t.Fatal("presence survived removal")
	}
}
