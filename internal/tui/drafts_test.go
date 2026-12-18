package tui

import (
	"encoding/json"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

func previewFixture(d *fakeDaemon) {
	d.on(proto.MethodModelsPreview, func(f proto.Frame) (any, *proto.Error) {
		var p proto.ModelsPreviewParams
		_ = json.Unmarshal(f.Params, &p)
		current, thinking := view.ModelInfo{ID: "m1", Provider: "p"}, "medium"
		if p.File != "" {
			current, thinking = view.ModelInfo{ID: "hist", Provider: "p"}, "low"
		}
		return proto.ModelsPreviewResult{Current: current, Thinking: thinking, Models: []proto.ModelPreview{
			{ModelInfo: view.ModelInfo{ID: "m1", Provider: "p"}, Levels: []string{"low", "medium", "high"}},
			{ModelInfo: view.ModelInfo{ID: "m2", Provider: "p"}, Levels: []string{"off", "high"}},
		}}, nil
	})
}

// nextOf returns the next request among methods, skipping background ones.
func nextOf(t *testing.T, d *fakeDaemon, methods ...string) proto.Frame {
	t.Helper()
	for {
		f := req(t, d)
		if slices.Contains(methods, f.Method) {
			return f
		}
		require.Thatf(t, !strings.HasPrefix(f.Method, "session.") || f.Method == proto.MethodSessionCommands, "unexpected %s before %v", f.Method, methods)
	}
}

// firstSubscribedPrompt checks wire order without skipping an early prompt.
func firstSubscribedPrompt(t *testing.T, d *fakeDaemon) proto.PromptParams {
	t.Helper()
	f := nextOf(t, d, proto.MethodSessionSubscribe, proto.MethodSessionPrompt)
	require.That(t, f.Method == proto.MethodSessionSubscribe, "prompt before subscribe")
	var p proto.PromptParams
	expect(t, d, proto.MethodSessionPrompt, &p)
	return p
}

func TestDraftIsLocalUntilFirstSend(t *testing.T) {
	m, d := modelFixture(t)
	// The assertions below use the English sidebar copy.
	m.setLanguage(i18n.English)
	previewFixture(d)
	drain(t, m, m.requestPreview("/project"))
	expect(t, d, proto.MethodModelsPreview, nil)
	// New session sends nothing: no Pi, no file.
	press(t, m, key('n', tea.ModCtrl))
	noRequest(t, d)
	require.That(t, m.sid() == "" && m.cur.explicit && len(m.listedTabs()) == 1, "New session did not open a listed draft")
	mustContain(t, m, "New session", "m1 medium")
	// Ctrl+N again reuses the empty draft.
	press(t, m, key('n', tea.ModCtrl))
	require.That(t, len(m.tabs) == 1, "second New session added a tab")
	// The model panel uses the preview and only stages choices.
	press(t, m, key('l', tea.ModCtrl))
	noRequest(t, d)
	mustContain(t, m, "▎ m1", "m2", "Thinking")
	press(t, m, key(tea.KeyDown), key(tea.KeyEnter))
	noRequest(t, d)
	mustNotContain(t, m, "m2 medium")
	require.That(t, slices.Equal(m.thinkingLevels(m.cur), []string{"off", "high"}), "carried m1's level into m2")
	press(t, m, key(tea.KeyEscape))
	mustNotContain(t, m, "▎ m1", "▎ m2")
	press(t, m, key(tea.KeyTab, tea.ModShift))
	mustContain(t, m, "m2 off")
	press(t, m, key(tea.KeyTab, tea.ModShift))
	noRequest(t, d)
	mustContain(t, m, "m2 high")
	// The first send creates the session with the staged settings, then
	// subscribes and prompts, in that order. A second Enter meanwhile does
	// not create another session.
	typeText(t, m, "hello")
	first := m.update(key(tea.KeyEnter))
	require.That(t, m.cur.editor.Value() == "" && m.cur.creating, "editor not cleared at once")
	mustContain(t, m, "hello")
	typeText(t, m, "again")
	press(t, m, key(tea.KeyEnter))
	require.That(t, m.toast.text == "The previous message is still being sent", "second send not refused")
	drain(t, m, first)
	var n proto.SessionNewParams
	f := nextOf(t, d, proto.MethodSessionNew)
	_ = json.Unmarshal(f.Params, &n)
	require.That(t, n.Cwd == "/project" && n.Provider == "p" && n.ModelID == "m2" && n.Thinking == "high", n)
	p := firstSubscribedPrompt(t, d)
	require.That(t, p.Session == "n" && p.Text == "hello" && m.sid() == "n" && m.cur.staged.empty() && m.cur.editor.Value() == "again", p, m.sid(), m.cur.editor.Value())
}

func TestLegacyModelSwitchClearsStagedThinking(t *testing.T) {
	m, d := modelFixture(t)
	previewFixture(d)
	x := m.cur
	drain(t, m, m.requestPreview(x.cwd))
	expect(t, d, proto.MethodModelsPreview, nil)
	x.staged.thinking = "low"
	m.cyclePreview(x, proto.MethodSessionModels, 1)
	require.That(t, x.staged.model.ID == "m2" && x.staged.thinking == "", x.staged)
	x.staged.thinking = "off"
	m.applyModel(x, footerOption{model: m.previewFor(x).Current})
	require.That(t, x.staged.model.ID == "m1" && x.staged.thinking == "", x.staged)
	noRequest(t, d)
}

func TestDraftCreateFailureRestoresInput(t *testing.T) {
	m, d := modelFixture(t)
	d.on(proto.MethodSessionNew, func(proto.Frame) (any, *proto.Error) {
		return nil, &proto.Error{Code: proto.CodeUnknown, Message: "timeout"}
	})
	typeText(t, m, "keep me")
	press(t, m, key(tea.KeyEnter))
	expect(t, d, proto.MethodSessionNew, nil)
	require.That(t, m.cur.editor.Value() == "keep me" && m.cur.session == "" && strings.Contains(m.toast.text, "未自动重发"), m.cur.editor.Value(), m.toast)
	noRequest(t, d)
}

func TestColdSessionPickersNeverStartPi(t *testing.T) {
	m, d := modelFixture(t)
	previewFixture(d)
	d.on(proto.MethodSessionSubscribe, func(f proto.Frame) (any, *proto.Error) {
		var ref proto.SessionRef
		_ = json.Unmarshal(f.Params, &ref)
		s := snapshot(ref.Session)
		s.Meta.Phase, s.Meta.Status, s.Meta.Busy = proto.PhaseCold, proto.StatusIdle, false
		s.Meta.Model, s.Meta.Thinking = view.ModelInfo{ID: "hist", Provider: "p"}, "low"
		return s, nil
	})
	tb := focusLive(t, m, d, "a")
	mustContain(t, m, "hist low")
	press(t, m, key('l', tea.ModCtrl))
	var pp proto.ModelsPreviewParams
	f := nextOf(t, d, proto.MethodModelsPreview, proto.MethodSessionModels)
	_ = json.Unmarshal(f.Params, &pp)
	require.That(t, f.Method == proto.MethodModelsPreview && pp.File == "/sessions/a.jsonl", f.Method, pp)
	press(t, m, key(tea.KeyEnter)) // m1 (the first) is staged
	mustNotContain(t, m, "m1 low")
	press(t, m, key(tea.KeyTab, tea.ModShift), key(tea.KeyTab, tea.ModShift))
	noRequest(t, d)
	mustContain(t, m, "m1 medium")
	// Slash completion offers built-ins only while Pi is not running.
	tb.commands = []proto.Command{{Name: "ext-only"}}
	typeText(t, m, "/ext")
	require.That(t, !strings.Contains(screen(m), "/ext-only"), "cold tab completes Pi commands")
	press(t, m, key('u', tea.ModCtrl))
	m.update(tea.KeyPressMsg{Code: tea.KeyEscape})
	// The first send applies the staged settings, then prompts.
	typeText(t, m, "go")
	press(t, m, key(tea.KeyEnter))
	f = nextOf(t, d, proto.MethodSessionSetModel)
	require.That(t, f.Method == proto.MethodSessionSetModel, f.Method)
	nextOf(t, d, proto.MethodSessionSetThinking)
	var p proto.PromptParams
	_ = json.Unmarshal(nextOf(t, d, proto.MethodSessionPrompt).Params, &p)
	require.That(t, p.Text == "go" && tb.staged.empty(), p, tb.staged)
}

func TestRecentsMarkLaterLiveSessionsWithoutAddingTabs(t *testing.T) {
	m, d := wideFixture(t)
	m.acceptLive(nil) // The startup list was empty.
	focusLive(t, m, d, "a")
	recent := []proto.SessionSummary{
		{File: "/s/one.jsonl", Name: "One busy", Cwd: "/project", Modified: time.Now().UnixMilli()},
		{File: "/s/two.jsonl", Name: "Two idle", Cwd: "/project", Modified: time.Now().Add(-time.Minute).UnixMilli()},
	}
	d.on(proto.MethodSessionsList, func(proto.Frame) (any, *proto.Error) { return proto.SessionsListResult{Sessions: recent}, nil })
	drain(t, m, event(m, proto.EventSessionsLive, proto.SessionsLive{Sessions: []proto.SessionInfo{
		{Session: "s1", File: "/s/one.jsonl", Cwd: "/project", Phase: proto.PhaseLive, Status: proto.StatusWorking},
		{Session: "s2", Cwd: "/project", Phase: proto.PhaseLive, Status: proto.StatusWaiting, Title: "Fresh run"},
		{Session: "s3", File: "/s/two.jsonl", Cwd: "/project", Phase: proto.PhaseLive, Status: proto.StatusIdle},
		{Session: "s4", Cwd: "/elsewhere", Phase: proto.PhaseLive, Status: proto.StatusWorking, Title: "Other project"},
	}}))
	require.That(t, len(m.tabs) == 1, "running sessions became tabs")
	rows := strings.Split(screen(m), "\n")
	icon := func(name string) string {
		for _, r := range rows {
			if i := strings.Index(r, name); i >= 0 {
				return strings.TrimRight(r[:i], " ")
			}
		}
		t.Fatalf("%q not in RECENTS:\n%s", name, strings.Join(rows, "\n"))
		return ""
	}
	require.Thatf(t, icon("One busy") == icon("Two idle") && strings.HasSuffix(icon("Fresh run"), "?"), "unexpected working or waiting marker: %q %q", icon("One busy"), icon("Fresh run"))
	s := icon("Two idle")
	require.Thatf(t, !strings.ContainsAny(s, "?•◆⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏"), "idle row has an icon: %q", s)
	mustContain(t, m, "Other project")
	for _, e := range m.sideEntries() {
		require.That(t, e.name != "Other project", "other project leaked into RECENTS")
	}
	// A fileless running session is attached by its handle.
	entries := m.sideEntries()
	for _, e := range entries {
		if e.name == "Fresh run" {
			drain(t, m, m.selectEntry(e))
		}
	}
	var ref proto.SessionRef
	f := nextOf(t, d, proto.MethodSessionSubscribe, proto.MethodSessionOpen)
	_ = json.Unmarshal(f.Params, &ref)
	require.That(t, f.Method == proto.MethodSessionSubscribe && ref.Session == "s2" && m.sid() == "s2" && len(m.tabs) == 2, f.Method, ref, m.sid())
}
