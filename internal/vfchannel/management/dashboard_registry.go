package management

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/ehmo/mj"
	"net/http"
	"strings"
)

func dashboardDigest(data []byte) string {
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}

func dashboardDocuments() ([]byte, []byte) {
	files := map[string]string{}
	for _, name := range []string{"index.html", "dashboard.css", "dashboard.js"} {
		data, err := dashboard.ReadFile("static/" + name)
		if err != nil {
			panic(err)
		}
		files[name] = dashboardDigest(data)
	}
	index, _ := json.Marshal(map[string]any{"schemaVersion": 1, "files": files})
	declaration, _ := json.Marshal(map[string]any{
		"schemaVersion": 1, "appId": "midjourney", "appVersion": mj.Version(),
		"dashboard": map[string]any{
			"entryRef": "dashboard/index.html", "artifactDigest": "sha256:" + dashboardDigest(index),
			"adapter": "wujie", "sdkMajor": 1, "minimumSdkVersion": "1.2.0",
			"requiredCapabilities": []string{"app.request", "navigation.request"},
			"optionalCapabilities": []string{"navigation.openApp"},
			"appApiPolicyRef":      "midjourney-management-v1", "keepAlive": true,
			// Studio routes already assign breadcrumbs to midjourney. Hub schema v1 rejects ownsBreadcrumb.
		},
	})
	return index, declaration
}

func dashboardRegistryRoutes(mux *http.ServeMux) {
	index, declaration := dashboardDocuments()
	for path, data := range map[string][]byte{"/internal/dashboard-index": index, "/internal/dashboard-declaration": declaration} {
		mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			_, _ = w.Write(data)
		})
	}
	mux.Handle("GET /internal/dashboard/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		copy := r.Clone(r.Context())
		copy.URL.Path = "/" + strings.TrimPrefix(r.URL.Path, "/internal/dashboard/")
		dashboardHandler().ServeHTTP(w, copy)
	}))
}
