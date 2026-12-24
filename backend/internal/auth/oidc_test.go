package auth

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"golang.org/x/oauth2"

	"github.com/lykart/alertforge/internal/config"
)

const testRedirect = "https://app.example/auth/callback"

func testOIDC(t *testing.T) (*OIDC, *http.ServeMux) {
	t.Helper()
	newSigner := func() (jose.Signer, jose.JSONWebKey) {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: key}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return signer, jose.JSONWebKey{Key: &key.PublicKey}
	}
	signer, public := newSigner()
	other, _ := newSigner()
	provider := http.NewServeMux()
	server := httptest.NewTLSServer(provider)
	t.Cleanup(server.Close)
	expiry := time.Now().Add(time.Hour).Unix()
	provider.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer": server.URL, "authorization_endpoint": server.URL + "/authorize",
			"token_endpoint": server.URL + "/token", "jwks_uri": server.URL + "/keys",
			"id_token_signing_alg_values_supported": []string{"ES256"},
		})
	})
	provider.HandleFunc("GET /keys", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{public}})
	})
	provider.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		client, secret, ok := r.BasicAuth()
		parts := strings.Split(r.FormValue("code"), ".")
		if !ok || client != "app" || secret != "synthetic" || r.FormValue("redirect_uri") != testRedirect ||
			r.FormValue("grant_type") != "authorization_code" || len(parts) != 3 ||
			oauth2.S256ChallengeFromVerifier(r.FormValue("code_verifier")) != parts[1] {
			http.Error(w, "bad exchange", http.StatusBadRequest)
			return
		}
		claims := map[string]any{
			"iss": server.URL, "sub": "reader", "aud": "app", "nonce": parts[0],
			"exp": expiry, "iat": time.Now().Unix(), "groups": []string{"ops", "dev"},
		}
		key := signer
		switch parts[2] {
		case "signature":
			key = other
		case "expired":
			claims["exp"] = time.Now().Add(-time.Minute).Unix()
		case "short":
			claims["exp"] = expiry - 3500
		case "groups":
			claims["groups"] = "ops"
		case "sub":
			delete(claims, "sub")
		case "nonce", "iss", "aud", "azp":
			claims[parts[2]] = "wrong"
		}
		raw, err := jwt.Signed(key).Claims(claims).Serialize()
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		response := map[string]string{"access_token": "unused", "token_type": "Bearer"}
		if parts[2] != "missing" {
			response["id_token"] = raw
		}
		_ = json.NewEncoder(w).Encode(response)
	})
	path := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(path, []byte("synthetic\n"), 0600); err != nil {
		t.Fatal(err)
	}
	o, err := NewOIDC(oidc.ClientContext(t.Context(), server.Client()), config.OIDC{
		Issuer: server.URL, ClientID: "app", ClientSecretFile: path, RedirectURL: testRedirect, SessionTTL: time.Hour / 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	o.Register(mux)
	return o, mux
}

func oidcCookie(t *testing.T, w *httptest.ResponseRecorder, name string) *http.Cookie {
	t.Helper()
	for _, c := range w.Result().Cookies() {
		if c.Name == name {
			if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode || c.Path != "/" || c.Domain != "" {
				t.Fatal("unsafe cookie")
			}
			return c
		}
	}
	t.Fatalf("missing cookie %s", name)
	return nil
}

func startOIDC(t *testing.T, mux *http.ServeMux, scenario string) *http.Request {
	t.Helper()
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/auth/login", nil))
	u, err := url.Parse(w.Header().Get("Location"))
	if err != nil || w.Code != http.StatusFound || u.Path != "/authorize" {
		t.Fatal("missing authorization redirect")
	}
	q := u.Query()
	c := oidcCookie(t, w, loginCookie)
	if q.Get("response_type") != "code" || q.Get("client_id") != "app" || q.Get("redirect_uri") != testRedirect ||
		q.Get("state") == "" || q.Get("nonce") == "" || q.Get("code_challenge_method") != "S256" ||
		q.Get("code_challenge") == "" || q.Has("code_verifier") || q.Has("client_secret") || c.Value == "" {
		t.Fatal("invalid authorization request")
	}
	code := strings.Join([]string{q.Get("nonce"), q.Get("code_challenge"), scenario}, ".")
	r := httptest.NewRequest("GET", testRedirect+"?state="+q.Get("state")+"&code="+code, nil)
	r.AddCookie(c)
	return r
}

func TestOIDCSession(t *testing.T) {
	o, mux := testOIDC(t)
	r := startOIDC(t, mux, "short")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != http.StatusFound || w.Header().Get("Location") != "/ui/overview" || oidcCookie(t, w, loginCookie).MaxAge >= 0 {
		t.Fatal("callback failed")
	}
	c := oidcCookie(t, w, sessionCookie)
	if !c.Expires.After(time.Now()) || c.Expires.After(time.Now().Add(100*time.Second)) || !o.sessions[c.Value].expires.Equal(c.Expires) {
		t.Fatal("session must respect ID token expiry")
	}
	replay := httptest.NewRecorder()
	mux.ServeHTTP(replay, r)
	if replay.Code != http.StatusBadRequest {
		t.Fatal("replayed callback accepted")
	}
	logout := httptest.NewRequest("POST", "/auth/logout", nil)
	logout.Header.Set("Authorization", "Bearer "+c.Value)
	if _, _, ok := o.Identity(logout); ok {
		t.Fatal("session accepted via Authorization")
	}
	logout.AddCookie(c)
	sub, groups, ok := o.Identity(logout)
	if !ok || sub != "reader" || !slices.Equal(groups, []string{"ops", "dev"}) {
		t.Fatal("unexpected session identity")
	}
	policy := Policy{kind: "oidc", oidc: o, roles: []config.Role{{Name: "operations", Groups: []string{"ops"}}}}
	if who, status := policy.Authorize(logout); status != 0 || who.Subject != "reader" || who.SourceID != "" {
		t.Fatal("OIDC group not applied")
	}
	policy.roles[0].Groups = []string{"admins"}
	if who, status := policy.Authorize(logout); status != http.StatusForbidden || policy.AuditActor(who) != "oidc:reader" {
		t.Fatal("expected a denied, attributable OIDC request")
	}
	groups[0] = "changed"
	for _, method := range []string{"GET", "POST"} {
		logout.Method = method
		w = httptest.NewRecorder()
		mux.ServeHTTP(w, logout)
		if w.Code != http.StatusForbidden && w.Code != http.StatusMethodNotAllowed {
			t.Fatal("unprotected logout")
		}
	}
	if _, groups, ok := o.Identity(logout); !ok || groups[0] != "ops" {
		t.Fatal("session mutated")
	}
	logout.Header.Set("X-AlertForge-Write", "1")
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, logout)
	if _, _, ok := o.Identity(logout); ok || w.Code != http.StatusNoContent || oidcCookie(t, w, sessionCookie).MaxAge >= 0 {
		t.Fatal("logout did not revoke session")
	}
}

