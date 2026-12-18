package tui

import (
	"encoding/json"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func panelModels(d *fakeDaemon, models ...view.ModelInfo) {
	d.on(proto.MethodSessionModels, func(proto.Frame) (any, *proto.Error) {
		return proto.ModelsResult{Models: models, Current: models[0]}, nil
	})
	d.on(proto.MethodSessionThinkingLevels, func(proto.Frame) (any, *proto.Error) {
		return proto.ThinkingLevelsResult{Levels: []string{"low", "medium", "high"}, Current: "medium"}, nil
	})
}

func clickAt(t *testing.T, m *Model, x, y int) {
	t.Helper()
	screen(m)
	drain(t, m, m.update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft}))
}

// openPanel clicks the footer's model(thinking) target.
func openPanel(t *testing.T, m *Model) {
	t.Helper()
	screen(m)
	r := m.lay.model
	require.That(t, r.w != 0, "no footer model target")
	clickAt(t, m, m.lay.mainX+r.x, r.y)
	require.That(t, m.cur.footer.pinned, "panel not opened")
	screen(m)
}

func TestModelPanelMouse(t *testing.T) { bothSides(t, testModelPanelMouse) }

func testModelPanelMouse(t *testing.T, right bool) {
	m, d, tb := wideSideFixture(t, right)
	panelModels(d, view.ModelInfo{ID: "fixture", Provider: "test"}, view.ModelInfo{ID: "big", Provider: "other"})
	openPanel(t, m)
	expect(t, d, proto.MethodSessionModels, nil)
	expect(t, d, proto.MethodSessionThinkingLevels, nil)
	// The panel sits on the footer target, inside the main pane.
	box, start, count := m.footerGeom(tb)
	r := m.lay.model
	require.Thatf(t, box.w != 0 && box.y+box.h == r.y && box.x >= 0 && box.x+box.w <= m.lay.mainW && start == 0 && count == 4, "panel %+v start %d count %d, target %+v, main %d", box, start, count, r, m.lay.mainW)
	rows := strings.Split(screen(m), "\n")
	cell := func(y int) string { return ansi.Cut(rows[y], m.lay.mainX+box.x, m.lay.mainX+box.x+box.w) }
	if !strings.Contains(cell(box.y+1), "other") || !strings.Contains(cell(box.y+2), "big") || !strings.Contains(cell(box.y+4), "▎ fixture") {
		t.Fatalf("panel rows:\n%s\n%s\n%s", cell(box.y+1), cell(box.y+2), cell(box.y+4))
	}
	// Rows and the open dropdown are pointer targets; the transcript is not.
	wantShape(t, m, m.lay.mainX+box.x+3, box.y+2, pointerHand, "model row")
	wantShape(t, m, m.lay.mainX+2, 1, pointerText, "transcript")
	// A heading does nothing; a model row applies it.
	clickAt(t, m, m.lay.mainX+box.x+3, box.y+1)
	noQueuedRequest(t, d)
	clickAt(t, m, m.lay.mainX+box.x+3, box.y+2)
	var sm proto.SetModelParams
	expect(t, d, proto.MethodSessionSetModel, &sm)
	require.That(t, sm.ID == "big" && tb.footer.pinned, sm, tb.footer.pinned)
	// The Thinking row opens a dropdown upward, right-aligned with the row.
	row := m.settingRect(tb, false)
	clickAt(t, m, m.lay.mainX+row.x+1, row.y)
	menu, open := m.settingMenu(tb)
	require.Thatf(t, open && menu.y+menu.h == row.y && menu.x+menu.w == row.x+row.w, "menu %+v open %v, row %+v", menu, open, row)
	mustContain(t, m, "> medium")
	wantShape(t, m, m.lay.mainX+menu.x+2, menu.y+1, pointerHand, "dropdown")
	clickAt(t, m, m.lay.mainX+menu.x+2, menu.y+1+2) // high
	var st proto.SetThinkingParams
	expect(t, d, proto.MethodSessionSetThinking, &st)
	require.That(t, st.Level == "high" && tb.footer.menu == 0, st, tb.footer.menu)
	// Esc closes the dropdown first, then the panel.
	clickAt(t, m, m.lay.mainX+row.x+1, row.y)
	press(t, m, key(tea.KeyEscape))
	require.That(t, tb.footer.menu == 0 && tb.footer.pinned, "escape did not close only the dropdown")
	// The wheel over the Thinking row steps it; elsewhere it is consumed.
	screen(m)
	drain(t, m, m.update(tea.MouseWheelMsg{X: m.lay.mainX + row.x + 1, Y: row.y, Button: tea.MouseWheelDown}))
	expect(t, d, proto.MethodSessionSetThinking, &st)
	require.That(t, st.Level == "high", st)
	press(t, m, key(tea.KeyEscape))
	require.That(t, !tb.footer.pinned, "escape did not close the panel")
	// A click elsewhere, the footer target included, closes the panel and
	// does nothing else.
	openPanel(t, m)
	clickAt(t, m, m.lay.mainX+2, 1)
	require.That(t, !tb.footer.pinned, "outside click kept the panel")
	openPanel(t, m)
	clickAt(t, m, m.lay.mainX+r.x, r.y)
	require.That(t, !tb.footer.pinned, "footer target did not close the panel")
	noQueuedRequest(t, d)
}

