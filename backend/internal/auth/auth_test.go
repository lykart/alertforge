package auth

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lykart/alertforge/internal/config"
	"golang.org/x/sys/unix"
)

func writeToken(t *testing.T, data string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestAuthenticate(t *testing.T) {
	maxToken := strings.Repeat("z", maxTokenBytes)
	auth, err := Load([]config.Source{
		{ID: "first", TokenFile: writeToken(t, "sample-First._~+/=\n")},
		{ID: "second", TokenFile: writeToken(t, maxToken+"\r\n")},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name    string
		headers []string
		want    string
	}{
		{name: "first source", headers: []string{"Bearer sample-First._~+/="}, want: "first"},
		{name: "case-insensitive scheme", headers: []string{"bEaReR  sample-First._~+/="}, want: "first"},
		{name: "max-size token", headers: []string{"Bearer " + maxToken}, want: "second"},
		{name: "wrong case token", headers: []string{"Bearer sample-first._~+/="}},
		{name: "unknown token", headers: []string{"Bearer sample-unknown"}},
		{name: "over-size token", headers: []string{"Bearer " + maxToken + "z"}},
		{name: "wrong scheme", headers: []string{"Basic sample-First._~+/="}},
		{name: "missing"},
		{name: "missing token", headers: []string{"Bearer "}},
		{name: "tab separator", headers: []string{"Bearer\tsample-First._~+/="}},
		{name: "extra token", headers: []string{"Bearer sample-First._~+/= extra"}},
		{name: "comma-joined", headers: []string{"Bearer sample-First._~+/=, Bearer sample-other"}},
		{name: "duplicate headers", headers: []string{"Bearer sample-First._~+/=", "Bearer sample-First._~+/="}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest("POST", "/", nil)
			for _, value := range tt.headers {
				r.Header.Add("Authorization", value)
			}
			got, ok := auth.Authenticate(r)
			if ok != (tt.want != "") || got.SourceID != tt.want {
				t.Fatalf("Authenticate: %+v, %t; want source %q", got, ok, tt.want)
			}
		})
	}
}

func TestLoadRejectsInvalidTokenFiles(t *testing.T) {
	for name, data := range map[string]string{
		"empty":           "",
		"blank":           " \n",
		"embedded space":  "sample token",
		"multiline":       "sample-token\nanother",
		"extra newline":   "sample-token\n\n",
		"bare CR":         "sample-token\r",
		"invalid padding": "sample=token",
		"oversize":        strings.Repeat("z", maxTokenBytes+1) + "\r\n",
	} {
		t.Run(name, func(t *testing.T) {
			path := writeToken(t, data)
			auth, err := Load([]config.Source{{ID: "example", TokenFile: path}})
			if auth != nil || err == nil {
				t.Fatal("invalid token file accepted")
			}
			if strings.Contains(err.Error(), path) || strings.Contains(err.Error(), "sample") {
				t.Fatal("error disclosed token file path or contents")
			}
		})
	}
}

func TestLoadRejectsMissingAndNonRegularFiles(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "fifo")
	if err := unix.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{dir, fifo, filepath.Join(dir, "missing")} {
		if auth, err := Load([]config.Source{{ID: "example", TokenFile: file}}); auth != nil || err == nil {
			t.Fatal("missing or non-regular token file accepted")
		}
	}
}

func TestLoadRejectsDuplicateTokens(t *testing.T) {
	const token = "synthetic-token"
	auth, err := Load([]config.Source{
		{ID: "first", TokenFile: writeToken(t, token)},
		{ID: "second", TokenFile: writeToken(t, token+"\r\n")},
	})
	if auth != nil || err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatal("duplicate token was not reported")
	}
	if strings.Contains(err.Error(), token) {
		t.Fatal("error disclosed token")
	}
}

func TestLoadWithoutSources(t *testing.T) {
	auth, err := Load(nil)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/", nil)
	r.Header.Set("Authorization", "Bearer synthetic-token")
	if principal, ok := auth.Authenticate(r); ok || principal != (Principal{}) {
		t.Fatal("authentication succeeded without configured sources")
	}
}