func TestOIDCRejectsInvalidCallback(t *testing.T) {
	o, mux := testOIDC(t)
	for _, scenario := range []string{"cookie", "state", "timeout", "signature", "expired", "missing", "nonce", "iss", "aud", "azp", "sub", "groups"} {
		t.Run(scenario, func(t *testing.T) {
			r := startOIDC(t, mux, scenario)
			want := http.StatusBadRequest
			switch scenario {
			case "cookie":
				r.Header.Del("Cookie")
			case "state":
				r.URL.RawQuery = "state=wrong&code=test"
			case "timeout":
				id := cookieID(r, loginCookie)
				p := o.logins[id]
				p.expires = time.Now().Add(-time.Second)
				o.logins[id] = p
			default:
				want = http.StatusUnauthorized
			}
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, r)
			if w.Code != want || len(o.sessions) != 0 {
				t.Fatalf("callback status %d, want %d and no session", w.Code, want)
			}
		})
	}
}

func TestOIDCLimits(t *testing.T) {
	o, mux := testOIDC(t)
	r := startOIDC(t, mux, "valid")
	for range maxSessions {
		o.sessions[rand.Text()] = oidcSession{expires: time.Now().Add(time.Hour)}
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != http.StatusServiceUnavailable || len(o.sessions) != maxSessions {
		t.Fatal("session limit not enforced")
	}
	clear(o.sessions)
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, startOIDC(t, mux, "valid"))
	c := oidcCookie(t, w, sessionCookie)
	s := o.sessions[c.Value]
	if s.expires.After(time.Now().Add(o.ttl)) {
		t.Fatal("session exceeds configured TTL")
	}
	s.expires = time.Now()
	o.sessions[c.Value] = s
	r = httptest.NewRequest("GET", "/", nil)
	r.AddCookie(c)
	if _, _, ok := o.Identity(r); ok {
		t.Fatal("expired session accepted")
	}
	for range maxLogins {
		o.logins[rand.Text()] = pendingLogin{expires: time.Now().Add(loginTTL)}
	}
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/auth/login", nil))
	if w.Code != http.StatusServiceUnavailable || len(o.logins) != maxLogins {
		t.Fatal("pending login limit not enforced")
	}
}
