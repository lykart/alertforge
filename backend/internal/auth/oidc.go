package auth

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/lykart/alertforge/internal/config"
)

const (
	loginCookie   = "__Host-alertforge-login"
	sessionCookie = "__Host-alertforge-session"
	loginTTL      = 5 * time.Minute
	maxLogins     = 1024
	maxSessions   = 4096
)

type pendingLogin struct {
	state, nonce, verifier string
	expires                time.Time
}

type oidcSession struct {
	subject string
	groups  []string
	expires time.Time
}

type OIDC struct {
	client   *http.Client
	oauth    oauth2.Config
	verifier *oidc.IDTokenVerifier
	ttl      time.Duration

	mu       sync.Mutex
	logins   map[string]pendingLogin
	sessions map[string]oidcSession
}

func NewOIDC(ctx context.Context, c config.OIDC) (*OIDC, error) {
	if !httpsEndpoint(c.Issuer) || !httpsEndpoint(c.RedirectURL) || c.ClientID == "" || c.SessionTTL <= 0 {
		return nil, errors.New("invalid OIDC configuration")
	}
	f, err := os.Open(c.ClientSecretFile)
	if err != nil {
		return nil, errors.New("cannot open OIDC client_secret_file")
	}
	defer func() { _ = f.Close() }()
	const maxSecret = 64 << 10
	data, err := io.ReadAll(io.LimitReader(f, maxSecret+1))
	secret := strings.TrimSpace(string(data))
	if err != nil || len(data) > maxSecret || secret == "" {
		return nil, errors.New("invalid OIDC client_secret_file")
	}
	client := &http.Client{
		Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	if custom, ok := ctx.Value(oauth2.HTTPClient).(*http.Client); ok && custom != nil {
		client.Transport = custom.Transport
	}
	provider, err := oidc.NewProvider(oidc.ClientContext(ctx, client), c.Issuer)
	if err != nil {
		return nil, errors.New("OIDC discovery failed")
	}
	endpoint := provider.Endpoint()
	var metadata struct {
		JWKS string `json:"jwks_uri"`
	}
	if provider.Claims(&metadata) != nil || !httpsEndpoint(metadata.JWKS) ||
		!httpsEndpoint(endpoint.AuthURL) || !httpsEndpoint(endpoint.TokenURL) {
		return nil, errors.New("invalid OIDC discovery endpoints")
	}
	return &OIDC{
		client: client,
		oauth: oauth2.Config{
			ClientID:     c.ClientID,
			ClientSecret: secret,
			Endpoint:     endpoint,
			RedirectURL:  c.RedirectURL,
			Scopes:       []string{oidc.ScopeOpenID, "groups"},
		},
		verifier: provider.Verifier(&oidc.Config{ClientID: c.ClientID}),
		ttl:      c.SessionTTL,
		logins:   make(map[string]pendingLogin),
		sessions: make(map[string]oidcSession),
	}, nil
}

func httpsEndpoint(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Fragment == ""
}

func (o *OIDC) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /auth/login", o.login)
	mux.HandleFunc("GET /auth/callback", o.callback)
	mux.HandleFunc("POST /auth/logout", o.logout)
}

func setOIDCCookie(w http.ResponseWriter, name, value string, expires time.Time) {
	c := &http.Cookie{
		Name: name, Value: value, Path: "/", Expires: expires,
		Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode,
	}
	if value == "" {
		c.MaxAge = -1
	}
	http.SetCookie(w, c)
}

func cookieID(r *http.Request, name string) string {
	if c, err := r.Cookie(name); err == nil {
		return c.Value
	}
	return ""
}

func (o *OIDC) login(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id := rand.Text()
	now := time.Now()
	p := pendingLogin{rand.Text(), rand.Text(), oauth2.GenerateVerifier(), now.Add(loginTTL)}
	o.mu.Lock()
	maps.DeleteFunc(o.logins, func(_ string, v pendingLogin) bool { return !now.Before(v.expires) })
	delete(o.logins, cookieID(r, loginCookie))
	if len(o.logins) >= maxLogins {
		o.mu.Unlock()
		http.Error(w, "too many pending logins", http.StatusServiceUnavailable)
		return
	}
	o.logins[id] = p
	o.mu.Unlock()

	setOIDCCookie(w, loginCookie, id, p.expires)
	location := o.oauth.AuthCodeURL(p.state, oidc.Nonce(p.nonce), oauth2.S256ChallengeOption(p.verifier))
	http.Redirect(w, r, location, http.StatusFound)
}

