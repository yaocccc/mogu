package tui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

func withDialogs(t *testing.T, m *Model, id string, dialogs ...proto.Dialog) {
	t.Helper()
	patchMeta(t, m, id, func(meta *proto.SessionMeta) { meta.Dialogs = dialogs })
}

func TestExtensionDialogAnswers(t *testing.T) {
	m, d := modelFixture(t)
	focusLive(t, m, d, "a")
	now := time.Now().UnixMilli()
	cases := []struct {
		dialog proto.Dialog
		keys   []tea.KeyPressMsg
		text   string
		check  func(proto.DialogResponse) bool
	}{
		{proto.Dialog{ID: "s", Method: "select", Title: "Pick", Options: []string{"x", "y"}, Created: now},
			[]tea.KeyPressMsg{key(tea.KeyDown), key(tea.KeyEnter)}, "",
			func(r proto.DialogResponse) bool { return r.Value != nil && *r.Value == "y" && r.Confirmed == nil }},
		{proto.Dialog{ID: "c", Method: "confirm", Title: "Sure?", Created: now},
			[]tea.KeyPressMsg{key('n')}, "",
			func(r proto.DialogResponse) bool { return r.Confirmed != nil && !*r.Confirmed && r.Value == nil }},
		{proto.Dialog{ID: "i", Method: "input", Title: "Name", Prefill: "A", Created: now},
			[]tea.KeyPressMsg{key(tea.KeyEnter)}, "da",
			func(r proto.DialogResponse) bool { return r.Value != nil && *r.Value == "Ada" }},
		{proto.Dialog{ID: "e", Method: "editor", Title: "Notes", Prefill: "one", Created: now},
			[]tea.KeyPressMsg{key(tea.KeyEnter), key('2'), key('s', tea.ModCtrl)}, "",
			func(r proto.DialogResponse) bool { return r.Value != nil && *r.Value == "one\n2" }},
		{proto.Dialog{ID: "x", Method: "select", Title: "Esc", Options: []string{"x"}, Created: now},
			[]tea.KeyPressMsg{key(tea.KeyEscape)}, "",
			func(r proto.DialogResponse) bool { return r.Cancelled && r.Value == nil && r.Confirmed == nil }},
	}
	for _, c := range cases {
		withDialogs(t, m, "a", c.dialog)
		mustContain(t, m, c.dialog.Title)
		typeText(t, m, c.text)
		press(t, m, c.keys...)
		var r proto.DialogResponse
		viewRequest(t, d, proto.MethodSessionDialog, &r)
		require.Thatf(t, r.Session == "a" && r.Dialog == c.dialog.ID && c.check(r), "%s: %+v", c.dialog.ID, r)
		require.Thatf(t, m.cur.ask == nil && m.top() == nil, "%s: popup still open", c.dialog.ID)
		withDialogs(t, m, "a") // daemon removes it
	}
}

func TestDialogTrustClippedScope(t *testing.T) {
	m, d := modelFixture(t)
	focusLive(t, m, d, "a")
	longMsg := "Run command: " + strings.Repeat("arg ", 40)
	withDialogs(t, m, "a", proto.Dialog{ID: "c", Method: "confirm", Title: "Run?", Message: longMsg, TrustSession: true, BindingEpoch: 7, Created: time.Now().UnixMilli()})
	m.renderPopup(m.cur.ask, 30, 8)
	press(t, m, key(tea.KeyDown), key(tea.KeyDown), key(tea.KeyEnter))
	r := m.top()
	require.That(t, r != nil && r.kind == kindText && strings.Contains(r.message, "仅当前会话"), "missing scrollable scope")
	m.renderPopup(r, 30, 8)
	press(t, m, key(tea.KeyEnter))
	noQueuedRequest(t, d)
	require.That(t, m.top() == r, "cannot accept clipped warning")
	for i := 0; i < 50 && !r.messageEnd; i++ {
		press(t, m, key(tea.KeyDown))
		m.renderPopup(r, 30, 8)
	}
	press(t, m, key(tea.KeyEnter))
	var reply proto.DialogResponse
	viewRequest(t, d, proto.MethodSessionDialog, &reply)
	require.That(t, reply.TrustSession && reply.Dialog == "c", reply)
}

