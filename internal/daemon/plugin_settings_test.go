package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestEmptyPluginToolViews(t *testing.T) {
	t.Parallel()
	var zero pluginBridge
	r := zero.toolViews()
	require.That(t, r != nil && r == (*pluginBridge)(nil).toolViews())
	require.That(t, r.Has("codex", "worker") && !r.Has("pi", "worker"))
	// Without plugins these tools fall back to generic tool rendering on both drivers.
	for _, name := range []string{"update_plan", "ask_question", "web_search", "fetch_content", "get_search_content",
		"source_check", "web_enable", "obs_recall"} {
		require.That(t, !r.Has("pi", name) && !r.Has("codex", name), name)
		name = "functions." + name
		require.That(t, !r.Has("pi", name) && !r.Has("codex", name), name)
	}
}

func TestPluginSettingsQuotaDiscoveryBudget(t *testing.T) {
	t.Parallel()
	dir := privateStateDir(t)
	plugins := filepath.Join(dir, "plugins")
	require.NoError(t, os.MkdirAll(plugins, 0700))
	write := func(id string) {
		t.Helper()
		src := fmt.Sprintf(`return {id=%q, description="Test"}`, id)
		require.NoError(t, os.WriteFile(filepath.Join(plugins, id+".lua"), []byte(src), 0600))
	}
	// Fill the entire discovery batch with ordinary plugins.
	const limit = 256
	ids := []string{"quota", "planUsage"}
	for _, id := range ids {
		write(id)
	}
	for i := range limit - len(ids) {
		write(fmt.Sprintf("demo%d", i))
	}
	func() {
		s, err := New(Config{Token: "test", StateDir: dir, BackendConfigs: []BackendConfig{}})
		require.NoError(t, err)
		defer s.Close()
		list, err := s.pluginSettings(proto.PluginSetEnabledParams{})
		require.NoError(t, err)
		require.Thatf(t, len(list.Plugins) == limit, "discovered %d ordinary plugins", len(list.Plugins))
		for _, id := range ids {
			require.That(t, slices.ContainsFunc(list.Plugins, func(p proto.PluginInfo) bool { return p.ID == id }), id)
			change, err := pluginChange(marshal(proto.PluginSetEnabledParams{ID: id, Enabled: true}))
			require.NoError(t, err)
			list, err = s.pluginSettings(change)
			require.NoError(t, err)
			require.That(t, slices.ContainsFunc(list.Plugins, func(p proto.PluginInfo) bool { return p.ID == id && p.Active && p.Enabled }), id)
		}
		require.That(t, !s.quotaEnabled)
	}()
	cfg, err := LoadConfig(dir)
	require.NoError(t, err)
	require.That(t, cfg.PlanUsage == nil && slices.Equal(cfg.Plugins, ids), cfg)
	s, err := New(Config{Token: "test", StateDir: dir, Plugins: cfg.Plugins, BackendConfigs: []BackendConfig{}})
	require.NoError(t, err)
	defer s.Close()
	require.That(t, !s.quotaEnabled && len(s.plugins.manager.IDs()) == len(ids), s.plugins.manager.IDs())
	require.NoError(t, s.setQuotaEnabled(true))
	cfg, err = LoadConfig(dir)
	require.NoError(t, err)
	require.That(t, cfg.quotaEnabled() && slices.Equal(cfg.Plugins, ids), cfg)
}

func TestUsageSettingsAdmission(t *testing.T) {
	t.Parallel()
	dir := privateStateDir(t)
	s, err := New(Config{Token: "test", StateDir: dir, BackendConfigs: []BackendConfig{}})
	require.NoError(t, err)
	newPeer := func() *peer {
		ctx, cancel := context.WithCancel(t.Context())
		return &peer{s: s, ctx: ctx, cancel: cancel, out: make(chan outgoing, 128)}
	}
	read := proto.Frame{ID: 1, Method: proto.MethodUsageSettings}
	write := proto.Frame{ID: 81, Method: proto.MethodUsageSetEnabled, Params: marshal(proto.UsageSetEnabledParams{})}
	source := proto.Frame{Method: proto.MethodUsageSetSource, Params: marshal(proto.UsageSetSourceParams{InstanceID: "pi", Provider: "test", Item: "plan"})}
	p, other, gone := newPeer(), newPeer(), newPeer()
	defer func() {
		require.NoError(t, s.Close())
		require.That(t, p.usagePending == 0 && other.usagePending == 0 && gone.usagePending == 0)
		cfg, err := LoadConfig(dir)
		require.NoError(t, err)
		require.That(t, cfg.PlanUsage == nil, "disconnected mutation ran")
	}()
	// A catalog save holds the same lock as settings. One connection can
	// wait for it, but cannot exhaust admission for any other connection.
	func() {
		s.reloadMu.Lock()
		defer s.reloadMu.Unlock()
		const total = 80
		for i := range total {
			f := []proto.Frame{read, write}[i%2]
			if i >= maxPendingUsageSettings && i%3 == 0 {
				f = source
			}
			f.ID = uint64(i + 1)
			s.dispatch(p, f)
		}
		s.dispatch(other, read)
		read.ID++
		s.dispatch(other, read)
		s.dispatch(gone, proto.Frame{ID: 1, Method: write.Method, Params: marshal(proto.UsageSetEnabledParams{Enabled: true})})
		gone.cancel()
		require.Thatf(t, len(p.out) == total-maxPendingUsageSettings && len(other.out) == 0 && len(gone.out) == 0, "busy replies: %d/%d/%d", len(p.out), len(other.out), len(gone.out))
		for id := uint64(maxPendingUsageSettings + 1); id <= total; id++ {
			var f proto.Frame
			require.NoError(t, json.Unmarshal((<-p.out).data, &f))
			require.That(t, f.ID == id && f.Error != nil && f.Error.Code == proto.CodeBusy, f)
		}
	}()
	check := func(p *peer, n int) {
		t.Helper()
		for range n {
			select {
			case msg := <-p.out:
				var f proto.Frame
				require.NoError(t, json.Unmarshal(msg.data, &f))
				require.That(t, f.Error == nil, f)
			case <-time.After(3 * time.Second):
				t.Fatal("missing usage reply")
			}
		}
	}
	check(other, 2)
	check(p, maxPendingUsageSettings)
	s.dispatch(p, write)
	check(p, 1)
}

