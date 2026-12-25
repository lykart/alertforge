package httpapi

import (
	"net/http"
	"time"

	"github.com/lykart/alertforge/internal/auth"
)

type demoIdentity struct{}

func (demoIdentity) Authenticate(*http.Request) (auth.Principal, bool) {
	return auth.Principal{Subject: "demo"}, true
}

func DemoHandler(store interface {
	reader
	silenceStore
	eventStore
}, documents PolicyDocuments) http.Handler {
	p := &auth.Policy{Provider: demoIdentity{}}
	policies := auth.Policies{API: p, Silences: p}
	a := Adapters{Policies: documents, NotificationMode: "shadow"}
	mux := http.NewServeMux()
	mux.Handle("/", a.readHandler(store, p, "demo"))
	registerSilences(mux, store, policies)
	registerEvents(http.NewServeMux(), mux, store, policies, 15*time.Minute)
	_, public := a.routes(http.NotFoundHandler(), mux, policies)
	return public
}
