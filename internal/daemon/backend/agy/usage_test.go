package agy_test

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/agy"
	"github.com/yaocccc/mogu/internal/daemon/driver"
)

const fakeUsageScript = `#!/usr/bin/env python3
import json, os, sys

log_path = os.environ.get("FAKE_AGY_USAGE_LOG")
if log_path:
    with open(log_path, "a", encoding="utf-8") as f:
        f.write(json.dumps({
            "argv": sys.argv[1:],
            "home": os.environ.get("HOME", ""),
            "disable_auto_update": os.environ.get("AGY_CLI_DISABLE_AUTO_UPDATE", ""),
        }) + "\n")

cfg_path = os.environ["FAKE_AGY_USAGE_CFG"]
with open(cfg_path, "r", encoding="utf-8") as f:
    cfg = json.load(f)

if cfg.get("stderr"):
    sys.stderr.write(cfg["stderr"])
    sys.stderr.flush()

if cfg.get("oversize"):
    # Valid JSON padded past 1 MiB so truncation cannot look valid.
    pad = " " * (1024 * 1024 + 128)
    sys.stdout.write('{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[]}}}' + pad)
    sys.stdout.flush()
    sys.exit(int(cfg.get("exit", 0)))

if cfg.get("stream_oversize"):
    chunk = "x" * 65536
    for _ in range(1024):
        sys.stdout.write(chunk)
        sys.stdout.flush()
    sys.exit(0)

if "stdout" in cfg:
    sys.stdout.write(cfg["stdout"])
    sys.stdout.flush()

sys.exit(int(cfg.get("exit", 0)))
`

type usageRig struct {
	home    string
	root    string
	bin     string
	cfgPath string
	logPath string
	d       *agy.Driver
}

func newUsageRig(t *testing.T, extraArgs ...string) *usageRig {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(home, "custom-agy-bin")
	if err := os.WriteFile(bin, []byte(fakeUsageScript), 0o700); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(home, "usage-cfg.json")
	logPath := filepath.Join(home, "usage-calls.jsonl")
	t.Setenv("FAKE_AGY_USAGE_CFG", cfgPath)
	t.Setenv("FAKE_AGY_USAGE_LOG", logPath)

	d, err := agy.New(agy.Config{Bin: bin, Args: extraArgs})
	if err != nil {
		t.Fatal(err)
	}
	return &usageRig{home: home, root: root, bin: bin, cfgPath: cfgPath, logPath: logPath, d: d}
}

func (r *usageRig) setConfig(t *testing.T, cfg map[string]any) {
	t.Helper()
	b, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.cfgPath, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

type usageCallRecord struct {
	Argv              []string `json:"argv"`
	Home              string   `json:"home"`
	DisableAutoUpdate string   `json:"disable_auto_update"`
}

func (r *usageRig) calls(t *testing.T) []usageCallRecord {
	t.Helper()
	raw, err := os.ReadFile(r.logPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out []usageCallRecord
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if line == "" {
			continue
		}
		var rec usageCallRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatal(err)
		}
		out = append(out, rec)
	}
	return out
}

func TestDriverImplementsUsageProvider(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	// Non-existent executable proves UsageProviders performs no IO.
	d, err := agy.New(agy.Config{
		Bin:  filepath.Join(home, "does-not-exist"),
		Root: filepath.Join(home, ".gemini", "antigravity-cli"),
	})
	if err != nil {
		t.Fatal(err)
	}
	up, ok := any(d).(driver.UsageProvider)
	if !ok {
		t.Fatal("agy.Driver does not implement driver.UsageProvider")
	}
	if _, ok := any(d).(driver.AccountProvider); ok {
		t.Fatal("agy.Driver must not implement driver.AccountProvider")
	}
	got := up.UsageProviders()
	if !slices.Equal(got, []string{"antigravity"}) {
		t.Fatalf("UsageProviders() = %v, want [antigravity]", got)
	}
	// Mutating the returned slice must not affect subsequent calls.
	got[0] = "mutated"
	if again := up.UsageProviders(); !slices.Equal(again, []string{"antigravity"}) {
		t.Fatalf("UsageProviders() after mutation = %v, want [antigravity]", again)
	}
}

func TestUsageRejectsUnknownProviderWithoutRunningCommand(t *testing.T) {
	r := newUsageRig(t)
	r.setConfig(t, map[string]any{"stdout": `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[]}}}`})

	for _, bad := range []string{"", "openai-codex", "anthropic", "Antigravity", "agy"} {
		got, err := r.d.UsageFor(t.Context(), bad)
		if got != nil || !errors.Is(err, driver.ErrUnknownUsageProvider) {
			t.Fatalf("UsageFor(%q) = (%+v, %v), want (nil, ErrUnknownUsageProvider)", bad, got, err)
		}
	}
	if calls := r.calls(t); len(calls) != 0 {
		t.Fatalf("unknown provider executed subprocess: %+v", calls)
	}
}

