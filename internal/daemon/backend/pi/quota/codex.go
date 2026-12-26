package quota

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	shared "github.com/yaocccc/mogu/internal/daemon/quota"
)

const (
	codexUsageURL   = "https://chatgpt.com/backend-api/wham/usage"
	codexCacheTTL   = 24 * time.Hour
	codexCacheLimit = 4096
)

var (
	errCodexClosed  = errors.New("Codex quota client closed")
	errCodexPayload = errors.New("Codex quota response invalid")
)

// CodexIdentity must use the selected model's effective BaseURL from pi,
// including any model-level override; passing a provider default would bypass
// that gate.
type CodexIdentity struct{ Provider, BaseURL string }

type CodexSnapshot struct {
	LoggedIn         bool
	RemainingPercent *float64
	ResetAt          time.Time
	Credits          *float64
	UnlimitedCredits bool
	FetchedAt        time.Time
}

// CodexClient reads the current official Codex OAuth account quota. It does
// not poll or refresh OAuth tokens. FetchContext cancels an older request;
// Close cancels outstanding requests and waits until their resources are closed.
// The agent directory is read only, and credentials never leave the fixed origin.
type CodexClient struct {
	Client
}

// NewCodex reads logins from agentDir and keeps its 24h fallback cache under
// cacheDir/quota-v1. An empty cacheDir disables the disk cache.
func NewCodex(agentDir, cacheDir string) *CodexClient {
	return &CodexClient{Client: New(agentDir, cacheDir)}
}

func officialCodexOrigin(value string) bool {
	u, err := url.Parse(value)
	return err == nil && u.Opaque == "" && u.User == nil && strings.EqualFold(u.Scheme, "https") && strings.EqualFold(u.Hostname(), "chatgpt.com") && (u.Port() == "" || u.Port() == "443")
}

// readConfig follows links for Pi settings and models only, never credentials.
func (c *CodexClient) readConfig(name string) (map[string]json.RawMessage, error) {
	path, err := filepath.EvalSymlinks(filepath.Join(c.AgentDir, name))
	if errors.Is(err, os.ErrNotExist) {
		return map[string]json.RawMessage{}, nil
	}
	if err != nil {
		return nil, ErrConfig
	}
	return ReadObject(path)
}

func (c *CodexClient) configured(id CodexIdentity) (bool, error) {
	if id.Provider != "openai-codex" || !officialCodexOrigin(id.BaseURL) {
		return false, nil
	}
	if strings.TrimSpace(c.AgentDir) == "" {
		return false, ErrConfig
	}
	models, err := c.readConfig("models.json")
	if err != nil {
		return false, ErrConfig
	}
	var providers map[string]struct {
		BaseURL string `json:"baseUrl"`
	}
	if raw := models["providers"]; len(raw) > 0 && json.Unmarshal(raw, &providers) != nil {
		return false, ErrConfig
	}
	if base := providers["openai-codex"].BaseURL; base != "" && !officialCodexOrigin(base) {
		return false, nil
	}
	settings, err := c.readConfig("settings.json")
	if err != nil {
		return false, ErrConfig
	}
	return UsageEnabled(settings["usageDisplay"]), nil
}

func (c *CodexClient) credentials(now time.Time) (OAuthRecord, bool, error) {
	return c.ReadOAuth("openai-codex", now)
}

