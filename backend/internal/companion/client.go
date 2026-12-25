package companion

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

type Client struct {
	base  string
	token string
	http  *http.Client
}

var (
	errRequest = errors.New("request to Alertmanager failed")
	errToken   = errors.New("invalid Alertmanager bearer token file")
	tokenRE    = regexp.MustCompile(`^[a-zA-Z0-9._~+/-]+=*$`)
)

func NewClient(baseURL, tokenFile string) (*Client, error) {
	u, err := url.Parse(baseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.User != nil || strings.ContainsAny(baseURL, "?#") {
		return nil, errors.New("invalid Alertmanager URL")
	}
	c := &Client{
		base: strings.TrimRight(u.String(), "/") + "/api/v2/",
		http: &http.Client{
			Timeout: 15 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
	if tokenFile != "" {
		info, err := os.Stat(tokenFile)
		if err != nil || !info.Mode().IsRegular() {
			return nil, errToken
		}
		f, err := os.Open(tokenFile)
		if err != nil {
			return nil, errToken
		}
		defer func() { _ = f.Close() }()
		data, err := io.ReadAll(io.LimitReader(f, 4099))
		if token, ok := bytes.CutSuffix(data, []byte("\n")); ok {
			data = bytes.TrimSuffix(token, []byte("\r"))
		}
		if err != nil || len(data) > 4096 || !tokenRE.Match(data) {
			return nil, errToken
		}
		c.token = string(data)
	}
	return c, nil
}

func (c *Client) request(ctx context.Context, method, path string, body []byte) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, bytes.NewReader(body))
	if err != nil {
		return nil, errRequest
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, errRequest
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Range") != "" || resp.ContentLength > maxPayload {
		return nil, errRequest
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxPayload+1))
	if err != nil || len(data) > maxPayload {
		return nil, errRequest
	}
	return data, nil
}

func (c *Client) Snapshot(ctx context.Context, at time.Time) (Batch, error) {
	data, err := c.request(ctx, http.MethodGet, "alerts?active=true&silenced=true&inhibited=true&unprocessed=true", nil)
	if err != nil {
		return Batch{}, err
	}
	b, err := decodeAlerts(data, at)
	if err != nil {
		return Batch{}, err
	}
	data, err = c.request(ctx, http.MethodGet, "silences", nil)
	if err != nil {
		return Batch{}, err
	}
	b.Silences, err = decodeSilences(data)
	if err != nil {
		return Batch{}, err
	}
	return b, nil
}
