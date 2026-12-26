//go:build linux

package daemon_test

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

// Fake credentials: they must never appear in any frame sent to a client.
var usageSecrets = []string{"FAKE-CX-ACCESS", "FAKE-CX-ACCOUNT", "FAKE-CL-ACCESS", "FAKE-CX-OTHER", "FAKE-CL-OTHER"}

const (
	codexBody  = `{"rate_limit":{"secondary_window":{"limit_window_seconds":604800,"used_percent":19.8,"reset_at":4000000000}},"credits":{"has_credits":true,"balance":"82334"}}`
	claudeBody = `{"seven_day":{"utilization":30,"resets_at":"2096-10-02T07:06:40Z"},"limits":[{"kind":"weekly_scoped","percent":50,"resets_at":"2096-10-02T07:06:40Z","scope":{"model":{"display_name":"Opus\u001b[31m"}}}]}`
)

// fakeQuota answers the two fixed endpoints; any other host fails the test.
type fakeQuota struct {
	t       *testing.T
	mu      sync.Mutex
	status  map[string]int
	body    map[string]string
	block   bool
	entered chan struct{}
	calls   map[string]int
	auth    map[string]string
	seen    map[string]bool // fake credentials sent to either quota endpoint
}

func newFakeQuota(t *testing.T) *fakeQuota {
	return &fakeQuota{t: t, status: map[string]int{"chatgpt.com": 200, "api.anthropic.com": 200},
		body:  map[string]string{"chatgpt.com": codexBody, "api.anthropic.com": claudeBody},
		calls: map[string]int{}, auth: map[string]string{}, seen: map[string]bool{}, entered: make(chan struct{}, 16)}
}

func (q *fakeQuota) RoundTrip(r *http.Request) (*http.Response, error) {
	host := r.URL.Host
	if r.URL.Scheme != "https" || (host != "chatgpt.com" && host != "api.anthropic.com") {
		q.t.Errorf("request to unexpected endpoint %s", r.URL.Redacted())
		return nil, errors.New("blocked")
	}
	q.mu.Lock()
	q.calls[host]++
	q.auth[host] = r.Header.Get("Authorization")
	q.seen[q.auth[host]] = true
	status, body, block := q.status[host], q.body[host], q.block
	q.mu.Unlock()
	if block {
		q.entered <- struct{}{}
		<-r.Context().Done()
		return nil, r.Context().Err()
	}
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func (q *fakeQuota) set(host string, status int, body string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.status[host], q.body[host] = status, body
}

func (q *fakeQuota) count(host string) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.calls[host]
}

func (q *fakeQuota) sent(h string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.seen[h]
}

func (q *fakeQuota) total() int { return q.count("chatgpt.com") + q.count("api.anthropic.com") }

func writeAuth(t *testing.T, agent string, v any) {
	t.Helper()
	require.NoError(t, os.MkdirAll(agent, 0700))
	b, _ := json.Marshal(v)
	require.NoError(t, os.WriteFile(filepath.Join(agent, "auth.json"), b, 0600))
}

func loggedIn(cx, cl string) map[string]any {
	future := time.Now().Add(24 * time.Hour).UnixMilli()
	return map[string]any{
		"openai-codex": map[string]any{"type": "oauth", "access": cx, "accountId": strings.Replace(cx, "ACCESS", "ACCOUNT", 1), "expires": future},
		"anthropic":    map[string]any{"type": "oauth", "access": cl, "expires": future},
	}
}

// setupUsage starts a daemon whose quota requests go to q, polling every interval.
func setupUsage(t *testing.T, q http.RoundTripper, interval time.Duration, edit func(*daemon.Config)) fixture {
	t.Helper()
	root := t.TempDir()
	agent := filepath.Join(root, "agent")
	bin := fixtureScript(t, fakeRPCScript)
	cfg := daemon.Config{Token: "secret", Cwd: root, BackendConfigs: daemon.FixturePiBackend(agent, bin)}
	daemon.SetConfigUsage(&cfg, q, interval)
	if edit != nil {
		edit(&cfg)
	}
	return fixture{root: root, agent: agent}.serve(t, cfg)
}