func codexSnapshot(fast string) func(proto.Frame) (any, *proto.Error) {
	return func(f proto.Frame) (any, *proto.Error) {
		var ref proto.SessionRef
		_ = json.Unmarshal(f.Params, &ref)
		s := snapshot(ref.Session)
		s.Meta.Busy, s.Meta.Status = false, proto.StatusIdle
		s.Meta.Model, s.Meta.Fast = view.ModelInfo{ID: "gpt-x", Provider: "openai-codex"}, fast
		return s, nil
	}
}

func TestFastmodeOnRunningSession(t *testing.T) {
	m, d := modelFixture(t)
	levels := []string{"normal", "fast", "ultrafast"}
	d.on(proto.MethodSessionSubscribe, codexSnapshot("fast"))
	d.on(proto.MethodFastSet, func(f proto.Frame) (any, *proto.Error) {
		var p proto.FastSetParams
		_ = json.Unmarshal(f.Params, &p)
		return proto.FastState{Level: p.Level, Levels: levels}, nil
	})
	panelModels(d, view.ModelInfo{ID: "gpt-x", Provider: "openai-codex"}, view.ModelInfo{ID: "fixture", Provider: "test"})
	drain(t, m, event(m, proto.EventFastChanged, proto.FastState{Level: "normal", Levels: levels}))
	tb := focusLive(t, m, d, "a")
	// The session's own mode (not the daemon default) drives the footer.
	mustContain(t, m, "gpt-x medium x2.5")
	// The multiplier means higher spend, so it carries the warning colour.
	footer := m.inputFooter(tb, 100, 0)
	require.That(t, strings.Contains(footer, paint("gpt-x", m.opts.Theme.Text)+paint(" medium", m.opts.Theme.Dim)+paint(" x2.5", m.opts.Theme.Warning)), footer)
	press(t, m, key('l', tea.ModCtrl))
	expect(t, d, proto.MethodSessionModels, nil)
	mustContain(t, m, "Fastmode", "fast x2.5 ▾", "Thinking")
	// The word-move keys step Fastmode; the daemon applies it everywhere.
	press(t, m, key(tea.KeyRight, tea.ModAlt))
	var p proto.FastSetParams
	expect(t, d, proto.MethodFastSet, &p)
	require.That(t, p.Level == "ultrafast" && m.fast.Level == "ultrafast" && !(m.fastSetting), p, m.fast, m.fastSetting)
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) { meta.Fast = "ultrafast" })
	mustContain(t, m, "gpt-x medium x8", "ultrafast x8 ▾")
	// The Fastmode dropdown lists the labelled modes.
	row := m.settingRect(tb, true)
	clickAt(t, m, m.lay.mainX+row.x+1, row.y)
	mustContain(t, m, "normal x1", "> ultrafast x8")
	press(t, m, key(tea.KeyEscape), key(tea.KeyEscape))
	// normal has no footer suffix.
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) { meta.Fast = "normal" })
	mustContain(t, m, "gpt-x medium")
	// Not an openai-codex model, or the extension is missing: no row.
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) { meta.Model = view.ModelInfo{ID: "fixture", Provider: "test"} })
	press(t, m, key('l', tea.ModCtrl))
	mustNotContain(t, m, "Fastmode")
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) {
		meta.Model, meta.Fast = view.ModelInfo{ID: "gpt-x", Provider: "openai-codex"}, ""
	})
	mustNotContain(t, m, "Fastmode", "x2.5", "x8")
}

