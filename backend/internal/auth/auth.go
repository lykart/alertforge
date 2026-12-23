package auth

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"

	"github.com/lykart/alertforge/internal/config"
	"golang.org/x/sys/unix"
)

const maxTokenBytes = 4096

var bearerTokenPattern = regexp.MustCompile(`^[a-zA-Z0-9._~+/-]+=*$`)

type Principal struct {
	Subject  string
	SourceID string
}

type credential struct {
	digest    [sha256.Size]byte
	principal Principal
}

type Authenticator struct {
	credentials []credential
}

func Load(sources []config.Source) (*Authenticator, error) {
	if err := config.ValidateSources(sources); err != nil {
		return nil, err
	}
	auth := &Authenticator{credentials: make([]credential, 0, len(sources))}
	seen := make(map[[sha256.Size]byte]struct{}, len(sources))
	for _, source := range sources {
		digest, err := readDigest(source.TokenFile)
		if err != nil {
			return nil, fmt.Errorf("source %q: %w", source.ID, err)
		}
		if _, exists := seen[digest]; exists {
			return nil, fmt.Errorf("source %q: duplicate bearer token", source.ID)
		}
		seen[digest] = struct{}{}
		auth.credentials = append(auth.credentials, credential{
			digest:    digest,
			principal: Principal{Subject: source.ID, SourceID: source.ID},
		})
	}
	return auth, nil
}

func readDigest(path string) ([sha256.Size]byte, error) {
	// Nonblocking open prevents a FIFO from blocking before the type check.
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return [sha256.Size]byte{}, errors.New("cannot open token_file")
	}
	file := os.NewFile(uintptr(fd), path)
	defer func() { _ = file.Close() }()

	info, err := file.Stat()
	if err != nil {
		return [sha256.Size]byte{}, errors.New("cannot stat token_file")
	}
	if !info.Mode().IsRegular() {
		return [sha256.Size]byte{}, errors.New("token_file must be a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(file, maxTokenBytes+3))
	if err != nil {
		return [sha256.Size]byte{}, errors.New("cannot read token_file")
	}
	if token, found := bytes.CutSuffix(data, []byte("\n")); found {
		data = bytes.TrimSuffix(token, []byte("\r"))
	}
	if len(data) > maxTokenBytes || !bearerTokenPattern.Match(data) {
		return [sha256.Size]byte{}, fmt.Errorf("token_file must contain one bearer token of 1–%d bytes", maxTokenBytes)
	}
	return sha256.Sum256(data), nil
}

func (a *Authenticator) Authenticate(r *http.Request) (Principal, bool) {
	if a == nil || len(a.credentials) == 0 {
		return Principal{}, false
	}
	values := r.Header.Values("Authorization")
	if len(values) != 1 {
		return Principal{}, false
	}
	scheme, token, _ := strings.Cut(values[0], " ")
	token = strings.TrimLeft(token, " ")
	if !strings.EqualFold(scheme, "Bearer") || len(token) > maxTokenBytes || !bearerTokenPattern.MatchString(token) {
		return Principal{}, false
	}
	digest := sha256.Sum256([]byte(token))
	match := -1
	for i, credential := range a.credentials {
		equal := subtle.ConstantTimeCompare(digest[:], credential.digest[:])
		match = subtle.ConstantTimeSelect(equal, i, match)
	}
	if match == -1 {
		return Principal{}, false
	}
	return a.credentials[match].principal, true
}
