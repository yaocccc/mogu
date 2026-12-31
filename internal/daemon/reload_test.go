package daemon

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/handoff"
	"github.com/yaocccc/mogu/internal/daemon/plugin/notify"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestReloadConcurrencyAndClose(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	s, err := New(Config{Token: "test", StateDir: dir, BackendConfigs: []BackendConfig{}, NoPlanUsage: true})
	require.NoError(t, err)
	closed := false
	defer func() {
		if !closed {
			s.Close()
		}
	}()
	p := &peer{s: s, ctx: t.Context(), out: make(chan outgoing, 4)}
	// An incoming request cannot pile up behind SIGHUP or another client.
	s.reloadMu.Lock()
	s.dispatch(p, proto.Frame{ID: 1, Method: proto.MethodDaemonReload})
	s.reloadMu.Unlock()
	var f proto.Frame
	require.NoError(t, json.Unmarshal((<-p.out).data, &f))
	require.That(t, f.ID == 1 && f.Error != nil && f.Error.Code == proto.CodeBusy, f)
	// Pin publication while the reload is in progress: dispatch must return
	// immediately, an overlapping request is rejected and Close joins it.
	s.mu.Lock()
	s.dispatch(p, proto.Frame{ID: 2, Method: proto.MethodDaemonReload})
	s.dispatch(p, proto.Frame{ID: 3, Method: proto.MethodDaemonReload})
	done := make(chan error, 1)
	go func() { done <- s.Close() }()
	s.mu.Unlock()
	closed = true
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown stalled during reload")
	}
	f = proto.Frame{}
	require.NoError(t, json.Unmarshal((<-p.out).data, &f))
	require.That(t, f.ID == 3 && f.Error != nil && f.Error.Code == proto.CodeBusy, f)
	require.That(t, len(p.out) == 1 && s.Reload() != nil, "reload outlived shutdown")
}

// relayID is any plugin ID: the host does not know Telegram or the shipped
// example. The scripts below build the URL from their own config group.
const relayID = "relay"

func writeRelayConfig(t *testing.T, dir, chat string) {
	t.Helper()
	data := marshal(map[string]any{"other": map[string]any{}, relayID: map[string]string{"tg_token": "123:fake", "tg_chat": chat}})
	require.NoError(t, os.WriteFile(filepath.Join(dir, "plugins", "config.json"), data, 0600))
}

type heldTelegramRequests struct {
	started, stopped chan struct{}
}

func (h heldTelegramRequests) RoundTrip(r *http.Request) (*http.Response, error) {
	defer r.Body.Close()
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	h.started <- struct{}{}
	<-r.Context().Done()
	h.stopped <- struct{}{}
	return nil, r.Context().Err()
}

