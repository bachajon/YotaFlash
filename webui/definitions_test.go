package webui

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestIndependentDefinitionEndpoints(t *testing.T) {
	h := testBackend()
	metadata := call(t, h, http.MethodGet, "/api/tune/independent?calibration=89663-04B33", "", "", http.StatusOK)
	var got struct {
		ID     string `json:"id"`
		Module string `json:"module"`
		File   string `json:"file"`
	}
	if err := json.Unmarshal(metadata.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.ID != "tacoma-3g-engine-04b31-04b33" || got.Module != "engine" || got.File == "" {
		t.Fatalf("unexpected definition metadata: %+v", got)
	}
	file := call(t, h, http.MethodGet, "/api/tune/independent/file?calibration=89663-04B33-", "", "", http.StatusOK)
	if !strings.Contains(file.Header().Get("Content-Disposition"), "89663-04B31-04B33.xdf") || !strings.Contains(file.Body.String(), "<XDFFORMAT") {
		t.Fatal("definition file was not served as the matching XDF")
	}
	call(t, h, http.MethodGet, "/api/tune/independent?calibration=89663-unknown", "", "", http.StatusNotFound)
}
