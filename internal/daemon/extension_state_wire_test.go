//go:build linux

package daemon_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func extensionStateFixture(t *testing.T, bridge string) fixture {
	t.Helper()
	t.Setenv("MOGU_TEST_BRIDGE", bridge)
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0700))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "plugins"), 0700))
	const script = `return {id='demo',setup=function(mogu)
		mogu.backend.subscribe({driver='pi',key='demo.progress',renderer='custom'})
	end}`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "plugins", "demo.lua"), []byte(script), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, proto.DaemonConfigFile), []byte(`{"plugins":["demo"]}`), 0600))
	return setupWith(t, "", func(c *daemon.Config) {
		c.StateDir, c.Plugins = dir, []string{"demo"}
	})
}

func TestExtensionStateOverWire(t *testing.T) {
	f := extensionStateFixture(t, "state")
	w, other := f.connect(t), f.connect(t)
	i := w.create()
	require.That(t, callResult[proto.DaemonInfo](w, proto.MethodDaemonInfo, nil).PlanPlacement == "")
	snap := w.snapshot(i.Session)
	// Read actual patches, including those buffered while waiting for a reply.
	seen := 0
	next := func(match func(proto.SessionMeta) bool) proto.SessionMeta {
		t.Helper()
		for {
			if seen == len(w.events) {
				w.read()
				continue
			}
			e := w.events[seen]
			seen++
			require.That(t, e.Event != proto.EventSessionNotify, "state escaped as a notice", string(e.Data))
			if e.Event != proto.EventSessionPatch {
				continue
			}
			var p proto.Patch
			require.NoError(t, json.Unmarshal(e.Data, &p))
			if p.Session == i.Session && p.Meta != nil && match(*p.Meta) {
				return *p.Meta
			}
		}
	}
	check := func(meta proto.SessionMeta, revision uint64, value string) {
		t.Helper()
		require.That(t, len(meta.Extensions) == 1, meta.Extensions)
		v := meta.Extensions[0]
		require.That(t, v.Key == "demo.progress" && v.Renderer == "custom" && v.Revision == revision, v)
		var data struct{ Value string }
		require.NoError(t, json.Unmarshal(v.Data, &data))
		require.That(t, data.Value == value, data)
	}
	present := func(meta proto.SessionMeta) bool { return len(meta.Extensions) != 0 }
	if !present(snap.Meta) {
		snap.Meta = next(present)
	}
	check(snap.Meta, 1, "initial")

	push := func(key string, rev int, data any) string {
		state := map[string]any{"key": key, "revision": rev, "data": data}
		message := "pi-goui:event:v1:" + stringify(map[string]any{"name": "extension.state.changed", "data": state})
		return stringify(map[string]string{"type": "extension_ui_request", "method": "notify", "message": message})
	}
	// The status update follows the pushes on the same Pi stream. It lets us
	// assert that rejected frames have been consumed without sleeping.
	through := func(marker string, frames ...string) proto.SessionMeta {
		t.Helper()
		barrier := stringify(map[string]string{"type": "extension_ui_request", "method": "setStatus", "statusKey": "fence", "statusText": marker})
		f.control(t, i, append(frames, barrier)...)
		return next(func(m proto.SessionMeta) bool { return m.Statuses["fence"] == marker })
	}
	const key = "demo.progress"
	stale := map[string]string{"value": "stale"}
	check(through("updated", push(key, 3, map[string]string{"value": "live"}), push(key, 2, stale),
		push(key, 3, stale), push("private.other", 4, stale)), 3, "live")
	check(w.snapshot(i.Session).Meta, 3, "live")
	cleared := through("cleared", push(key, 4, nil), push(key, 3, stale))
	require.That(t, len(cleared.Extensions) == 0, cleared.Extensions)
	// A push must publish a patch even without a subsequent status change.
	f.control(t, i, push(key, 5, map[string]string{"value": "restored"}))
	check(next(present), 5, "restored")

	w.call(proto.MethodPluginsSetEnabled, proto.PluginSetEnabledParams{ID: "demo", Enabled: false}, nil)
	next(func(meta proto.SessionMeta) bool { return len(meta.Extensions) == 0 })
	disabled := through("disabled", push(key, 6, stale))
	require.That(t, len(disabled.Extensions) == 0, disabled.Extensions)
	// Re-enabling starts a fresh stream; its initial revision is valid again.
	w.call(proto.MethodPluginsSetEnabled, proto.PluginSetEnabledParams{ID: "demo", Enabled: true}, nil)
	check(next(present), 1, "initial")
	other.call(proto.MethodDaemonInfo, nil, nil) // drain frames queued before the reply
	for _, e := range other.events {
		require.That(t, e.Event != proto.EventSessionPatch && e.Event != proto.EventSessionNotify, "unsubscribed connection", e.Event)
	}
}

func TestExtensionStateWithoutBridge(t *testing.T) {
	f := extensionStateFixture(t, "")
	w := f.connect(t)
	i := w.create()
	before := commands(t, f.root, "get_commands")
	w.snapshot(i.Session)
	waitFor(t, 3*time.Second, "extension bridge discovery", func() bool {
		return commands(t, f.root, "get_commands") > before
	})
	w.call(proto.MethodSessionPrompt, proto.PromptParams{Session: i.Session, Text: "ordinary prompt"}, nil)
	s := w.until(i.Session, 5*time.Second, func(s proto.Snapshot) bool {
		return len(s.Items) > 0 && s.Items[len(s.Items)-1].Text == "Fixture prompt completed" && !s.Meta.Busy
	})
	require.That(t, len(s.Meta.Extensions) == 0 && commands(t, f.root, "prompt") == 1, "bridge lookup must not send a prompt")
}
