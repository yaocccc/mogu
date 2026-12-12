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
}

func newFakeQuota(t *testing.T) *fakeQuota {
	return &fakeQuota{t: t, status: map[string]int{"chatgpt.com": 200, "api.anthropic.com": 200},
		body:  map[string]string{"chatgpt.com": codexBody, "api.anthropic.com": claudeBody},
		calls: map[string]int{}, auth: map[string]string{}, entered: make(chan struct{}, 16)}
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
	t.Cleanup(daemon.SetUsage(q, interval)) // runs after the server is closed
	if edit == nil {
		edit = func(*daemon.Config) {}
	}
	return setupWith(t, "", edit)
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
		var out []proto.UsagePlans
		for _, f := range w.events {
			if f.Event == proto.EventUsageChanged {
				var u proto.UsagePlans
				if err := json.Unmarshal(f.Data, &u); err != nil {
					w.t.Fatal(err)
				}
				out = append(out, u)
			}
		}
		if len(out) >= n {
			return out
		}
		w.read()
	}
}

func plans(w *wire) []view.PlanQuota {
	w.t.Helper()
	id := w.send(proto.MethodUsagePlans, nil)
	f := func() proto.Frame {
		for {
			if f, ok := w.replies[id]; ok {
				delete(w.replies, id)
				return f
			}
			w.read()
		}
	}()
	for _, s := range usageSecrets {
		if strings.Contains(string(f.Result), s) {
			w.t.Fatal("usage.plans leaks a credential")
		}
	}
	if f.Error != nil || !strings.Contains(string(f.Result), `"plans":[`) {
		w.t.Fatalf("usage.plans: %s %v", f.Result, f.Error)
	}
	var u proto.UsagePlans
	if err := json.Unmarshal(f.Result, &u); err != nil {
		w.t.Fatal(err)
	}
	return u.Plans
}

func eventually(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		require.That(t, !time.Now().After(deadline), "condition not reached")
		time.Sleep(10 * time.Millisecond)
	}
}

func float(v *float64) float64 {
	if v == nil {
		return -1
	}
	return *v
}