func noSecrets(t *testing.T, w *wire) {
	t.Helper()
	for _, f := range w.events {
		for _, s := range usageSecrets {
			require.Thatf(t, !strings.Contains(string(f.Data), s), "event %s leaks a credential", f.Event)
		}
	}
}

// usageEvents reads until n usage.changed events arrived and returns them all.
func usageEvents(w *wire, n int) []proto.UsagePlans {
	w.t.Helper()
	for {
		out := decodedWireEvents[proto.UsagePlans](w.t, w.events, proto.EventUsageChanged)
		if len(out) >= n {
			return out
		}
		w.read()
	}
}

func plans(w *wire) []view.PlanQuota {
	w.t.Helper()
	raw := callResult[json.RawMessage](w, proto.MethodUsagePlans, nil)
	for _, s := range usageSecrets {
		require.That(w.t, !strings.Contains(string(raw), s), "usage.plans leaks a credential")
	}
	require.Thatf(w.t, strings.Contains(string(raw), `"plans":[`), "usage.plans: %s", raw)
	var u proto.UsagePlans
	require.NoError(w.t, json.Unmarshal(raw, &u))
	return u.Plans
}

func eventually(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	delay := time.Millisecond
	for !ok() {
		require.That(t, !time.Now().After(deadline), "condition not reached")
		time.Sleep(delay)
		delay = min(delay*2, 10*time.Millisecond)
	}
}

func float(v *float64) float64 {
	if v == nil {
		return -1
	}
	return *v
}

func TestPlanUsageBroadcastsOnlyChanges(t *testing.T) {
	t.Parallel()
	q := newFakeQuota(t)
	f := setupUsage(t, q, 10*time.Millisecond, nil)
	writeAuth(t, f.agent, loggedIn("FAKE-CX-ACCESS", "FAKE-CL-ACCESS"))
	w := f.connect(t)
	w.call(proto.MethodDaemonInfo, nil, nil)
	require.That(t, f.s.UsageActiveCount() == 0 && q.total() == 0, "queried without a subscription")
	require.That(t, len(plans(w)) == 0, "first reply should precede the first poll")
	// Each provider publishes independently, in either arrival order.
	got := usageEvents(w, 2)[1].Plans
	reset := time.Date(2096, 10, 2, 7, 6, 40, 0, time.UTC).UnixMilli()
	want := []view.PlanQuota{
		{InstanceID: "pi", Provider: "openai-codex", Item: "codex", Label: "Codex", Short: "❯", Logo: "hex-knot", WindowMinutes: 10080, RemainingPercent: ptr(80.2), ResetAt: 4000000000 * 1000},
		{InstanceID: "pi", Provider: "openai-codex", Item: "codex.credits", Label: "Codex credits", Logo: "hex-knot", Credits: ptr(82334)},
		{InstanceID: "pi", Provider: "anthropic", Item: "claude", Label: "Claude", Short: "✳", Logo: "starburst", WindowMinutes: 10080, RemainingPercent: ptr(70), ResetAt: reset},
		{InstanceID: "pi", Provider: "anthropic", Item: "claude.model.opus-31m", Label: "Opus[31m", Short: "✳", Logo: "starburst", WindowMinutes: 10080, RemainingPercent: ptr(50), ResetAt: reset},
	}
	if !reflect.DeepEqual(got, want) {
		b, _ := json.Marshal(got)
		t.Fatalf("plans %s", b)
	}
	q.mu.Lock()
	if q.auth["chatgpt.com"] != "Bearer FAKE-CX-ACCESS" || q.auth["api.anthropic.com"] != "Bearer FAKE-CL-ACCESS" {
		t.Error("wrong credentials sent")
	}
	q.mu.Unlock()
	// Unchanged polls broadcast nothing: after several more polls the reply
	// (ordered after every earlier event) still follows one event per provider.
	n := q.count("chatgpt.com")
	eventually(t, func() bool { return q.count("chatgpt.com") >= n+3 && q.count("api.anthropic.com") >= n+3 })
	require.That(t, reflect.DeepEqual(plans(w), want) && len(usageEvents(w, 2)) == 2, "unchanged usage was broadcast again")
	// A new client gets the current list at once.
	require.That(t, reflect.DeepEqual(plans(f.connect(t)), want), "new client did not get the current list")
	q.set("chatgpt.com", 200, strings.Replace(codexBody, "19.8", "50", 1))
	second := usageEvents(w, 3)[2].Plans
	require.Thatf(t, len(second) == 4 && float(second[0].RemainingPercent) == 50 && float(second[1].Credits) == 82334, "change not broadcast: %+v", second)
	noSecrets(t, w)
}

