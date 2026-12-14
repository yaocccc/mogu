//go:build linux

package daemon_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/notify"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestDaemonReloadOverWire(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	writeExamplePlugin(t, dir)
	f := setupWith(t, "", func(c *daemon.Config) { c.StateDir = dir })
	w, other := f.connect(t), f.connect(t)
	file := filepath.Join(dir, proto.DaemonConfigFile)
	write := func(path, value string) {
		t.Helper()
		require.NoError(t, os.WriteFile(path, []byte(value), 0600))
	}
	reload := func(params any, ids ...string) []string {
		t.Helper()
		r := callResult[proto.ReloadResult](w, proto.MethodDaemonReload, params)
		require.That(t, r.Plugins != nil && r.Errors != nil && slices.Equal(r.Plugins, ids), r)
		return r.Errors
	}
	// Unknown fields cannot select a source, enable a plugin or supply code.
	require.That(t, len(reload(map[string]any{"plugins": []string{"example"}, "source": pluginExample})) == 0, "unconfigured plugin loaded")
	w.fails(proto.CodeBadRequest, proto.MethodDaemonReload, "arbitrary path")
	write(file, `{"plugins":["example"]}`)
	require.That(t, len(reload(nil, "example")) == 0, "enable failed")
	info := callResult[proto.DaemonInfo](other, proto.MethodDaemonInfo, nil)
	require.That(t, slices.Equal(info.PluginCommands, []string{"example.review"}) && hasEvent(other.events, proto.EventPluginCommandsChanged), info)
	path := filepath.Join(dir, "plugins", "example.lua")
	write(path, strings.Replace(pluginExample, `"ready"`, `"new"`, 1))
	require.That(t, len(reload(nil, "example")) == 0, "replacement failed")
	// A failed replacement keeps the previous VM. A new commandless plugin
	// succeeds and a missing one remains absent from the active list.
	write(path, `error("private lua")`)
	write(filepath.Join(dir, "plugins", "abc.lua"), `return {id="abc", setup=function() end}`)
	write(file, `{"plugins":["example","missing","abc"]}`)
	errs := reload(nil, "abc", "example")
	joined := strings.Join(errs, " ")
	require.That(t, len(errs) == 2 && strings.Contains(joined, "example") && strings.Contains(joined, "missing") && !strings.Contains(joined, "private") && !strings.Contains(joined, dir), errs)
	write(file, `{"private header":true}`)
	err := w.wait(w.send(proto.MethodDaemonReload, nil), nil)
	require.That(t, err != nil && err.Code == proto.CodeBackend && !strings.Contains(err.Message, "private") && !strings.Contains(err.Message, dir), err)
	params := proto.PluginRunParams{Name: "example.review"}
	r := callResult[proto.PluginRunResult](other, proto.MethodPluginsRun, params)
	require.That(t, r.Notify == "new", r)
	write(file, `{}`)
	require.That(t, len(reload(nil)) == 0, "unload failed")
	other.fails(proto.CodeBackend, proto.MethodPluginsRun, params)
	require.That(t, len(liveList(w)) == 0, "reload opened a session")
}

func TestDaemonReloadWebhook(t *testing.T) {
	events := make(notifications, 16)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var ev notify.Event
		if err := json.NewDecoder(r.Body).Decode(&ev); err != nil {
			t.Error(err)
			return
		}
		ev.Source.Name = r.Header.Get("X-Test")
		events <- ev
	}))
	t.Cleanup(srv.Close)
	e := queueEdgeFixture(t)
	m := openEdgePi(e)
	writeExamplePlugin(t, e.cfg.StateDir)
	file := filepath.Join(e.cfg.StateDir, proto.DaemonConfigFile)
	reload := func(header string) {
		t.Helper()
		cfg := map[string]any{"plugins": []string{"example"}}
		if header != "" {
			cfg["notify"] = notify.Config{Webhook: &notify.WebhookConfig{URL: srv.URL, Headers: map[string]string{"X-Test": header}}}
		}
		writeJSON(t, file, cfg)
		e.w.call(proto.MethodDaemonReload, nil, nil)
	}
	reload("") // metadata only
	for _, header := range []string{"first", "changed"} {
		e.submit(m.Session, e.pi, header, "/fixture-hold", m.SelectionVersion, "accepted")
		reload(header)
		pid, _ := e.piCalls(t)
		info := proto.SessionInfo{NativeID: strconv.Itoa(pid)}
		e.control(t, info, `{"type":"extension_ui_request","method":"input","id":"`+header+`","title":"old question"}`)
		snap := e.w.until(m.Session, 2*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) > 0 })
		d, answer := snap.Meta.Dialogs[0], "ok"
		e.w.call(proto.MethodSessionDialog, proto.DialogResponse{Session: m.Session, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, Value: &answer}, nil)
		e.control(t, info,
			`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"old answer"}]}}`,
			`{"type":"agent_settled"}`)
		e.await(t, header, "completed")
		events.quiet(t)
		// The current plugin still gets the event, without any turn text.
		r := callResult[proto.PluginRunResult](e.w, proto.MethodPluginsRun, proto.PluginRunParams{Name: "example.review"})
		require.That(t, r.Notify == "turn.completed:pi:"+m.LogicalID, r)
	}
	e.submit(m.Session, e.pi, "same", "/fixture-hold", m.SelectionVersion, "accepted")
	reload("changed") // unchanged target: preserve the current turn
	pid, _ := e.piCalls(t)
	e.control(t, proto.SessionInfo{NativeID: strconv.Itoa(pid)},
		`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"new answer"}]}}`,
		`{"type":"agent_settled"}`)
	ev := events.next(t, "turn.completed")
	require.That(t, ev.Source.Name == "changed" && ev.Turn.Output == "new answer", ev)
	e.await(t, "same", "completed")
	reload("")
	e.submit(m.Session, e.pi, "off", "new turn", m.SelectionVersion, "accepted")
	e.await(t, "off", "completed")
	events.quiet(t)
}

func TestDaemonReloadHandoff(t *testing.T) {
	e := queueEdgeFixture(t)
	m := openEdgePi(e)
	e.submit(m.Session, e.pi, "warm", "original task", m.SelectionVersion, "accepted")
	e.await(t, "warm", "completed")
	file := filepath.Join(e.cfg.StateDir, proto.DaemonConfigFile)
	require.NoError(t, os.WriteFile(file, []byte(`{"handoff":{"maxBytes":1}}`), 0600))
	e.w.call(proto.MethodDaemonReload, nil, nil)
	require.NoError(t, os.WriteFile(file, []byte(`{"notify":{"webhook":{"url":"invalid"}}}`), 0600))
	e.w.fails(proto.CodeBackend, proto.MethodDaemonReload, nil)
	op := e.local(localInput(m, e.cx, "limited", "request"))
	require.That(t, op.State == "failed" && op.TargetLogicalID == "" && e.cxCount(t, "create") == 0, op)
	require.NoError(t, os.WriteFile(file, []byte(`{}`), 0600))
	require.NoError(t, e.s.Reload()) // SIGHUP uses the same code path
	op = e.local(localInput(m, e.cx, "adaptive", "request"))
	require.That(t, op.State == "accepted" && op.TargetLogicalID != "", op)
	e.await(t, "adaptive", "completed")
}