func TestDialogTrustSession(t *testing.T) {
	m, d := modelFixture(t)
	focusLive(t, m, d, "a")
	now := time.Now().UnixMilli()
	trusted := func(r proto.DialogResponse) bool {
		return r.TrustSession && r.Value == nil && r.Confirmed == nil && !r.Cancelled && r.BindingEpoch != nil && *r.BindingEpoch == 7
	}
	cases := []struct {
		dialog proto.Dialog
		keys   []tea.KeyPressMsg
		check  func(proto.DialogResponse) bool
	}{
		// Default stays on refusal.
		{proto.Dialog{ID: "c0", Method: "confirm", Title: "Run?", TrustSession: true, BindingEpoch: 7, Created: now},
			[]tea.KeyPressMsg{key(tea.KeyEnter)},
			func(r proto.DialogResponse) bool { return r.Confirmed != nil && !*r.Confirmed && !r.TrustSession }},
		{proto.Dialog{ID: "c1", Method: "confirm", Title: "Run?", TrustSession: true, BindingEpoch: 7, Created: now},
			[]tea.KeyPressMsg{key('y')},
			func(r proto.DialogResponse) bool { return r.Confirmed != nil && *r.Confirmed && !r.TrustSession }},
		{proto.Dialog{ID: "c2", Method: "confirm", Title: "Run?", TrustSession: true, BindingEpoch: 7, Created: now},
			[]tea.KeyPressMsg{key(tea.KeyDown), key(tea.KeyDown), key(tea.KeyEnter)}, trusted},
		{proto.Dialog{ID: "s0", Method: "select", Title: "Net?", Options: []string{"Decline", "Allow once"}, TrustSession: true, BindingEpoch: 7, Created: now},
			[]tea.KeyPressMsg{key(tea.KeyEnter)},
			func(r proto.DialogResponse) bool { return r.Value != nil && *r.Value == "Decline" && !r.TrustSession }},
		{proto.Dialog{ID: "s1", Method: "select", Title: "Net?", Options: []string{"Decline", "Allow once"}, TrustSession: true, BindingEpoch: 7, Created: now},
			[]tea.KeyPressMsg{key(tea.KeyDown), key(tea.KeyDown), key(tea.KeyEnter)}, trusted},
	}
	for _, c := range cases {
		withDialogs(t, m, "a", c.dialog)
		mustContain(t, m, "信任此会话", "仅当前会话", "不写入磁盘")
		press(t, m, c.keys...)
		var r proto.DialogResponse
		viewRequest(t, d, proto.MethodSessionDialog, &r)
		require.That(t, r.Session == "a" && r.Dialog == c.dialog.ID && c.check(r), c.dialog.ID, r)
		withDialogs(t, m, "a")
	}
	// Not advertised: no trust action.
	withDialogs(t, m, "a", proto.Dialog{ID: "n", Method: "confirm", Title: "Plain", Created: now})
	require.That(t, len(m.cur.ask.options) == 2, m.cur.ask.options)
	withDialogs(t, m, "a", proto.Dialog{ID: "i", Method: "input", Title: "Name", TrustSession: true, Created: now})
	require.That(t, len(m.cur.ask.options) == 0, m.cur.ask.options)
}