func (c *CodexClient) FetchContext(parent context.Context, identity CodexIdentity) (snapshot CodexSnapshot, err error) {
	if err := parent.Err(); err != nil {
		return snapshot, err
	}
	fetch := c.Requests.Begin(parent, c.Timeout)
	if fetch == nil {
		return snapshot, errCodexClosed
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
	data, e := c.FetchJSON(ctx, codexUsageURL, headers)
	if e != nil {
		if errors.Is(e, ErrUnauthorized) {
			fetch.UpdateCache(path, nil)
		}
		return snapshot, e
	}
	decoded, e := decodeCodex(data, now)
	if e != nil {
		return snapshot, e
	}
	decoded.LoggedIn = true
	if codexCacheFresh(decoded, c.Now()) {
		fetch.UpdateCache(path, decoded)
	} else {
		fetch.UpdateCache(path, nil)
	}
	return decoded, nil
}

func (c *CodexClient) quotaCachePath(record OAuthRecord) string {
	// Prefer the stable account across OAuth refreshes. When no account ID is
	// available, fail closed across token changes. Only the digest is persisted.
	scope := "account\x00" + record.AccountID
	if strings.TrimSpace(record.AccountID) == "" {
		scope = "access\x00" + record.Access
	}
	return shared.CachePath(c.CacheDir, "quota-v1", c.AgentDir, scope)
}

func codexCacheFresh(s CodexSnapshot, now time.Time) bool {
	if !s.LoggedIn || s.FetchedAt.IsZero() || s.FetchedAt.After(now) || now.Sub(s.FetchedAt) >= codexCacheTTL {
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
func (c *CodexClient) StartupIdentity(provider, model string) (CodexIdentity, bool, error) {
	if provider != "" && provider != "openai-codex" {
		return CodexIdentity{}, false, nil
	}
	id := CodexIdentity{Provider: "openai-codex", BaseURL: "https://chatgpt.com/backend-api"}
	obj, err := c.readConfig("models.json")
	if err != nil {
		return CodexIdentity{}, false, err
	}
	type endpoint struct{ ID, BaseURL string }
	var providers map[string]struct {
		BaseURL        string
		Models         []endpoint
		ModelOverrides map[string]endpoint
	}
	if raw := obj["providers"]; len(raw) > 0 && json.Unmarshal(raw, &providers) != nil {
		return CodexIdentity{}, false, ErrConfig
	}
	p := providers[id.Provider]
	if p.BaseURL != "" {
		id.BaseURL = p.BaseURL
	}
	if !officialCodexOrigin(id.BaseURL) {
		return CodexIdentity{}, false, nil
	}
	apply := func(name, base string) bool {
		if base == "" || (model != "" && name != model) {
			return true
		}
		if !officialCodexOrigin(base) {
			return false
		}
		if model != "" {
			id.BaseURL = base
		}
		return true
	}
	for _, m := range p.Models {
		if !apply(m.ID, m.BaseURL) {
			return CodexIdentity{}, false, nil
		}
	}
	for name, m := range p.ModelOverrides {
		if !apply(name, m.BaseURL) {
			return CodexIdentity{}, false, nil
		}
	}
	return id, true, nil
}

// LoadCached reads only a local snapshot for the current eligible OAuth login.
// A cache miss is silent; the returned snapshot still reports login status.
func (c *CodexClient) LoadCached(identity CodexIdentity) (CodexSnapshot, bool) {
	if ok, err := c.configured(identity); !ok || err != nil {
		return CodexSnapshot{}, false
	}
	now := c.Now()
	record, loggedIn, err := c.credentials(now)
	empty := CodexSnapshot{LoggedIn: loggedIn}
	if !loggedIn || err != nil {
		return empty, false
	}
	var s CodexSnapshot
	if !shared.Load(c.quotaCachePath(record), codexCacheLimit, &s) || !codexCacheFresh(s, now) {
		return empty, false
	}
	return s, true
}

func jsonObject(raw json.RawMessage) map[string]json.RawMessage {
	var value map[string]json.RawMessage
	if json.Unmarshal(raw, &value) != nil {
		return nil
	}
	return value
}

func jsonTrue(raw json.RawMessage) bool {
	var value bool
	return json.Unmarshal(raw, &value) == nil && value
}

func decodeCodex(data []byte, now time.Time) (CodexSnapshot, error) {
	snapshot := CodexSnapshot{FetchedAt: now}
	root := jsonObject(data)
	if root == nil {
		return CodexSnapshot{}, errCodexPayload
	}
	// A missing display flag matches the existing pi extension's default. An
	// explicit false opt-out never becomes a numeric quota or credit estimate.
	if !UsageEnabled(root["usageDisplay"]) {
		return snapshot, nil
	}
	limits := jsonObject(root["rate_limit"])
	if UsageEnabled(limits["usageDisplay"]) {
		for _, key := range []string{"secondary_window", "primary_window"} {
			window := jsonObject(limits[key])
			if window == nil || !UsageEnabled(window["usageDisplay"]) {
				continue
			}
			seconds, ok := Number(window["limit_window_seconds"])
			if !ok || seconds != 604800 {
				continue
			}
			used, ok := Number(window["used_percent"])
			if !ok {
				continue
			}
			reset, ok := Number(window["reset_at"])
			if !ok || reset <= 0 || reset > 253402300799 {
				continue
			}
			remaining := 100 - math.Min(100, math.Max(0, used))
			snapshot.RemainingPercent = &remaining
			snapshot.ResetAt = time.Unix(int64(reset), 0)
			break
		}
	}
	if credits := jsonObject(root["credits"]); credits != nil && UsageEnabled(credits["usageDisplay"]) {
		if jsonTrue(credits["unlimited"]) {
			snapshot.UnlimitedCredits = true
		} else if balance, ok := Number(credits["balance"]); ok && balance >= 0 {
			// has_credits=false may accompany a zero balance; contradictory positive
			// balances are unknown rather than fabricated as either positive or zero.
			if raw, exists := credits["has_credits"]; !exists || jsonTrue(raw) || balance == 0 {
				snapshot.Credits = &balance
			}
		}
	}
	return snapshot, nil
}
