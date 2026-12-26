//go:build linux

package daemon_test

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestDaemonReloadOverWire(t *testing.T) {
	t.Parallel()
	dir := pluginWireDir(t)
	writeExamplePlugin(t, dir)
	f := newWireDaemon(t, func(c *daemon.Config) { c.StateDir = dir })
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
	write(file, `{"plugins":["example"],"defaultBackend":"codex","unknown":{"k":"v"}}`)
	require.That(t, len(reload(nil, "example")) == 0, "replacement failed")
	// A failed replacement keeps the previous VM. A new commandless plugin
	// succeeds and a missing one remains absent from the active list.
	write(path, `error("private lua")`)
	write(filepath.Join(dir, "plugins", "abc.lua"), `return {id="abc", description="Test", onLoad=function() end}`)
	write(file, `{"plugins":["example","missing","abc"]}`)
	errs := reload(nil, "abc", "example")
	joined := strings.Join(errs, " ")
	require.That(t, len(errs) == 2 && strings.Contains(joined, "example") && strings.Contains(joined, "missing") && !strings.Contains(joined, "private") && !strings.Contains(joined, dir), errs)
	write(file, `{"plugins":["private/secret"]}`)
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

func TestDaemonReloadNotificationPlugin(t *testing.T) {
	t.Parallel()
	events := make(notifications, 16)
	e := piEdgeFixture(t, func(cfg *daemon.Config) { events.install(t, cfg) })
	m := openEdgePi(e)
	writeExamplePlugin(t, e.cfg.StateDir)
	file := filepath.Join(e.cfg.StateDir, proto.DaemonConfigFile)
	plugins := []string{"example", notifierID}
	reload := func(chat string) {
		t.Helper()
		writeTelegramChat(t, e.cfg.StateDir, chat)
		writeJSON(t, file, map[string]any{"plugins": plugins})
		e.w.call(proto.MethodDaemonReload, nil, nil)
	}
	reload("") // metadata only
	for _, chat := range []string{"123", "456"} {
		e.submit(m.Session, e.pi, chat, "/fixture-hold", "accepted")
		reload(chat)
		pid, _ := e.piCalls(t)
		info := proto.SessionInfo{NativeID: strconv.Itoa(pid)}
		e.control(t, info, `{"type":"extension_ui_request","method":"input","id":"`+chat+`","title":"old question"}`)
		snap := e.w.until(m.Session, 2*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) > 0 })
		d, answer := snap.Meta.Dialogs[0], "ok"
		e.w.call(proto.MethodSessionDialog, proto.DialogResponse{Session: m.Session, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, Value: &answer}, nil)
		e.control(t, info,
			`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"old answer"}]}}`,
			`{"type":"agent_settled"}`)
		e.await(t, chat, "completed")
		events.quiet(t)
		// The current plugin still gets the event, without any turn text.
		r := callResult[proto.PluginRunResult](e.w, proto.MethodPluginsRun, proto.PluginRunParams{Name: "example.review"})
		require.That(t, r.Notify == "turn.completed:pi:"+m.LogicalID, r)
	}
	e.submit(m.Session, e.pi, "same", "/fixture-hold", "accepted")
	reload("456") // unchanged target: preserve the current turn
	pid, _ := e.piCalls(t)
	e.control(t, proto.SessionInfo{NativeID: strconv.Itoa(pid)},
		`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"new answer"}]}}`,
		`{"type":"agent_settled"}`)
	ev := events.nextChat(t, "456", "turn.completed")
	require.That(t, ev.Turn.Output == "new answer", ev)
	e.await(t, "same", "completed")
	reload("")
	e.submitCompleted(t, m.Session, e.pi, "off", "new turn")
	events.quiet(t)
	// A chat without the notifier plugin delivers nothing.
	plugins = []string{"example"}
	reload("456")
	e.submitCompleted(t, m.Session, e.pi, "unplugged", "another turn")
	events.quiet(t)
}

func TestDaemonReloadHandoff(t *testing.T) {
	t.Parallel()
	cwd, src, dst, f, w, routes := explicitHandoffFakes(t, []string{"original task"}, nil)
	opened := callResult[proto.SessionOpened](w, proto.MethodSessionNew, proto.SessionNewParams{
		CreationID: "reload-handoff-src", Cwd: cwd, RouteID: routes["src-1"],
	})
	h := opened.Session.Session
	w.snapshot(h)
	op := callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: h, OperationID: "warm", RouteID: routes["src-1"], Intent: "next", Text: "original task",
	})
	b := <-src.opened
	require.NoError(t, src.Emit(b, driver.Event{Kind: driver.TurnEnded, TurnID: op.NativeReceipt, Outcome: driver.TurnCompleted}))
	w.waitCompleted(t, &op, "warm", 3*time.Second, "warm turn completes")

	file := filepath.Join(cwd, "state", proto.DaemonConfigFile)
	require.NoError(t, os.WriteFile(file, []byte(`{"handoff":{"maxBytes":1}}`), 0600))
	w.call(proto.MethodDaemonReload, nil, nil)
	// An invalid config keeps the previous handoff limit intact.
	require.NoError(t, os.WriteFile(file, []byte(`{"handoff":{"maxBytes":0}}`), 0600))
	w.fails(proto.CodeBackend, proto.MethodDaemonReload, nil)
	req := proto.SessionHandoffParams{Session: h, TargetBackend: "dst"}
	w.fails(proto.CodeUnavailable, proto.MethodSessionHandoff, req)
	require.That(t, dst.Counts().Opened == 0, "handoff started destination on budget error")
	// Removed/unknown top-level keys (such as notify or defaultBackend) are ignored on reload.
	require.NoError(t, os.WriteFile(file, []byte(`{"notify":{"webhook":{"url":"https://n.example/m"}},"defaultBackend":"cx"}`), 0600))
	require.NoError(t, f.s.Reload()) // SIGHUP uses the same code path
	draft := callResult[proto.SessionHandoffResult](w, proto.MethodSessionHandoff, req)
	require.That(t, draft.TargetBackend == "dst" && strings.Contains(draft.Text, "original task") && dst.Counts().Opened == 0, draft)
}