func TestDialogClosesWhenAnsweredElsewhereAndExpires(t *testing.T) {
	m, d := modelFixture(t)
	focusLive(t, m, d, "a")
	focusLive(t, m, d, "b")
	withDialogs(t, m, "a", proto.Dialog{ID: "q", Method: "confirm", Title: "Approve?", Created: time.Now().UnixMilli()})
	require.That(t, m.top() == nil && m.cur.ask == nil, "unfocused session's dialog popped up")
	focusTab(m, "a")
	p := m.cur.ask
	require.That(t, p != nil && p.dialog == "q", "dialog not shown on focus")
	withDialogs(t, m, "a") // another client answered
	require.That(t, m.cur.ask == nil, "stale dialog stayed open")
	// A not-found reply is silent.
	withDialogs(t, m, "a", proto.Dialog{ID: "z", Method: "confirm", Title: "Again?", Created: time.Now().UnixMilli()})
	d.on(proto.MethodSessionDialog, func(proto.Frame) (any, *proto.Error) {
		return nil, &proto.Error{Code: proto.CodeNotFound, Message: "gone"}
	})
	press(t, m, key('y'))
	viewRequest(t, d, proto.MethodSessionDialog, nil)
	require.That(t, !m.toastActive(time.Now()) || m.toast.level != levelError, "not-found answer reported as error")
	withDialogs(t, m, "a")
	synctest.Test(t, func(t *testing.T) {
		now := time.Now().Add(10 * time.Minute).UnixMilli() // daemon ahead of the client
		m.setInfo(proto.DaemonInfo{Now: now})
		meta := m.cur.snapshot.Meta
		meta.Dialogs = []proto.Dialog{{ID: "t", Method: "confirm", Title: "Quick", Created: now, TimeoutMS: 30000}}
		// Reject commands rather than draining real daemon I/O on the fake clock.
		patch := proto.Patch{Session: "a", Revision: m.cur.snapshot.Revision + 1, Meta: &meta}
		require.That(t, event(m, proto.EventSessionPatch, patch) == nil, "unexpected dialog command")
		mustContain(t, m, "Quick", "剩余 30s")
		time.Sleep(30*time.Second - time.Nanosecond)
		require.That(t, m.update(tickMsg{}) == nil, "unexpected command before expiry")
		require.That(t, m.cur.ask != nil && m.cur.ask.dialog == "t", "dialog closed early")
		time.Sleep(time.Nanosecond)
		require.That(t, m.update(tickMsg{}) == nil, "unexpected command on expiry")
		require.That(t, m.cur.ask == nil, "expired dialog still open")
	})
	noQueuedRequest(t, d)
}

func TestInputDialogWithJSONPlaceholder(t *testing.T) {
	m, d := modelFixture(t)
	focusLive(t, m, d, "a")
	const title = "plugin:choose-region:v2"
	const placeholder = `{"options":["A","B"]}`
	withDialogs(t, m, "a", proto.Dialog{ID: "input", Method: "input", Title: title, Placeholder: placeholder, BindingEpoch: 7})
	p := m.cur.ask
	require.That(t, p != nil && p.kind == kindInput && p.title == title && p.edit.Area.Placeholder == placeholder, "ordinary input intercepted")
	typeText(t, m, "plain")
	press(t, m, key(tea.KeyEnter))
	var r proto.DialogResponse
	viewRequest(t, d, proto.MethodSessionDialog, &r)
	require.That(t, r.Dialog == "input" && r.BindingEpoch != nil && *r.BindingEpoch == 7 && !r.Cancelled && r.Value != nil && *r.Value == "plain", r)
}