func TestUsageSubprocessArgsExecutableAndGroups(t *testing.T) {
	// Configure ACP startup flags to verify they are NOT forwarded to `agy usage --json`.
	r := newUsageRig(t, "--disable-telemetry", "--sandbox")
	const payload = `{
		"conversation_id": "",
		"status": "SUCCESS",
		"duration_seconds": 0,
		"num_turns": 0,
		"command": {
			"name": "usage",
			"data": {
				"description": "Within each group, models share limits.",
				"groups": [
					{
						"name": "Gemini Models",
						"description": "Models within this group: Gemini Flash, Gemini Pro",
						"buckets": [
							{
								"id": "gemini-5h",
								"name": "5-Hour Limit Remaining",
								"window": "5h",
								"remaining_fraction": 0.9983674883842468,
								"remaining_amount": 42,
								"reset_time": "2026-12-25T14:30:00Z"
							},
							{
								"id": "gemini-weekly",
								"name": "Weekly Limit Remaining",
								"window": "weekly",
								"remaining_fraction": 0.9342781901359558,
								"remaining_amount": "120",
								"reset_time": "2026-12-31T23:59:59.250+08:00"
							}
						]
					},
					{
						"name": "Claude and GPT models",
						"buckets": [
							{
								"id": "3p-5h",
								"name": "5-Hour Limit Remaining",
								"window": "5h",
								"remaining_fraction": 1,
								"reset_time": "2026-12-25T16:00:00Z"
							},
							{
								"id": "3p-weekly",
								"name": "Weekly Limit Remaining",
								"window": "weekly",
								"remaining_fraction": 0,
								"reset_time": "2026-12-29T10:00:00Z"
							}
						]
					},
					{
						"name": "Gemini 4 Argon",
						"buckets": [
							{
								"id": "gemini-argon-wtu-weekly",
								"name": "Weekly Limit Remaining",
								"window": "weekly",
								"remaining_fraction": -0.0
							}
						]
					},
					{
						"name": "Experimental Pool",
						"buckets": [
							{
								"id": "exp-custom",
								"name": "Custom Limit",
								"window": "monthly",
								"remaining_fraction": 0.375
							}
						]
					}
				]
			}
		}
	}`
	r.setConfig(t, map[string]any{"stdout": payload})

	got, err := r.d.UsageFor(t.Context(), "antigravity")
	if err != nil {
		t.Fatalf("UsageFor: %v", err)
	}

	calls := r.calls(t)
	if len(calls) != 1 {
		t.Fatalf("expected 1 invocation, got %+v", calls)
	}
	if !slices.Equal(calls[0].Argv, []string{"usage", "--json"}) {
		t.Fatalf("argv = %v, want [usage --json]", calls[0].Argv)
	}
	if calls[0].DisableAutoUpdate != "true" {
		t.Fatalf("AGY_CLI_DISABLE_AUTO_UPDATE = %q, want true", calls[0].DisableAutoUpdate)
	}
	realHome, err := filepath.EvalSymlinks(r.home)
	if err != nil {
		t.Fatal(err)
	}
	if calls[0].Home != realHome {
		t.Fatalf("HOME = %q, want %q", calls[0].Home, realHome)
	}

	r1 := time.Date(2026, 12, 25, 14, 30, 0, 0, time.UTC).UnixMilli()
	r2 := time.Date(2026, 12, 31, 15, 59, 59, 250_000_000, time.UTC).UnixMilli()
	r3 := time.Date(2026, 12, 25, 16, 0, 0, 0, time.UTC).UnixMilli()
	r4 := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC).UnixMilli()

	opaqueBucketRe := regexp.MustCompile(`^bucket\.[0-9a-f]{16}$`)
	if len(got) != 6 {
		t.Fatalf("expected 6 plans, got %d: %+v", len(got), got)
	}
	// Canonical public IDs stay readable; unrecognized bucket IDs stay opaque and distinct.
	for _, idx := range []int{4, 5} {
		if !opaqueBucketRe.MatchString(got[idx].Item) {
			t.Fatalf("unrecognized bucket[%d] Item = %q, want opaque bucket.<16hex>", idx, got[idx].Item)
		}
	}
	if got[4].Item == got[5].Item {
		t.Fatalf("distinct unrecognized buckets collided on Item %q", got[4].Item)
	}

	want := []driver.PlanQuota{
		{
			Provider:         "antigravity",
			Item:             "gemini-5h",
			Label:            "Gemini Models 5h",
			Short:            "✦",
			Logo:             "four-spark",
			WindowMinutes:    300,
			RemainingPercent: new(0.9983674883842468 * 100),
			ResetAt:          r1,
		},
		{
			Provider:         "antigravity",
			Item:             "gemini-weekly",
			Label:            "Gemini Models 7d",
			Short:            "✦",
			Logo:             "four-spark",
			WindowMinutes:    10080,
			RemainingPercent: new(0.9342781901359558 * 100),
			ResetAt:          r2,
		},
		{
			Provider:         "antigravity",
			Item:             "3p-5h",
			Label:            "Claude and GPT models 5h",
			Short:            "△",
			Logo:             "rising-arch",
			WindowMinutes:    300,
			RemainingPercent: new(100.0),
			ResetAt:          r3,
		},
		{
			Provider:         "antigravity",
			Item:             "3p-weekly",
			Label:            "Claude and GPT models 7d",
			Short:            "△",
			Logo:             "rising-arch",
			WindowMinutes:    10080,
			RemainingPercent: new(0.0),
			ResetAt:          r4,
		},
		{
			Provider:         "antigravity",
			Item:             got[4].Item,
			Label:            "Gemini 4 Argon 7d",
			Short:            "✦",
			Logo:             "four-spark",
			WindowMinutes:    10080,
			RemainingPercent: new(0.0),
			ResetAt:          0,
		},
		{
			Provider:         "antigravity",
			Item:             got[5].Item,
			Label:            "Experimental Pool monthly",
			Short:            "△",
			Logo:             "rising-arch",
			WindowMinutes:    0,
			RemainingPercent: new(37.5),
			ResetAt:          0,
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got:\n%+v\nwant:\n%+v", got, want)
	}
	// Verify genuine zero is preserved and positive, and remaining_amount never becomes Credits.
	for _, q := range got {
		if q.Credits != nil || q.UnlimitedCredits {
			t.Fatalf("unexpected credits populated from remaining_amount: %+v", q)
		}
		if q.RemainingPercent == nil {
			t.Fatalf("missing RemainingPercent: %+v", q)
		}
		if *q.RemainingPercent == 0 && math.Signbit(*q.RemainingPercent) {
			t.Fatalf("negative zero percent in %+v", q)
		}
	}
}