func TestPlanUsageEmptyWhenLoggedOutOrDisabled(t *testing.T) {
	t.Parallel()
	t.Run("logged out", func(t *testing.T) {
		t.Parallel()
		q := newFakeQuota(t)
		f := setupUsage(t, q, 5*time.Millisecond, nil)
		w := f.connect(t)
		plans(w)
		time.Sleep(25 * time.Millisecond)
		p := plans(w)
		require.Thatf(t, len(p) == 0 && q.total() == 0, "unexpected quota request or plans: %+v", p)
	})
	t.Run("disabled", func(t *testing.T) {
		t.Parallel()
		q := newFakeQuota(t)
		state := filepath.Join(t.TempDir(), "state")
		f := setupUsage(t, q, 5*time.Millisecond, func(c *daemon.Config) { c.NoPlanUsage, c.StateDir = true, state })
		writeAuth(t, f.agent, loggedIn("FAKE-CX-ACCESS", "FAKE-CL-ACCESS"))
		w := f.connect(t)
		p := plans(w)
		require.Thatf(t, len(p) == 0 && f.s.UsageActiveCount() == 0 && q.total() == 0, "unexpected quota request or plans: %+v", p)
		_, err := os.Lstat(filepath.Join(state, "cache"))
		require.Thatf(t, errors.Is(err, os.ErrNotExist), "disabled plan usage touched the cache: %v", err)
	})
}