func TestModelPanelOnRunningSession(t *testing.T) {
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	big := bigRoute()
	big.BackendID = "pi"
	extra := proto.ModelRoute{RouteID: "extra", BackendID: "work", Provider: "other", Model: "extra", Available: true}
	panelModels(d, extra, big, fixtureRoute())
	m.rememberThinking(m.thinkingKey(big), "medium")
	typeText(t, m, "/model")
	press(t, m, key(tea.KeyEnter))
	expectPanelModels(t, d, "a")
	// Existing sessions only show their owning backend's models; foreign routes are hidden.
	mustContain(t, m, "▎ fixture", "big", "Thinking", "‹ high ›")
	mustNotContain(t, m, "extra", "选择模型")
	press(t, m, key(tea.KeyTab))
	mustNotContain(t, m, "extra")
	press(t, m, key(tea.KeyDown), key(tea.KeyEnter))
	noQueuedRequest(t, d)
	require.That(t, !tb.footer.pinned, "Enter on Thinking left the panel open")
	mustNotContain(t, m, "Thinking")

	// Switching models within the owning backend works via keyboard.
	press(t, m, key('l', tea.ModCtrl))
	expectPanelModels(t, d, "a")
	press(t, m, key(tea.KeyUp), key(tea.KeyEnter))
	noQueuedRequest(t, d)
	require.That(t, !tb.footer.pinned && tb.nextRouteID == big.RouteID && tb.session == "a", tb.nextRouteID, tb.session)
	mustContain(t, m, "big medium")
	mustNotContain(t, m, "Thinking")

	// Only on the Thinking row do ←/→ step the level.
	press(t, m, key('l', tea.ModCtrl))
	expectPanelModels(t, d, "a")
	press(t, m, key(tea.KeyDown), key(tea.KeyDown))
	require.That(t, tb.footer.focus == 1, "cursor did not reach Thinking")
	press(t, m, key(tea.KeyRight))
	mustContain(t, m, "big high", "‹ high ›")
	press(t, m, key(tea.KeyLeft))
	mustContain(t, m, "big medium", "‹ medium ›")
	press(t, m, key(tea.KeyLeft))
	mustContain(t, m, "big low", "‹ low ›")
	press(t, m, key(tea.KeyEscape))
	mustNotContain(t, m, "Thinking")
	// Cycle locally through the owning backend's catalog, restoring big's saved level.
	press(t, m, key('p', tea.ModCtrl))
	mustContain(t, m, "fixture high")
	press(t, m, key('p', tea.ModCtrl))
	mustContain(t, m, "big low")
	mustNotContain(t, m, "extra")
	press(t, m, key(tea.KeyTab, tea.ModShift))
	mustContain(t, m, "big medium")
	press(t, m, key(tea.KeyTab, tea.ModShift))
	mustContain(t, m, "big high")
	require.That(t, tb.nextRouteID == big.RouteID && tb.nextThinking == "high" && tb.snapshot.Meta.ActiveRoute == "fixture" && tb.snapshot.Meta.ActiveThinking == "medium", tb.meta())
	noQueuedRequest(t, d)
	typeText(t, m, "/model")
	press(t, m, key(tea.KeyEnter))
	expectPanelModels(t, d, "a")
	require.That(t, tb.footer.pinned, "/model did not open the panel")
	mustContain(t, m, "▎ big", "‹ high ›")
	press(t, m, key(tea.KeyEscape))
	typeText(t, m, "use the selected model")
	press(t, m, key(tea.KeyEnter))
	f := req(t, d)
	var p proto.SubmitParams
	require.NoError(t, json.Unmarshal(f.Params, &p))
	require.That(t, f.Method == proto.MethodSessionSubmit && p.Session == "a" && p.Text == "use the selected model", f.Method, p)
	require.That(t, p.RouteID == "fixture" && p.Thinking == "medium" && p.Speed == "", p)
	require.That(t, tb.nextRouteID == big.RouteID && tb.nextThinking == "high", "active send consumed next selection")

	// New drafts still show all backends with Tab switching and skip backend headings on Up/Down.
	d.on(proto.MethodModelsPreview, fixedReply(proto.ModelsPreviewResult{Routes: []proto.ModelRoute{extra, fixtureRoute(), big}}, nil))
	m.previews[tb.cwd] = &proto.ModelsPreviewResult{Routes: []proto.ModelRoute{extra, fixtureRoute(), big}}
	drain(t, m, m.newDraft())
	draft := m.cur
	press(t, m, key('l', tea.ModCtrl))
	expect(t, d, proto.MethodModelsPreview, nil)
	mustContain(t, m, "extra", "fixture", "▎  big")
	press(t, m, key(tea.KeyTab))
	mustContain(t, m, "▎ extra")
	press(t, m, key(tea.KeyTab, tea.ModShift))
	press(t, m, key(tea.KeyUp), key(tea.KeyUp))
	mustContain(t, m, "▎  extra")
	press(t, m, key(tea.KeyEnter))
	noQueuedRequest(t, d)
	require.That(t, !draft.footer.pinned && draft.draftRoute == extra.RouteID, draft.draftRoute)
}

