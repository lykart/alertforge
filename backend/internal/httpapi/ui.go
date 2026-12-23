package httpapi

import (
	"embed"
	"net/http"
	"strings"

	"github.com/lykart/alertforge/internal/auth"
)

//go:embed web
var web embed.FS

func publicHandler(store reader, policies auth.Policies, version string) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/api/v1/", readHandler(store, policies.API, version))
	if s, ok := store.(silenceStore); ok {
		registerSilences(mux, s, policies)
	}
	if policies.UI != nil {
		mux.Handle("GET /ui/", protect(policies.UI, http.HandlerFunc(serveUI)))
	}
	return mux
}

func serveUI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; object-src 'none'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-cache")
	name := "web/dist/index.html"
	if strings.HasPrefix(r.URL.Path, "/ui/assets/") || r.URL.Path == "/ui/mark.svg" {
		name = "web/dist/" + strings.TrimPrefix(r.URL.Path, "/ui/")
	}
	http.ServeFileFS(w, r, web, name)
}