func TestPlanUsageFallsBackToCacheAndDropsOldAccounts(t *testing.T) {
	// Another client's cache must remain untouched.
	home := t.TempDir()
	t.Setenv("HOME", home)
	other := filepath.Join(home, ".pi", "cache", "other-client")
	otherFiles := map[string]string{}
	for _, dir := range []string{"quota-v1", "claude-quota-v1"} {
		require.NoError(t, os.MkdirAll(filepath.Join(other, dir), 0700))
		name := filepath.Join(other, dir, "snapshot.json")
		otherFiles[name] = `{"external":true}`
		require.NoError(t, os.WriteFile(name, []byte(otherFiles[name]), 0600))
	}
	state := filepath.Join(t.TempDir(), "state")
	q := newFakeQuota(t)
	f := setupUsage(t, q, 10*time.Millisecond, func(c *daemon.Config) { c.StateDir = state })
	writeAuth(t, f.agent, loggedIn("FAKE-CX-ACCESS", "FAKE-CL-ACCESS"))
	w := f.connect(t)
	plans(w)
	want := usageEvents(w, 2)[1].Plans
	require.That(t, len(want) == 4 && float(want[0].RemainingPercent) == 80.2 && float(want[1].Credits) == 82334 && float(want[2].RemainingPercent) == 70 && float(want[3].RemainingPercent) == 50, "incomplete initial poll")
	f.s.Close()
	for _, dir := range []string{"quota-v1", "claude-quota-v1"} {
		m, _ := filepath.Glob(filepath.Join(state, "cache", dir, "*.json"))
		require.Thatf(t, len(m) == 1, "%s: %d cache files in the state directory", dir, len(m))
	}

	// A failing provider falls back to the private cache of the same login.
	q2 := newFakeQuota(t)
	q2.set("chatgpt.com", 503, "FAKE-CX-ACCESS error body")
	q2.set("api.anthropic.com", 503, "FAKE-CL-ACCESS error body")
	f2 := setupUsage(t, q2, 10*time.Millisecond, func(c *daemon.Config) { c.BackendConfigs[0].Root, c.StateDir = f.agent, state })
	w2 := f2.connect(t)
	require.That(t, len(plans(w2)) == 0, "read cache before subscription")
	eventually(t, func() bool { return q2.count("chatgpt.com") > 1 && q2.count("api.anthropic.com") > 1 })
	fallback := plans(w2)
	require.Thatf(t, reflect.DeepEqual(fallback, want), "cache fallback: %+v want %+v", fallback, want)

	// Another Codex account never sees the old account's cached numbers:
	// without its own cache the failed group reports nothing, while Claude
	// keeps its cached rows.
	writeAuth(t, f.agent, loggedIn("FAKE-CX-OTHER", "FAKE-CL-ACCESS"))
	eventually(t, func() bool { return reflect.DeepEqual(plans(w2), want[2:]) })

	// Logging out removes the plans.
	writeAuth(t, f.agent, map[string]any{})
	eventually(t, func() bool { return len(plans(w2)) == 0 })
	noSecrets(t, w2)

	for name, data := range otherFiles {
		got, err := os.ReadFile(name)
		require.Thatf(t, err == nil && string(got) == data, "external cache %s changed: %v", name, err)
		m, _ := filepath.Glob(filepath.Join(filepath.Dir(name), "*"))
		require.Thatf(t, len(m) == 1, "external cache directory written: %v", m)
	}
}

// Without a state directory (tests, embedding) there is no disk cache: a
// failing provider has nothing to fall back to and nothing is written.
func TestPlanUsageWithoutStateDirHasNoDiskCache(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	q := newFakeQuota(t)
	f := setupUsage(t, q, 10*time.Millisecond, nil)
	writeAuth(t, f.agent, loggedIn("FAKE-CX-ACCESS", "FAKE-CL-ACCESS"))
	w := f.connect(t)
	plans(w)
	usageEvents(w, 2)
	f.s.Close()

	q2 := newFakeQuota(t)
	q2.set("chatgpt.com", 503, "")
	q2.set("api.anthropic.com", 503, "")
	f2 := setupUsage(t, q2, 10*time.Millisecond, func(c *daemon.Config) { c.BackendConfigs[0].Root = f.agent })
	w2 := f2.connect(t)
	plans(w2)
	eventually(t, func() bool { return q2.count("chatgpt.com") > 1 && q2.count("api.anthropic.com") > 1 })
	// A failed read with no cache reports nothing rather than placeholders.
	got := plans(w2)
	require.Thatf(t, len(got) == 0, "rows without a successful read or cache: %+v", got)
	for _, dir := range []string{home, f.root, f.agent} {
		m, _ := filepath.Glob(filepath.Join(dir, "*", "*quota-v1"))
		require.Thatf(t, len(m) == 0, "quota cache written: %v", m)
	}
	_, err := os.Lstat(filepath.Join(home, ".pi", "cache"))
	require.Thatf(t, errors.Is(err, os.ErrNotExist), "HOME cache touched: %v", err)
}