func TestResumeRenameDelete(t *testing.T) {
	m, d := modelFixture(t)
	list := func(f proto.Frame) (any, *proto.Error) {
		var p proto.SessionsListParams
		_ = json.Unmarshal(f.Params, &p)
		rows := []proto.SessionSummary{{LogicalID: "one", File: "/s/one.jsonl", Name: "One", Cwd: "/project", Modified: time.Now().UnixMilli()}}
		if p.Cwd == "" && p.ProjectCwd == "" {
			rows = append(rows, proto.SessionSummary{LogicalID: "b", File: "/sessions/b.jsonl", FirstMessage: "Elsewhere", Cwd: "/other", Session: "b", Status: proto.StatusWorking})
		}
		return proto.SessionsListResult{Sessions: rows}, nil
	}
	d.on(proto.MethodSessionsList, list)
	typeText(t, m, "/resume")
	press(t, m, key(tea.KeyEnter))
	var lp proto.SessionsListParams
	viewRequest(t, d, proto.MethodSessionsList, &lp)
	require.That(t, lp.ProjectCwd == "/project" && lp.Cwd == "", lp)
	mustContain(t, m, "当前项目", "按标题或目录搜索…", "One")
	mustNotContain(t, m, "恢复会话")
	mustNotContain(t, m, "Elsewhere")
	press(t, m, key(tea.KeyTab))
	lp = proto.SessionsListParams{}
	viewRequest(t, d, proto.MethodSessionsList, &lp)
	require.That(t, lp.ProjectCwd == "" && lp.Cwd == "", lp)
	mustContain(t, m, "Elsewhere", "/other", "全部项目")
	mustNotContain(t, m, "working")
	// Rename from the picker.
	press(t, m, key('r', tea.ModCtrl))
	mustContain(t, m, "重命名会话")
	press(t, m, key('u', tea.ModCtrl))
	typeText(t, m, "Renamed")
	press(t, m, key(tea.KeyEnter))
	var rp proto.SessionsRenameParams
	viewRequest(t, d, proto.MethodSessionsRename, &rp)
	require.That(t, rp.LogicalID == "one" && rp.File == "" && rp.Name == "Renamed", rp)
	// Deletion never offers to stop a writer. The user must do that separately.
	d.on(proto.MethodSessionsDelete, fixedReply(nil, &proto.Error{Code: proto.CodeBusy, Message: "running"}))
	press(t, m, key(tea.KeyDown), key(tea.KeyDelete))
	expect(t, d, proto.MethodSessionsDeletePreview, nil)
	mustContain(t, m, "删除会话", "Elsewhere")
	press(t, m, key('y'))
	var dp proto.SessionsDeleteParams
	viewRequest(t, d, proto.MethodSessionsDelete, &dp)
	require.That(t, !dp.Force && dp.File == "/sessions/b.jsonl", dp)
	require.That(t, strings.Contains(m.toast.text, "单独停止"), m.toast.text)
	mustNotContain(t, m, "强制删除")
	noQueuedRequest(t, d)
	// Choosing a session already open in a tab focuses that tab; another is
	// opened in a new tab.
	m.modals = nil
	focusLive(t, m, d, "b")
	drain(t, m, m.newDraft())
	drain(t, m, m.openResume(true))
	viewRequest(t, d, proto.MethodSessionsList, nil)
	press(t, m, key(tea.KeyDown), key(tea.KeyEnter))
	require.That(t, m.sid() == "b", "open session not focused")
	drain(t, m, m.openResume(false))
	viewRequest(t, d, proto.MethodSessionsList, nil)
	press(t, m, key(tea.KeyEnter))
	var op proto.SessionOpenParams
	expect(t, d, proto.MethodSessionOpen, &op)
	require.That(t, op.LogicalID == "one" && op.File == "", op)
}

