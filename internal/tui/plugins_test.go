package tui

import (
	"encoding/json"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/i18n"
)

func TestPluginCommandFromDraft(t *testing.T) {
	m, d := modelFixture(t)
	m.setInfo(proto.DaemonInfo{PluginCommands: []string{
		"devFlow.review", "DevFlow.review", "bad.name\n/quit", strings.Repeat("a", 33) + ".x", "x." + strings.Repeat("b", 33),
	}})
	d.on(proto.MethodPluginsRun, func(proto.Frame) (any, *proto.Error) {
		return proto.PluginRunResult{Notify: "\x1b]0;bad\aOK", Editor: "/quit\n\x1b[31mdraft\x1b[0m\x01"}, nil
	})
	typeText(t, m, "/plugin:")
	require.That(t, len(m.cur.comp.items) == 1 && m.cur.comp.items[0].label == "/plugin:devFlow.review", m.cur.comp.items)
	press(t, m, key(tea.KeyTab))
	typeText(t, m, "args here")
	press(t, m, key(tea.KeyEnter))
	f := req(t, d)
	var p proto.PluginRunParams
	require.NoError(t, json.Unmarshal(f.Params, &p))
	require.That(t, f.Method == proto.MethodPluginsRun && p.Name == "devFlow.review" && p.Args == "args here", f)
	require.That(t, m.toast.text == "OK" && m.cur.editor.Value() == "/quit\ndraft" && m.cur.session == "", m.toast, m.cur.editor.Value())
	noRequest(t, d)
}

func TestPluginShortNames(t *testing.T) {
	m, d := modelFixture(t)
	m.setInfo(proto.DaemonInfo{PluginCommands: []string{"work.待办", "work.Review-2"}})
	typeText(t, m, "/待")
	items := m.cur.comp.items
	require.That(t, len(items) == 1 && items[0].label == "/待办" && strings.Contains(items[0].detail, "work"), items)
	press(t, m, key(tea.KeyTab))
	typeText(t, m, "修文档")
	press(t, m, key(tea.KeyEnter))
	var p proto.PluginRunParams
	expect(t, d, proto.MethodPluginsRun, &p)
	require.That(t, p.Name == "work.待办" && p.Args == "修文档", p)
	typeText(t, m, "/work.待办")
	items = m.cur.comp.items
	require.That(t, len(items) == 1 && items[0].label == "/work.待办", items)
	press(t, m, key(tea.KeyEnter))
	expect(t, d, proto.MethodPluginsRun, &p)
	require.That(t, p.Name == "work.待办", p)
	typeText(t, m, "/Review-2")
	press(t, m, key(tea.KeyEnter))
	expect(t, d, proto.MethodPluginsRun, &p)
	require.That(t, p.Name == "work.Review-2", p)
	// A full-width space from a CJK input method still separates arguments.
	m.cur.editor.SetValue("/待办\u3000修文档")
	press(t, m, key(tea.KeyEnter))
	expect(t, d, proto.MethodPluginsRun, &p)
	require.That(t, p.Name == "work.待办" && p.Args == "修文档", p)
	_, ok := m.slash("/review-2 arg")
	require.That(t, !ok, "plugin command matching should be case sensitive")
	noRequest(t, d)
}

func TestPluginNameConflictsAndUnload(t *testing.T) {
	m, d := modelFixture(t)
	d.on(proto.MethodSessionCommands, func(proto.Frame) (any, *proto.Error) {
		return proto.CommandsResult{Commands: []proto.Command{{Name: "review", Source: "prompt"}}}, nil
	})
	tb := focusCommands(t, m, d, "a")
	info := proto.DaemonInfo{PluginCommands: []string{"code.review", "code.help"}}
	m.setInfo(info)
	items := m.slashItems(tb, "help")
	require.That(t, len(items) == 2 && items[0].label == "/help" && items[1].label == "/code.help", items)
	typeText(t, m, "/help")
	press(t, m, key(tea.KeyEnter))
	require.That(t, len(m.modals) > 0, "builtin /help must win")
	press(t, m, key(tea.KeyEscape))
	typeText(t, m, "/review")
	items = tb.comp.items
	require.That(t, len(items) == 1 && items[0].label == "/review" && strings.Contains(items[0].detail, "code"), items)
	press(t, m, key(tea.KeyEnter))
	var p proto.PluginRunParams
	expect(t, d, proto.MethodPluginsRun, &p)
	require.That(t, p.Name == "code.review", p)

	change := func(names ...string) {
		drain(t, m, event(m, proto.EventPluginCommandsChanged, proto.PluginCommands{Commands: names}))
	}
	typeText(t, m, "/review")
	change("code.review", "docs.review")
	items = tb.comp.items
	require.That(t, len(items) == 2 && items[0].label == "/code.review" && items[1].label == "/docs.review", items)
	press(t, m, key(tea.KeyEnter))
	require.That(t, tb.editor.Value() == "/review" && strings.Contains(m.toast.text, "/id.name"), tb.editor.Value(), m.toast)
	typeText(t, m, " private")
	press(t, m, key(tea.KeyEnter))
	require.That(t, tb.editor.Value() == "/review private", tb.editor.Value())
	noRequest(t, d)
	change("docs.review")
	press(t, m, key(tea.KeyEnter))
	expect(t, d, proto.MethodPluginsRun, &p)
	require.That(t, p.Name == "docs.review" && p.Args == "private", p)
	change()
	for _, input := range []string{"/review private", "/docs.review private", "/code.review private"} {
		tb.editor.SetValue(input)
		drain(t, m, m.send())
		require.That(t, tb.editor.Value() == input && m.toast.level == levelWarning, input)
	}
	noRequest(t, d)
	for _, next := range []proto.DaemonInfo{{}, {PluginCommands: []string{"other.command"}}} {
		m.setInfo(next)
		_, handled := m.slash("/review pi")
		require.That(t, !handled, "new connection must not reserve stale commands")
	}
}

