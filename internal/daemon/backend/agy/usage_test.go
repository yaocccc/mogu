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
    for _ in range(32):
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
	t.Parallel()
	home := t.TempDir()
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
