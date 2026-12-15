package management

import (
	"embed"
	"net/http"
	"strings"
)

//go:embed static/*
var dashboard embed.FS

// Exact allowlist: no filesystem paths, directories, SPA fallback or redirects.
func dashboardHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name, kind := "", ""
		switch r.URL.Path {
		case "/", "/index.html":
			name, kind = "index.html", "text/html; charset=utf-8"
		case "/dashboard.js":
			name, kind = "dashboard.js", "text/javascript; charset=utf-8"
		case "/dashboard.css":
			name, kind = "dashboard.css", "text/css; charset=utf-8"
		}
		if name == "" || (r.Method != "GET" && r.Method != "HEAD") || strings.Contains(r.URL.EscapedPath(), "%") {
			http.NotFound(w, r)
			return
		}
		b, err := dashboard.ReadFile("static/" + name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", kind)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data: blob:; script-src 'self'; style-src 'self'; connect-src 'self'; frame-ancestors 'self'; base-uri 'none'; object-src 'none'")
		if r.Method == "GET" {
			_, _ = w.Write(b)
		}
	})
}
