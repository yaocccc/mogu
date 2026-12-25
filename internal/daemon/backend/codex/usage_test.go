//go:build unix

package codex

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

// Only the two read-only account RPCs may follow the handshake. Require the
// pinned home as cwd and CODEX_HOME even when the caller's environment differs.
const accountServer = `#!/usr/bin/env python3
import json, os, sys, time
home = os.environ['CODEX_HOME']
assert os.path.samefile(os.getcwd(), home)
assert sys.argv[1:] == ['app-server']
with open('fixture.json') as f:
    config = json.load(f)
for line in sys.stdin:
    frame = json.loads(line)
    method = frame['method']
    if method == 'initialize':
        result = {'codexHome':home, 'userAgent':'test'}
    elif method == 'initialized':
        continue
    else:
        assert frame['params'] == {'account/read': {'refreshToken': False}, 'account/rateLimits/read': {}}[method]
        with open('fixture-counts.jsonl', 'a') as log:
            print(json.dumps({'Action':method}), file=log)
        if config.get('wait'):
            time.sleep(60)
        if config.get('fail'):
            print(json.dumps({'id':frame['id'], 'error':{'code':-32601, 'message':'secret-access-token'}}), flush=True)
            continue
        result = config[method]
    print(json.dumps({'id':frame['id'], 'result':result}), flush=True)
`

func accountRig(t *testing.T) *rig {
	t.Helper()
	r := setup(t)
	r.d.bin = filepath.Join(r.root, "fake-account-server")
	require.NoError(t, os.WriteFile(r.d.bin, []byte(accountServer), 0700))
	t.Setenv("CODEX_HOME", r.cwd)
	return r
}

func TestAccountMetadata(t *testing.T) {
	r := accountRig(t)
	for _, tc := range []struct {
		account, kind, username string
	}{
		{`{"type":"chatgpt","email":"alice@example.org","access":"never-return","accountId":"private"}`, "oauth", "alice@example.org"},
		{`{"type":"chatgpt","email":null}`, "oauth", ""},
		{`{"type":"chatgpt","email":"\u001b[31mname@example.org"}`, "oauth", ""},
		{`{"type":"apiKey","email":"wrong@example.org","key":"secret"}`, "api_key", ""},
		{`{"type":"secret","email":"wrong@example.org"}`, "", ""},
		{`null`, "", ""},
	} {
		r.config(t, `{"account/read":{"account":`+tc.account+`}}`)
		got, err := r.d.Accounts(t.Context())
		require.NoError(t, err)
		var want []driver.Account
		if tc.kind != "" {
			want = []driver.Account{{Provider: "openai-codex", Type: tc.kind, Username: tc.username}}
		}
		require.That(t, reflect.DeepEqual(got, want), got, want)
	}
	require.That(t, r.count(t, "account/rateLimits/read") == 0, "account discovery read usage")
}

func TestAccountUsage(t *testing.T) {
	r := accountRig(t)
	r.config(t, `{"account/rateLimits/read":{
		"accountId":"private",
		"rateLimits":{"primary":{"usedPercent":92}},
		"rateLimitsByLimitId":{
			"z":{"limitName":"Other","primary":{"usedPercent":25,"windowDurationMins":30,"resetsAt":9223372036854775807}},
			"codex":{"limitName":"\u001b[31msecret", "primary":{"usedPercent":0,"windowDurationMins":300,"resetsAt":4000000000},
				"secondary":{"usedPercent":67.5,"windowDurationMins":10080,"resetsAt":null},
				"credits":{"hasCredits":true,"balance":"9.25"}},
			"invalid":{"primary":{"usedPercent":-1},"secondary":{"usedPercent":101},"credits":{"hasCredits":true,"balance":"Inf"}}
		}
	}}`)
	require.That(t, reflect.DeepEqual(r.d.UsageProviders(), []string{"openai-codex"}), r.d.UsageProviders())
	got, err := r.d.UsageFor(t.Context(), "openai-codex")
	require.NoError(t, err)
	fiveHours, weekly, other, balance := 100.0, 32.5, 75.0, 9.25
	want := []driver.PlanQuota{
		{Provider: "openai-codex", Item: "codex.primary", Label: "Codex 5h", Short: "❯", Logo: "hex-knot", WindowMinutes: 300, RemainingPercent: &fiveHours, ResetAt: 4000000000000},
		{Provider: "openai-codex", Item: "codex.secondary", Label: "Codex 7d", Short: "❯", Logo: "hex-knot", WindowMinutes: 10080, RemainingPercent: &weekly},
		{Provider: "openai-codex", Item: "codex.credits", Label: "Codex credits", Logo: "hex-knot", Credits: &balance},
		{Provider: "openai-codex", Item: "codex.z.primary", Label: "Codex Other 30m", Short: "❯", Logo: "hex-knot", WindowMinutes: 30, RemainingPercent: &other},
	}
	require.That(t, reflect.DeepEqual(got, want), got)
	r.config(t, `{"account/rateLimits/read":{"rateLimits":{"primary":{},"secondary":{"usedPercent":100},"credits":{"unlimited":true}}}}`)
	got, err = r.d.UsageFor(t.Context(), "openai-codex")
	require.NoError(t, err)
	require.That(t, len(got) == 2 && got[0].Item == "codex.secondary" && got[0].WindowMinutes == 0 && !got[0].UnlimitedCredits && got[0].RemainingPercent != nil && *got[0].RemainingPercent == 0, got)
	require.That(t, got[1].Item == "codex.credits" && got[1].UnlimitedCredits && got[1].RemainingPercent == nil && got[1].Credits == nil, got)
	r.config(t, `{"account/rateLimits/read":{"rateLimits":{"limitId":"codex_other","credits":{"hasCredits":true,"balance":"3"}}}}`)
	got, err = r.d.UsageFor(t.Context(), "openai-codex")
	require.NoError(t, err)
	require.That(t, len(got) == 1 && got[0].Item == "codex.codex-other.credits" && got[0].Label == "Codex codex_other credits" && got[0].RemainingPercent == nil, got)
	r.config(t, `{"account/rateLimits/read":{"rateLimits":{"primary":null,"secondary":null}}}`)
	got, err = r.d.UsageFor(t.Context(), "openai-codex")
	require.That(t, err == nil && len(got) == 0, got, err)
	require.That(t, r.count(t, "account/read") == 0, "usage read account details")
	calls := r.count(t, "account/rateLimits/read")
	for _, bad := range []string{"", "anthropic", "OpenAI-Codex"} {
		got, err := r.d.UsageFor(t.Context(), bad)
		require.That(t, got == nil && errors.Is(err, driver.ErrUnknownUsageProvider), bad, err)
	}
	require.That(t, r.count(t, "account/rateLimits/read") == calls, "unknown provider sent a request")
}