func TestReloadSettingsAndCancelPluginPosts(t *testing.T) {
	transport := heldTelegramRequests{make(chan struct{}, 3), make(chan struct{}, 3)}
	dir := filepath.Join(t.TempDir(), "state")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "plugins"), 0700))
	src := `return {id="relay", description="Test", onLoad=function(m)
		local sent, c = 0, m.config
		local function send(e)
			if not e.payload then return end
			local url = "https://api.telegram.org/bot" .. c.tg_token .. "/sendMessage"
			local msg = {chat_id=c.tg_chat, text="test", payload=e.payload}
			if m.http.post(url, {json=msg}) then sent = sent + 1 end
		end
		if c.tg_token then m.on("turn.completed", send, {payload=true}) else m.on("turn.completed", send) end
		m.command("count", function(ctx) ctx:notify(tostring(sent)) end)
	end}`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "plugins", relayID+".lua"), []byte(src), 0600))
	writeRelayConfig(t, dir, "123")
	plugins := []string{relayID}
	s, err := New(Config{Token: "test", StateDir: dir, BackendConfigs: []BackendConfig{}, Plugins: plugins, notificationTransport: transport})
	require.NoError(t, err)
	defer s.Close()
	m := s.plugins.manager
	file := filepath.Join(dir, proto.DaemonConfigFile)
	gen := m.NotificationGeneration()
	require.That(t, m.NotificationSubscribed(gen, "turn.completed") && s.settings.Load().handoffLimit == handoff.DefaultBudget, "missing subscription or wrong budget at startup")
	// A change in a different setting must not restart the plugin's delivery.
	require.NoError(t, os.WriteFile(file, marshal(map[string]any{"plugins": plugins, "handoff": map[string]int{"maxBytes": 65536}}), 0600))
	require.NoError(t, s.Reload())
	after := s.settings.Load()
	require.That(t, m.NotificationSubscribed(gen, "turn.completed") && after.handoffLimit == 65536, "delivery restarted or budget mismatch")
	require.NoError(t, os.WriteFile(file, []byte(`{"handoff":{"maxBytes":-1}}`), 0600))
	require.That(t, s.Reload() != nil && s.settings.Load() == after && m.NotificationSubscribed(gen, "turn.completed"), "invalid config replaced settings")
	// Unknown/obsolete top-level keys (such as legacy notify or defaultBackend) are ignored without failing or restarting delivery.
	require.NoError(t, os.WriteFile(file, marshal(map[string]any{"plugins": plugins, "handoff": map[string]int{"maxBytes": 65536}, "defaultBackend": "codex", "notify": map[string]any{"webhook": map[string]string{"url": "https://n.example/m"}}}), 0600))
	require.That(t, s.Reload() == nil && s.settings.Load().handoffLimit == 65536 && m.NotificationSubscribed(gen, "turn.completed"), "unknown keys broke reload or delivery")
	// Fill both workers and leave a third event queued, then delete the group.
	for range 3 {
		m.EmitNotice(gen, notify.Event{Event: "turn.completed"})
	}
	// A command queued behind the callbacks confirms all three POSTs were accepted.
	r, err := m.Run(t.Context(), relayID+".count", "")
	require.NoError(t, err)
	require.That(t, r.Notify == "3", "missing queued POST", r)
	for range 2 {
		select {
		case <-transport.started:
		case <-time.After(3 * time.Second):
			t.Fatal("notification not started")
		}
	}
	require.NoError(t, os.Remove(filepath.Join(dir, "plugins", "config.json")))
	require.NoError(t, os.WriteFile(file, marshal(map[string]any{"plugins": plugins}), 0600))
	require.NoError(t, s.Reload())
	for range 2 {
		select {
		case <-transport.stopped:
		case <-time.After(3 * time.Second):
			t.Fatal("old notification request still running")
		}
	}
	last := m.NotificationGeneration()
	require.That(t, !m.NotificationSubscribed(gen, "") && !m.NotificationSubscribed(last, "") && s.settings.Load().handoffLimit == handoff.DefaultBudget, "delivery kept or limit not reset")
	m.EmitNotice(gen, notify.Event{Event: "turn.completed"})
	m.EmitNotice(last, notify.Event{Event: "turn.completed"})
	r, err = m.Run(t.Context(), relayID+".count", "")
	require.NoError(t, err)
	require.That(t, r.Notify == "0" && len(transport.started) == 0, "old or unsubscribed event delivered")
}

// relaySource subscribes to event bodies only when its own group has a
// token, and rejects a malformed one itself (Go no longer knows the fields).
func relaySource(events ...string) string {
	on := ""
	for _, e := range events {
		on += `m.on("` + e + `", function() end, {payload=true})
`
	}
	return `return {id="relay", description="Test", onLoad=function(m)
		local t = m.config.tg_token
		if t == nil then return end
		assert(type(t) == "string" and t:byte(1) >= 48 and t:byte(1) <= 57, "invalid token")
		` + on + `end}`
}