func TestFastmodeOnDraftStartsNoPi(t *testing.T) {
	m, d := modelFixture(t)
	levels := []string{"normal", "fast", "ultrafast"}
	d.on(proto.MethodModelsPreview, func(proto.Frame) (any, *proto.Error) {
		codex := view.ModelInfo{ID: "gpt-x", Provider: "openai-codex"}
		return proto.ModelsPreviewResult{Current: codex, Thinking: "high", Models: []proto.ModelPreview{
			{ModelInfo: codex, Levels: []string{"low", "high"}},
		}, Available: []proto.ModelPreview{
			{ModelInfo: codex, Levels: []string{"low", "high"}},
			{ModelInfo: view.ModelInfo{ID: "other", Provider: "test"}},
		}}, nil
	})
	d.on(proto.MethodFastGet, func(proto.Frame) (any, *proto.Error) { return proto.FastState{Level: "fast", Levels: levels}, nil })
	drain(t, m, m.requestFast())
	drain(t, m, m.requestPreview("/project"))
	expect(t, d, proto.MethodFastGet, nil)
	expect(t, d, proto.MethodModelsPreview, nil)
	mustContain(t, m, "gpt-x high x2.5")
	press(t, m, key('l', tea.ModCtrl))
	noQueuedRequest(t, d)
	mustContain(t, m, "Fastmode", "fast x2.5 ▾", "▎ gpt-x")
	mustNotContain(t, m, "other")
	press(t, m, key(tea.KeyTab)) // every available model
	mustContain(t, m, "other")
	before := m.cur.staged
	press(t, m, key(tea.KeyLeft)) // on the list ←→ switch the scope, not thinking
	mustNotContain(t, m, "other")
	press(t, m, key(tea.KeyRight))
	mustContain(t, m, "other")
	require.That(t, m.cur.staged == before, "switching the scope changed the selection", m.cur.staged)
	for i := 0; i < 4 && m.cur.footer.focus != 1; i++ {
		press(t, m, key(tea.KeyDown))
	}
	require.That(t, m.cur.footer.focus == 1, "cursor did not reach Thinking")
	press(t, m, key(tea.KeyLeft)) // thinking: staged only
	noQueuedRequest(t, d)
	require.That(t, m.cur.staged.thinking == "low", m.cur.staged)
	press(t, m, key(tea.KeyUp)) // back to the list, where alt+← is Fastmode
	press(t, m, key(tea.KeyLeft, tea.ModAlt))
	f := req(t, d)
	var p proto.FastSetParams
	_ = json.Unmarshal(f.Params, &p)
	require.That(t, f.Method == proto.MethodFastSet && p.Level == "normal", f.Method, p)
	noQueuedRequest(t, d) // nothing else: no session, no Pi
	drain(t, m, event(m, proto.EventFastChanged, proto.FastState{Level: "ultrafast", Levels: levels}))
	mustContain(t, m, "gpt-x low x8")
}

