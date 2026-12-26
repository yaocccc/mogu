package pi

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi/quota"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

type usageTransport func(*http.Request) (*http.Response, error)

func (f usageTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestAccountsPublicMetadataOnly(t *testing.T) {
	t.Parallel()
	agent := t.TempDir()
	d, err := New(Config{AgentDir: agent, UsageTransport: usageTransport(func(*http.Request) (*http.Response, error) {
		t.Error("account discovery attempted a network request")
		return nil, errors.New("blocked")
	})})
	require.NoError(t, err)
	got, err := d.Accounts(t.Context())
	require.NoError(t, err)
	require.That(t, len(got) == 0, "missing auth.json")
	path := filepath.Join(agent, "auth.json")
	const data = `{
		"some.other-provider":{"type":"api_key","key":"!FAKE-COMMAND","username":"Alice"},
		"openai-codex":{"type":"oauth","access":"FAKE-ACCESS","refresh":"FAKE-REFRESH","accountId":"FAKE-ID","email":"test@example.com"},
		"anthropic":{"type":"oauth","access":"FAKE-ANTHROPIC","username":"private\u001bname"},
		"local":{"type":"api_key","key":"FAKE-KEY","username":"FAKE-KEY"},
		"bad\nname":{"type":"api_key","key":"FAKE-KEY"},
		"future":{"type":"FAKE-UNKNOWN"},"broken":42,"missing":{"type":"oauth"}
	}`
	require.NoError(t, os.WriteFile(path, []byte(data), 0600))
	got, err = d.Accounts(t.Context())
	require.NoError(t, err)
	want := []driver.Account{
		{Provider: "anthropic", Type: "oauth"},
		{Provider: "local", Type: "api_key"},
		{Provider: "openai-codex", Type: "oauth", Username: "test@example.com"},
		{Provider: "some.other-provider", Type: "api_key", Username: "Alice"},
	}
	require.That(t, reflect.DeepEqual(got, want), "unexpected metadata or secret in result")
	for _, bad := range []string{`{"FAKE-SECRET":`, strings.Repeat("x", (1<<20)+1)} {
		require.NoError(t, os.WriteFile(path, []byte(bad), 0600))
		_, err = d.Accounts(t.Context())
		require.That(t, err == errAccounts, "input error must not expose paths or JSON")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = d.Accounts(ctx)
	require.That(t, errors.Is(err, context.Canceled), "canceled read")
}

const usageAuth = `{
	"openai-codex":{"type":"oauth","access":"FAKE-ACCESS","accountId":"FAKE-ID"},
	"anthropic":{"type":"oauth","access":"FAKE-CLAUDE"}
}`

func TestUsagePerLoginFallback(t *testing.T) {
	t.Parallel()
	agent, cache := t.TempDir(), t.TempDir()
	path := filepath.Join(agent, "auth.json")
	require.NoError(t, os.WriteFile(path, []byte(usageAuth), 0600))
	offline := false
	rt := usageTransport(func(r *http.Request) (*http.Response, error) {
		if offline {
			return nil, errors.New("FAKE-SECRET")
		}
		var body string
		switch r.URL.Host {
		case "chatgpt.com":
			body = `{"rate_limit":{"secondary_window":{"limit_window_seconds":604800,"used_percent":19.8,"reset_at":4000000000}},"credits":{"balance":"5"}}`
		case "api.anthropic.com":
			body = `{"seven_day":{"utilization":30,"resets_at":"2096-10-02T07:06:40Z"},"limits":[{"kind":"weekly_scoped","percent":50,"resets_at":"2096-10-02T07:06:40Z","scope":{"model":{"display_name":"Opus\u001b"}}}]}`
		default:
			t.Error("unexpected authority")
			return nil, errors.New("blocked")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	d, err := New(Config{AgentDir: agent, UsageCacheDir: cache, UsageTransport: rt})
	require.NoError(t, err)
	require.That(t, reflect.DeepEqual(d.UsageProviders(), []string{"openai-codex", "anthropic"}), d.UsageProviders())
	poll := func() []driver.PlanQuota {
		t.Helper()
		var all []driver.PlanQuota
		for _, p := range d.UsageProviders() {
			got, err := d.UsageFor(t.Context(), p)
			require.NoError(t, err)
			for _, q := range got {
				require.That(t, q.Provider == p, "row crossed providers", q)
			}
			all = append(all, got...)
		}
		return all
	}
	got := poll()
	reset := time.Date(2096, 10, 2, 7, 6, 40, 0, time.UTC).UnixMilli()
	want := []driver.PlanQuota{
		{Provider: "openai-codex", Item: "codex", Label: "Codex", Short: "❯", Logo: "hex-knot", WindowMinutes: 10080, RemainingPercent: new(80.2), ResetAt: 4000000000000},
		{Provider: "openai-codex", Item: "codex.credits", Label: "Codex credits", Logo: "hex-knot", Credits: new(5.0)},
		{Provider: "anthropic", Item: "claude", Label: "Claude", Short: "✳", Logo: "starburst", WindowMinutes: 10080, RemainingPercent: new(70.0), ResetAt: reset},
		{Provider: "anthropic", Item: "claude.model.opus", Label: "Opus", Short: "✳", Logo: "starburst", WindowMinutes: 10080, RemainingPercent: new(50.0), ResetAt: reset},
	}
	require.That(t, reflect.DeepEqual(got, want), "wrong provider order or display data")
	offline = true
	got = poll()
	require.That(t, reflect.DeepEqual(got, want), "missing cache fallback")
	// A new login has no cache: a failed read reports no rows, never placeholders.
	require.NoError(t, os.WriteFile(path, []byte(strings.ReplaceAll(usageAuth, "FAKE-", "OTHER-")), 0600))
	for _, p := range d.UsageProviders() {
		got, err := d.UsageFor(t.Context(), p)
		require.That(t, got == nil && errors.Is(err, driver.ErrUnavailable), p, got, err)
	}
	// One group failing leaves the other's successful rows intact.
	offline = false
	got = poll()
	require.That(t, len(got) == 4 && got[0].RemainingPercent != nil, "fresh login after recovery", got)
	require.NoError(t, os.WriteFile(path, []byte(`{"openai-codex":{"type":"oauth","access":"FAKE-ACCESS","accountId":"FAKE-ID"},"anthropic":{"type":"oauth","access":"NEW-CLAUDE"}}`), 0600))
	offline = true
	cx, err := d.UsageFor(t.Context(), "openai-codex")
	require.That(t, err == nil && reflect.DeepEqual(cx, want[:2]), "cached group", cx, err)
	cl, err := d.UsageFor(t.Context(), "anthropic")
	require.That(t, cl == nil && errors.Is(err, driver.ErrUnavailable), "uncached group", cl, err)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = d.UsageFor(ctx, "anthropic")
	require.That(t, errors.Is(err, context.Canceled), err)
	// Logged out is a successful, empty report, even offline.
	require.NoError(t, os.WriteFile(path, []byte(`{}`), 0600))
	for _, p := range d.UsageProviders() {
		got, err := d.UsageFor(t.Context(), p)
		require.That(t, got == nil && err == nil, p, got, err)
	}
	// An unreadable auth file is a failure, not a logout.
	require.NoError(t, os.WriteFile(path, []byte(`{`), 0600))
	cl, err = d.UsageFor(t.Context(), "anthropic")
	require.That(t, cl == nil && errors.Is(err, driver.ErrUnavailable), cl, err)
}

func TestUsageClaudeSettings(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, settings string
		requests       int
		wantErr        error
	}{
		{"missing-file", "", 1, nil},
		{"missing-display", "{}", 1, nil},
		{"missing-show", `{"usageDisplay":{}}`, 1, nil},
		{"null-root", "null", 1, nil},
		{"null-display", `{"usageDisplay":null}`, 1, nil},
		{"null-show", `{"usageDisplay":{"show":null}}`, 1, nil},
		{"enabled", `{"usageDisplay":{"show":true}}`, 1, nil},
		{"disabled", `{"usageDisplay":{"show":false}}`, 0, nil},
		{"capital-show", `{"usageDisplay":{"Show":false}}`, 0, nil},
		{"capital-display", `{"UsageDisplay":{"show":false}}`, 0, nil},
		{"invalid-show", `{"usageDisplay":{"show":"false"}}`, 0, driver.ErrUnavailable},
		{"invalid-display", `{"usageDisplay":false}`, 0, driver.ErrUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			agent := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(agent, "auth.json"), []byte(usageAuth), 0600))
			if tc.settings != "" {
				require.NoError(t, os.WriteFile(filepath.Join(agent, "settings.json"), []byte(tc.settings), 0600))
			}
			requests := 0
			rt := usageTransport(func(r *http.Request) (*http.Response, error) {
				requests++
				require.That(t, r.URL.Host == "api.anthropic.com", "unexpected quota host")
				body := `{"seven_day":{"utilization":30,"resets_at":"2096-10-02T07:06:40Z"}}`
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
			})
			d, err := New(Config{AgentDir: agent, UsageCacheDir: t.TempDir(), UsageTransport: rt})
			require.NoError(t, err)
			got, err := d.UsageFor(t.Context(), "anthropic")
			require.Thatf(t, requests == tc.requests && errors.Is(err, tc.wantErr) && len(got) == tc.requests,
				"requests=%d rows=%d err=%v", requests, len(got), err)
			if len(got) != 0 {
				require.That(t, got[0].Item == "claude" && got[0].RemainingPercent != nil && *got[0].RemainingPercent == 70, got)
			}
		})
	}
}

// A malformed models.json fails without a request; an explicit unofficial
// origin is a successful, empty report.
func TestUsageCodexModelsConfig(t *testing.T) {
	t.Parallel()
	agent := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(agent, "auth.json"), []byte(usageAuth), 0600))
	requests := 0
	d, err := New(Config{AgentDir: agent, UsageCacheDir: t.TempDir(), UsageTransport: usageTransport(func(r *http.Request) (*http.Response, error) {
		requests++
		return nil, errors.New("offline")
	})})
	require.NoError(t, err)
	models := filepath.Join(agent, "models.json")
	for _, tc := range []struct {
		body string
		fail bool
	}{
		{`{`, true},
		{`{"providers":[]}`, true},
		{`{"providers":{"openai-codex":{"baseUrl":"https://example.com/api"}}}`, false},
	} {
		require.NoError(t, os.WriteFile(models, []byte(tc.body), 0600))
		got, err := d.UsageFor(t.Context(), "openai-codex")
		if tc.fail {
			require.That(t, got == nil && errors.Is(err, driver.ErrUnavailable), tc.body, got, err)
		} else {
			require.That(t, len(got) == 0 && err == nil, tc.body, got, err)
		}
	}
	require.That(t, requests == 0, "models.json check sent a request")
}

