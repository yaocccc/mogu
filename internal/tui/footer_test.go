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
)

func panelModels(d *fakeDaemon, routes ...proto.ModelRoute) {
	d.on(proto.MethodSessionModels, fixedReply(proto.ModelsResult{Routes: routes}, nil))
}

func expectPanelModels(t *testing.T, d *fakeDaemon, session string) {
	t.Helper()
	f := req(t, d)
	var ref proto.SessionRef
	require.NoError(t, json.Unmarshal(f.Params, &ref))
	require.That(t, f.Method == proto.MethodSessionModels && ref.Session == session, f.Method, ref)
	noQueuedRequest(t, d)
}

func bigRoute() proto.ModelRoute {
	return proto.ModelRoute{RouteID: "other-big", BackendID: "other", Provider: "other", Model: "big", Name: "Big One", Available: true, Thinking: []string{"low", "medium", "high"}}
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
	big := bigRoute()
	m.rememberThinking(m.thinkingKey(big), "medium")
	panelModels(d, big, fixtureRoute())
	openPanel(t, m)
	expectPanelModels(t, d, tb.session)
	press(t, m, key(tea.KeyTab)) // from the active backend to All
	// The panel sits on the footer target, inside the main pane.
	box, start, count := m.footerGeom(tb)
	r := m.lay.model
	require.Thatf(t, box.w != 0 && box.y+box.h == r.y && box.x >= 0 && box.x+box.w <= m.lay.mainW && start == 0 && count == 4, "panel %+v start %d count %d, target %+v, main %d", box, start, count, r, m.lay.mainW)
	rows := strings.Split(screen(m), "\n")
	cell := func(y int) string { return ansi.Cut(rows[y], m.lay.mainX+box.x, m.lay.mainX+box.x+box.w) }
	first := box.y + 1 + box.header
	if !strings.Contains(cell(first), "other") || !strings.Contains(cell(first+1), "big") || !strings.Contains(cell(first+3), "▎  fixture") {
		t.Fatalf("panel rows:\n%s\n%s\n%s", cell(first), cell(first+1), cell(first+3))
	}
	// Rows and the open dropdown are pointer targets; the transcript is not.
	wantShape(t, m, m.lay.mainX+box.x+3, first+1, pointerHand, "model row")
	wantShape(t, m, m.lay.mainX+2, 1, pointerText, "transcript")
	// A heading does nothing; a model row stages the local route.
	clickAt(t, m, m.lay.mainX+box.x+3, first)
	noQueuedRequest(t, d)
	require.That(t, tb.localRoute == "", tb.localRoute)
	clickAt(t, m, m.lay.mainX+box.x+3, first+1)
	noQueuedRequest(t, d)
	require.That(t, tb.localRoute == big.RouteID && tb.footer.pinned, tb.localRoute, tb.footer.pinned)
	mustContain(t, m, "▎  big", "big medium")
	// The Thinking row opens a dropdown upward, right-aligned with the row.
	row := m.settingRect(tb, false)
	clickAt(t, m, m.lay.mainX+row.x+1, row.y)
	menu, open := m.settingMenu(tb)
	require.Thatf(t, open && menu.y+menu.h == row.y && menu.x+menu.w == row.x+row.w, "menu %+v open %v, row %+v", menu, open, row)
	mustContain(t, m, "> medium")
	wantShape(t, m, m.lay.mainX+menu.x+2, menu.y+1, pointerHand, "dropdown")
	clickAt(t, m, m.lay.mainX+menu.x+2, menu.y+1+2) // high
	noQueuedRequest(t, d)
	require.That(t, tb.localThinking == "high" && tb.footer.menu == 0, tb.localThinking, tb.footer.menu)
	mustContain(t, m, "big high", "‹ high ›")
	// Esc closes the dropdown first, then the panel.
	clickAt(t, m, m.lay.mainX+row.x+1, row.y)
	press(t, m, key(tea.KeyEscape))
	require.That(t, tb.footer.menu == 0 && tb.footer.pinned, "escape did not close only the dropdown")
	// The wheel over the Thinking row steps it; elsewhere it is consumed.
	screen(m)
	drain(t, m, m.update(tea.MouseWheelMsg{X: m.lay.mainX + row.x + 1, Y: row.y, Button: tea.MouseWheelUp}))
	mustContain(t, m, "big medium", "‹ medium ›")
	drain(t, m, m.update(tea.MouseWheelMsg{X: m.lay.mainX + row.x + 1, Y: row.y, Button: tea.MouseWheelDown}))
	noQueuedRequest(t, d)
	require.That(t, tb.localThinking == "high" && tb.snapshot.Meta.SelectedThinking == "medium", tb.localThinking)
	mustContain(t, m, "big high", "‹ high ›")
	press(t, m, key(tea.KeyEscape))
	require.That(t, !tb.footer.pinned, "escape did not close the panel")
	// A click elsewhere, the footer target included, closes the panel and
	// does nothing else.
	openPanel(t, m)
	expectPanelModels(t, d, tb.session)
	clickAt(t, m, m.lay.mainX+2, 1)
	require.That(t, !tb.footer.pinned, "outside click kept the panel")
	openPanel(t, m)
	expectPanelModels(t, d, tb.session)
	clickAt(t, m, m.lay.mainX+r.x, r.y)
	require.That(t, !tb.footer.pinned, "footer target did not close the panel")
	noQueuedRequest(t, d)
}