func TestUsageDisabledMissingInvalidAndEmptyBuckets(t *testing.T) {
	r := newUsageRig(t)

	// Mix of valid, disabled, missing-fraction, amount-only, invalid-fraction, invalid-reset, and nameless buckets.
	r.setConfig(t, map[string]any{"stdout": `{
		"status": "SUCCESS",
		"command": {
			"name": "usage",
			"data": {
				"groups": [
					{
						"name": "Gemini Models",
						"buckets": [
							{"id": "disabled-5h", "window": "5h", "remaining_fraction": 1, "disabled": true},
							{"id": "missing-frac", "window": "weekly"},
							{"id": "null-frac", "window": "weekly", "remaining_fraction": null},
							{"id": "amount-only-num", "window": "weekly", "remaining_amount": 50},
							{"id": "amount-only-str", "window": "weekly", "remaining_amount": "50"},
							{"id": "neg-frac", "window": "5h", "remaining_fraction": -0.01},
							{"id": "over-frac", "window": "5h", "remaining_fraction": 1.01},
							{"id": "epoch-reset", "window": "5h", "remaining_fraction": 0, "reset_time": "1970-01-01T00:00:00Z"},
							{"id": "bad-reset", "window": "weekly", "remaining_fraction": 0.5, "reset_time": "not-a-timestamp"},
							{"id": "pre-epoch", "window": "weekly", "remaining_fraction": 0.25, "reset_time": "1969-12-31T23:59:59Z"}
						]
					},
					{
						"name": "",
						"buckets": [
							{"remaining_fraction": 0.8}
						]
					}
				]
			}
		}
	}`})

	got, err := r.d.UsageFor(t.Context(), "antigravity")
	if err != nil {
		t.Fatalf("UsageFor: %v", err)
	}
	opaqueBucketRe := regexp.MustCompile(`^bucket\.[0-9a-f]{16}$`)
	if len(got) != 3 {
		t.Fatalf("expected 3 valid plans, got %d: %+v", len(got), got)
	}
	seenItems := map[string]bool{}
	for i, p := range got {
		if !opaqueBucketRe.MatchString(p.Item) || seenItems[p.Item] {
			t.Fatalf("bucket[%d] Item = %q, want unique opaque bucket.<16hex>", i, p.Item)
		}
		seenItems[p.Item] = true
	}
	want := []driver.PlanQuota{
		{
			Provider:         "antigravity",
			Item:             got[0].Item,
			Label:            "Gemini Models 5h",
			Short:            "✦",
			Logo:             "four-spark",
			WindowMinutes:    300,
			RemainingPercent: new(0.0),
			ResetAt:          0,
		},
		{
			Provider:         "antigravity",
			Item:             got[1].Item,
			Label:            "Gemini Models 7d",
			Short:            "✦",
			Logo:             "four-spark",
			WindowMinutes:    10080,
			RemainingPercent: new(50.0),
			ResetAt:          0,
		},
		{
			Provider:         "antigravity",
			Item:             got[2].Item,
			Label:            "Gemini Models 7d",
			Short:            "✦",
			Logo:             "four-spark",
			WindowMinutes:    10080,
			RemainingPercent: new(25.0),
			ResetAt:          0,
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got:\n%+v\nwant:\n%+v", got, want)
	}

	// Empty groups and all-disabled groups are valid empty snapshots (not errors).
	for _, tc := range []struct {
		name string
		body string
	}{
		{"empty_groups", `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[]}}}`},
		{"null_groups", `{"status":"SUCCESS","command":{"name":"usage","data":{}}}`},
		{"all_disabled", `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[{"id":"g","window":"5h","remaining_fraction":1,"disabled":true}]}]}}}`},
		{"only_amount", `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[{"id":"g","window":"5h","remaining_amount":10}]}]}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r.setConfig(t, map[string]any{"stdout": tc.body})
			got, err := r.d.UsageFor(t.Context(), "antigravity")
			if err != nil || len(got) != 0 {
				t.Fatalf("got (%+v, %v), want empty nil error", got, err)
			}
		})
	}
}

func TestUsageStableItemsAcrossReorderValueAndResetChanges(t *testing.T) {
	r := newUsageRig(t)

	// Includes normal IDs, colliding slug IDs, duplicate cross-group IDs, anonymous buckets,
	// and private/token-like identifiers that must never leak.
	secretToken := "sk-" + strings.Repeat("A", 40)
	oauthToken := "ya29.a0ARrdaM_secret_token_value"

	r.setConfig(t, map[string]any{"stdout": `{
		"status": "SUCCESS",
		"command": {
			"name": "usage",
			"data": {
				"groups": [
					{
						"name": "Gemini Models",
						"buckets": [
							{"id": "gemini-5h", "window": "5h", "remaining_fraction": 0.9, "reset_time": "2026-12-25T10:00:00Z"},
							{"id": "pool_alpha", "window": "weekly", "remaining_fraction": 0.8, "reset_time": "2026-12-29T10:00:00Z"},
							{"id": "pool-alpha", "window": "5h", "remaining_fraction": 0.7},
							{"id": "shared-id", "window": "weekly", "remaining_fraction": 0.6},
							{"window": "5h", "remaining_fraction": 0.55},
							{"id": "` + secretToken + `", "window": "weekly", "remaining_fraction": 0.4}
						]
					},
					{
						"name": "Claude and GPT models",
						"buckets": [
							{"id": "shared-id", "window": "weekly", "remaining_fraction": 0.3},
							{"id": "3p-weekly", "window": "weekly", "remaining_fraction": 0.2}
						]
					},
					{
						"name": "alice@example.com",
						"buckets": [
							{"id": "` + oauthToken + `", "window": "5h", "remaining_fraction": 0.1},
							{"window": "weekly", "remaining_fraction": 0.05}
						]
					}
				]
			}
		}
	}`})

	first, err := r.d.UsageFor(t.Context(), "antigravity")
	if err != nil {
		t.Fatalf("first UsageFor: %v", err)
	}
	if len(first) != 10 {
		t.Fatalf("expected 10 items, got %d: %+v", len(first), first)
	}

	// Reorder groups and buckets, change remaining_fraction and reset_time.
	r.setConfig(t, map[string]any{"stdout": `{
		"status": "SUCCESS",
		"command": {
			"name": "usage",
			"data": {
				"groups": [
					{
						"name": "alice@example.com",
						"buckets": [
							{"window": "weekly", "remaining_fraction": 0.95, "reset_time": "2026-12-30T00:00:00Z"},
							{"id": "` + oauthToken + `", "window": "5h", "remaining_fraction": 0.91}
						]
					},
					{
						"name": "Claude and GPT models",
						"buckets": [
							{"id": "3p-weekly", "window": "weekly", "remaining_fraction": 0.88, "reset_time": "2026-12-31T00:00:00Z"},
							{"id": "shared-id", "window": "weekly", "remaining_fraction": 0.77}
						]
					},
					{
						"name": "Gemini Models",
						"buckets": [
							{"id": "` + secretToken + `", "window": "weekly", "remaining_fraction": 0.66},
							{"window": "5h", "remaining_fraction": 0.5},
							{"id": "shared-id", "window": "weekly", "remaining_fraction": 0.44},
							{"id": "pool-alpha", "window": "5h", "remaining_fraction": 0.33},
							{"id": "pool_alpha", "window": "weekly", "remaining_fraction": 0.22, "reset_time": "2027-01-01T00:00:00Z"},
							{"id": "gemini-5h", "window": "5h", "remaining_fraction": 0.0, "reset_time": "2026-12-26T00:00:00Z"}
						]
					}
				]
			}
		}
	}`})

	second, err := r.d.UsageFor(t.Context(), "antigravity")
	if err != nil {
		t.Fatalf("second UsageFor: %v", err)
	}

	itemKeyRe := regexp.MustCompile(`^[A-Za-z0-9._-]{1,96}$`)
	byItem := func(list []driver.PlanQuota) map[string]driver.PlanQuota {
		m := make(map[string]driver.PlanQuota, len(list))
		for _, q := range list {
			if !itemKeyRe.MatchString(q.Item) {
				t.Fatalf("unsafe item key %q", q.Item)
			}
			if _, dup := m[q.Item]; dup {
				t.Fatalf("duplicate item key %q in %+v", q.Item, list)
			}
			for _, secret := range []string{"alice@example.com", "aaaa", "ya29", "arardam", "sk-"} {
				if strings.Contains(strings.ToLower(q.Item), secret) || strings.Contains(strings.ToLower(q.Label), secret) {
					t.Fatalf("private marker %q leaked into %+v", secret, q)
				}
			}
			m[q.Item] = q
		}
		return m
	}

	m1 := byItem(first)
	m2 := byItem(second)
	if len(m1) != len(m2) {
		t.Fatalf("item count changed after reorder: %d vs %d", len(m1), len(m2))
	}
	for item, q1 := range m1 {
		q2, ok := m2[item]
		if !ok {
			t.Fatalf("item %q disappeared after reorder (first=%+v, second=%+v)", item, first, second)
		}
		if q1.Label != q2.Label || q1.WindowMinutes != q2.WindowMinutes || q1.Short != q2.Short {
			t.Fatalf("metadata changed for item %q: %+v vs %+v", item, q1, q2)
		}
	}
	// Verify Gemini 5h updated cleanly to 0% under the same Item key.
	if g := m2["gemini-5h"]; g.RemainingPercent == nil || *g.RemainingPercent != 0 {
		t.Fatalf("gemini-5h after reorder = %+v, want 0%%", g)
	}
}

func TestUsageErrorsOversizedAndSanitization(t *testing.T) {
	r := newUsageRig(t)

	secrets := []string{
		"ya29.SECRET-ACCESS-TOKEN-1234567890",
		"1//0gSECRET-REFRESH-TOKEN",
		"alice@example.com",
		"https://accounts.google.com/o/oauth2/auth?state=secret",
		"NATIVE_STDERR_SECRET_PAYLOAD",
		"NATIVE_STDOUT_SECRET_PAYLOAD",
	}
	assertNoLeaks := func(t *testing.T, err error) {
		t.Helper()
		if !errors.Is(err, driver.ErrUnavailable) {
			t.Fatalf("got error %v, want ErrUnavailable", err)
		}
		msg := err.Error()
		for _, s := range secrets {
			if strings.Contains(msg, s) {
				t.Fatalf("error leaked sensitive text %q: %s", s, msg)
			}
		}
		if strings.Contains(msg, r.home) || strings.Contains(msg, r.bin) {
			t.Fatalf("error leaked host path: %s", msg)
		}
	}

	for _, tc := range []struct {
		name string
		cfg  map[string]any
	}{
		{
			name: "command_failed_with_secrets",
			cfg: map[string]any{
				"exit":   1,
				"stdout": "NATIVE_STDOUT_SECRET_PAYLOAD ya29.SECRET-ACCESS-TOKEN-1234567890",
				"stderr": "Error: sign in at https://accounts.google.com/o/oauth2/auth?state=secret for alice@example.com NATIVE_STDERR_SECRET_PAYLOAD",
			},
		},
		{
			name: "status_error_envelope",
			cfg: map[string]any{
				"exit":   0,
				"stdout": `{"status":"ERROR","error":"1//0gSECRET-REFRESH-TOKEN alice@example.com"}`,
				"stderr": "NATIVE_STDERR_SECRET_PAYLOAD",
			},
		},
		{
			name: "malformed_json",
			cfg: map[string]any{
				"exit":   0,
				"stdout": `{not-json NATIVE_STDOUT_SECRET_PAYLOAD`,
				"stderr": "NATIVE_STDERR_SECRET_PAYLOAD",
			},
		},
		{
			name: "empty_stdout",
			cfg:  map[string]any{"exit": 0, "stdout": "   \n"},
		},
		{
			name: "missing_command_data",
			cfg:  map[string]any{"exit": 0, "stdout": `{"status":"SUCCESS","response":"unknown command"}`},
		},
		{
			name: "wrong_command_name",
			cfg:  map[string]any{"exit": 0, "stdout": `{"status":"SUCCESS","command":{"name":"models","data":{"groups":[]}}}`},
		},
		{
			name: "trailing_garbage_after_json",
			cfg:  map[string]any{"exit": 0, "stdout": `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[]}}} NATIVE_STDOUT_SECRET_PAYLOAD`},
		},
		{
			name: "oversized_padded_json",
			cfg:  map[string]any{"exit": 0, "oversize": true},
		},
		{
			name: "oversized_stream_killed",
			cfg:  map[string]any{"exit": 0, "stream_oversize": true},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r.setConfig(t, tc.cfg)
			got, err := r.d.UsageFor(t.Context(), "antigravity")
			if got != nil || err == nil {
				t.Fatalf("expected error, got (%+v, %v)", got, err)
			}
			assertNoLeaks(t, err)
		})
	}

	// Missing executable fails cleanly with ErrUnavailable and leaks no binary path.
	missingBin := filepath.Join(r.home, "missing-agy-exec")
	dMissing, err := agy.New(agy.Config{Bin: missingBin})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dMissing.UsageFor(t.Context(), "antigravity"); !errors.Is(err, driver.ErrUnavailable) || strings.Contains(err.Error(), missingBin) {
		t.Fatalf("missing bin error = %v", err)
	}
}

func TestUsageCustomRootIsolationFailsClosed(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	defaultRoot := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(defaultRoot, 0o700); err != nil {
		t.Fatal(err)
	}

	bin := filepath.Join(home, "fake-agy")
	if err := os.WriteFile(bin, []byte(fakeUsageScript), 0o700); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(home, "cfg.json")
	logPath := filepath.Join(home, "calls.jsonl")
	t.Setenv("FAKE_AGY_USAGE_CFG", cfgPath)
	t.Setenv("FAKE_AGY_USAGE_LOG", logPath)
	if err := os.WriteFile(cfgPath, []byte(`{"stdout":"{\"status\":\"SUCCESS\",\"command\":{\"name\":\"usage\",\"data\":{\"groups\":[{\"name\":\"Gemini Models\",\"buckets\":[{\"id\":\"gemini-5h\",\"window\":\"5h\",\"remaining_fraction\":0.5}]}]}}}"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Non-standard custom root fails closed without invoking agy.
	nonStdRoot := filepath.Join(t.TempDir(), "custom-agy-store")
	if err := os.MkdirAll(nonStdRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	dNonStd, err := agy.New(agy.Config{Bin: bin, Root: nonStdRoot})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := dNonStd.UsageFor(t.Context(), "antigravity"); got != nil || !errors.Is(err, driver.ErrUnavailable) {
		t.Fatalf("non-standard custom root = (%+v, %v), want ErrUnavailable", got, err)
	} else if strings.Contains(err.Error(), nonStdRoot) || strings.Contains(err.Error(), home) {
		t.Fatalf("non-standard custom root error leaked path: %v", err)
	}

	// 2. Standard-layout custom root under a different HOME also fails closed because
	// agy usage shares host keyring auth and returns no account identity.
	otherHomeRoot := filepath.Join(t.TempDir(), ".gemini", "antigravity-cli")
	if err := os.MkdirAll(otherHomeRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	dOtherHome, err := agy.New(agy.Config{Bin: bin, Root: otherHomeRoot})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := dOtherHome.UsageFor(t.Context(), "antigravity"); got != nil || !errors.Is(err, driver.ErrUnavailable) {
		t.Fatalf("other-HOME custom root = (%+v, %v), want ErrUnavailable", got, err)
	} else if strings.Contains(err.Error(), otherHomeRoot) || strings.Contains(err.Error(), home) {
		t.Fatalf("custom root error leaked path: %v", err)
	}

	// Neither custom root may have invoked the executable at all.
	if _, statErr := os.Stat(logPath); !errors.Is(statErr, os.ErrNotExist) {
		raw, _ := os.ReadFile(logPath)
		t.Fatalf("custom root executed agy unexpectedly: %s (err=%v)", raw, statErr)
	}

	// 3. Explicit root pointing to the daemon's default root succeeds.
	dExplicitDefault, err := agy.New(agy.Config{Bin: bin, Root: defaultRoot})
	if err != nil {
		t.Fatal(err)
	}
	got, err := dExplicitDefault.UsageFor(t.Context(), "antigravity")
	if err != nil || len(got) != 1 || got[0].Item != "gemini-5h" {
		t.Fatalf("explicit default root = (%+v, %v), want 1 gemini-5h quota", got, err)
	}

	// 4. Untrusted storage root (world-writable after New) fails closed without invoking agy.
	if err := os.Chmod(defaultRoot, 0o777); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(defaultRoot, 0o700) }()
	before, _ := os.ReadFile(logPath)
	if got, err := dExplicitDefault.UsageFor(t.Context(), "antigravity"); got != nil || !errors.Is(err, driver.ErrUnavailable) {
		t.Fatalf("untrusted root = (%+v, %v), want ErrUnavailable", got, err)
	}
	after, _ := os.ReadFile(logPath)
	if string(before) != string(after) {
		t.Fatalf("untrusted root executed agy unexpectedly")
	}
}

func TestUsageCancelledContextSkipsExecution(t *testing.T) {
	r := newUsageRig(t)
	r.setConfig(t, map[string]any{"stdout": `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[]}}}`})

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	got, err := r.d.UsageFor(ctx, "antigravity")
	if got != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("UsageFor(canceled) = (%+v, %v), want context.Canceled", got, err)
	}
	if calls := r.calls(t); len(calls) != 0 {
		t.Fatalf("canceled context executed subprocess: %+v", calls)
	}
}

func TestUsageSanitizesANSIAndControlLabels(t *testing.T) {
	r := newUsageRig(t)
	r.setConfig(t, map[string]any{"stdout": `{
		"status": "SUCCESS",
		"command": {
			"name": "usage",
			"data": {
				"groups": [
					{
						"name": "\u001b[31mGemini\nModels\t",
						"buckets": [
							{"id": "gemini-5h", "window": "5h", "remaining_fraction": 0.5}
						]
					},
					{
						"name": "\u001b[31msecret",
						"buckets": [
							{"id": "fallback-weekly", "window": "weekly", "remaining_fraction": 0.25}
						]
					}
				]
			}
		}
	}`})
	got, err := r.d.UsageFor(t.Context(), "antigravity")
	if err != nil {
		t.Fatalf("UsageFor: %v", err)
	}
	if len(got) != 2 || got[0].Label != "Gemini Models 5h" || got[1].Label != "Antigravity 7d" {
		t.Fatalf("sanitized labels = %+v", got)
	}
}

func TestUsageItemStabilityAcrossSiblingChanges(t *testing.T) {
	r := newUsageRig(t)

	findByLabel := func(t *testing.T, plans []driver.PlanQuota, label string) driver.PlanQuota {
		t.Helper()
		for _, p := range plans {
			if p.Label == label {
				return p
			}
		}
		t.Fatalf("missing plan with label %q in %+v", label, plans)
		return driver.PlanQuota{}
	}

	const allPresent = `{
		"status": "SUCCESS",
		"command": {
			"name": "usage",
			"data": {
				"groups": [
					{
						"name": "Gemini Models",
						"buckets": [
							{"id": "gemini-5h", "window": "5h", "remaining_fraction": 0.9},
							{"id": "pool_alpha", "window": "weekly", "remaining_fraction": 0.8},
							{"id": "pool-alpha", "window": "monthly", "remaining_fraction": 0.7},
							{"id": "shared-id", "window": "daily", "remaining_fraction": 0.6},
							{"window": "quarterly", "remaining_fraction": 0.5}
						]
					},
					{
						"name": "Claude and GPT models",
						"buckets": [
							{"id": "shared-id", "window": "daily", "remaining_fraction": 0.4}
						]
					}
				]
			}
		}
	}`

	r.setConfig(t, map[string]any{"stdout": allPresent})
	initial, err := r.d.UsageFor(t.Context(), "antigravity")
	if err != nil {
		t.Fatalf("initial UsageFor: %v", err)
	}
	if len(initial) != 6 {
		t.Fatalf("expected 6 plans, got %d: %+v", len(initial), initial)
	}

	wantGem5h := findByLabel(t, initial, "Gemini Models 5h").Item
	wantPoolAlpha := findByLabel(t, initial, "Gemini Models 7d").Item
	wantPoolDash := findByLabel(t, initial, "Gemini Models monthly").Item
	wantGemShared := findByLabel(t, initial, "Gemini Models daily").Item
	wantAnon := findByLabel(t, initial, "Gemini Models quarterly").Item
	want3pShared := findByLabel(t, initial, "Claude and GPT models daily").Item

	if wantGem5h != "gemini-5h" {
		t.Fatalf("canonical gemini-5h item = %q, want gemini-5h", wantGem5h)
	}
	seen := map[string]bool{}
	for _, it := range []string{wantGem5h, wantPoolAlpha, wantPoolDash, wantGemShared, wantAnon, want3pShared} {
		if seen[it] {
			t.Fatalf("duplicate initial item %q in %+v", it, initial)
		}
		seen[it] = true
	}

	// Sibling disappearance, disabling, and missing fraction must NEVER alter surviving Items.
	mutations := []struct {
		name string
		body string
	}{
		{
			name: "siblings_disappear",
			body: `{
				"status": "SUCCESS",
				"command": {
					"name": "usage",
					"data": {
						"groups": [
							{
								"name": "Gemini Models",
								"buckets": [
									{"id": "gemini-5h", "window": "5h", "remaining_fraction": 0.85},
									{"id": "pool_alpha", "window": "weekly", "remaining_fraction": 0.75},
									{"id": "shared-id", "window": "daily", "remaining_fraction": 0.55},
									{"window": "quarterly", "remaining_fraction": 0.45}
								]
							}
						]
					}
				}
			}`,
		},
		{
			name: "siblings_disabled",
			body: `{
				"status": "SUCCESS",
				"command": {
					"name": "usage",
					"data": {
						"groups": [
							{
								"name": "Gemini Models",
								"buckets": [
									{"id": "gemini-5h", "window": "5h", "remaining_fraction": 0.85},
									{"id": "pool_alpha", "window": "weekly", "remaining_fraction": 0.75},
									{"id": "pool-alpha", "window": "monthly", "remaining_fraction": 0.7, "disabled": true},
									{"id": "shared-id", "window": "daily", "remaining_fraction": 0.55},
									{"window": "quarterly", "remaining_fraction": 0.45}
								]
							},
							{
								"name": "Claude and GPT models",
								"buckets": [
									{"id": "shared-id", "window": "daily", "remaining_fraction": 0.4, "disabled": true}
								]
							}
						]
					}
				}
			}`,
		},
		{
			name: "siblings_lose_fraction",
			body: `{
				"status": "SUCCESS",
				"command": {
					"name": "usage",
					"data": {
						"groups": [
							{
								"name": "Gemini Models",
								"buckets": [
									{"id": "gemini-5h", "window": "5h", "remaining_fraction": 0.85},
									{"id": "pool_alpha", "window": "weekly", "remaining_fraction": 0.75},
									{"id": "pool-alpha", "window": "monthly", "remaining_fraction": null},
									{"id": "shared-id", "window": "daily", "remaining_fraction": 0.55},
									{"window": "quarterly", "remaining_fraction": 0.45}
								]
							},
							{
								"name": "Claude and GPT models",
								"buckets": [
									{"id": "shared-id", "window": "daily"}
								]
							}
						]
					}
				}
			}`,
		},
	}

	for _, tc := range mutations {
		t.Run(tc.name, func(t *testing.T) {
			r.setConfig(t, map[string]any{"stdout": tc.body})
			got, err := r.d.UsageFor(t.Context(), "antigravity")
			if err != nil {
				t.Fatalf("UsageFor: %v", err)
			}
			if len(got) != 4 {
				t.Fatalf("expected 4 surviving plans, got %d: %+v", len(got), got)
			}
			if gotItem := findByLabel(t, got, "Gemini Models 5h").Item; gotItem != wantGem5h {
				t.Errorf("gemini-5h item drifted: got %q want %q", gotItem, wantGem5h)
			}
			if gotItem := findByLabel(t, got, "Gemini Models 7d").Item; gotItem != wantPoolAlpha {
				t.Errorf("pool_alpha item drifted when colliding sibling changed: got %q want %q", gotItem, wantPoolAlpha)
			}
			if gotItem := findByLabel(t, got, "Gemini Models daily").Item; gotItem != wantGemShared {
				t.Errorf("shared-id item drifted when cross-group sibling changed: got %q want %q", gotItem, wantGemShared)
			}
			if gotItem := findByLabel(t, got, "Gemini Models quarterly").Item; gotItem != wantAnon {
				t.Errorf("anonymous item drifted: got %q want %q", gotItem, wantAnon)
			}
		})
	}

	// When siblings reappear, all six Items must match the initial poll exactly.
	r.setConfig(t, map[string]any{"stdout": allPresent})
	reappeared, err := r.d.UsageFor(t.Context(), "antigravity")
	if err != nil {
		t.Fatalf("reappeared UsageFor: %v", err)
	}
	if !reflect.DeepEqual(reappeared, initial) {
		t.Fatalf("reappeared plans differed from initial:\ngot:  %+v\nwant: %+v", reappeared, initial)
	}
}

func TestUsageUnknownIdentifierPrivacy(t *testing.T) {
	r := newUsageRig(t)

	const (
		uuidID     = "550e8400-e29b-41d4-a716-446655440000"
		compactUID = "550e8400e29b41d4a716446655440000"
		gaiaID     = "104857629384756192834"
		acctID     = "acct_9f8e7d6c5b4a"
		userID     = "user-987654"
		orgID      = "org-acme-42"
		opaqueHex  = "9f8e7d6c5b4a"
		unknownID  = "tenant-internal-pool-weekly"
	)

	r.setConfig(t, map[string]any{"stdout": `{
		"status": "SUCCESS",
		"command": {
			"name": "usage",
			"data": {
				"groups": [
					{
						"name": "Gemini Models",
						"buckets": [
							{"id": "gemini-5h", "window": "5h", "remaining_fraction": 0.9},
							{"id": "gemini-weekly", "window": "weekly", "remaining_fraction": 0.8},
							{"id": "` + uuidID + `", "window": "5h", "remaining_fraction": 0.7},
							{"id": "` + gaiaID + `", "window": "weekly", "remaining_fraction": 0.6},
							{"id": "` + acctID + `", "window": "` + uuidID + `", "remaining_fraction": 0.5},
							{"id": "` + unknownID + `", "name": "` + opaqueHex + `", "remaining_fraction": 0.4}
						]
					},
					{
						"name": "Claude and GPT models",
						"buckets": [
							{"id": "3p-5h", "window": "5h", "remaining_fraction": 0.95},
							{"id": "3p-weekly", "window": "weekly", "remaining_fraction": 0.85}
						]
					},
					{
						"name": "Gemini 4 Argon",
						"buckets": [
							{"id": "gemini-argon-wtu-weekly", "window": "weekly", "remaining_fraction": 0.5}
						]
					},
					{
						"name": "` + uuidID + `",
						"buckets": [
							{"id": "` + userID + `", "window": "weekly", "remaining_fraction": 0.3}
						]
					},
					{
						"name": "` + gaiaID + `",
						"buckets": [
							{"window": "5h", "remaining_fraction": 0.2}
						]
					},
					{
						"name": "` + orgID + `",
						"buckets": [
							{"id": "` + compactUID + `", "window": "weekly", "remaining_fraction": 0.1}
						]
					}
				]
			}
		}
	}`})

	got, err := r.d.UsageFor(t.Context(), "antigravity")
	if err != nil {
		t.Fatalf("UsageFor: %v", err)
	}
	if len(got) != 12 {
		t.Fatalf("expected 12 plans, got %d: %+v", len(got), got)
	}

	// Canonical public IDs remain readable.
	byItem := map[string]driver.PlanQuota{}
	for _, p := range got {
		byItem[p.Item] = p
	}
	for _, wantCanon := range []string{"gemini-5h", "gemini-weekly", "3p-5h", "3p-weekly"} {
		if _, ok := byItem[wantCanon]; !ok {
			t.Errorf("canonical public item %q missing from %+v", wantCanon, got)
		}
	}

	// Future public model group stays readable in Label while unrecognized ID stays opaque in Item.
	argon := got[8]
	if argon.Label != "Gemini 4 Argon 7d" {
		t.Errorf("future group label = %q, want %q", argon.Label, "Gemini 4 Argon 7d")
	}
	if !strings.HasPrefix(argon.Item, "bucket.") || strings.Contains(argon.Item, "argon") {
		t.Errorf("unrecognized bucket ID leaked into Item: %q", argon.Item)
	}

	// None of the private/UUID/numeric/internal identifiers may appear in ANY Item or Label.
	forbidden := []string{
		"550e8400", "446655440000", "104857629384756192834",
		"acct", "9f8e7d6c", "user-987654", "987654",
		"org-acme", "acme", "tenant-internal",
	}
	itemKeyRe := regexp.MustCompile(`^[A-Za-z0-9._-]{1,96}$`)
	for _, p := range got {
		if !itemKeyRe.MatchString(p.Item) {
			t.Errorf("invalid item key %q", p.Item)
		}
		lowItem := strings.ToLower(p.Item)
		lowLabel := strings.ToLower(p.Label)
		for _, bad := range forbidden {
			if strings.Contains(lowItem, bad) {
				t.Errorf("private/unknown marker %q leaked into Item %q (plan=%+v)", bad, p.Item, p)
			}
			if strings.Contains(lowLabel, bad) {
				t.Errorf("private/unknown marker %q leaked into Label %q (plan=%+v)", bad, p.Label, p)
			}
		}
	}

	// Groups whose names were UUID/Gaia/org IDs must fall back to readable public labels.
	if got[9].Label != "Antigravity 7d" || got[10].Label != "Antigravity 5h" || got[11].Label != "Antigravity 7d" {
		t.Errorf("private group labels did not fall back safely: %+v", got[9:12])
	}
	// Buckets whose window/name were UUID/hex must drop the private window tag.
	if got[4].Label != "Gemini Models" || got[5].Label != "Gemini Models" {
		t.Errorf("private window/name leaked or distorted label: %+v", got[4:6])
	}
}
