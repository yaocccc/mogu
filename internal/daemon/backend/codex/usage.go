package codex

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex/rpc"
	"github.com/yaocccc/mogu/internal/daemon/driver"
)

const accountProvider = "openai-codex"

var (
	_ driver.AccountProvider = (*Driver)(nil)
	_ driver.UsageProvider   = (*Driver)(nil)

	accountEmail = regexp.MustCompile(`^[\p{L}\p{N}._%+-]+@[\p{L}\p{N}.-]+$`)
	limitName    = regexp.MustCompile(`^[\p{L}\p{N} ._()+-]+$`)
)

// Account metadata belongs to the pinned CODEX_HOME, never a project or a
// thread. Discard both partial replies and backend diagnostics on failure.
func (d *Driver) readAccount(ctx context.Context, method string, params map[string]bool, out any) error {
	_, err := meta(ctx, d, "", func(ctx context.Context, c *rpc.Client) (bool, error) {
		return c.Call(ctx, method, params, out)
	})
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return driver.ErrUnavailable
	}
	return nil
}

func (d *Driver) Accounts(ctx context.Context) ([]driver.Account, error) {
	var result struct{ Account struct{ Type, Email string } }
	if err := d.readAccount(ctx, "account/read", map[string]bool{"refreshToken": false}, &result); err != nil {
		return nil, err
	}
	account := driver.Account{Provider: accountProvider}
	switch result.Account.Type {
	case "chatgpt":
		account.Type = driver.AccountOAuth
		if email := result.Account.Email; len(email) <= 254 && accountEmail.MatchString(email) && !sensitive.MatchString(email) {
			account.Username = email
		}
	case "apiKey":
		account.Type = driver.AccountAPIKey
	default:
		// Logged out, or a login with no known public auth type.
		return nil, nil
	}
	return []driver.Account{account}, nil
}

type rateLimitWindow struct {
	UsedPercent        *float64
	WindowDurationMins int64
	ResetsAt           int64
}

type rateLimitSnapshot struct {
	LimitID, LimitName string
	Primary, Secondary *rateLimitWindow
	Credits            *struct {
		HasCredits, Unlimited bool
		Balance               string
	}
}

// UsageProviders lists the only login UsageFor polls; it performs no IO.
func (d *Driver) UsageProviders() []string { return []string{accountProvider} }

func (d *Driver) UsageFor(ctx context.Context, provider string) ([]driver.PlanQuota, error) {
	if provider != accountProvider {
		return nil, driver.ErrUnknownUsageProvider
	}
	var result struct {
		RateLimits          rateLimitSnapshot
		RateLimitsByLimitID map[string]rateLimitSnapshot
	}
	if err := d.readAccount(ctx, "account/rateLimits/read", map[string]bool{}, &result); err != nil {
		return nil, err
	}
	// The two views normally mirror one bucket, but the map may omit
	// that bucket or some of its windows. Prefer each valid map entry,
	// filling gaps only from the same bucket in this very response.
	single, buckets := result.RateLimits, result.RateLimitsByLimitID
	id := cmp.Or(single.LimitID, "codex")
	if len(buckets) == 0 {
		return single.plans(id, bucketItem(id, nil)), nil
	}
	if single.Primary != nil || single.Secondary != nil || single.Credits != nil {
		b := buckets[id]
		if !b.Primary.valid() {
			b.Primary = single.Primary
		}
		if !b.Secondary.valid() {
			b.Secondary = single.Secondary
		}
		if balance, unlimited := b.balance(); balance == nil && !unlimited {
			b.Credits = single.Credits
		}
		b.LimitName = cmp.Or(b.LimitName, single.LimitName)
		buckets[id] = b
	}
	var out []driver.PlanQuota
	used := map[string]bool{}
	for _, id := range slices.Sorted(maps.Keys(buckets)) {
		out = append(out, buckets[id].plans(id, bucketItem(id, used))...)
		if len(out) >= 64 {
			return out[:64], nil
		}
	}
	return out, nil
}

var tokenLike = regexp.MustCompile(`[a-z0-9]{32,}`)

// bucketItem is the public Item prefix of a native bucket: "codex" for the
// default bucket, else "codex." plus a slug of the ID. IDs that are unsafe or
// collide after slugging use a short digest so the raw ID never leaves.
func bucketItem(id string, used map[string]bool) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(strings.TrimSpace(id)) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			dash = false
			b.WriteRune(r)
		} else {
			dash = true
		}
	}
	slug := b.String()
	digest := func() string {
		sum := sha256.Sum256([]byte(id))
		return hex.EncodeToString(sum[:4])
	}
	item := "codex." + slug
	switch {
	case slug == "" || slug == "codex":
		item = "codex"
	case len(slug) > 48 || tokenLike.MatchString(slug) || sensitive.MatchString(id):
		item = "codex.b" + digest()
	}
	if used[item] {
		item += "-" + digest()
	}
	if used != nil {
		used[item] = true
	}
	return item
}

func (w *rateLimitWindow) valid() bool {
	return w != nil && w.UsedPercent != nil && *w.UsedPercent >= 0 && *w.UsedPercent <= 100
}

func (s rateLimitSnapshot) balance() (*float64, bool) {
	if c := s.Credits; c != nil {
		if c.Unlimited {
			return nil, true
		}
		if v, err := strconv.ParseFloat(c.Balance, 64); err == nil && !math.IsInf(v, 0) && (v == 0 || v > 0 && c.HasCredits) {
			return &v, false
		}
	}
	return nil, false
}

func (s rateLimitSnapshot) plans(id, item string) []driver.PlanQuota {
	base := driver.PlanQuota{Provider: accountProvider, Label: "Codex"}
	for _, name := range []string{s.LimitName, s.LimitID, id} {
		name = strings.TrimSpace(name)
		if len(name) <= 64 && limitName.MatchString(name) && !sensitive.MatchString(name) {
			if !strings.EqualFold(name, "codex") {
				base.Label += " " + name
			}
			break
		}
	}
	var plans []driver.PlanQuota
	for i, window := range []*rateLimitWindow{s.Primary, s.Secondary} {
		if !window.valid() {
			continue
		}
		plan := base
		plan.Short = "Cx"
		plan.Item = item + []string{".primary", ".secondary"}[i]
		remaining := 100 - *window.UsedPercent
		plan.RemainingPercent = &remaining
		if window.ResetsAt > 0 && window.ResetsAt <= 253402300799 {
			plan.ResetAt = window.ResetsAt * 1000
		}
		if mins := window.WindowDurationMins; mins > 0 && mins <= 365*24*60 {
			plan.WindowMinutes = mins
			plan.Short = windowDuration(mins)
			plan.Label += " " + plan.Short
		} else if s.Primary != nil && s.Secondary != nil {
			plan.Label += []string{" primary", " secondary"}[i]
		}
		plans = append(plans, plan)
	}
	if balance, unlimited := s.balance(); balance != nil || unlimited {
		base.Item = item + ".credits"
		base.Label += " credits"
		base.Credits, base.UnlimitedCredits = balance, unlimited
		plans = append(plans, base)
	}
	return plans
}

func windowDuration(mins int64) string {
	switch {
	case mins%1440 == 0:
		return strconv.FormatInt(mins/1440, 10) + "d"
	case mins%60 == 0:
		return strconv.FormatInt(mins/60, 10) + "h"
	default:
		return strconv.FormatInt(mins, 10) + "m"
	}
}