func piCodexRoute() proto.ModelRoute {
	r := fixtureRoute()
	r.RouteID, r.Model, r.Provider = "pi-gpt", "gpt-x", "openai-codex"
	return r
}

func TestFastmodeOnRunningSession(t *testing.T) {
	m, d := modelFixture(t)
	levels := []string{"normal", "fast", "ultrafast"}
	codex := piCodexRoute()
	s := snapshot("a")
	s.Meta.Busy, s.Meta.Status = false, proto.StatusIdle
	s.Meta.ActiveRoute, s.Meta.SelectedRoute = codex.RouteID, codex.RouteID
	s.Meta.Model, s.Meta.Fast = routeModel(codex), "fast"
	d.on(proto.MethodSessionSubscribe, fixedReply(s, nil))
	d.on(proto.MethodFastSet, func(f proto.Frame) (any, *proto.Error) {
		var p proto.FastSetParams
		_ = json.Unmarshal(f.Params, &p)
		return proto.FastState{Level: p.Level, Levels: levels}, nil
	})
	panelModels(d, codex, fixtureRoute())
	drain(t, m, event(m, proto.EventFastChanged, proto.FastState{Level: "normal", Levels: levels}))
	tb := focusLive(t, m, d, "a")
	// The session's own mode (not the daemon default) drives the footer.
	mustContain(t, m, "gpt-x medium x2.5")
	// The multiplier means higher spend, so it carries the warning colour.
	footer := m.inputFooter(tb, 100, 0)
	require.That(t, strings.Contains(footer, paint("gpt-x", m.opts.Theme.Text)+paint(" medium", m.opts.Theme.Dim)+paint(" x2.5", m.opts.Theme.Warning)), footer)
	press(t, m, key('l', tea.ModCtrl))
	expect(t, d, proto.MethodSessionModels, nil)
	mustContain(t, m, "Fastmode", "‹ fast x2.5 ›", "Thinking")
	// The word-move keys step Fastmode; the daemon applies it everywhere.
	press(t, m, key(tea.KeyRight, tea.ModAlt))
	var p proto.FastSetParams
	expect(t, d, proto.MethodFastSet, &p)
	require.That(t, p.Level == "ultrafast" && m.fast.Level == "ultrafast" && !(m.fastSetting), p, m.fast, m.fastSetting)
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) { meta.Fast = "ultrafast" })
	mustContain(t, m, "gpt-x medium x8", "‹ ultrafast x8 ›")
	// The Fastmode dropdown lists the labelled modes.
	row := m.settingRect(tb, true)
	clickAt(t, m, m.lay.mainX+row.x+1, row.y)
	mustContain(t, m, "normal x1", "> ultrafast x8")
	press(t, m, key(tea.KeyEscape), key(tea.KeyEscape))
	// normal has no footer suffix.
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) { meta.Fast = "normal" })
	mustContain(t, m, "gpt-x medium")
	mustNotContain(t, m, "x2.5", "x8")
	// Not an openai-codex model, or the extension is missing: no row.
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) {
		meta.Model = routeModel(fixtureRoute())
		meta.ActiveRoute, meta.SelectedRoute = "fixture", "fixture"
	})
	press(t, m, key('l', tea.ModCtrl))
	mustContain(t, m, "fixture medium", "Thinking")
	mustNotContain(t, m, "Fastmode")
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) {
		meta.Model, meta.Fast = routeModel(codex), ""
		meta.ActiveRoute, meta.SelectedRoute = codex.RouteID, codex.RouteID
	})
	mustContain(t, m, "gpt-x medium", "Thinking")
	mustNotContain(t, m, "Fastmode", "x2.5", "x8")
}

