package httpapi

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/config"
)

func listenerIdentity(t *testing.T) config.TLS {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
	}
	cert, err := x509.CreateCertificate(rand.Reader, template, template, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	private, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write := func(name, kind string, data []byte) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: data}), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	return config.TLS{CertFile: write("cert.pem", "CERTIFICATE", cert), KeyFile: write("key.pem", "PRIVATE KEY", private)}
}

func TestPublicTLS(t *testing.T) {
	server, trusted, other := listenerIdentity(t), listenerIdentity(t), listenerIdentity(t)
	for _, invalid := range []config.TLS{
		{CertFile: server.CertFile, KeyFile: other.KeyFile},
		{CertFile: server.CertFile, KeyFile: server.KeyFile, ClientCAFile: trusted.KeyFile},
	} {
		if _, err := invalid.Load(); err == nil {
			t.Fatal("accepted invalid TLS material")
		}
	}
	for _, tc := range []struct {
		name   string
		ca     string
		client *config.TLS
		allow  bool
	}{
		{"HTTPS", "", nil, true},
		{"trusted", trusted.CertFile, &trusted, true},
		{"missing", trusted.CertFile, nil, false},
		{"untrusted", trusted.CertFile, &other, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server.ClientCAFile = tc.ca
			publicTLS, err := server.Load()
			if err != nil {
				t.Fatal(err)
			}
			roots := x509.NewCertPool()
			roots.AddCert(publicTLS.Certificates[0].Leaf)
			clientTLS := &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
			if tc.client != nil {
				pair, err := tc.client.Load()
				if err != nil {
					t.Fatal(err)
				}
				clientTLS.Certificates = pair.Certificates
			}
			var listeners []net.Listener
			for range 2 {
				l, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				listeners = append(listeners, l)
			}
			ctx, cancel := context.WithCancel(t.Context())
			h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
			done := make(chan error, 1)
			go func() {
				done <- serveListeners(ctx, "test", h, h, listeners, Adapters{RoutePrefix: "/alerts"}, publicTLS)
			}()
			defer func() {
				cancel()
				if err := <-done; err != nil {
					t.Error(err)
				}
			}()
			client := http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{TLSClientConfig: clientTLS}}
			defer client.CloseIdleConnections()
			for i, url := range []string{"https://" + listeners[0].Addr().String() + "/alerts/", "http://" + listeners[1].Addr().String() + "/"} {
				resp, err := client.Get(url)
				if err != nil {
					if i != 0 || tc.allow {
						t.Error(err)
					}
					continue
				}
				_ = resp.Body.Close()
				if (i == 0 && !tc.allow) || resp.StatusCode != http.StatusNoContent {
					t.Errorf("%s: unexpected %s", url, resp.Status)
				}
			}
		})
	}
}