func TestPluginCommandsRefreshAndNeverFallThrough(t *testing.T) {
	m, d := modelFixture(t)
	const prefix = "/plugin:"
	m.setInfo(proto.DaemonInfo{PluginCommands: []string{"example.one"}})
	typeText(t, m, prefix)
	drain(t, m, event(m, proto.EventPluginCommandsChanged, proto.PluginCommands{Commands: []string{"example.two"}}))
	require.That(t, len(m.cur.comp.items) == 1 && m.cur.comp.items[0].label == prefix+"example.two", m.cur.comp.items)
	drain(t, m, event(m, proto.EventPluginCommandsChanged, proto.PluginCommands{Commands: []string{}}))
	require.That(t, !m.cur.comp.visible(), m.cur.comp.items)
	text := prefix + "example.two PRIVATE"
	m.cur.editor.SetValue(text)
	drain(t, m, m.send())
	require.That(t, m.cur.editor.Value() == text && m.toast.level == levelWarning && !strings.Contains(m.toast.text, "PRIVATE"), m.toast)
	noRequest(t, d)
}

func TestPluginDelayedResultsAndReconnect(t *testing.T) {
	m, d := modelFixture(t)
	origin := focusLive(t, m, d, "a")
	info := proto.DaemonInfo{PluginCommands: []string{"example.review"}}
	m.setInfo(info)
	d.on(proto.MethodPluginsRun, func(proto.Frame) (any, *proto.Error) {
		return proto.PluginRunResult{Editor: "replacement", Notify: "done"}, nil
	})
	run := func() tea.Cmd {
		origin.editor.SetValue("/plugin:example.review")
		return m.send()
	}
	cmd := run()
	origin.editor.SetValue("new user input")
	drain(t, m, cmd)
	require.That(t, origin.editor.Value() == "new user input", origin.editor.Value())
	old := run()
	latest := run()
	drain(t, m, old)
	require.That(t, origin.editor.Value() == "", "superseded result")
	m.cur = m.addTab("/other")
	drain(t, m, latest)
	require.That(t, origin.editor.Value() == "replacement" && m.cur.editor.Value() == "" && m.toast.text != "done", "reply applied to wrong tab")
	m.cur = origin
	origin.editor.SetValue("/plugin:")
	m.updateCompletion(origin)
	require.That(t, origin.comp.visible(), "plugin completion missing")
	gen := m.generation
	m.dropConnection()
	require.That(t, !origin.comp.visible(), "stale completion on disconnect")
	m.update(wireMsg{gen: gen, Message: client.Message{Frame: proto.Frame{Event: proto.EventPluginCommandsChanged, Data: raw(proto.PluginCommands{Commands: []string{"stale.name"}})}}})
	require.That(t, len(m.info.PluginCommands) == 0, "old connection changed commands")
}

func TestPluginEditedThenCleared(t *testing.T) {
	m, d := modelFixture(t)
	m.setInfo(proto.DaemonInfo{PluginCommands: []string{"example.review"}})
	for _, failure := range []*proto.Error{nil, {Code: proto.CodeUnavailable}} {
		d.on(proto.MethodPluginsRun, func(proto.Frame) (any, *proto.Error) {
			return proto.PluginRunResult{Editor: "replacement"}, failure
		})
		m.cur.editor.SetValue("/plugin:example.review secret")
		cmd := m.send()
		press(t, m, key('x'), key(tea.KeyBackspace))
		require.That(t, m.cur.editor.Value() == "", "expected cleared input")
		drain(t, m, cmd)
		require.That(t, m.cur.editor.Value() == "", "late plugin reply filled an edited draft")
	}
}