func TestReloadNotificationSubscriptions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "plugins"), 0700))
	file := filepath.Join(dir, proto.DaemonConfigFile)
	source := filepath.Join(dir, "plugins", relayID+".lua")
	writeRelayConfig(t, dir, "123")
	s, err := New(Config{Token: "test", StateDir: dir, BackendConfigs: []BackendConfig{}, notificationTransport: blockedTransport{}})
	require.NoError(t, err)
	defer s.Close()
	m := s.plugins.manager
	old := m.NotificationGeneration()
	require.That(t, !m.NotificationSubscribed(old, ""), "config alone enabled delivery")

	set := func(id string, enabled bool) error {
		s.reloadMu.Lock()
		defer s.reloadMu.Unlock()
		_, err := s.pluginSettings(proto.PluginSetEnabledParams{ID: id, Enabled: enabled})
		return err
	}
	current := func(event string) bool { return m.NotificationSubscribed(m.NotificationGeneration(), event) }
	require.NoError(t, os.WriteFile(file, marshal(map[string]any{"handoff": map[string]int{"maxBytes": 1}}), 0600))
	require.That(t, set(relayID, true) != nil && !current(""), "missing plugin enabled delivery")
	require.NoError(t, os.WriteFile(source, []byte(relaySource("turn.failed")), 0600))
	require.NoError(t, set(relayID, true))
	first := m.NotificationGeneration()
	require.That(t, s.settings.Load().handoffLimit == handoff.DefaultBudget, "enable changed unrelated settings")
	require.That(t, !m.NotificationSubscribed(old, "turn.failed"), "enable picked up an old turn")
	require.That(t, m.NotificationSubscribed(first, "turn.failed") && !m.NotificationSubscribed(first, "turn.completed"), "wrong subscriptions")

	// Failed replacement with an unchanged group keeps the old VM's
	// subscriptions. A successful subscription change invalidates even
	// events common to both versions.
	require.NoError(t, os.WriteFile(source, []byte(`error("bad")`), 0600))
	require.That(t, s.Reload() != nil && m.NotificationSubscribed(first, "turn.failed") && current("turn.failed"), "lost old subscriptions")
	require.NoError(t, os.WriteFile(source, []byte(relaySource("turn.failed", "turn.completed")), 0600))
	require.NoError(t, s.Reload())
	second := m.NotificationGeneration()
	require.That(t, !m.NotificationSubscribed(first, "turn.failed"), "subscription change picked up an old turn")
	require.That(t, m.NotificationSubscribed(second, "turn.completed"), "new subscription not applied")

	// An unrelated toggle neither restarts delivery nor reapplies settings.
	require.NoError(t, os.WriteFile(file, marshal(map[string]any{"plugins": []string{relayID}}), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "plugins", "other.lua"), []byte(`return {id="other", description="Test", onLoad=function() end}`), 0600))
	require.NoError(t, set("other", true))
	require.That(t, m.NotificationSubscribed(second, "turn.completed") && s.settings.Load().handoffLimit == 1, "unrelated toggle restarted delivery or reapplied settings")

	// A broken script together with a changed group withdraws the old
	// delivery: the retained VM must not keep posting with stale settings.
	require.NoError(t, os.WriteFile(source, []byte(`error("bad")`), 0600))
	writeRelayConfig(t, dir, "456")
	require.That(t, s.Reload() != nil && !m.NotificationSubscribed(second, "") && !current(""), "changed group kept the old delivery")
	require.NoError(t, os.WriteFile(source, []byte(relaySource("turn.failed", "turn.completed")), 0600))
	require.NoError(t, s.Reload())
	require.That(t, current("turn.completed"), "repaired script not applied")
	require.NoError(t, set(relayID, false))
	require.That(t, !current(""), "disabled plugin still delivering")

	// A group the script rejects stops delivery with a redacted error, and
	// does not affect other plugins.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "plugins", "config.json"), []byte(`{"relay":{"tg_token":"top-secret","tg_chat":"123"}}`), 0600))
	err = set(relayID, true)
	require.That(t, err != nil && !strings.Contains(err.Error(), "top-secret") && !current(""), "invalid group delivering or leaked", err)
	require.NoError(t, set("other", false))
	require.NoError(t, set("other", true))
	h, j := &handle{s: s}, &routeInput{}
	j.op.Intent = "next"
	h.beginRouteNotice(j)
	require.That(t, h.routes.notice == nil, "plugin without event handlers tracked the turn")
	writeRelayConfig(t, dir, "123")
	require.NoError(t, set(relayID, true))
	require.That(t, current("turn.completed"), "restored group not applied")
	h.beginRouteNotice(j)
	require.That(t, h.routes.notice != nil && h.routes.notice.captureOutput, "restored subscription missed the next turn")
	// A group that disappears from the shared file stops delivery.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "plugins", "config.json"), []byte(`{"other":{}}`), 0600))
	require.NoError(t, s.Reload())
	require.That(t, !current(""), "deleted group still delivering")
}