func TestDeleteLogicalRefusal(t *testing.T) {
	for _, action := range []string{"cancel", "confirm", "busy", "noID", "other"} {
		t.Run(action, func(t *testing.T) {
			m, d := modelFixture(t)
			id := render.Variant(action == "noID", "", "logical-A")
			d.on(proto.MethodSessionsDelete, func(f proto.Frame) (any, *proto.Error) {
				var p proto.SessionsDeleteParams
				_ = json.Unmarshal(f.Params, &p)
				if action == "busy" && !p.Force {
					return nil, &proto.Error{Code: proto.CodeBusy}
				}
				reason := render.Variant(action == "other", "unverified_identity", "logical_session_required")
				return nil, &proto.Error{Code: proto.CodeUnavailable, Reason: reason, Message: reason}
			})
			openDelete(t, m, d, target{file: "/history", logicalID: id})
			press(t, m, key('y'))
			f := req(t, d)
			require.That(t, f.Method == proto.MethodSessionsDelete, f.Method)
			if action == "noID" {
				viewRequest(t, d, proto.MethodSessionsList, nil)
			} else if action == "other" {
				require.That(t, m.toast.level == levelError && strings.Contains(m.toast.text, "unverified_identity"), m.toast)
			} else if action == "busy" {
				require.That(t, m.top() == nil && strings.Contains(m.toast.text, "单独停止"), m.toast.text)
			} else {
				mustContain(t, m, "保留原生历史")
				if action == "cancel" {
					press(t, m, key('n'))
				} else {
					press(t, m, key('y'))
					var ref proto.LogicalRef
					f := req(t, d)
					require.That(t, f.Method == proto.MethodSessionsHide, f.Method)
					require.NoError(t, json.Unmarshal(f.Params, &ref))
					viewRequest(t, d, proto.MethodSessionsList, nil)
					require.That(t, ref.LogicalID == id, ref)
				}
			}
			noQueuedRequest(t, d)
		})
	}
}

func TestRenameAndDeleteCurrentSession(t *testing.T) {
	m, d := modelFixture(t)
	focusLive(t, m, d, "a")
	typeText(t, m, "/name  Fresh name ")
	press(t, m, key(tea.KeyEnter))
	var rp proto.SessionsRenameParams
	viewRequest(t, d, proto.MethodSessionsRename, &rp)
	require.That(t, rp.LogicalID == "a" && rp.File == "" && rp.Name == "Fresh name", rp)
	press(t, m, key(tea.KeyF2))
	mustContain(t, m, "重命名会话")
	press(t, m, key(tea.KeyEscape))
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) { meta.File = "" })
	m.cur.file = ""
	typeText(t, m, "/name")
	press(t, m, key(tea.KeyEnter))
	mustContain(t, m, "重命名会话") // A logical session does not need a file.
	press(t, m, key(tea.KeyEscape))
	drain(t, m, m.newDraft())
	typeText(t, m, "/name")
	press(t, m, key(tea.KeyEnter))
	noQueuedRequest(t, d)
	mustContain(t, m, "尚未保存")
	drain(t, m, focusTab(m, "a"))
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) { meta.File = "/sessions/a.jsonl" })
	typeText(t, m, "/delete")
	press(t, m, key(tea.KeyEnter))
	expect(t, d, proto.MethodSessionsDeletePreview, nil)
	press(t, m, key('n'))
	noQueuedRequest(t, d)
	typeText(t, m, "/delete")
	press(t, m, key(tea.KeyEnter))
	expect(t, d, proto.MethodSessionsDeletePreview, nil)
	press(t, m, key('y'))
	var dp proto.SessionsDeleteParams
	viewRequest(t, d, proto.MethodSessionsDelete, &dp)
	require.That(t, dp.File == "/sessions/a.jsonl" && !dp.Force, dp)
}

