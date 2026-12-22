package codex

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	piquota "github.com/yaocccc/mogu/internal/daemon/backend/pi/quota"
)

const usageURL = "https://chatgpt.com/backend-api/wham/usage"
const responseLimit = piquota.MaxBody

var (
	errClosed       = errors.New("Codex quota client closed")
	errConfig       = piquota.ErrConfig
	errCredentials  = piquota.ErrCredentials
	errExpired      = piquota.ErrExpired
	errRequest      = piquota.ErrRequest
	errUnauthorized = piquota.ErrUnauthorized
	errPayload      = errors.New("Codex quota response invalid")
	errTooLarge     = piquota.ErrTooLarge
)

// Client does not poll or refresh OAuth tokens. FetchContext cancels an older request;
// Close cancels outstanding requests and waits until their resources are closed.
// The agent directory is read only, and credentials never leave the fixed origin.
type Client struct {
	piquota.Client
}

// New reads logins from agentDir and keeps its 24h fallback cache under
// cacheDir/quota-v1. An empty cacheDir disables the disk cache.
func New(agentDir, cacheDir string) *Client {
	return &Client{Client: piquota.New(agentDir, cacheDir)}
}

func officialOrigin(value string) bool {
	u, err := url.Parse(value)
	return err == nil && u.Opaque == "" && u.User == nil && strings.EqualFold(u.Scheme, "https") && strings.EqualFold(u.Hostname(), "chatgpt.com") && (u.Port() == "" || u.Port() == "443")
}

// readConfig follows links for Pi settings and models only, never credentials.
func (c *Client) readConfig(name string) (map[string]json.RawMessage, error) {
	path, err := filepath.EvalSymlinks(filepath.Join(c.AgentDir, name))
	if errors.Is(err, os.ErrNotExist) {
		return map[string]json.RawMessage{}, nil
	}
	if err != nil {
		return nil, errConfig
	}
	return piquota.ReadObject(path)
}

func (c *Client) configured(id Identity) (bool, error) {
	if id.Provider != "openai-codex" || !officialOrigin(id.BaseURL) {
		return false, nil
	}
	if strings.TrimSpace(c.AgentDir) == "" {
		return false, errConfig
	}
	models, err := c.readConfig("models.json")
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
	settings, err := c.readConfig("settings.json")
	if err != nil {
		return false, errConfig
	}
	return piquota.UsageEnabled(settings["usageDisplay"]), nil
}

func (c *Client) credentials(now time.Time) (piquota.OAuthRecord, bool, error) {
	return c.ReadOAuth("openai-codex", now)
}

func (c *Client) FetchContext(parent context.Context, identity Identity) (snapshot Snapshot, err error) {
	if err := parent.Err(); err != nil {
		return snapshot, err
	}
	fetch := c.Requests.Begin(parent, c.Timeout)
	if fetch == nil {
		return snapshot, errClosed
	}
	defer fetch.Finish()
	ctx := fetch.Context
	eligible, e := c.configured(identity)
	if e != nil || !eligible {
		return snapshot, e
	}
	now := c.Now()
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
	headers := map[string]string{"Authorization": "Bearer " + record.Access}
	if record.AccountID != "" {
		headers["ChatGPT-Account-Id"] = record.AccountID
	}
	data, e := c.FetchJSON(ctx, usageURL, headers)
	if e != nil {
		if errors.Is(e, errUnauthorized) {
			fetch.UpdateCache(path, nil)
		}
		return snapshot, e
	}
	decoded, e := decode(data, now)
	if e != nil {
		return snapshot, e
	}
	decoded.LoggedIn = true
	if cacheFresh(decoded, c.Now()) {
		fetch.UpdateCache(path, decoded)
	} else {
		fetch.UpdateCache(path, nil)
	}
	return decoded, nil
}