func TestPlanUsagePiCreditsOnly(t *testing.T) {
	t.Parallel()
	for _, s := range []quota.CodexSnapshot{
		{LoggedIn: true, Credits: new(0.0)},
		{LoggedIn: true, UnlimitedCredits: true},
	} {
		got := codexQuotas(s)
		want := []driver.PlanQuota{{Provider: "openai-codex", Item: "codex.credits", Label: "Codex credits", Logo: "hex-knot", Credits: s.Credits, UnlimitedCredits: s.UnlimitedCredits}}
		require.That(t, reflect.DeepEqual(got, want), got)
	}
}

func TestUsageForOnlyRequestedProvider(t *testing.T) {
	t.Parallel()
	agent := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(agent, "auth.json"), []byte(usageAuth), 0600))
	var hosts []string
	d, err := New(Config{AgentDir: agent, UsageCacheDir: t.TempDir(), UsageTransport: usageTransport(func(r *http.Request) (*http.Response, error) {
		hosts = append(hosts, r.URL.Host)
		return nil, errors.New("offline")
	})})
	require.NoError(t, err)
	for provider, host := range map[string]string{"openai-codex": "chatgpt.com", "anthropic": "api.anthropic.com"} {
		hosts = nil
		got, err := d.UsageFor(t.Context(), provider)
		require.That(t, got == nil && errors.Is(err, driver.ErrUnavailable), provider, err)
		require.That(t, len(hosts) > 0, provider)
		for _, h := range hosts {
			require.That(t, h == host, provider, h)
		}
	}
	hosts = nil
	for _, bad := range []string{"", "local", "Anthropic", "openai-codex "} {
		got, err := d.UsageFor(t.Context(), bad)
		require.That(t, got == nil && errors.Is(err, driver.ErrUnknownUsageProvider), bad, err)
	}
	require.That(t, len(hosts) == 0, "unknown provider sent a request")
}

