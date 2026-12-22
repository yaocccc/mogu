package codex

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"time"

	piquota "github.com/yaocccc/mogu/internal/daemon/backend/pi/quota"
	"github.com/yaocccc/mogu/internal/daemon/quota"
)

const quotaCacheTTL = 24 * time.Hour
const quotaCacheLimit = 4096

func (c *Client) quotaCachePath(record piquota.OAuthRecord) string {
	// Prefer the stable account across OAuth refreshes. When no account ID is
	// available, fail closed across token changes. Only the digest is persisted.
	scope := "account\x00" + record.AccountID
	if strings.TrimSpace(record.AccountID) == "" {
		scope = "access\x00" + record.Access
	}
	return quota.CachePath(c.CacheDir, "quota-v1", c.AgentDir, scope)
}

func cacheFresh(s Snapshot, now time.Time) bool {
	if !s.LoggedIn || s.FetchedAt.IsZero() || s.FetchedAt.After(now) || now.Sub(s.FetchedAt) >= quotaCacheTTL {
		return false
	}
	if s.RemainingPercent != nil {
		if *s.RemainingPercent < 0 || *s.RemainingPercent > 100 || !s.ResetAt.After(now) {
			return false
		}
	} else if !s.ResetAt.IsZero() {
		return false
	}
	if s.Credits != nil && (*s.Credits < 0 || s.UnlimitedCredits) {
		return false
	}
	return s.RemainingPercent != nil || s.Credits != nil || s.UnlimitedCredits
}

// StartupIdentity resolves the effective origin without starting a backend.
// For an unknown model, refuse if any possible Codex override is unofficial.
// A refusal is (false, nil); an unreadable or malformed models.json is an
// error, so callers can tell a read failure from an explicit opt-out.
func (c *Client) StartupIdentity(provider, model string) (Identity, bool, error) {
	if provider != "" && provider != "openai-codex" {
		return Identity{}, false, nil
	}
	id := Identity{Provider: "openai-codex", BaseURL: "https://chatgpt.com/backend-api"}
	obj, err := piquota.ReadObject(filepath.Join(c.AgentDir, "models.json"))
	if err != nil {
		return Identity{}, false, err
	}
	type endpoint struct{ ID, BaseURL string }
	var providers map[string]struct {
		BaseURL        string
		Models         []endpoint
		ModelOverrides map[string]endpoint
	}
	if raw := obj["providers"]; len(raw) > 0 && json.Unmarshal(raw, &providers) != nil {
		return Identity{}, false, errConfig
	}
	p := providers[id.Provider]
	if p.BaseURL != "" {
		id.BaseURL = p.BaseURL
	}
	if !officialOrigin(id.BaseURL) {
		return Identity{}, false, nil
	}
	apply := func(name, base string) bool {
		if base == "" || (model != "" && name != model) {
			return true
		}
		if !officialOrigin(base) {
			return false
		}
		if model != "" {
			id.BaseURL = base
		}
		return true
	}
	for _, m := range p.Models {
		if !apply(m.ID, m.BaseURL) {
			return Identity{}, false, nil
		}
	}
	for name, m := range p.ModelOverrides {
		if !apply(name, m.BaseURL) {
			return Identity{}, false, nil
		}
	}
	return id, true, nil
}

// LoadCached reads only a local snapshot for the current eligible OAuth login.
// A cache miss is silent; the returned snapshot still reports login status.
func (c *Client) LoadCached(identity Identity) (Snapshot, bool) {
	if ok, err := c.configured(identity); !ok || err != nil {
		return Snapshot{}, false
	}
	now := c.Now()
	record, loggedIn, err := c.credentials(now)
	empty := Snapshot{LoggedIn: loggedIn}
	if !loggedIn || err != nil {
		return empty, false
	}
	var s Snapshot
	if !quota.Load(c.quotaCachePath(record), quotaCacheLimit, &s) || !cacheFresh(s, now) {
		return empty, false
	}
	return s, true
}
