package management

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDashboardRegistryHashesAndExactAssets(t *testing.T) {
	index, declaration := dashboardDocuments()
	var doc struct {
		Dashboard struct {
			Artifact       string          `json:"artifactDigest"`
			OwnsBreadcrumb json.RawMessage `json:"ownsBreadcrumb"`
		} `json:"dashboard"`
	}
	if err := json.Unmarshal(declaration, &doc); err != nil || doc.Dashboard.Artifact != "sha256:"+dashboardDigest(index) || doc.Dashboard.OwnsBreadcrumb != nil {
		t.Fatal("declaration/index mismatch", err)
	}
	var files struct {
		Files map[string]string `json:"files"`
	}
	if err := json.Unmarshal(index, &files); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	dashboardRegistryRoutes(mux)
	for name, hash := range files.Files {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/internal/dashboard/"+name, nil))
		if w.Code != 200 || dashboardDigest(w.Body.Bytes()) != hash {
			t.Fatalf("bad asset %s", name)
		}
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/internal/dashboard/unknown", nil))
	if w.Code != 404 {
		t.Fatal("unknown asset accepted")
	}
}