func TestPiFastmodeWithNativeCodexInCatalog(t *testing.T) {
	m, d := modelFixture(t)
	m.routes = true
	m.fast = proto.FastState{Level: "fast", Levels: codexFastLevels}
	pi := proto.ModelRoute{RouteID: "p", BackendID: "work", Provider: "openai-codex", Model: "gpt-x", Available: true, Thinking: []string{"high"}}
	native := proto.ModelRoute{RouteID: "c", BackendID: "cx", Provider: "codex", Model: "gpt-x", Available: true, Speeds: []string{"normal", "fast"}}
	pv := proto.ModelsPreviewResult{Routes: []proto.ModelRoute{pi, native}, DefaultRoute: pi.RouteID, Models: []proto.ModelPreview{{ModelInfo: routeModel(pi)}}}
	d.on(proto.MethodModelsPreview, func(proto.Frame) (any, *proto.Error) { return pv, nil })
	d.on(proto.MethodFastSet, func(proto.Frame) (any, *proto.Error) {
		return proto.FastState{Level: "ultrafast", Levels: codexFastLevels}, nil
	})
	openPanel(t, m)
	expect(t, d, proto.MethodModelsPreview, nil)
	mustContain(t, m, "Fastmode", "fast x2.5", "gpt-x high x2.5")
	press(t, m, key(tea.KeyRight, tea.ModAlt))
	var p proto.FastSetParams
	expect(t, d, proto.MethodFastSet, &p)
	require.That(t, p.Level == "ultrafast", p)
	mustContain(t, m, "ultrafast x8")
	noQueuedRequest(t, d)

	m.chooseRoute(m.cur, native.RouteID, "")
	row, ok := m.fastRow(m.cur)
	require.That(t, ok && row.native && row.value == "auto", row)
	press(t, m, key(tea.KeyRight, tea.ModAlt))
	noQueuedRequest(t, d)
	m.chooseRoute(m.cur, pi.RouteID, "")
	other := pi
	other.RouteID, other.BackendID = "other", "second-pi"
	catalog := m.previews[m.cur.cwd]
	catalog.Routes = append(catalog.Routes, other)
	mustNotContain(t, m, "Fastmode")
	press(t, m, key(tea.KeyRight, tea.ModAlt))
	noQueuedRequest(t, d)
}

func TestPiFastmodeFollowsSelectedBackend(t *testing.T) {
	m, _ := modelFixture(t)
	m.routes = true
	m.fast = proto.FastState{Level: "fast", Levels: codexFastLevels}
	x := m.cur
	x.session, x.ready = "h", true
	x.snapshot.Meta.SessionInfo = proto.SessionInfo{Session: "h", SelectedRoute: "next", ActiveRoute: "current", Phase: proto.PhaseLive}
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: []proto.ModelRoute{
		{RouteID: "next", BackendID: "work", Provider: "openai-codex", Model: "gpt-next", Available: true},
		{RouteID: "current", BackendID: "work", Provider: "openai-codex", Model: "gpt-old", Available: true},
		{RouteID: "native", BackendID: "cx", Provider: "codex", Model: "gpt-old", Available: true},
	}}
	check := func(want string) {
		t.Helper()
		row, ok := m.fastRow(x)
		require.Thatf(t, ok == (want != "") && row.value == want && !(row.native), "want Pi Fastmode %q, got %+v visible=%v", want, row, ok)
	}
	x.snapshot.Meta.Fast = "ultrafast"
	check("ultrafast") // same writer, different model
	x.snapshot.Meta.Fast = ""
	check("") // live Pi without the extension
	x.snapshot.Meta.ActiveRoute = "native"
	check("fast") // the current writer cannot report the next Pi's level
	x.snapshot.Meta.ActiveRoute = ""
	check("fast")
	x.snapshot.Meta.Source = "work"
	x.snapshot.Meta.Fast = "normal"
	check("normal")
	x.snapshot.Meta.Phase = proto.PhaseCold
	check("fast")
}

func TestFastmodeQuietOnOlderDaemon(t *testing.T) {
	m, d := modelFixture(t)
	d.on(proto.MethodFastGet, func(proto.Frame) (any, *proto.Error) {
		return nil, &proto.Error{Code: proto.CodeUnknownMethod, Message: "unknown method"}
	})
	m.fast = proto.FastState{Level: "fast", Levels: codexFastLevels}
	drain(t, m, m.requestFast())
	require.That(t, m.fast.Level == "" && m.toast.text == "", m.fast, m.toast.text)
}