func TestThemePreviewSaveAndRestore(t *testing.T) {
	m, _ := modelFixture(t)
	m.setMessageStyle(config.MessageStyle3)
	orig := m.opts.Theme
	name := m.opts.ThemeName
	require.NoError(t, config.SaveTheme(name))
	path := filepath.Join(os.Getenv(proto.EnvStateDir), "tui.json")
	disk := func() string {
		b, err := os.ReadFile(path)
		require.NoError(t, err)
		return string(b)
	}
	initial := disk()
	p := openSetting(t, m)
	press(t, m, key(tea.KeyEnter))
	untouched := func() {
		t.Helper()
		require.That(t, m.top() == p && len(m.modals) == 1 && m.opts.Theme == orig && m.opts.ThemeName == name && disk() == initial, "preview changed applied preferences or popup")
	}
	// Browsing previews on the whole client, never on disk.
	previewing := func(i int) {
		t.Helper()
		o := p.options[p.visible()[i]]
		require.Thatf(t, p.selected == i && m.top() == p && m.opts.ThemeName == o.value && m.opts.Theme != orig && disk() == initial && m.opts.Theme.MessageStyle == config.MessageStyle3, "not previewing %q: %q", o.value, m.opts.ThemeName)
	}
	_, g := m.renderPopup(p, 100, 28)
	press(t, m, key(tea.KeyDown))
	previewing(1)
	rows, _ := m.renderPopup(p, 100, 28)
	require.That(t, strings.Contains(rows[0], "\x1b[38;2;"), "the list is not drawn in the previewed palette")
	drain(t, m, m.wheel(tea.Mouse{Button: tea.MouseWheelDown}))
	require.That(t, p.selected != 1, "wheel did not browse")
	drain(t, m, m.popupClick(p, g, g.optionLeft, g.optionY+2))
	previewing(2)
	drain(t, m, m.popupClick(p, g, g.optionRight+2, g.optionY))
	previewing(2) // the sample column is not a list row
	press(t, m, key(tea.KeyEscape))
	untouched()
	if o, _ := p.chosen(); o.value != "theme" {
		t.Fatal("cancel did not return to theme row")
	}
	press(t, m, key(tea.KeyEnter), key(tea.KeyDown))
	candidate, _ := p.chosen()
	press(t, m, key(tea.KeyEnter))
	require.That(t, m.top() == p && m.opts.ThemeName == candidate.value && config.ReadPreferences().ThemeName() == candidate.value && disk() != initial && m.opts.Theme.MessageStyle == config.MessageStyle3, "confirmation did not apply and persist selection independently of message style")
}

func TestHelpUsesEffectiveKeys(t *testing.T) {
	m, _, x := ownerFixture(t)
	patchMeta(t, m, x.session, func(s *proto.SessionMeta) {
		s.Actions.Fork, s.Actions.Handoff, s.Actions.Compact, s.Actions.CompactInstructions = true, true, true, true
	})
	typeText(t, m, "/help")
	press(t, m, key(tea.KeyEnter))
	mustContain(t, m, "快捷键与命令", "^N", "在当前项目新建会话")
	text := m.helpText()
	for _, k := range keymap {
		require.That(t, strings.Contains(text, k.help.zh), "help lacks", k.action)
		require.That(t, k.action != "app.message.steer" && k.action != "app.message.cancelPending", k.action)
	}
	for _, c := range builtins {
		require.That(t, strings.Contains(text, "/"+c.name) && strings.Contains(text, c.help.zh), "help lacks", c.name)
	}
}

