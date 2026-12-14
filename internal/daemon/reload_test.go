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

func writeTGNotifyConfig(t *testing.T, dir string) {
	t.Helper()
	data := []byte(`{"other":{},"tgNotify":{"tg_token":"123:fake","tg_chat":"123"}}`)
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

func TestReloadSettingsAndCancelTGNotify(t *testing.T) {
	transport := heldTelegramRequests{make(chan struct{}, 3), make(chan struct{}, 3)}
	dir := filepath.Join(t.TempDir(), "state")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "plugins"), 0700))
	src := `return {id="tgNotify", setup=function(m)
		local sent = 0
		m.on("turn.completed", function(e)
			if not e.payload then return end
			local msg = {chat_id=m.config.tg_chat, text="test", payload=e.payload}
			if m.http.post("sendMessage", {json=msg}) then sent = sent + 1 end
		end)
		m.command("count", function(ctx) ctx:notify(tostring(sent)) end)
	end}`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "plugins", "tgNotify.lua"), []byte(src), 0600))
	writeTGNotifyConfig(t, dir)
	plugins := []string{"tgNotify"}
	s, err := New(Config{Token: "test", StateDir: dir, BackendConfigs: []BackendConfig{}, Plugins: plugins, notificationTransport: transport})
	require.NoError(t, err)
	defer s.Close()
	m := s.plugins.manager
	file := filepath.Join(dir, proto.DaemonConfigFile)
	gen := m.NotificationGeneration()
	require.That(t, m.NotificationSubscribed(gen, "turn.completed") && s.settings.Load().handoffLimit == handoff.DefaultBudget, "missing subscription or wrong budget at startup")
	// A change in a different setting must not restart the notification workers.
	require.NoError(t, os.WriteFile(file, marshal(map[string]any{"plugins": plugins, "handoff": map[string]int{"maxBytes": 65536}}), 0600))
	require.NoError(t, s.Reload())
	after := s.settings.Load()
	require.That(t, m.NotificationGeneration() == gen && after.handoffLimit == 65536, "notification restarted or budget mismatch")
	require.NoError(t, os.WriteFile(file, []byte(`{"handoff":{"maxBytes":-1}}`), 0600))
	require.That(t, s.Reload() != nil && s.settings.Load() == after && m.NotificationGeneration() == gen, "invalid config replaced settings")
	// The old daemon-level section is gone: it is an unknown key now.
	require.NoError(t, os.WriteFile(file, marshal(map[string]any{"plugins": plugins, "notify": map[string]any{"webhook": map[string]string{"url": "https://n.example/m"}}}), 0600))
	require.That(t, s.Reload() != nil && s.settings.Load() == after && m.NotificationGeneration() == gen, "legacy notify accepted")
	// Fill both workers and leave a third event queued, then delete the target.
	for range 3 {
		m.EmitNotice(gen, notify.Event{Event: "turn.completed"})
	}
	// A command queued behind the callbacks confirms all three POSTs were accepted.
	r, err := m.Run(t.Context(), "tgNotify.count", "")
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
	require.That(t, last != gen && !m.NotificationSubscribed(last, "") && s.settings.Load().handoffLimit == handoff.DefaultBudget, "target kept or limit not reset")
	m.EmitNotice(gen, notify.Event{Event: "turn.completed"})
	m.EmitNotice(last, notify.Event{Event: "turn.completed"})
	r, err = m.Run(t.Context(), "tgNotify.count", "")
	require.NoError(t, err)
	require.That(t, r.Notify == "0" && len(transport.started) == 0, "old or untargeted event delivered")
}

