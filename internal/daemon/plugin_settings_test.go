package daemon

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestEmptyPluginToolViews(t *testing.T) {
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

func TestPluginSettingsWaitAndShutdown(t *testing.T) {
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