func TestPlanUsageMatchesPiGouiAndBroadcastsOnlyChanges(t *testing.T) {
	q := newFakeQuota(t)
	f := setupUsage(t, q, 30*time.Millisecond, nil)
	writeAuth(t, f.agent, loggedIn("FAKE-CX-ACCESS", "FAKE-CL-ACCESS"))
	time.Sleep(150 * time.Millisecond)
	require.That(t, q.count("chatgpt.com")+q.count("api.anthropic.com") == 0, "queried without a connected client")
	w := f.connect(t)
	got := usageEvents(w, 2)[1].Plans
	reset := time.Date(2096, 10, 2, 7, 6, 40, 0, time.UTC).UnixMilli()
	want := []view.PlanQuota{
		{Label: "Codex", Short: "Cx", RemainingPercent: ptr(80.2), ResetAt: 4000000000 * 1000, Credits: ptr(82334)},
		{Label: "Claude", Short: "Cl", RemainingPercent: ptr(70), ResetAt: reset},
		{Label: "Opus[31m", RemainingPercent: ptr(50), ResetAt: reset},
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
	// (ordered after every earlier event) still follows exactly two events.
	n := q.count("chatgpt.com")
	eventually(t, func() bool { return q.count("chatgpt.com") >= n+3 && q.count("api.anthropic.com") >= n+3 })
	require.That(t, reflect.DeepEqual(plans(w), want) && len(usageEvents(w, 2)) == 2, "unchanged usage was broadcast again")
	// A new client gets the current list at once.
	require.That(t, reflect.DeepEqual(plans(f.connect(t)), want), "new client did not get the current list")
	q.set("chatgpt.com", 200, strings.Replace(codexBody, "19.8", "50", 1))
	third := usageEvents(w, 3)[2].Plans
	require.Thatf(t, float(third[0].RemainingPercent) == 50 && len(third) == 3, "change not broadcast: %+v", third)
	noSecrets(t, w)
}

func TestPlanUsageEmptyWhenLoggedOutOrDisabled(t *testing.T) {
	t.Run("logged out", func(t *testing.T) {
		q := newFakeQuota(t)
		f := setupUsage(t, q, 20*time.Millisecond, nil)
		w := f.connect(t)
		time.Sleep(100 * time.Millisecond)
		if p := plans(w); len(p) != 0 || q.count("chatgpt.com")+q.count("api.anthropic.com") != 0 {
			t.Fatalf("plans %+v without a login", p)
		}
	})
	t.Run("disabled", func(t *testing.T) {
		q := newFakeQuota(t)
		state := filepath.Join(t.TempDir(), "state")
		f := setupUsage(t, q, 20*time.Millisecond, func(c *daemon.Config) { c.NoPlanUsage, c.StateDir = true, state })
		writeAuth(t, f.agent, loggedIn("FAKE-CX-ACCESS", "FAKE-CL-ACCESS"))
		w := f.connect(t)
		time.Sleep(100 * time.Millisecond)
		if p := plans(w); len(p) != 0 || q.count("chatgpt.com")+q.count("api.anthropic.com") != 0 {
			t.Fatalf("disabled plan usage still queried: %+v", p)
		}
		if _, err := os.Lstat(filepath.Join(state, "cache")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("disabled plan usage touched the cache: %v", err)
		}
	})
}

func TestPlanUsageFallsBackToCacheAndDropsOldAccounts(t *testing.T) {
	// pi-goui's shared cache is neither read, written nor removed.
	home := t.TempDir()
	t.Setenv("HOME", home)
	legacy := filepath.Join(home, ".pi", "cache", "pi-goui")
	legacyFiles := map[string]string{}
	for _, dir := range []string{"quota-v1", "claude-quota-v1"} {
		require.NoError(t, os.MkdirAll(filepath.Join(legacy, dir), 0700))
		name := filepath.Join(legacy, dir, "legacy.json")
		legacyFiles[name] = `{"legacy":true}`
		require.NoError(t, os.WriteFile(name, []byte(legacyFiles[name]), 0600))
	}
	state := filepath.Join(t.TempDir(), "state")
	q := newFakeQuota(t)
	f := setupUsage(t, q, 20*time.Millisecond, func(c *daemon.Config) { c.StateDir = state })
	writeAuth(t, f.agent, loggedIn("FAKE-CX-ACCESS", "FAKE-CL-ACCESS"))
	w := f.connect(t)
	// The providers load and refresh independently. A startup cache read
	// can publish a partial list before both fake fetches have completed.
	usageEvents(w, 2)
	var want []view.PlanQuota
	eventually(t, func() bool {
		want = plans(w)
		return len(want) == 3 && float(want[0].RemainingPercent) == 80.2 && float(want[1].RemainingPercent) == 70 && float(want[2].RemainingPercent) == 50
	})
	f.s.Close()
	for _, dir := range []string{"quota-v1", "claude-quota-v1"} {
		if m, _ := filepath.Glob(filepath.Join(state, "cache", dir, "*.json")); len(m) != 1 {
			t.Fatalf("%s: %d cache files in the state directory", dir, len(m))
		}
	}

	// A failing provider falls back to the private cache of the same login.
	q2 := newFakeQuota(t)
	q2.set("chatgpt.com", 503, "FAKE-CX-ACCESS error body")
	q2.set("api.anthropic.com", 503, "FAKE-CL-ACCESS error body")
	f2 := setupUsage(t, q2, 20*time.Millisecond, func(c *daemon.Config) { c.AgentDir, c.StateDir = f.agent, state })
	w2 := f2.connect(t)
	eventually(t, func() bool { return q2.count("chatgpt.com") > 1 && q2.count("api.anthropic.com") > 1 })
	if got := plans(w2); !reflect.DeepEqual(got, want) {
		t.Fatalf("cache fallback: %+v want %+v", got, want)
	}

	// Another account never sees the old account's cached numbers.
	writeAuth(t, f.agent, loggedIn("FAKE-CX-OTHER", "FAKE-CL-OTHER"))
	eventually(t, func() bool {
		p := plans(w2)
		return len(p) == 2 && p[0].RemainingPercent == nil && p[1].RemainingPercent == nil && p[0].Credits == nil
	})

	// Logging out removes the plans.
	writeAuth(t, f.agent, map[string]any{})
	eventually(t, func() bool { return len(plans(w2)) == 0 })
	noSecrets(t, w2)

	for name, data := range legacyFiles {
		if got, err := os.ReadFile(name); err != nil || string(got) != data {
			t.Fatalf("legacy cache %s changed: %v", name, err)
		}
		if m, _ := filepath.Glob(filepath.Join(filepath.Dir(name), "*")); len(m) != 1 {
			t.Fatalf("legacy cache directory written: %v", m)
		}
	}
}

// Without a state directory (tests, embedding) there is no disk cache: a
// failing provider has nothing to fall back to and nothing is written.
func TestPlanUsageWithoutStateDirHasNoDiskCache(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	q := newFakeQuota(t)
	f := setupUsage(t, q, 20*time.Millisecond, nil)
	writeAuth(t, f.agent, loggedIn("FAKE-CX-ACCESS", "FAKE-CL-ACCESS"))
	w := f.connect(t)
	usageEvents(w, 2)
	f.s.Close()

	q2 := newFakeQuota(t)
	q2.set("chatgpt.com", 503, "")
	q2.set("api.anthropic.com", 503, "")
	f2 := setupUsage(t, q2, 20*time.Millisecond, func(c *daemon.Config) { c.AgentDir = f.agent })
	w2 := f2.connect(t)
	eventually(t, func() bool { return q2.count("chatgpt.com") > 1 && q2.count("api.anthropic.com") > 1 })
	for _, p := range plans(w2) {
		require.Thatf(t, p.RemainingPercent == nil, "cached numbers without a cache: %+v", p)
	}
	for _, dir := range []string{home, f.root, f.agent} {
		if m, _ := filepath.Glob(filepath.Join(dir, "*", "*quota-v1")); len(m) != 0 {
			t.Fatalf("quota cache written: %v", m)
		}
	}
	if _, err := os.Lstat(filepath.Join(home, ".pi", "cache")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("HOME cache touched: %v", err)
	}
}

func TestPlanUsageCloseCancelsRequests(t *testing.T) {
	q := newFakeQuota(t)
	q.block = true
	f := setupUsage(t, q, time.Minute, nil)
	writeAuth(t, f.agent, loggedIn("FAKE-CX-ACCESS", "FAKE-CL-ACCESS"))
	f.connect(t)
	<-q.entered
	<-q.entered
	done := make(chan struct{})
	go func() { f.s.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not cancel the quota requests")
	}
}

func ptr(v float64) *float64 { return &v }
