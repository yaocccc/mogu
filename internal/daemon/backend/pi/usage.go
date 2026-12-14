package pi

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/quota/claude"
	"github.com/yaocccc/mogu/internal/daemon/quota/codex"
	"github.com/yaocccc/mogu/internal/statefile"
)

var (
	_ driver.AccountProvider = (*Driver)(nil)
	_ driver.UsageProvider   = (*Driver)(nil)

	providerID  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
	errAccounts = errors.New("Pi account metadata unavailable")
)

// Accounts describes explicit Pi logins, not credential validity. Never resolve
// a configured value, inspect token claims, or guess a name from accountId.
func (d *Driver) Accounts(ctx context.Context) ([]driver.Account, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if d.cfg.AgentDir == "" {
		return nil, errAccounts
	}
	var auth map[string]json.RawMessage
	err := statefile.ReadJSON(filepath.Join(d.cfg.AgentDir, "auth.json"), 1<<20, nil, &auth)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil || auth == nil {
		return nil, errAccounts
	}
	var accounts []driver.Account
	for provider, raw := range auth {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var r struct {
			Type, Username, Email           string
			Access, Refresh, Key, AccountID string
		}
		if !providerID.MatchString(provider) || json.Unmarshal(raw, &r) != nil {
			continue
		}
		switch r.Type {
		case driver.AccountOAuth:
			if strings.TrimSpace(r.Access) == "" {
				continue
			}
		case driver.AccountAPIKey:
			if strings.TrimSpace(r.Key) == "" {
				continue
			}
		default:
			continue
		}
		private := func(s string) bool {
			return s == r.Access || s == r.Refresh || s == r.Key || s == r.AccountID
		}
		if private(provider) {
			continue
		}
		account := driver.Account{Provider: provider, Type: r.Type}
		for _, name := range []string{r.Username, r.Email} {
			if displayName(name) && !private(name) {
				account.Username = name
				break
			}
		}
		if len(accounts) >= 128 {
			return nil, errAccounts
		}
		accounts = append(accounts, account)
	}
	slices.SortFunc(accounts, func(a, b driver.Account) int { return strings.Compare(a.Provider, b.Provider) })
	return accounts, nil
}

func displayName(name string) bool {
	if name == "" || len(name) > 256 || strings.TrimSpace(name) != name {
		return false
	}
	for _, r := range name {
		if !unicode.IsPrint(r) || r == '/' || r == '\\' || r == '\uFFFD' {
			return false
		}
	}
	return true
}

var usageProviders = []string{"openai-codex", "anthropic"}

// UsageProviders lists the logins UsageFor can poll; it performs no IO.
func (d *Driver) UsageProviders() []string { return slices.Clone(usageProviders) }

// UsageFor polls one provider. The client owns only this poll's resources; a
// failure falls back to the current login's fresh disk cache for that
// provider. Without one it reports ErrUnavailable and no rows, so the daemon
// keeps the provider's last known items instead of treating it as empty.
func (d *Driver) UsageFor(ctx context.Context, provider string) ([]driver.PlanQuota, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var plans []driver.PlanQuota
	switch provider {
	case "openai-codex":
		c := codex.New(d.cfg.AgentDir, d.cfg.UsageCacheDir)
		defer c.Close()
		if d.cfg.UsageTransport != nil {
			c.SetTransport(d.cfg.UsageTransport)
		}
		var cx codex.Snapshot
		// Reject non-official origins, including per-model overrides. An
		// unreadable models.json is a failure, not an opt-out.
		id, ok, err := c.StartupIdentity("", "")
		if err != nil {
			return nil, driver.ErrUnavailable
		}
		if ok {
			cx, err = c.FetchContext(ctx, id)
			if err != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				if cx, ok = c.LoadCached(id); !ok {
					return nil, driver.ErrUnavailable
				}
			}
		}
		plans = codexQuotas(cx)
	case "anthropic":
		c := claude.New(d.cfg.AgentDir, d.cfg.UsageCacheDir)
		defer c.Close()
		if d.cfg.UsageTransport != nil {
			c.SetTransport(d.cfg.UsageTransport)
		}
		cl, err := c.FetchContext(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			var ok bool
			if cl, ok = c.LoadCached(); !ok {
				return nil, driver.ErrUnavailable
			}
		}
		plans = claudeQuotas(cl)
	default:
		return nil, driver.ErrUnknownUsageProvider
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return plans, nil
}

// codexQuotas and claudeQuotas are pi-goui's displayQuota with Unix-millisecond
// reset times and a stable Item per row.
func codexQuotas(cx codex.Snapshot) []driver.PlanQuota {
	if !cx.LoggedIn {
		return nil
	}
	var plans []driver.PlanQuota
	// A successful read with no known values keeps the unknown-status row,
	// but don't invent a weekly window when only a credit balance was reported.
	hasCredits := cx.Credits != nil || cx.UnlimitedCredits
	if cx.RemainingPercent != nil || !hasCredits {
		plans = append(plans, driver.PlanQuota{Provider: "openai-codex", Item: "codex", Label: "Codex", Short: "Cx", WindowMinutes: 7 * 24 * 60, RemainingPercent: cx.RemainingPercent, ResetAt: millis(cx.ResetAt)})
	}
	if hasCredits {
		plans = append(plans, driver.PlanQuota{Provider: "openai-codex", Item: "codex.credits", Label: "Codex credits", Credits: cx.Credits, UnlimitedCredits: cx.UnlimitedCredits})
	}
	return plans
}

func claudeQuotas(cl claude.Snapshot) []driver.PlanQuota {
	if !cl.LoggedIn {
		return nil
	}
	plans := []driver.PlanQuota{{Provider: "anthropic", Item: "claude", Label: "Claude", Short: "Cl", WindowMinutes: 7 * 24 * 60, RemainingPercent: cl.Weekly.RemainingPercent, ResetAt: millis(cl.Weekly.ResetAt)}}
	used := map[string]bool{"claude": true}
	for _, w := range cl.Models {
		base := "claude.model." + modelSlug(w.Name)
		item := base
		for n := 2; used[item]; n++ {
			item = base + "-" + strconv.Itoa(n)
		}
		used[item] = true
		plans = append(plans, driver.PlanQuota{Provider: "anthropic", Item: item, Label: printable(w.Name), WindowMinutes: 7 * 24 * 60, RemainingPercent: w.RemainingPercent, ResetAt: millis(w.ResetAt)})
	}
	return plans
}

var tokenLike = regexp.MustCompile(`[a-z0-9]{32,}`)

// modelSlug maps a public model name to [a-z0-9-]{1,48}; anything that looks
// like an opaque token collapses to a generic key.
func modelSlug(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			dash = false
			b.WriteRune(r)
		} else {
			dash = true
		}
		if b.Len() >= 48 {
			break
		}
	}
	slug := strings.TrimRight(b.String(), "-")
	if slug == "" || tokenLike.MatchString(slug) {
		return "model"
	}
	return slug
}

func millis(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}