func TestUntrustedEditorPrefillsSanitized(t *testing.T) {
	dirty := "\x1b[31m\x1b]0;evil\a\u202ehello\x07\x1b[0m"
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")

	// 1. handoff draft + control-only handoff rejection.
	m.handoffReady(request{tab: tb.id, session: tb.session, epoch: tb.epoch}, proto.SessionHandoffResult{TargetBackend: "b2", Text: "\x1b[31m\x07\u202e   "})
	require.That(t, m.cur == tb, "control-only handoff was accepted")
	m.applyHandoffDraft(tb, proto.SessionHandoffResult{TargetBackend: "b2", Text: dirty}, true)
	require.Thatf(t, m.cur.editor.Value() == "hello", "handoff draft unsanitized: %q", m.cur.editor.Value())

	// 2. extension dialog Prefill.
	p := m.dialogPopup("a", proto.Dialog{ID: "d1", Method: "input", Title: "Input", Prefill: dirty})
	require.Thatf(t, p.edit.Value() == "hello", "dialog prefill unsanitized: %q", p.edit.Value())

	// 3. questionnaire custom answer (direct input and option-selected input).
	qp := m.questionnairePopup("a", proto.Dialog{ID: "q1", Questionnaire: &view.Questionnaire{
		Questions: []view.Question{{Question: "Q?", Answer: &view.QuestionAnswer{Custom: []string{dirty}}}},
	}})
	require.Thatf(t, qp.edit.Value() == "hello", "questionnaire open prefill unsanitized: %q", qp.edit.Value())
	qp2 := m.questionnairePopup("a", proto.Dialog{ID: "q2", Questionnaire: &view.Questionnaire{
		Questions: []view.Question{{Question: "Q?", Options: []string{"A"}, Answer: &view.QuestionAnswer{Custom: []string{dirty}}}},
	}})
	qp2.selected = qp2.quest.inputRow()
	m.questSubmit(qp2)
	require.Thatf(t, qp2.edit.Value() == "hello", "questionnaire edit prefill unsanitized: %q", qp2.edit.Value())

	// 4. askRename / prompt.
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) { meta.Name = dirty })
	m.askRename(tb.target())
	require.Thatf(t, m.top().edit.Value() == "hello", "rename prompt unsanitized: %q", m.top().edit.Value())
	m.modals = nil

	// 5. openProjectForm (rename, cwd, and tab candidate).
	m.opts.Cwd = "/tmp/" + dirty
	m.openProjectForm(&proto.ProjectRef{Name: dirty, Cwd: m.opts.Cwd})
	require.Thatf(t, m.form.name.Value() == "hello" && m.form.path.Value() == "/tmp/hello", "project form rename unsanitized: %q %q", m.form.name.Value(), m.form.path.Value())
	m.openProjectForm(nil)
	require.Thatf(t, m.form.path.Value() == "/tmp/hello", "project form path unsanitized: %q", m.form.path.Value())
	m.form.pathActive = true
	m.form.candidate = "/dir/" + dirty
	m.formKey(key(tea.KeyTab), "tab")
	require.Thatf(t, m.form.path.Value() == "/dir/hello", "project form candidate unsanitized: %q", m.form.path.Value())
	m.form = nil
}

func TestSessionActionsShortTerminalPlacement(t *testing.T) {
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	for _, h := range []int{2, 3, 4, 5} {
		m.update(tea.WindowSizeMsg{Width: 60, Height: h})
		m.modals = nil
		m.openSessionActions(tb)
		screen(m)
		require.Thatf(t, !m.lay.popup.active || m.lay.popup.y >= 0, "height %d placed sessionActions at negative y=%d", h, m.lay.popup.y)
	}
}
