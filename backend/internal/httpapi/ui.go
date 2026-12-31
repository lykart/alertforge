package httpapi

import (
	"bytes"
	"embed"
	"encoding/json"
	"html"
	"net/http"
	"strings"
	"time"

	"github.com/lykart/alertforge/internal/auth"
)

//go:embed web
var web embed.FS

func (a Adapters) publicHandler(store reader, policies auth.Policies, version string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /auth/session", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		var active bool
		if policies.OIDC != nil {
			_, _, active = policies.OIDC.Identity(r)
		}
		audit := policies.Audit != nil
		if audit && policies.OIDC != nil {
			_, status := policies.Audit.Authorize(r)
			audit = status == 0
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"oidc": policies.OIDC != nil, "authenticated": active, "audit": audit,
			"readerMethods": policies.ReaderMethods(),
		})
	})
	if policies.OIDC != nil {
		policies.OIDC.Register(mux)
	}
	if s, ok := store.(auditStore); ok && policies.Audit != nil {
		mux.Handle("GET /api/v1/audit", auditHandler(s, policies.Audit, s.SilenceAudit))
		mux.Handle("GET /api/v1/audit/events", auditHandler(s, policies.Audit, s.Audit))
	}
	mux.Handle("/api/v1/", a.readHandler(store, policies.API, version))
	if s, ok := store.(silenceStore); ok {
		registerSilences(mux, s, policies)
	}
	if policies.UI != nil {
		ui := protect(policies.UI, http.HandlerFunc(serveUI))
		mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, routePrefix(r)+"/ui/", http.StatusFound)
		})
		mux.HandleFunc("GET /ui", func(w http.ResponseWriter, r *http.Request) {
			target := routePrefix(r) + "/ui/"
			if r.URL.RawQuery != "" {
				target += "?" + r.URL.RawQuery
			}
			http.Redirect(w, r, target, http.StatusMovedPermanently)
		})
		mux.HandleFunc("GET /ui/", func(w http.ResponseWriter, r *http.Request) {
			if policies.OIDC != nil {
				if _, _, ok := policies.OIDC.Identity(r); !ok {
					w.Header().Set("Cache-Control", "no-store")
					http.Redirect(w, r, routePrefix(r)+"/auth/login", http.StatusFound)
					return
				}
			}
			ui.ServeHTTP(w, r)
		})
	}
	return mux
}

func serveUI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; object-src 'none'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-cache")
	if strings.HasPrefix(r.URL.Path, "/ui/assets/") || r.URL.Path == "/ui/mark.svg" {
		http.ServeFileFS(w, r, web, "web/dist/"+strings.TrimPrefix(r.URL.Path, "/ui/"))
		return
	}
	index, err := web.ReadFile("web/dist/index.html")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	// Resolve Vite's relative entry points against the UI mount, even on deep links.
	base := html.EscapeString(routePrefix(r) + "/ui/")
	index = bytes.ReplaceAll(index, []byte(`="./`), []byte(`="`+base))
	http.ServeContent(w, r, "index.html", time.Time{}, bytes.NewReader(index))
}