func TestReloadNotificationSubscriptions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "plugins"), 0700))
	file := filepath.Join(dir, proto.DaemonConfigFile)
	source := filepath.Join(dir, "plugins", "tgNotify.lua")
	writeTGNotifyConfig(t, dir)
	s, err := New(Config{Token: "test", StateDir: dir, BackendConfigs: []BackendConfig{}, notificationTransport: blockedTransport{}})
	require.NoError(t, err)
	defer s.Close()
	m := s.plugins.manager
	old := m.NotificationGeneration()
	require.That(t, !m.NotificationSubscribed(old, ""), "target alone enabled delivery")

	set := func(id string, enabled bool) error {
		s.reloadMu.Lock()
		defer s.reloadMu.Unlock()
		_, err := s.pluginSettings(proto.PluginSetEnabledParams{ID: id, Enabled: enabled})
		return err
	}
	require.NoError(t, os.WriteFile(file, marshal(map[string]any{"handoff": map[string]int{"maxBytes": 1}}), 0600))
	require.That(t, set("tgNotify", true) != nil && !m.NotificationSubscribed(m.NotificationGeneration(), ""), "missing plugin enabled delivery")
	src := `return {id="tgNotify", setup=function(m) m.on("turn.failed", function() end) end}`
	require.NoError(t, os.WriteFile(source, []byte(src), 0600))
	require.NoError(t, set("tgNotify", true))
	first := m.NotificationGeneration()
	require.That(t, first != old && s.settings.Load().handoffLimit == handoff.DefaultBudget, "enable changed unrelated settings")
	require.That(t, !m.NotificationSubscribed(old, "turn.failed"), "enable picked up an old turn")
	require.That(t, m.NotificationSubscribed(first, "turn.failed") && !m.NotificationSubscribed(first, "turn.completed"), "wrong subscriptions")

	// Failed replacement keeps the old VM's subscriptions. A successful
	// subscription change invalidates even events common to both versions.
	require.NoError(t, os.WriteFile(source, []byte(`error("bad")`), 0600))
	require.That(t, s.Reload() != nil && m.NotificationGeneration() == first && m.NotificationSubscribed(first, "turn.failed"), "lost old subscriptions")
	src = `return {id="tgNotify", setup=function(m)
		m.on("turn.failed", function() end)
		m.on("turn.completed", function() end)
	end}`
	require.NoError(t, os.WriteFile(source, []byte(src), 0600))
	require.NoError(t, s.Reload())
	second := m.NotificationGeneration()
	require.That(t, second != first && !m.NotificationSubscribed(first, "turn.failed"), "subscription change picked up an old turn")
	require.That(t, m.NotificationSubscribed(second, "turn.completed"), "new subscription not applied")

	// An unrelated toggle neither restarts delivery nor reapplies settings.
	require.NoError(t, os.WriteFile(file, []byte(`{"plugins":["tgNotify"]}`), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "plugins", "other.lua"), []byte(`return {id="other", setup=function() end}`), 0600))
	require.NoError(t, set("other", true))
	require.That(t, m.NotificationGeneration() == second && s.settings.Load().handoffLimit == 1, "unrelated toggle reapplied settings")
	require.NoError(t, set("tgNotify", false))
	require.That(t, !m.NotificationSubscribed(m.NotificationGeneration(), ""), "disabled plugin still delivering")

	// A broken private target stops delivery with a redacted error.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "plugins", "config.json"), []byte(`{"tgNotify":{"tg_token":"top-secret","tg_chat":"123"}}`), 0600))
	err = set("tgNotify", true)
	require.That(t, err != nil && !strings.Contains(err.Error(), "top-secret") && !m.NotificationSubscribed(m.NotificationGeneration(), ""), "invalid target delivering or leaked", err)
	writeTGNotifyConfig(t, dir)
	require.NoError(t, set("tgNotify", true))
	require.That(t, m.NotificationSubscribed(m.NotificationGeneration(), "turn.completed"), "restored target not applied")
	// A section that disappears from the shared file stops delivery.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "plugins", "config.json"), []byte(`{"other":{}}`), 0600))
	require.NoError(t, s.Reload())
	require.That(t, !m.NotificationSubscribed(m.NotificationGeneration(), ""), "deleted target still delivering")
}
