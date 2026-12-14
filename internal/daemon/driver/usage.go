package driver

import (
	"context"
	"errors"
)

// Account types a backend may report. Unknown native types map to none of
// these and are left out rather than forwarded verbatim.
const (
	AccountOAuth  = "oauth"
	AccountAPIKey = "api_key"
)

// Account is the public identity of one provider login in an instance: at
// most one current identity per provider, related to quotas by instance ID
// plus Provider. Username is an optional display name or email the backend
// explicitly exposes. Never put credentials, internal login or account IDs,
// file paths or raw auth fields here.
type Account struct {
	Provider string
	Type     string // AccountOAuth or AccountAPIKey
	Username string
}

// ErrUnknownUsageProvider rejects a provider not listed by UsageProviders.
var ErrUnknownUsageProvider = errors.New("unknown usage provider")

// PlanQuota is one subscription window or credit balance of a provider login.
// Item is a stable, non-empty public key for this row within Provider (at
// most 96 ASCII bytes of [A-Za-z0-9._-]). It never depends on values, order
// or reset times and never carries credentials or internal account IDs.
type PlanQuota struct {
	Provider, Item, Label, Short string
	WindowMinutes                int64    // 0 for unknown durations and credits
	RemainingPercent             *float64 // nil when unknown or not a window
	ResetAt                      int64    // Unix milliseconds; 0 when unknown
	Credits                      *float64
	UnlimitedCredits             bool
}

// AccountProvider and UsageProvider are optional driver capabilities. Each
// call returns a snapshot (empty = no data) and honors ctx. Implementations
// must not open sessions, take a writer, start a login or refresh tokens.
type AccountProvider interface {
	Accounts(context.Context) ([]Account, error)
}

// UsageProviders lists, without IO, the providers UsageFor accepts. It only
// lets the daemon split requests; settings key rows by Provider plus Item.
// UsageFor queries (or falls back to the cache of) only that provider and
// returns ErrUnknownUsageProvider for anything else.
type UsageProvider interface {
	UsageProviders() []string
	UsageFor(context.Context, string) ([]PlanQuota, error)
}
