package codex

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/quota"
)

const usageURL = "https://chatgpt.com/backend-api/wham/usage"
const responseLimit = 1 << 20

var (
	errClosed       = errors.New("Codex quota client closed")
	errConfig       = errors.New("Codex quota configuration unavailable")
	errCredentials  = errors.New("Codex OAuth credentials unavailable")
	errExpired      = errors.New("Codex OAuth credentials expired; pi must refresh them")
	errRequest      = errors.New("Codex quota request failed")
	errUnauthorized = errors.New("Codex quota authorization failed")
	errPayload      = errors.New("Codex quota response invalid")
	errTooLarge     = errors.New("Codex quota response too large")
)

// Client does not poll or refresh OAuth tokens. Fetch cancels an older Fetch;
// Close cancels outstanding requests and waits until their resources are closed.
// The agent directory is read only, and credentials never leave the fixed origin.
type Client struct {
	agentDir string
	cacheDir string // private quota cache root; empty disables the disk cache
	http     *http.Client
	now      func() time.Time
	timeout  time.Duration
	requests quota.Requests
}

// New reads logins from agentDir and keeps its 24h fallback cache under
// cacheDir/quota-v1. An empty cacheDir disables the disk cache.
func New(agentDir, cacheDir string) *Client {
	return &Client{agentDir: agentDir, cacheDir: cacheDir, now: time.Now, timeout: quota.QueryTimeout, http: quota.NewHTTPClient()}
}
func (c *Client) Cancel() { c.requests.Cancel() }
func (c *Client) Close() {
	c.requests.Close()
	c.http.CloseIdleConnections()
}

func officialOrigin(value string) bool {
	u, err := url.Parse(value)
	return err == nil && u.Opaque == "" && u.User == nil && strings.EqualFold(u.Scheme, "https") && strings.EqualFold(u.Hostname(), "chatgpt.com") && (u.Port() == "" || u.Port() == "443")
}

// readObject intentionally discards filesystem/JSON errors that can expose paths
// or secret input. Missing optional files are represented by an empty object.
func readObject(path string) (map[string]json.RawMessage, error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]json.RawMessage{}, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > responseLimit {
		return nil, errConfig
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, errConfig
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, responseLimit+1))
	if err != nil || len(data) > responseLimit {
		return nil, errConfig
	}
	var value map[string]json.RawMessage
	if json.Unmarshal(data, &value) != nil || value == nil {
		return nil, errConfig
	}
	return value, nil
}
func enabled(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return true
	}
	var display map[string]json.RawMessage
	if json.Unmarshal(raw, &display) != nil || display == nil {
		return false
	}
	show, present := display["show"]
	return !present || trueValue(show)
}
func (c *Client) configured(id Identity) (bool, error) {
	if id.Provider != "openai-codex" || !officialOrigin(id.BaseURL) {
		return false, nil
	}
	if strings.TrimSpace(c.agentDir) == "" {
		return false, errConfig
	}
	models, err := readObject(filepath.Join(c.agentDir, "models.json"))
	if err != nil {
		return false, errConfig
	}
	var providers map[string]struct {
		BaseURL string `json:"baseUrl"`
	}
	if raw := models["providers"]; len(raw) > 0 && json.Unmarshal(raw, &providers) != nil {
		return false, errConfig
	}
	if base := providers["openai-codex"].BaseURL; base != "" && !officialOrigin(base) {
		return false, nil
	}
	settings, err := readObject(filepath.Join(c.agentDir, "settings.json"))
	if err != nil {
		return false, errConfig
	}
	return enabled(settings["usageDisplay"]), nil
}

type oauthRecord struct {
	Type      string          `json:"type"`
	Access    string          `json:"access"`
	AccountID string          `json:"accountId"`
	Expires   json.RawMessage `json:"expires"`
}

// credentials returns loggedIn for a record with OAuth credentials even if
// validation fails, preserving the live quota API's error projection.
func (c *Client) credentials(now time.Time) (oauthRecord, bool, error) {
	auth, err := readObject(filepath.Join(c.agentDir, "auth.json"))
	if err != nil {
		return oauthRecord{}, false, errCredentials
	}
	if len(auth["openai-codex"]) == 0 {
		return oauthRecord{}, false, nil
	}
	var record oauthRecord
	if json.Unmarshal(auth["openai-codex"], &record) != nil {
		return oauthRecord{}, false, errCredentials
	}
	if record.Type != "oauth" || strings.TrimSpace(record.Access) == "" {
		return oauthRecord{}, false, nil
	}
	if strings.ContainsAny(record.Access, "\r\n") || strings.ContainsAny(record.AccountID, "\r\n") {
		return record, true, errCredentials
	}
	if len(record.Expires) > 0 && string(record.Expires) != "null" {
		expiry, valid := number(record.Expires)
		if !valid {
			return record, true, errCredentials
		}
		if expiry <= float64(now.UnixMilli()) {
			return record, true, errExpired
		}
	}
	return record, true, nil
}

func (c *Client) Fetch(identity Identity) (Snapshot, error) {
	return c.FetchContext(context.Background(), identity)
}

func (c *Client) FetchContext(parent context.Context, identity Identity) (snapshot Snapshot, err error) {
	if err := parent.Err(); err != nil {
		return snapshot, err
	}
	fetch := c.requests.Begin(parent, c.timeout)
	if fetch == nil {
		return snapshot, errClosed
	}
	defer fetch.Finish()
	ctx := fetch.Context
	eligible, e := c.configured(identity)
	if e != nil || !eligible {
		return snapshot, e
	}
	now := c.now()
	record, loggedIn, e := c.credentials(now)
	snapshot.LoggedIn = loggedIn
	if !loggedIn {
		return snapshot, e
	}
	path := c.quotaCachePath(record)
	if e != nil {
		fetch.UpdateCache(path, nil)
		return snapshot, e
	}
	if ctx.Err() != nil {
		return snapshot, ctx.Err()
	}
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, usageURL, nil)
	if e != nil {
		return snapshot, errRequest
	}
	req.Header.Set("Authorization", "Bearer "+record.Access)
	req.Header.Set("Accept", "application/json")
	if record.AccountID != "" {
		req.Header.Set("ChatGPT-Account-Id", record.AccountID)
	}
	response, e := c.http.Do(req)
	if e != nil {
		if ctx.Err() != nil {
			return snapshot, ctx.Err()
		}
		return snapshot, errRequest
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden {
		fetch.UpdateCache(path, nil)
		return snapshot, errUnauthorized
	}
	if response.StatusCode != http.StatusOK {
		return snapshot, errRequest
	}
	data, e := io.ReadAll(io.LimitReader(response.Body, responseLimit+1))
	if ctx.Err() != nil {
		return snapshot, ctx.Err()
	}
	if e != nil {
		return snapshot, errRequest
	}
	if len(data) > responseLimit {
		return snapshot, errTooLarge
	}
	decoded, e := decode(data, now)
	if e != nil {
		return snapshot, e
	}
	decoded.LoggedIn = true
	if cacheFresh(decoded, c.now()) {
		fetch.UpdateCache(path, decoded)
	} else {
		fetch.UpdateCache(path, nil)
	}
	return decoded, nil
}
