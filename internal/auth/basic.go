package auth

import (
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v4"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/sys/unix"
)

const (
	maxUsersBytes    = 64 << 10
	maxBasicUsers    = 128
	maxBasicChecks   = 2
	maxBcryptCost    = 14
	maxBasicPassword = 72
)

var (
	basicUsername = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)
	// The last salt and checksum characters must have zero padding bits.
	basicHash = regexp.MustCompile(`^\$2[aby]\$[0-9]{2}\$[./A-Za-z0-9]{21}[.Oeu][./A-Za-z0-9]{30}[.CGKOSWaeimquy26]$`)
)

type Basic struct {
	users map[string][]byte
}

func LoadBasic(path string) (*Basic, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, errors.New("cannot open users_file")
	}
	file := os.NewFile(uintptr(fd), path)
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("users_file must be a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(file, maxUsersBytes+1))
	if err != nil || len(data) > maxUsersBytes {
		return nil, errors.New("users_file must be readable and at most 64 KiB")
	}

	var doc yaml.Node
	if err := yaml.Load(data, &doc); err != nil || len(doc.Content) != 1 {
		return nil, errors.New("users_file must contain one YAML document")
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode || root.ShortTag() != "!!map" || root.Anchor != "" ||
		len(root.Content) == 0 || len(root.Content) > 2*maxBasicUsers {
		return nil, errors.New("users_file must map 1–128 usernames to bcrypt hashes")
	}
	users := make(map[string][]byte, len(root.Content)/2)
	for i := 0; i < len(root.Content); i += 2 {
		key, value := root.Content[i], root.Content[i+1]
		if key.Kind != yaml.ScalarNode || key.ShortTag() != "!!str" || key.Anchor != "" || !basicUsername.MatchString(key.Value) {
			return nil, errors.New("invalid username in users_file")
		}
		if _, exists := users[key.Value]; exists {
			return nil, errors.New("duplicate username in users_file")
		}
		if value.Kind != yaml.ScalarNode || value.ShortTag() != "!!str" || value.Anchor != "" || !basicHash.MatchString(value.Value) {
			return nil, errors.New("invalid bcrypt hash in users_file")
		}
		hash := []byte(value.Value)
		if cost, err := bcrypt.Cost(hash); err != nil || cost > maxBcryptCost {
			return nil, errors.New("bcrypt cost in users_file must be between 4 and 14")
		}
		users[key.Value] = hash
	}
	return &Basic{users: users}, nil
}

func (b *Basic) Authenticate(r *http.Request) (Principal, bool) {
	if b == nil || r == nil {
		return Principal{}, false
	}
	values := r.Header.Values("Authorization")
	maxHeader := len("Basic ") + base64.StdEncoding.EncodedLen(64+1+maxBasicPassword)
	if len(values) != 1 || len(values[0]) > maxHeader || strings.ContainsAny(values[0], "\r\n") {
		return Principal{}, false
	}
	username, password, ok := r.BasicAuth()
	if !ok || len(password) == 0 || len(password) > maxBasicPassword {
		return Principal{}, false
	}
	for i := range len(password) {
		if password[i] < 0x20 || password[i] == 0x7f {
			return Principal{}, false
		}
	}
	hash, exists := b.users[username]
	if !exists {
		return Principal{}, false
	}
	if bcrypt.CompareHashAndPassword(hash, []byte(password)) != nil {
		return Principal{}, false
	}
	return Principal{Subject: username, SourceID: username}, true
}
