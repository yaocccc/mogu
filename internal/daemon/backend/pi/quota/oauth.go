// Package quota shares read-only OAuth credential, settings, and HTTP fetch
// plumbing across Pi's quota providers.
package quota

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	shared "github.com/yaocccc/mogu/internal/daemon/quota"
	"github.com/yaocccc/mogu/internal/statefile"
)

const MaxBody = 1 << 20

var (
	ErrConfig       = errors.New("quota configuration unavailable")
	ErrCredentials  = errors.New("OAuth credentials unavailable")
	ErrExpired      = errors.New("OAuth credentials expired")
	ErrRequest      = errors.New("quota request failed")
	ErrUnauthorized = errors.New("quota authorization failed")
	ErrTooLarge     = errors.New("quota response too large")
)

// Client owns the shared HTTP client, cancellation group, and cache roots for
// one quota provider.
type Client struct {
	AgentDir string
	CacheDir string // private quota cache root; empty disables the disk cache
	HTTP     *http.Client
	Now      func() time.Time
	Timeout  time.Duration
	Requests shared.Requests
}

func New(agentDir, cacheDir string) Client {
	return Client{
		AgentDir: agentDir,
		CacheDir: cacheDir,
		Now:      time.Now,
		Timeout:  shared.QueryTimeout,
		HTTP:     shared.NewHTTPClient(),
	}
}

func (c *Client) Close() {
	c.Requests.Close()
	c.HTTP.CloseIdleConnections()
}

// SetTransport replaces the HTTP transport; Mogu uses it only to keep tests
// off the network. Redirects stay disabled and the endpoint stays fixed.
func (c *Client) SetTransport(rt http.RoundTripper) { c.HTTP.Transport = rt }

// ReadObject reads a JSON object file bounded by MaxBody, discarding low-level
// filesystem/JSON details that could expose paths or credentials. A missing
// optional file returns an empty map.
func ReadObject(path string) (map[string]json.RawMessage, error) {
	var value map[string]json.RawMessage
	err := statefile.ReadJSON(path, MaxBody, nil, &value)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]json.RawMessage{}, nil
	}
	if err != nil || value == nil {
		return nil, ErrConfig
	}
	return value, nil
}

// UsageEnabled reports whether usageDisplay.show is absent or explicitly true.
func UsageEnabled(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return true
	}
	var display map[string]json.RawMessage
	if json.Unmarshal(raw, &display) != nil || display == nil {
		return false
	}
	show, present := display["show"]
	if !present {
		return true
	}
	var value bool
	return json.Unmarshal(show, &value) == nil && value
}

// SettingsEnabled checks agentDir/settings.json for usageDisplay opt-out.
func (c *Client) SettingsEnabled() (bool, error) {
	if strings.TrimSpace(c.AgentDir) == "" {
		return false, ErrConfig
	}
	settings, err := ReadObject(filepath.Join(c.AgentDir, "settings.json"))
	if err != nil {
		return false, ErrConfig
	}
	return UsageEnabled(settings["usageDisplay"]), nil
}

type OAuthRecord struct {
	Type      string          `json:"type"`
	Access    string          `json:"access"`
	AccountID string          `json:"accountId"`
	Expires   json.RawMessage `json:"expires"`
}

// Number parses a finite JSON number or numeric string.
func Number(raw json.RawMessage) (float64, bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return 0, false
	}
	var text string
	if raw[0] == '"' {
		if json.Unmarshal(raw, &text) != nil {
			return 0, false
		}
		text = strings.TrimSpace(text)
	} else {
		text = string(raw)
	}
	value, err := strconv.ParseFloat(text, 64)
	return value, err == nil && !math.IsNaN(value) && !math.IsInf(value, 0)
}

// ReadOAuth loads a provider's OAuth record from auth.json. When an OAuth
// record is present but malformed or expired, loggedIn is still true so
// callers preserve login status on error.
func (c *Client) ReadOAuth(provider string, now time.Time) (OAuthRecord, bool, error) {
	auth, err := ReadObject(filepath.Join(c.AgentDir, "auth.json"))
	if err != nil {
		return OAuthRecord{}, false, ErrCredentials
	}
	if len(auth[provider]) == 0 {
		return OAuthRecord{}, false, nil
	}
	var record OAuthRecord
	if json.Unmarshal(auth[provider], &record) != nil {
		return OAuthRecord{}, false, ErrCredentials
	}
	if record.Type != "oauth" || strings.TrimSpace(record.Access) == "" {
		return OAuthRecord{}, false, nil
	}
	if strings.ContainsAny(record.Access, "\r\n") || strings.ContainsAny(record.AccountID, "\r\n") {
		return record, true, ErrCredentials
	}
	if len(record.Expires) > 0 && string(record.Expires) != "null" {
		expiry, valid := Number(record.Expires)
		if !valid {
			return record, true, ErrCredentials
		}
		if expiry <= float64(now.UnixMilli()) {
			return record, true, ErrExpired
		}
	}
	return record, true, nil
}

// FetchJSON performs a bounded GET request with explicit headers, mapping
// auth failures (401/403) to ErrUnauthorized and oversized bodies to ErrTooLarge.
func (c *Client) FetchJSON(ctx context.Context, rawURL string, headers map[string]string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, ErrRequest
	}
	req.Header.Set("Accept", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := c.HTTP.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, ErrRequest
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
		return nil, ErrUnauthorized
	}
	if res.StatusCode != http.StatusOK {
		return nil, ErrRequest
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, MaxBody+1))
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, ErrRequest
	}
	if len(data) > MaxBody {
		return nil, ErrTooLarge
	}
	return data, nil
}