func TestPluginSettingsWaitAndShutdown(t *testing.T) {
	t.Parallel()
	s, err := New(Config{Token: "test", StateDir: filepath.Join(t.TempDir(), "state"), BackendConfigs: []BackendConfig{}, NoPlanUsage: true})
	require.NoError(t, err)
	p := &peer{s: s, ctx: t.Context(), out: make(chan outgoing, 4)}
	check := func(id uint64, code string) {
		t.Helper()
		select {
		case msg := <-p.out:
			var f proto.Frame
			require.NoError(t, json.Unmarshal(msg.data, &f))
			require.That(t, f.ID == id, f)
			if code == "" {
				require.That(t, f.Error == nil, f)
			} else {
				require.That(t, f.Error != nil && f.Error.Code == code, f)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("missing reply to %d", id)
		}
	}

	// A list reply must permit an immediate follow-up change when there are
	// no other clients, reloads or usage updates competing for the lock.
	s.dispatch(p, proto.Frame{ID: 4, Method: proto.MethodPluginsList})
	check(4, "")
	require.That(t, s.reloadMu.TryLock(), "settings lock still held after reply")

	// Simulate a slow reload: a list request must not block dispatch or fail
	// with busy, but a mutation cannot queue behind another writer.
	s.dispatch(p, proto.Frame{ID: 1, Method: proto.MethodPluginsList})
	s.dispatch(p, proto.Frame{ID: 2, Method: proto.MethodPluginsSetEnabled, Params: json.RawMessage(`{"id":"example","enabled":false}`)})
	done := make(chan error, 1)
	go func() { done <- s.Close() }()
	<-s.Done()
	s.reloadMu.Unlock()
	require.NoError(t, <-done)
	check(2, proto.CodeBusy)
	check(1, proto.CodeUnavailable)
	s.dispatch(p, proto.Frame{ID: 3, Method: proto.MethodPluginsList})
	check(3, proto.CodeUnavailable)
}

func TestPluginsListPendingWaitBounded(t *testing.T) {
	t.Parallel()
	dir := privateStateDir(t)
	s, err := New(Config{Token: "test", StateDir: dir, BackendConfigs: []BackendConfig{}, NoPlanUsage: true})
	require.NoError(t, err)
	defer func() { require.NoError(t, s.Close()) }()
	p := &peer{s: s, ctx: t.Context(), out: make(chan outgoing, 64)}
	const total = 20
	s.reloadMu.Lock()
	for i := range total {
		s.dispatch(p, proto.Frame{ID: uint64(i + 1), Method: proto.MethodPluginsList})
	}
	require.Thatf(t, len(p.out) == total-maxPendingUsageSettings, "expected %d busy replies, got %d", total-maxPendingUsageSettings, len(p.out))
	for id := uint64(maxPendingUsageSettings + 1); id <= total; id++ {
		var f proto.Frame
		require.NoError(t, json.Unmarshal((<-p.out).data, &f))
		require.That(t, f.ID == id && f.Error != nil && f.Error.Code == proto.CodeBusy, f)
	}
	s.reloadMu.Unlock()
	for range maxPendingUsageSettings {
		select {
		case msg := <-p.out:
			var f proto.Frame
			require.NoError(t, json.Unmarshal(msg.data, &f))
			require.That(t, f.Error == nil, f)
		case <-time.After(3 * time.Second):
			t.Fatal("missing plugins.list reply")
		}
	}
	require.That(t, p.usagePending == 0, p.usagePending)
}