func TestPluginDisconnectRestoresOnlyUneditedCommand(t *testing.T) {
	m, d := modelFixture(t)
	info := m.info
	info.PluginCommands = []string{"example.review"}
	m.setInfo(info)
	d.on(proto.MethodPluginsRun, func(proto.Frame) (any, *proto.Error) {
		return proto.PluginRunResult{Editor: "old result"}, nil
	})
	const command = "/plugin:example.review private args"
	origin, gen := m.cur, m.generation
	for _, tab := range []*tab{origin, m.addTab("/other")} {
		m.cur = tab
		tab.editor.SetValue(command)
		require.That(t, m.send()() == nil, "plugin request failed")
		require.That(t, req(t, d).Method == proto.MethodPluginsRun, "expected plugin request")
	}
	late := <-m.conn.Events() // response queued, but not applied before connection loss
	m.cur.editor.SetValue("next draft")
	m.dropConnection()
	require.That(t, origin.editor.Value() == command && m.cur.editor.Value() == "next draft", "lost or misdirected command")
	require.That(t, m.toast.level == levelWarning && !strings.Contains(m.toast.text, "private"), m.toast)
	c, _, err := m.dial(t.Context())
	require.NoError(t, err)
	defer c.Close()
	drain(t, m, m.retried(retryMsg{gen: m.generation, c: c, info: info}))
	m.update(wireMsg{gen: gen, Message: late})
	require.That(t, origin.editor.Value() == command, "stale result or reconnect replaced the restored command")
	for len(d.requests) > 0 {
		switch f := req(t, d); f.Method {
		case proto.MethodPluginsRun, proto.MethodSessionNew, proto.MethodSessionSubmit:
			t.Fatal("replayed on reconnect", f.Method)
		}
	}
}

func TestReloadCommand(t *testing.T) {
	m, d := modelFixture(t)
	m.setLanguage(i18n.English)
	// A plugin's short name and a Pi command of the same name never take /reload.
	m.setInfo(proto.DaemonInfo{PluginCommands: []string{"x.reload"}})
	reply := func(r proto.ReloadResult, e *proto.Error) {
		d.on(proto.MethodDaemonReload, func(proto.Frame) (any, *proto.Error) {
			if e != nil {
				return nil, e
			}
			return r, nil
		})
	}
	run := func() {
		t.Helper()
		typeText(t, m, "/reload")
		press(t, m, key(tea.KeyEnter))
		f := req(t, d)
		require.That(t, f.Method == proto.MethodDaemonReload && (len(f.Params) == 0 || string(f.Params) == "null" || string(f.Params) == "{}"), f)
	}
	typeText(t, m, "/relo")
	items := m.cur.comp.items
	require.That(t, len(items) == 2 && items[0].label == "/reload" && items[1].label == "/x.reload", items)
	press(t, m, key(tea.KeyEscape))
	m.cur.editor.SetValue("")

	reply(proto.ReloadResult{Plugins: []string{"a", "b"}, Errors: []string{}}, nil)
	run()
	require.That(t, m.toast.level == levelInfo && strings.Contains(m.toast.text, "2 active"), m.toast)
	require.That(t, m.cur.session == "" && m.cur.editor.Value() == "", m.cur.session, m.cur.editor.Value())

	reply(proto.ReloadResult{Plugins: []string{"a"}, Errors: []string{"plugin b: setup failed\x1b[31m\nnext"}}, nil)
	run()
	require.That(t, m.toast.level == levelWarning && strings.Contains(m.toast.text, "plugin b: setup failed") &&
		!strings.ContainsAny(m.toast.text, "\x1b\n"), m.toast)

	for _, c := range []struct {
		e     *proto.Error
		level string
		want  string
	}{
		{&proto.Error{Code: proto.CodeBusy, Message: "busy"}, levelWarning, "already running"},
		{&proto.Error{Code: proto.CodeBackend, Message: "invalid mogud.json\x07"}, levelError, "nothing changed: invalid mogud.json"},
	} {
		reply(proto.ReloadResult{}, c.e)
		run()
		require.That(t, m.toast.level == c.level && strings.Contains(m.toast.text, c.want) && !strings.Contains(m.toast.text, "\x07"), m.toast)
	}

	// Arguments are rejected locally; draft text typed later is untouched.
	typeText(t, m, "/reload now")
	press(t, m, key(tea.KeyEnter))
	require.That(t, m.toast.level == levelWarning && strings.Contains(m.toast.text, "Usage"), m.toast)
	noRequest(t, d)
}