func TestAccountUsageSparseBuckets(t *testing.T) {
	r := accountRig(t)
	// The weekly window can be primary. A missing default bucket, an
	// invalid window or an incomplete mirror must not hide valid entries.
	const weekly = `{"limitId":null,"primary":{"usedPercent":15,"windowDurationMins":10080},"credits":{"hasCredits":false,"balance":"0"}}`
	want := []driver.PlanQuota{
		{Provider: accountProvider, Item: "codex.primary", Label: "Codex 7d", Short: "❯", Logo: "hex-knot", WindowMinutes: 10080, RemainingPercent: new(85.0)},
		{Provider: accountProvider, Item: "codex.credits", Label: "Codex credits", Logo: "hex-knot", Credits: new(0.0)},
	}
	for _, buckets := range []string{
		`{}`, `null`, `{"codex":null}`, `{"codex":{"primary":{"usedPercent":-1}}}`, `{"codex":` + weekly + `}`,
	} {
		r.config(t, `{"account/rateLimits/read":{"rateLimits":`+weekly+`,"rateLimitsByLimitId":`+buckets+`}}`)
		got, err := r.d.UsageFor(t.Context(), accountProvider)
		require.NoError(t, err)
		require.That(t, reflect.DeepEqual(got, want), buckets, got)
	}
	r.config(t, `{"account/rateLimits/read":{"rateLimits":`+weekly+`,
		"rateLimitsByLimitId":{"extra":{"primary":{"usedPercent":15,"windowDurationMins":10080}}}}}`)
	got, err := r.d.UsageFor(t.Context(), accountProvider)
	require.NoError(t, err)
	require.That(t, len(got) == 3 && reflect.DeepEqual(got[:2], want) && got[2].Item == "codex.extra.primary", got)

	r.config(t, `{"account/rateLimits/read":{"rateLimits":`+weekly+`,
		"rateLimitsByLimitId":{"codex":{"secondary":{"usedPercent":36,"windowDurationMins":300},"credits":{"unlimited":true}}}}}`)
	got, err = r.d.UsageFor(t.Context(), accountProvider)
	require.NoError(t, err)
	require.That(t, len(got) == 3 && reflect.DeepEqual(got[0], want[0]) && got[1].Item == "codex.secondary" && got[1].WindowMinutes == 300, got)
	require.That(t, got[2].Item == "codex.credits" && got[2].UnlimitedCredits && got[2].Credits == nil, got)
	require.That(t, r.count(t, "account/rateLimits/read") == 7 && r.count(t, "account/read") == 0, "unexpected RPCs")
}

func TestBucketItemsStableAndSafe(t *testing.T) {
	secret := "sk-" + strings.Repeat("A", 40)
	used := map[string]bool{}
	var items []string
	for _, id := range []string{"Codex", "codex", "codex_bengalfox", "codex-bengalfox", secret, "", strings.Repeat("x", 60)} {
		items = append(items, bucketItem(id, used))
	}
	require.That(t, items[0] == "codex" && items[2] == "codex.codex-bengalfox", items)
	require.That(t, strings.HasPrefix(items[1], "codex-") && strings.HasPrefix(items[3], "codex.codex-bengalfox-"), items)
	safe := regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)
	seen := map[string]bool{}
	for _, it := range items[:5] {
		require.That(t, !seen[it] && len(it)+len(".secondary") <= 96 && safe.MatchString(it) && !strings.Contains(strings.ToLower(it), "aaaa"), it)
		seen[it] = true
	}
	require.That(t, bucketItem(secret, nil) == items[4] && bucketItem("codex_bengalfox", nil) == items[2], "item not stable")
	require.That(t, strings.HasPrefix(items[6], "codex.b") && len(items[6]) < 20, items[6])
}

func TestAccountFailureAndCancellation(t *testing.T) {
	r := accountRig(t)
	r.config(t, `{"fail":true}`)
	accounts, err := r.d.Accounts(t.Context())
	require.That(t, accounts == nil && err == driver.ErrUnavailable, accounts, err)
	plans, err := r.d.UsageFor(t.Context(), "openai-codex")
	require.That(t, plans == nil && err == driver.ErrUnavailable, plans, err)
	r.config(t, `{"wait":true}`)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := r.d.UsageFor(ctx, "openai-codex")
		done <- err
	}()
	deadline := time.Now().Add(5 * time.Second)
	for r.count(t, "account/rateLimits/read") != 2 {
		require.That(t, !time.Now().After(deadline), "rate limits RPC did not start")
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		require.That(t, errors.Is(err, context.Canceled), err)
	case <-time.After(5 * time.Second):
		t.Fatal("cancellation did not stop waiting for rate limits")
	}
}