func TestModelPanelDropsStaleReplies(t *testing.T) {
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	// Levels asked for another model are dropped and asked for again.
	tb.footer.pinned, tb.footer.levelsVersion = true, 9
	m.footerLevelsReady(request{version: 9, session: "a", model: "a\x00other/x"}, tb, []string{"x"})
	require.That(t, tb.footer.levelsVersion == 0 && tb.footer.levels == nil && tb.footer.levelsFor != levelsKey(tb), tb.footer)
	// A reply for a tab rebound to another handle only clears its flags.
	tb.footer.loading, tb.footer.version, tb.footer.setting = true, 11, true
	for _, method := range []string{proto.MethodSessionModels, proto.MethodSessionSetModel} {
		r := request{method: method, session: "old", tab: tb.id, action: actFooter, version: 11}
		drain(t, m, m.receive(client.Message{Frame: proto.Frame{ID: 1, Result: raw(proto.ModelsResult{Models: []view.ModelInfo{{ID: "x", Provider: "y"}}})}, Tag: r}))
	}
	require.That(t, !(tb.footer.loading) && !(tb.footer.setting) && tb.footer.modelsFor != "old", tb.footer)
	// A disconnect forgets the panel and any request in flight.
	m.fastSetting = true
	m.disconnected()
	require.That(t, !(tb.footer.pinned) && !(tb.footer.loading) && !(m.fastSetting), tb.footer, m.fastSetting)
}

func TestModelPanelReadOnly(t *testing.T) {
	m, d := wideFixture(t)
	focusLive(t, m, d, "a")
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) { meta.ReadOnly, meta.Owner = true, "PID 1" })
	screen(m)
	r := m.lay.model
	wantShape(t, m, m.lay.mainX+r.x, r.y, pointerText, "read-only footer model")
	clickAt(t, m, m.lay.mainX+r.x, r.y)
	press(t, m, key('l', tea.ModCtrl))
	require.That(t, !m.cur.footer.pinned || !m.footerVisible(m.cur), "panel shown on a read-only session")
	noQueuedRequest(t, d)
}

func TestModelPanelNeverOverflows(t *testing.T) {
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	long := view.ModelInfo{ID: "a-very-long-model-identifier-that-will-not-fit-anywhere-really", Provider: "openai-codex"}
	var models []view.ModelInfo
	for i := 0; i < 12; i++ {
		models = append(models, view.ModelInfo{ID: "model-" + string(rune('a'+i)), Provider: "p" + string(rune('a'+i%3))})
	}
	panelModels(d, append([]view.ModelInfo{long}, models...)...)
	m.fast = proto.FastState{Level: "fast", Levels: codexFastLevels}
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) { meta.Model, meta.Fast = long, "fast" })
	press(t, m, key('l', tea.ModCtrl))
	expect(t, d, proto.MethodSessionModels, nil)
	for _, right := range []bool{false, true} {
		m.opts.SidebarRight = right
		for _, s := range [][2]int{{40, 12}, {80, 24}, {140, 40}} {
			checkGeometry(t, m, s[0], s[1])
			tb.footer.menu = 2
			checkGeometry(t, m, s[0], s[1])
			tb.footer.menu = 0
		}
	}
	// The wheel scrolls the list, not the transcript.
	m.update(tea.WindowSizeMsg{Width: 140, Height: 40})
	screen(m)
	box, _, _ := m.footerGeom(tb)
	before, follow := tb.footer.offset, tb.follow
	drain(t, m, m.update(tea.MouseWheelMsg{X: m.lay.mainX + box.x + 2, Y: box.y + 2, Button: tea.MouseWheelDown}))
	require.That(t, tb.footer.offset == before+1 && tb.follow == follow, "wheel did not scroll the list", before, tb.footer.offset)
}
