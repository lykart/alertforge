package auth

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
	"golang.org/x/sys/unix"
)

func testBasicHash(t *testing.T, password string) string {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		t.Fatal(err)
	}
	return string(hash)
}

func TestBasicAuthenticate(t *testing.T) {
	longName, longPassword := strings.Repeat("a", 64), strings.Repeat("b", 72)
	hash := testBasicHash(t, "test:password")
	data := "User_.-1: " + hash + "\n" +
		`"123": "$2y` + hash[3:] + "\"\n" +
		longName + ": $2b" + testBasicHash(t, longPassword)[3:] + "\n" +
		"empty: " + testBasicHash(t, "") + "\n"
	b, err := LoadBasic(writeToken(t, data))
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name, username, password string
		valid                    bool
	}{
		{"colon in password", "User_.-1", "test:password", true},
		{"numeric username", "123", "test:password", true},
		{"max length", longName, longPassword, true},
		{"bcrypt truncation", longName, longPassword + "x", false},
		{"unknown", "unknown", "test:password", false},
		{"case sensitive", "user_.-1", "test:password", false},
		{"incorrect", "User_.-1", "wrong", false},
		{"empty password", "empty", "", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/", nil)
			r.SetBasicAuth(tt.username, tt.password)
			var want Principal
			if tt.valid {
				want = Principal{Subject: tt.username, SourceID: tt.username}
			}
			if got, ok := b.Authenticate(r); ok != tt.valid || got != want {
				t.Fatal("unexpected authentication result")
			}
		})
	}
}

func TestBasicHeadersAndSaturation(t *testing.T) {
	b, err := LoadBasic(writeToken(t, "user: "+testBasicHash(t, "password")))
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("GET", "/", nil)
	r.SetBasicAuth("user", "password")
	valid := r.Header.Get("Authorization")
	for _, headers := range [][]string{
		nil, {"Bearer synthetic"}, {"Basic !!!"}, {valid, valid}, {valid, "Bearer synthetic"},
		{valid + ", " + valid}, {valid + "\n"}, {"Basic " + strings.Repeat("a", 1024)},
	} {
		r.Header["Authorization"] = headers
		if got, ok := b.Authenticate(r); ok || got != (Principal{}) {
			t.Fatal("invalid headers accepted")
		}
	}
	r.Header.Set("Authorization", "bAsIc "+valid[6:])
	p := Policy{Provider: b, checks: make(chan struct{}, 1)}
	p.checks <- struct{}{}
	if _, status := p.Authorize(r); status != http.StatusServiceUnavailable {
		t.Fatal("expected transient failure at capacity")
	}
	<-p.checks
	if _, status := p.Authorize(r); status != 0 {
		t.Fatal("valid request rejected after capacity freed")
	}
	if _, ok := (*Basic)(nil).Authenticate(r); ok {
		t.Fatal("disabled basic authentication succeeded")
	}
}

func TestLoadBasicValidation(t *testing.T) {
	hash := testBasicHash(t, "password")
	entry := "example: " + hash + "\n"
	var users strings.Builder
	for i := range 128 {
		fmt.Fprintf(&users, "user%d: %s\n", i, hash)
	}
	if _, err := LoadBasic(writeToken(t, users.String())); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{
		"empty":              "",
		"empty map":          "{}",
		"sequence":           "- " + entry,
		"multiple documents": entry + "---\n" + entry,
		"malformed":          entry + "secret: [",
		"duplicate":          entry + `"example": ` + hash,
		"non-string key":     "123: " + hash,
		"invalid start":      "-" + entry,
		"invalid character":  "a/" + entry,
		"long name":          strings.Repeat("a", 65) + ": " + hash,
		"alias":              "example: &a " + hash + "\nother: *a",
		"custom tag":         "example: !custom " + hash,
		"nested":             "example:\n  password: " + hash,
		"null":               "example: null",
		"plaintext":          entry + "other: secret",
		"truncated":          "example: " + hash[:59],
		"version":            "example: $2x" + hash[3:],
		"cost low":           "example: $2a$03" + hash[6:],
		"legacy cost":        "example: $2a$09" + hash[6:],
		"cost high":          "example: $2a$15" + hash[6:],
		"salt":               "example: " + hash[:28] + "A" + hash[29:],
		"checksum":           "example: " + hash[:59] + "!",
		"too many users":     users.String() + entry,
		"oversize":           entry + "#" + strings.Repeat("a", 64<<10),
	} {
		t.Run(name, func(t *testing.T) {
			path := writeToken(t, data)
			b, err := LoadBasic(path)
			if b != nil || err == nil {
				t.Fatal("invalid users_file accepted")
			}
			for _, sensitive := range []string{path, "example", "secret", hash[7:28]} {
				if strings.Contains(err.Error(), sensitive) {
					t.Fatal("error disclosed path or contents")
				}
			}
		})
	}
}

func TestLoadBasicFileType(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "fifo")
	if err := unix.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{dir, fifo, filepath.Join(dir, "missing")} {
		if b, err := LoadBasic(path); b != nil || err == nil {
			t.Fatal("missing or non-regular file accepted")
		}
	}
}
