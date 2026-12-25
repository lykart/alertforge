package httpapi

import (
	"net/http"
	"regexp"
	"strings"

	"github.com/rs/cors"
)

func routePrefix(r *http.Request) string {
	return r.PathValue("routePrefix")
}

func (a Adapters) webHandler(next http.Handler) http.Handler {
	if a.CORSOrigin != "" {
		next = apiCORS(a.CORSOrigin, next)
	}
	prefix := a.RoutePrefix
	if prefix == "" {
		return next
	}
	stripped := http.StripPrefix(prefix, next)
	mux := http.NewServeMux()
	mux.HandleFunc(prefix+"/", func(w http.ResponseWriter, r *http.Request) {
		r.SetPathValue("routePrefix", prefix)
		stripped.ServeHTTP(w, r)
	})
	return mux
}

func apiCORS(origin string, next http.Handler) http.Handler {
	allowed := regexp.MustCompile("^(?:" + origin + ")$")
	api := cors.New(cors.Options{
		AllowOriginVaryRequestFunc: func(r *http.Request, origin string) (bool, []string) {
			if len(r.Header.Values("Origin")) != 1 || !allowed.MatchString(origin) {
				return false, nil
			}
			r.SetPathValue("corsOrigin", origin)
			return true, nil
		},
		AllowedMethods: []string{http.MethodGet, http.MethodPost, http.MethodDelete},
		AllowedHeaders: []string{"*"},
		MaxAge:         600,
	}).Handler(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/v2/") {
			next.ServeHTTP(w, r)
			return
		}
		api.ServeHTTP(w, r)
	})
}