func TestClaudeModelItemsDistinct(t *testing.T) {
	t.Parallel()
	cl := quota.ClaudeSnapshot{LoggedIn: true, Models: []quota.ClaudeWindow{
		{Name: "Fable"}, {Name: "fable"}, {Name: "Claude"}, {Name: "\u001b" + strings.Repeat("a1", 40)},
	}}
	got := claudeQuotas(cl)
	items := []string{}
	for _, q := range got {
		items = append(items, q.Item)
	}
	want := []string{"claude", "claude.model.fable", "claude.model.fable-2", "claude.model.claude", "claude.model.model"}
	require.That(t, reflect.DeepEqual(items, want), items)
	require.That(t, got[1].Label == "Fable" && got[2].Label == "fable", "labels changed")
	for _, it := range items {
		require.That(t, len(it) <= 96 && regexp.MustCompile(`^[a-zA-Z0-9._-]+$`).MatchString(it), it)
	}
	require.That(t, len(codexQuotas(quota.CodexSnapshot{})) == 0 && len(claudeQuotas(quota.ClaudeSnapshot{})) == 0, "logged out rows")
}

func TestUsageCancellation(t *testing.T) {
	t.Parallel()
	agent := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(agent, "auth.json"), []byte(usageAuth), 0600))
	started := make(chan struct{}, 2)
	d, err := New(Config{AgentDir: agent, UsageTransport: usageTransport(func(r *http.Request) (*http.Response, error) {
		started <- struct{}{}
		<-r.Context().Done()
		return nil, r.Context().Err()
	})})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 2)
	for _, p := range d.UsageProviders() {
		go func() { _, err := d.UsageFor(ctx, p); done <- err }()
	}
	for range 2 {
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("both providers should query in parallel")
		}
	}
	cancel()
	for range 2 {
		select {
		case err := <-done:
			require.That(t, errors.Is(err, context.Canceled), "canceled poll returned data")
		case <-time.After(2 * time.Second):
			t.Fatal("cancel did not interrupt both in-flight requests")
		}
	}
}