func (o *OIDC) callback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	q := r.URL.Query()
	id := cookieID(r, loginCookie)
	o.mu.Lock()
	p, ok := o.logins[id]
	delete(o.logins, id)
	o.mu.Unlock()
	setOIDCCookie(w, loginCookie, "", time.Time{})
	if !ok || !time.Now().Before(p.expires) || len(q["state"]) != 1 || q.Get("state") != p.state ||
		q.Has("error") || len(q["code"]) != 1 || q.Get("code") == "" {
		http.Error(w, "invalid login request", http.StatusBadRequest)
		return
	}
	s, ok := o.exchange(r.Context(), q.Get("code"), p)
	if !ok {
		http.Error(w, "login failed", http.StatusUnauthorized)
		return
	}
	sessionID := rand.Text()
	o.mu.Lock()
	now := time.Now()
	maps.DeleteFunc(o.sessions, func(_ string, v oidcSession) bool { return !now.Before(v.expires) })
	delete(o.sessions, cookieID(r, sessionCookie))
	if len(o.sessions) >= maxSessions {
		o.mu.Unlock()
		http.Error(w, "too many sessions", http.StatusServiceUnavailable)
		return
	}
	o.sessions[sessionID] = s
	o.mu.Unlock()
	setOIDCCookie(w, sessionCookie, sessionID, s.expires)
	http.Redirect(w, r, r.PathValue("routePrefix")+"/ui/overview", http.StatusFound)
}

func (o *OIDC) exchange(ctx context.Context, code string, p pendingLogin) (oidcSession, bool) {
	ctx = oidc.ClientContext(ctx, o.client)
	token, err := o.oauth.Exchange(ctx, code, oauth2.VerifierOption(p.verifier))
	if err != nil {
		return oidcSession{}, false
	}
	raw, ok := token.Extra("id_token").(string)
	if !ok || raw == "" {
		return oidcSession{}, false
	}
	id, err := o.verifier.Verify(ctx, raw)
	if err != nil || id.Nonce != p.nonce || strings.TrimSpace(id.Subject) == "" {
		return oidcSession{}, false
	}
	var claims struct {
		Groups []string `json:"groups"`
		Party  string   `json:"azp"`
	}
	if id.Claims(&claims) != nil || (claims.Party != "" || len(id.Audience) > 1) && claims.Party != o.oauth.ClientID {
		return oidcSession{}, false
	}
	now := time.Now()
	if !now.Before(id.Expiry) {
		return oidcSession{}, false
	}
	expires := now.Add(o.ttl)
	if id.Expiry.Before(expires) {
		expires = id.Expiry
	}
	return oidcSession{id.Subject, claims.Groups, expires}, true
}

func (o *OIDC) Identity(r *http.Request) (string, []string, bool) {
	if o == nil || r == nil {
		return "", nil, false
	}
	id := cookieID(r, sessionCookie)
	o.mu.Lock()
	defer o.mu.Unlock()
	s, ok := o.sessions[id]
	if !ok || !time.Now().Before(s.expires) {
		delete(o.sessions, id)
		return "", nil, false
	}
	return s.subject, slices.Clone(s.groups), true
}

func (o *OIDC) logout(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Header.Get("X-AlertForge-Write") != "1" {
		http.Error(w, "missing write header", http.StatusForbidden)
		return
	}
	o.mu.Lock()
	delete(o.sessions, cookieID(r, sessionCookie))
	delete(o.logins, cookieID(r, loginCookie))
	o.mu.Unlock()
	setOIDCCookie(w, sessionCookie, "", time.Time{})
	setOIDCCookie(w, loginCookie, "", time.Time{})
	w.WriteHeader(http.StatusNoContent)
}
