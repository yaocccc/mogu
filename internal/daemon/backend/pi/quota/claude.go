package quota

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	shared "github.com/yaocccc/mogu/internal/daemon/quota"
	"github.com/yaocccc/mogu/internal/statefile"
)

const (
	claudeUsageURL   = "https://api.anthropic.com/api/oauth/usage"
	claudeCacheLimit = 16 << 10
)

var errClaudeUnavailable = errors.New("Claude quota unavailable")

type ClaudeWindow struct {
	Name             string    `json:"name,omitempty"`
	RemainingPercent *float64  `json:"remainingPercent,omitempty"`
	ResetAt          time.Time `json:"resetAt"`
}

type ClaudeSnapshot struct {
	LoggedIn  bool
	FetchedAt time.Time
	Weekly    ClaudeWindow
	Models    []ClaudeWindow
}

// ClaudeClient reads the weekly limits for an Anthropic OAuth login. It never
// refreshes credentials or accepts a configurable network endpoint.
type ClaudeClient struct {
	Client
}

// NewClaude reads logins from agentDir and keeps its 24h fallback cache under
// cacheDir/claude-quota-v1. An empty cacheDir disables the disk cache.
func NewClaude(agentDir, cacheDir string) *ClaudeClient {
	return &ClaudeClient{Client: New(agentDir, cacheDir)}
}

func (c *ClaudeClient) credentials() (OAuthRecord, bool, error) {
	if strings.TrimSpace(c.AgentDir) == "" {
		return OAuthRecord{}, false, errClaudeUnavailable
	}
	var settings struct{ UsageDisplay *struct{ Show *bool } }
	if err := statefile.ReadJSON(filepath.Join(c.AgentDir, "settings.json"), MaxBody, nil, &settings); err != nil && !errors.Is(err, os.ErrNotExist) {
		return OAuthRecord{}, false, errClaudeUnavailable
	}
	if d := settings.UsageDisplay; d != nil && d.Show != nil && !*d.Show {
		return OAuthRecord{}, false, nil
	}
	r, in, err := c.ReadOAuth("anthropic", c.Now())
	if err != nil {
		return r, in, errClaudeUnavailable
	}
	return r, in, nil
}

func (c *ClaudeClient) cachePath(r OAuthRecord) string {
	return shared.CachePath(c.CacheDir, "claude-quota-v1", c.AgentDir, r.Access)
}

func claudeFresh(s ClaudeSnapshot, now time.Time) bool {
	if !s.LoggedIn || s.FetchedAt.After(now) || now.Sub(s.FetchedAt) >= 24*time.Hour || len(s.Models) > 4 {
		return false
	}
	invalid := func(w ClaudeWindow) bool {
		if value := w.RemainingPercent; value != nil {
			return *value < 0 || *value > 100 || !w.ResetAt.After(now)
		}
		return !w.ResetAt.IsZero() && !w.ResetAt.After(now)
	}
	return !invalid(s.Weekly) && !slices.ContainsFunc(s.Models, invalid)
}

// LoadCached returns the current login's fresh cached snapshot and true, or
// an empty snapshot reporting only login status and false on a miss.
func (c *ClaudeClient) LoadCached() (ClaudeSnapshot, bool) {
	r, in, err := c.credentials()
	empty := ClaudeSnapshot{LoggedIn: in}
	if !in || err != nil {
		return empty, false
	}
	var s ClaudeSnapshot
	if shared.Load(c.cachePath(r), claudeCacheLimit, &s) && claudeFresh(s, c.Now()) {
		return s, true
	}
	return empty, false
}

// FetchContext uses only the fixed endpoint, and never exposes raw HTTP/JSON errors
// (which may contain credentials).
func (c *ClaudeClient) FetchContext(parent context.Context) (ClaudeSnapshot, error) {
	if err := parent.Err(); err != nil {
		return ClaudeSnapshot{}, err
	}
	fetch := c.Requests.Begin(parent, c.Timeout)
	if fetch == nil {
		return ClaudeSnapshot{}, errClaudeUnavailable
	}
	defer fetch.Finish()
	r, in, err := c.credentials()
	empty := ClaudeSnapshot{LoggedIn: in}
	if !in || err != nil {
		return empty, err
	}
	path := c.cachePath(r)
	body, err := c.FetchJSON(fetch.Context, claudeUsageURL, map[string]string{
		"Authorization":  "Bearer " + r.Access,
		"anthropic-beta": "oauth-2025-04-20",
	})
	if err != nil {
		if errors.Is(err, ErrUnauthorized) {
			fetch.UpdateCache(path, nil)
		}
		return empty, errClaudeUnavailable
	}
	s, err := decodeClaude(body, c.Now())
	if err != nil {
		return empty, err
	}
	if !fetch.UpdateCache(path, s) {
		return empty, errClaudeUnavailable
	}
	return s, nil
}

func claudeWindow(name string, precise, rounded json.RawMessage, reset string) ClaudeWindow {
	w := ClaudeWindow{Name: name}
	w.ResetAt, _ = time.Parse(time.RFC3339Nano, reset)
	if len(precise) == 0 || string(precise) == "null" {
		precise = rounded
	}
	var used *float64
	if json.Unmarshal(precise, &used) == nil && used != nil && !math.IsInf(*used, 0) && !math.IsNaN(*used) {
		remaining := max(0., min(100., 100-*used))
		w.RemainingPercent = &remaining
	}
	return w
}

func decodeClaude(data []byte, now time.Time) (ClaudeSnapshot, error) {
	var v *struct {
		SevenDay *struct {
			Used    json.RawMessage `json:"utilization"`
			Precise json.RawMessage `json:"utilization_precise"`
			Reset   string          `json:"resets_at"`
		} `json:"seven_day"`
		Limits []struct {
			Kind    string
			Percent json.RawMessage
			Precise json.RawMessage `json:"percent_precise"`
			Reset   string          `json:"resets_at"`
			Scope   struct {
				Model struct {
					Name string `json:"display_name"`
				}
			}
		} `json:"limits"`
	}
	if json.Unmarshal(data, &v) != nil || v == nil {
		return ClaudeSnapshot{}, errors.New("invalid Claude usage response")
	}
	s := ClaudeSnapshot{LoggedIn: true, FetchedAt: now}
	if w := v.SevenDay; w != nil {
		s.Weekly = claudeWindow("", w.Precise, w.Used, w.Reset)
	}
	for _, l := range v.Limits {
		switch l.Kind {
		case "weekly_all":
			if v.SevenDay == nil {
				s.Weekly = claudeWindow("", l.Precise, l.Percent, l.Reset)
			}
		case "weekly_scoped":
			if name := strings.TrimSpace(l.Scope.Model.Name); name != "" && len(s.Models) < 4 {
				s.Models = append(s.Models, claudeWindow(name, l.Precise, l.Percent, l.Reset))
			}
		}
	}
	return s, nil
}
