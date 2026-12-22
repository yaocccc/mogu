package claude

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	piquota "github.com/yaocccc/mogu/internal/daemon/backend/pi/quota"
	"github.com/yaocccc/mogu/internal/daemon/quota"
	"github.com/yaocccc/mogu/internal/statefile"
)

const usageURL = "https://api.anthropic.com/api/oauth/usage"
const cacheLimit = 16 << 10

var errUnavailable = errors.New("Claude quota unavailable")

type Client struct {
	piquota.Client
}

// New reads logins from agentDir and keeps its 24h fallback cache under
// cacheDir/claude-quota-v1. An empty cacheDir disables the disk cache.
func New(agentDir, cacheDir string) *Client {
	return &Client{Client: piquota.New(agentDir, cacheDir)}
}

func (c *Client) credentials() (piquota.OAuthRecord, bool, error) {
	if strings.TrimSpace(c.AgentDir) == "" {
		return piquota.OAuthRecord{}, false, errUnavailable
	}
	var settings struct{ UsageDisplay *struct{ Show *bool } }
	if err := statefile.ReadJSON(filepath.Join(c.AgentDir, "settings.json"), piquota.MaxBody, nil, &settings); err != nil && !errors.Is(err, os.ErrNotExist) {
		return piquota.OAuthRecord{}, false, errUnavailable
	}
	if d := settings.UsageDisplay; d != nil && d.Show != nil && !*d.Show {
		return piquota.OAuthRecord{}, false, nil
	}
	r, in, err := c.ReadOAuth("anthropic", c.Now())
	if err != nil {
		return r, in, errUnavailable
	}
	return r, in, nil
}

func (c *Client) cachePath(r piquota.OAuthRecord) string {
	return quota.CachePath(c.CacheDir, "claude-quota-v1", c.AgentDir, r.Access)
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
	var s Snapshot
	if quota.Load(c.cachePath(r), cacheLimit, &s) && fresh(s, c.Now()) {
		return s, true
	}
	return empty, false
}

// FetchContext uses only the fixed endpoint, and never exposes raw HTTP/JSON errors
// (which may contain credentials).
func (c *Client) FetchContext(parent context.Context) (Snapshot, error) {
	if err := parent.Err(); err != nil {
		return Snapshot{}, err
	}
	fetch := c.Requests.Begin(parent, c.Timeout)
	if fetch == nil {
		return Snapshot{}, errUnavailable
	}
	defer fetch.Finish()
	r, in, err := c.credentials()
	empty := Snapshot{LoggedIn: in}
	if !in || err != nil {
		return empty, err
	}
	path := c.cachePath(r)
	body, err := c.FetchJSON(fetch.Context, usageURL, map[string]string{
		"Authorization":  "Bearer " + r.Access,
		"anthropic-beta": "oauth-2025-04-20",
	})
	if err != nil {
		if errors.Is(err, piquota.ErrUnauthorized) {
			fetch.UpdateCache(path, nil)
		}
		return empty, errUnavailable
	}
	s, err := decode(body, c.Now())
	if err != nil {
		return empty, err
	}
	if !fetch.UpdateCache(path, s) {
		return empty, errUnavailable
	}
	return s, nil
}
