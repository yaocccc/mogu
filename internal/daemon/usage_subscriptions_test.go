//go:build linux

package daemon_test

import (
	"encoding/json"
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

// authLog records which fake credentials reached the quota endpoints.
type authLog struct {
	*fakeQuota
	mu   sync.Mutex
	seen map[string]bool
}

func (a *authLog) RoundTrip(r *http.Request) (*http.Response, error) {
	a.mu.Lock()
	a.seen[r.Header.Get("Authorization")] = true
	a.mu.Unlock()
	return a.fakeQuota.RoundTrip(r)
}

func (a *authLog) sent(h string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.seen[h]
}

func (a *authLog) total() int { return a.count("chatgpt.com") + a.count("api.anthropic.com") }

// twoPi is a daemon with Pi instances "a" and "b", each with its own store.
// "a" has a Codex OAuth login with an email and an Anthropic API key; "b"
// has only an Anthropic OAuth login without a display name.
type twoPi struct {
	fixture
	q      *authLog
	a, b   string
	secret []string
}

func setupTwoPi(t *testing.T, edit func(*daemon.Config)) twoPi {
	t.Helper()
	root := t.TempDir()
	a, b := filepath.Join(root, "store-a"), filepath.Join(root, "store-b")
	future := time.Now().Add(24 * time.Hour).UnixMilli()
	writeAuth(t, a, map[string]any{
		"openai-codex": map[string]any{"type": "oauth", "access": "FAKE-CX-ACCESS", "refresh": "FAKE-CX-REFRESH", "accountId": "FAKE-CX-ACCOUNT", "expires": future, "email": "alice@example.com"},
		"anthropic":    map[string]any{"type": "api_key", "key": "FAKE-CL-KEY"},
	})
	writeAuth(t, b, map[string]any{"anthropic": map[string]any{"type": "oauth", "access": "FAKE-CL-OTHER", "expires": future}})
	bin, err := filepath.Abs("../../tests/fake_rpc.py")
	require.NoError(t, err)
	q := &authLog{fakeQuota: newFakeQuota(t), seen: map[string]bool{}}
	f := setupUsage(t, q, 20*time.Millisecond, func(c *daemon.Config) {
		c.BackendConfigs = []daemon.BackendConfig{
			{ID: "a", Driver: "pi", Enabled: true, Root: a, Bin: bin},
			{ID: "b", Driver: "pi", Enabled: true, Root: b, Bin: bin},
		}
		if edit != nil {
			edit(c)
		}
	})
	secret := append([]string{"FAKE-CX-REFRESH", "FAKE-CL-KEY", a, b}, usageSecrets...)
	return twoPi{f, q, a, b, secret}
}

func (p twoPi) leaks(t *testing.T, what string, b []byte) {
	t.Helper()
	for _, s := range p.secret {
		require.Thatf(t, !strings.Contains(string(b), s), "%s leaks %q: %s", what, s, b)
	}
}

// raw sends method and returns its result, failing on a protocol error.
func (p twoPi) raw(t *testing.T, w *wire, method string) json.RawMessage {
	t.Helper()
	id := w.send(method, nil)
	for {
		if f, ok := w.replies[id]; ok {
			delete(w.replies, id)
			require.Thatf(t, f.Error == nil, "%s: %v", method, f.Error)
			p.leaks(t, method, f.Result)
			return f.Result
		}
		w.read()
	}
}

// await subscribes with method and returns the first snapshot, from the reply
// or a later full-replacement event, that satisfies ok.
func await[T any](t *testing.T, p twoPi, w *wire, method, event string, ok func(T) bool) T {
	t.Helper()
	n := len(w.events)
	var v T
	require.NoError(t, json.Unmarshal(p.raw(t, w, method), &v))
	for !ok(v) {
		for ; n == len(w.events); w.read() {
		}
		e := w.events[n]
		n++
		if e.Event != event {
			continue
		}
		p.leaks(t, event, e.Data)
		v = *new(T)
		require.NoError(t, json.Unmarshal(e.Data, &v))
	}
	return v
}

func eventSince(w *wire, event string, from int) bool {
	for _, e := range w.events[from:] {
		if e.Event == event {
			return true
		}
	}
	return false
}

// quiet asserts that no quota request starts once in-flight polls settle.
func quiet(t *testing.T, q *authLog, what string) {
	t.Helper()
	time.Sleep(100 * time.Millisecond)
	n := q.total()
	time.Sleep(200 * time.Millisecond)
	require.Thatf(t, q.total() == n, "%s: quota still polled (%d -> %d)", what, n, q.total())
}

func polling(t *testing.T, q *authLog) {
	t.Helper()
	n := q.total()
	eventually(t, func() bool { return q.total() > n })
}

func TestUsageSubscriptionsAccounts(t *testing.T) {
	p := setupTwoPi(t, nil)
	w, other := p.connect(t), p.connect(t)
	callResult[proto.DaemonInfo](other, proto.MethodDaemonInfo, nil)
	want := []view.Account{
		{InstanceID: "a", Driver: "pi", Provider: "anthropic", Type: "api_key"},
		{InstanceID: "a", Driver: "pi", Provider: "openai-codex", Type: "oauth", Username: "alice@example.com"},
		{InstanceID: "b", Driver: "pi", Provider: "anthropic", Type: "oauth"},
	}
	accounts := func(w *wire, ok func([]view.Account) bool) []view.Account {
		t.Helper()
		return await(t, p, w, proto.MethodAccountsList, proto.EventAccountsChanged, func(v proto.Accounts) bool {
			require.That(t, v.Accounts != nil, "accounts must be a list")
			return ok(v.Accounts)
		}).Accounts
	}
	is := func(want []view.Account) func([]view.Account) bool {
		return func(v []view.Account) bool { return reflect.DeepEqual(v, want) }
	}
	accounts(w, is(want))
	// Subscribing again is idempotent and answers from the snapshot.
	var again proto.Accounts
	require.NoError(t, json.Unmarshal(p.raw(t, w, proto.MethodAccountsList), &again))
	require.Thatf(t, reflect.DeepEqual(again.Accounts, want), "resubscribe: %+v", again.Accounts)

	// A login change is pushed to the subscriber as a full replacement.
	future := time.Now().Add(24 * time.Hour).UnixMilli()
	writeAuth(t, p.b, map[string]any{"anthropic": map[string]any{"type": "oauth", "access": "FAKE-CL-OTHER", "expires": future, "username": "bob"}})
	want[2].Username = "bob"
	n := len(w.events)
	for !eventSince(w, proto.EventAccountsChanged, n) {
		w.read()
	}
	accounts(w, is(want))
	callResult[proto.DaemonInfo](other, proto.MethodDaemonInfo, nil)
	require.That(t, !eventSince(other, proto.EventAccountsChanged, 0) && !eventSince(other, proto.EventUsageChanged, 0), "unsubscribed connection got data")

	// After accounts.unsubscribe only the remaining subscriber sees changes.
	w.call(proto.MethodAccountsUnsubscribe, nil, nil)
	unsubscribed := len(w.events)
	writeAuth(t, p.b, map[string]any{"anthropic": map[string]any{"type": "oauth", "access": "FAKE-CL-OTHER", "expires": future, "username": "carol"}})
	want[2].Username = "carol"
	accounts(other, is(want))
	callResult[proto.DaemonInfo](w, proto.MethodDaemonInfo, nil)
	require.That(t, !eventSince(w, proto.EventAccountsChanged, unsubscribed), "accounts.changed after accounts.unsubscribe")

	// Account metadata never starts plan usage.
	require.Thatf(t, p.q.total() == 0, "accounts triggered %d quota requests", p.q.total())
	require.That(t, !eventSince(w, proto.EventUsageChanged, 0), "usage.changed without a usage subscription")
}

func TestUsageSubscriptionsPlans(t *testing.T) {
	p := setupTwoPi(t, nil)
	w := p.connect(t)
	callResult[proto.DaemonInfo](w, proto.MethodDaemonInfo, nil)
	time.Sleep(100 * time.Millisecond)
	require.Thatf(t, p.q.total() == 0, "a bare connection triggered %d quota requests", p.q.total())

	both := func(v proto.UsagePlans) bool {
		require.That(t, v.Plans != nil, "plans must be a list")
		var a, b bool
		for _, q := range v.Plans {
			a, b = a || q.InstanceID == "a", b || q.InstanceID == "b"
		}
		return a && b
	}
	got := await(t, p, w, proto.MethodUsagePlans, proto.EventUsageChanged, both).Plans
	// Registry order; each instance only reports its own logins: "a" has no
	// Claude OAuth and "b" has no Codex login.
	seenB := false
	for _, q := range got {
		seenB = seenB || q.InstanceID == "b"
		switch q.InstanceID {
		case "a":
			require.Thatf(t, !seenB && q.Provider == "openai-codex", "instance a out of order or wrong source: %+v", got)
		case "b":
			require.Thatf(t, q.Provider == "anthropic", "instance b wrong source: %+v", got)
		default:
			t.Fatalf("unknown source: %+v", q)
		}
	}
	require.That(t, p.q.sent("Bearer FAKE-CX-ACCESS") && p.q.sent("Bearer FAKE-CL-OTHER"), "each instance must use its own login")
	require.That(t, !p.q.sent("Bearer FAKE-CL-KEY"), "an API key was sent to the OAuth usage endpoint")
	require.That(t, !eventSince(w, proto.EventAccountsChanged, 0), "usage subscription received accounts")

	// Unsubscribing the only subscriber stops polling; resubscribing restarts
	// it and answers at once from the cached snapshot.
	w.call(proto.MethodUsageUnsubscribe, nil, nil)
	quiet(t, p.q, "after usage.unsubscribe")
	var cached proto.UsagePlans
	require.NoError(t, json.Unmarshal(p.raw(t, w, proto.MethodUsagePlans), &cached))
	require.That(t, both(cached), "resubscribe lost the cached snapshot")
	polling(t, p.q)

	// A disconnected subscriber is cleaned up without an unsubscribe.
	w.call(proto.MethodUsageUnsubscribe, nil, nil)
	d := p.connect(t)
	p.raw(t, d, proto.MethodUsagePlans)
	polling(t, p.q)
	d.c.CloseNow()
	quiet(t, p.q, "after the subscriber disconnected")
}

func TestUsageSubscriptionsPlugins(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0700))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "plugins"), 0700))
	for id, src := range map[string]string{
		"acct":  `return {id="acct", setup=function(m) m.accounts.subscribe(); m.command("count", function(c) c:notify("n" .. #m.accounts.list()) end) end}`,
		"quota": `return {id="quota", setup=function(m) m.usage.subscribe(); m.command("count", function(c) c:notify("n" .. #m.usage.plans()) end) end}`,
	} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "plugins", id+".lua"), []byte(src), 0600))
	}
	p := setupTwoPi(t, func(c *daemon.Config) { c.StateDir = dir })
	w := p.connect(t)
	reload := func(config string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(dir, proto.DaemonConfigFile), []byte(config), 0600))
		require.NoError(t, p.s.Reload())
	}
	count := func(cmd string) string {
		t.Helper()
		return callResult[proto.PluginRunResult](w, proto.MethodPluginsRun, proto.PluginRunParams{Name: cmd}).Notify
	}

	// An account subscription alone feeds accounts and never starts usage.
	reload(`{"plugins":["acct"]}`)
	eventually(t, func() bool { return count("acct.count") == "n3" })
	quiet(t, p.q, "account-only plugin")
	require.That(t, p.q.total() == 0, "account-only plugin queried plan usage")

	// A usage subscription polls without any client subscription.
	reload(`{"plugins":["acct","quota"]}`)
	eventually(t, func() bool { return count("quota.count") != "n0" })
	polling(t, p.q)

	// Unloading the last usage subscriber stops polling; reloading restarts it.
	reload(`{"plugins":["acct"]}`)
	quiet(t, p.q, "after unloading the usage plugin")
	reload(`{"plugins":["acct","quota"]}`)
	polling(t, p.q)
	reload(`{}`)
	quiet(t, p.q, "after unloading every plugin")
	require.That(t, !eventSince(w, proto.EventUsageChanged, 0) && !eventSince(w, proto.EventAccountsChanged, 0), "plugin subscriptions leaked events to a client")
}
