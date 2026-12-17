package claude

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/quota"
	"github.com/yaocccc/mogu/internal/statefile"
)

const usageURL = "https://api.anthropic.com/api/oauth/usage"
const maxBody = 1 << 20
const cacheLimit = 16 << 10

var errUnavailable = errors.New("Claude quota unavailable")

type Client struct {
	agentDir string
	cacheDir string // private quota cache root; empty disables the disk cache
	http     *http.Client
	requests quota.Requests
}

// New reads logins from agentDir and keeps its 24h fallback cache under
// cacheDir/claude-quota-v1. An empty cacheDir disables the disk cache.
func New(agentDir, cacheDir string) *Client {
	return &Client{agentDir: agentDir, cacheDir: cacheDir, http: quota.NewHTTPClient()}
}
func (c *Client) Close() {
	c.requests.Close()
	c.http.CloseIdleConnections()
}

type login struct {
	Type, Access string
	Expires      json.RawMessage
}

func (c *Client) credentials() (login, bool, error) {
	if c.agentDir == "" {
		return login{}, false, errUnavailable
	}
	var settings struct{ UsageDisplay *struct{ Show *bool } }
	if err := statefile.ReadJSON(filepath.Join(c.agentDir, "settings.json"), maxBody, nil, &settings); err != nil && !errors.Is(err, os.ErrNotExist) {
		return login{}, false, errUnavailable
	}
	if d := settings.UsageDisplay; d != nil && d.Show != nil && !*d.Show {
		return login{}, false, nil
	}
	var a struct{ Anthropic login }
	if err := statefile.ReadJSON(filepath.Join(c.agentDir, "auth.json"), maxBody, nil, &a); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return login{}, false, nil
		}
		// An unreadable or malformed auth file is a read failure, not a logout.
		return login{}, false, errUnavailable
	}
	r := a.Anthropic
	if r.Type != "oauth" || strings.TrimSpace(r.Access) == "" {
		return login{}, false, nil
	}
	if strings.ContainsAny(r.Access, "\r\n") {
		return r, true, errUnavailable
	}
	if len(r.Expires) > 0 && string(r.Expires) != "null" {
		var expiry int64
		if json.Unmarshal(r.Expires, &expiry) != nil || expiry <= time.Now().UnixMilli() {
			return r, true, errUnavailable
		}
	}
	return r, true, nil
}
func (c *Client) cachePath(r login) string {
	return quota.CachePath(c.cacheDir, "claude-quota-v1", c.agentDir, r.Access)
}
func fresh(s Snapshot, now time.Time) bool {
	if !s.LoggedIn || s.FetchedAt.After(now) || now.Sub(s.FetchedAt) >= 24*time.Hour || len(s.Models) > 4 {
		return false
	}
	invalid := func(w Window) bool {
		if value := w.RemainingPercent; value != nil {
			return *value < 0 || *value > 100 || !w.ResetAt.After(now)
		}
		return !w.ResetAt.IsZero() && !w.ResetAt.After(now)
	}
	return !invalid(s.Weekly) && !slices.ContainsFunc(s.Models, invalid)
}

// LoadCached returns the current login's fresh cached snapshot and true, or
// an empty snapshot reporting only login status and false on a miss.
func (c *Client) LoadCached() (Snapshot, bool) {
	r, in, err := c.credentials()
	empty := Snapshot{LoggedIn: in}
	if !in || err != nil {
		return empty, false
	}
	path := c.cachePath(r)
	var s Snapshot
	if quota.Load(path, cacheLimit, &s) && fresh(s, time.Now()) {
		return s, true
	}
	return empty, false
}

// Fetch uses only the fixed endpoint, and never exposes raw HTTP/JSON errors
// (which may contain credentials).
func (c *Client) Fetch() (Snapshot, error) {
	return c.FetchContext(context.Background())
}

func (c *Client) FetchContext(parent context.Context) (Snapshot, error) {
	if err := parent.Err(); err != nil {
		return Snapshot{}, err
	}
	fetch := c.requests.Begin(parent, quota.QueryTimeout)
	if fetch == nil {
		return Snapshot{}, errUnavailable
	}
	defer fetch.Finish()
	ctx := fetch.Context
	r, in, err := c.credentials()
	empty := Snapshot{LoggedIn: in}
	if !in || err != nil {
		return empty, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, usageURL, nil)
	if err != nil {
		return empty, errUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+r.Access)
	req.Header.Set("anthropic-beta", "oauth-2025-04-20")
	req.Header.Set("Accept", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		return empty, errUnavailable
	}
	defer res.Body.Close()
	path := c.cachePath(r)
	if res.StatusCode != http.StatusOK {
		if res.StatusCode == 401 || res.StatusCode == 403 {
			fetch.UpdateCache(path, nil)
		}
		return empty, errUnavailable
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	if err != nil || len(body) > maxBody {
		return empty, errUnavailable
	}
	s, err := decode(body, time.Now())
	if err != nil {
		return empty, err
	}
	if !fetch.UpdateCache(path, s) {
		return empty, errUnavailable
	}
	return s, nil
}