// A failed read without a cache must neither shrink the built-in usage
// catalog nor stop polling: with the Codex weekly row off and only its
// credits on, a failure hides just that group and the next success brings
// the row back. No usage.plans subscriber keeps the poll alive.
func TestPlanUsageFailureKeepsCatalogAndPolling(t *testing.T) {
	t.Parallel()
	state := pluginWireDir(t)
	q := newFakeQuota(t)
	f := setupUsage(t, q, 10*time.Millisecond, func(c *daemon.Config) { c.StateDir = state })
	writeAuth(t, f.agent, loggedIn("FAKE-CX-ACCESS", "FAKE-CL-ACCESS"))
	w := f.connect(t)
	w.call(proto.MethodUsageSetEnabled, proto.UsageSetEnabledParams{Enabled: true}, nil)
	// shows reports whether the footer has the Claude meters (the Codex
	// weekly row is off) and exactly the given hover rows.
	shows := func(want []view.PluginFooterDetail) bool {
		ft := w.quotaFooter()
		return ft != nil && len(ft.Meters) == 2 && ft.Meters[0].Label == "Claude" && reflect.DeepEqual(ft.Details, want)
	}
	codexSources := func(settings proto.UsageSettings) map[string]bool {
		out := map[string]bool{}
		for _, s := range settings.Sources {
			if s.Provider == "openai-codex" {
				out[s.Item] = s.Enabled
			}
		}
		return out
	}
	wantSources := map[string]bool{"codex": false, "codex.credits": true}
	credits := []view.PluginFooterDetail{{Label: "Codex credits", Value: "82334"}}

	// Sources become visible before the provider saves its first catalog
	// under reloadMu. Each provider finishes that write before its next poll.
	eventually(t, func() bool { return q.count("chatgpt.com") > 1 && q.count("api.anthropic.com") > 1 })
	sources := func() map[string]bool {
		return codexSources(callResult[proto.UsageSettings](w, proto.MethodUsageSettings, nil))
	}
	require.That(t, len(sources()) == 2, "missing Codex sources after initial polls")
	updated := callResult[proto.UsageSettings](w, proto.MethodUsageSetSource, proto.UsageSetSourceParams{
		InstanceID: "pi", Provider: "openai-codex", Item: "codex", Enabled: false})
	require.That(t, updated.Available && updated.Enabled && reflect.DeepEqual(codexSources(updated), wantSources), updated)
	eventually(t, func() bool { return shows(credits) })

	// A new Codex login has no cache; its reads fail while Claude succeeds.
	q.set("chatgpt.com", 503, "FAKE-CX-OTHER error body")
	writeAuth(t, f.agent, loggedIn("FAKE-CX-OTHER", "FAKE-CL-ACCESS"))
	eventually(t, func() bool { return shows(nil) })
	n := q.count("chatgpt.com")
	eventually(t, func() bool { return q.count("chatgpt.com") >= n+3 })
	require.Thatf(t, reflect.DeepEqual(sources(), wantSources), "failure changed the catalog: %v", sources())
	require.That(t, shows(nil), "failed group still shown or Claude lost")

	// Recovery publishes the enabled row again without any other action.
	q.set("chatgpt.com", 200, codexBody)
	eventually(t, func() bool { return shows(credits) })
	require.Thatf(t, reflect.DeepEqual(sources(), wantSources), "recovery changed the catalog: %v", sources())
	require.That(t, !hasEvent(w.events, proto.EventUsageChanged), "test subscribed to usage.plans")
	noSecrets(t, w)
}

func TestPlanUsageCloseCancelsRequests(t *testing.T) {
	t.Parallel()
	q := newFakeQuota(t)
	q.block = true
	f := setupUsage(t, q, time.Minute, nil)
	writeAuth(t, f.agent, loggedIn("FAKE-CX-ACCESS", "FAKE-CL-ACCESS"))
	plans(f.connect(t))
	for range 2 {
		select {
		case <-q.entered:
		case <-time.After(5 * time.Second):
			t.Fatal("subscribed provider was not polled")
		}
	}
	done := make(chan struct{})
	go func() { f.s.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not cancel the quota requests")
	}
}

func ptr(v float64) *float64 { return &v }