func TestFastmodeOnDraftStartsNoPi(t *testing.T) {
	m, d := modelFixture(t)
	levels := []string{"normal", "fast", "ultrafast"}
	codex := piCodexRoute()
	codex.Thinking = []string{"low", "high"}
	other := proto.ModelRoute{RouteID: "test-other", BackendID: "test", Model: "other", Provider: "test", Available: true}
	d.on(proto.MethodModelsPreview, fixedReply(proto.ModelsPreviewResult{DefaultRoute: codex.RouteID, Routes: []proto.ModelRoute{other, codex}}, nil))
	d.on(proto.MethodFastGet, func(proto.Frame) (any, *proto.Error) { return proto.FastState{Level: "fast", Levels: levels}, nil })
	drain(t, m, m.requestFast())
	drain(t, m, m.requestPreview("/project"))
	expect(t, d, proto.MethodFastGet, nil)
	expect(t, d, proto.MethodModelsPreview, nil)
	mustContain(t, m, "gpt-x high x2.5")
	press(t, m, key('l', tea.ModCtrl))
	require.That(t, req(t, d).Method == proto.MethodModelsPreview, "expected only a route preview")
	noQueuedRequest(t, d)
	mustContain(t, m, "Fastmode", "‹ fast x2.5 ›", "▎ gpt-x")
	mustNotContain(t, m, "other")
	press(t, m, key(tea.KeyTab)) // every available model
	mustContain(t, m, "other")
	route, before := m.cur.draftRoute, m.cur.draftThinking
	press(t, m, key(tea.KeyLeft)) // on the list ←→ switch the scope, not thinking
	mustNotContain(t, m, "other")
	press(t, m, key(tea.KeyRight))
	mustContain(t, m, "other")
	require.That(t, m.cur.draftRoute == route && m.cur.draftThinking == before, "switching the scope changed the selection", m.cur.draftThinking)
	for i := 0; i < 4 && m.cur.footer.focus != 1; i++ {
		press(t, m, key(tea.KeyDown))
	}
	require.That(t, m.cur.footer.focus == 1, "cursor did not reach Thinking")
	press(t, m, key(tea.KeyLeft)) // thinking: staged only
	noQueuedRequest(t, d)
	require.That(t, m.cur.draftThinking == "low", m.cur.draftThinking)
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
	m.fast = proto.FastState{Level: "fast", Levels: codexFastLevels}
	pi := proto.ModelRoute{RouteID: "p", BackendID: "work", Provider: "openai-codex", Model: "gpt-x", Available: true, Thinking: []string{"high"}}
	native := proto.ModelRoute{RouteID: "c", BackendID: "cx", Provider: "codex", Model: "gpt-x", Available: true, Speeds: []string{"normal", "fast"}}
	pv := proto.ModelsPreviewResult{Routes: []proto.ModelRoute{pi, native}, DefaultRoute: pi.RouteID}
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

func TestFastmodeQuietWhenUnavailable(t *testing.T) {
	m, d := modelFixture(t)
	d.on(proto.MethodFastGet, func(proto.Frame) (any, *proto.Error) {
		return nil, &proto.Error{Code: proto.CodeUnavailable, Message: "fast mode unavailable"}
	})
	m.fast = proto.FastState{Level: "fast", Levels: codexFastLevels}
	drain(t, m, m.requestFast())
	require.That(t, m.fast.Level == "" && m.toast.text == "", m.fast, m.toast.text)
}

func TestModelPanelDropsStaleReplies(t *testing.T) {
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	// A stale directory must not replace current choices or clear an in-flight request.
	tb.footer.pinned, tb.footer.loading, tb.footer.version = true, true, 11
	r := request{method: proto.MethodSessionModels, session: "a", tab: tb.id, action: actFooter, version: 9}
	reply := proto.Frame{ID: 1, Result: raw(proto.ModelsResult{Routes: routeRowsFixture()})}
	drain(t, m, m.receive(client.Message{Frame: reply, Tag: r}))
	require.That(t, tb.footer.loading && len(m.routeRows(tb)) == 1 && m.routeRows(tb)[0].RouteID == "fixture", tb.footer)
	r.session, r.version = "old", 11
	drain(t, m, m.receive(client.Message{Frame: reply, Tag: r}))
	require.That(t, !tb.footer.loading && tb.footer.modelsFor == "a", tb.footer)
	mustContain(t, m, "▎ fixture", "‹ medium ›")
	mustNotContain(t, m, "shared")
	// A disconnect forgets the panel and any request in flight.
	m.fastSetting = true
	m.disconnected()
	require.That(t, !(tb.footer.pinned) && !(tb.footer.loading) && !(m.fastSetting), tb.footer, m.fastSetting)
}

func TestModelPanelReadOnly(t *testing.T) {
	m, d := wideFixture(t)
	focusLive(t, m, d, "a")
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) { meta.ReadOnly = true })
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
	long := piCodexRoute()
	long.Model = "a-very-long-model-identifier-that-will-not-fit-anywhere-really"
	routes := []proto.ModelRoute{long}
	for i := 0; i < 12; i++ {
		id := "model-" + string(rune('a'+i))
		routes = append(routes, proto.ModelRoute{RouteID: id, BackendID: "pi", Model: id, Provider: "p" + string(rune('a'+i%3)), Available: true})
	}
	panelModels(d, routes...)
	m.fast = proto.FastState{Level: "fast", Levels: codexFastLevels}
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) {
		meta.ActiveRoute, meta.SelectedRoute = long.RouteID, long.RouteID
		meta.Model, meta.Fast = routeModel(long), "fast"
	})
	press(t, m, key('l', tea.ModCtrl))
	expect(t, d, proto.MethodSessionModels, nil)
	mustContain(t, m, "Fastmode", "‹ fast x2.5 ›", "a-very-long-model")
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
