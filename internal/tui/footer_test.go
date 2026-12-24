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
	big.BackendID = "pi"
	foreign := bigRoute()
	foreign.RouteID, foreign.Model = "other-foreign", "foreign"
	m.rememberThinking(m.thinkingKey(big), "medium")
	panelModels(d, foreign, big, fixtureRoute())
	openPanel(t, m)
	expectPanelModels(t, d, tb.session)
	// Existing sessions only show models on their owning backend instance.
	box, start, count := m.footerGeom(tb)
	r := m.lay.model
	require.Thatf(t, box.w != 0 && box.y+box.h == r.y && box.x >= 0 && box.x+box.w <= m.lay.mainW && start == 0 && count == 2, "panel %+v start %d count %d, target %+v, main %d", box, start, count, r, m.lay.mainW)
	rows := strings.Split(screen(m), "\n")
	cell := func(y int) string { return ansi.Cut(rows[y], m.lay.mainX+box.x, m.lay.mainX+box.x+box.w) }
	first := box.y + 1 + box.header
	if !strings.Contains(cell(first), "big") || !strings.Contains(cell(first+1), "▎ fixture") {
		t.Fatalf("panel rows:\n%s\n%s", cell(first), cell(first+1))
	}
	mustNotContain(t, m, "foreign")
	// Rows and the open dropdown are pointer targets; the transcript is not.
	wantShape(t, m, m.lay.mainX+box.x+3, first, pointerHand, "model row")
	wantShape(t, m, m.lay.mainX+2, 1, pointerText, "transcript")
	// Clicking a model row stages the local route on the owning backend.
	clickAt(t, m, m.lay.mainX+box.x+3, first)
	noQueuedRequest(t, d)
	require.That(t, tb.nextRouteID == big.RouteID && tb.footer.pinned, tb.nextRouteID, tb.footer.pinned)
	mustContain(t, m, "▎ big", "big medium")
	// The Thinking row opens a dropdown upward, right-aligned with the row.
	row := m.settingRect(tb, false)
	clickAt(t, m, m.lay.mainX+row.x+1, row.y)
	menu, open := m.settingMenu(tb)
	require.Thatf(t, open && menu.y+menu.h == row.y && menu.x+menu.w == row.x+row.w, "menu %+v open %v, row %+v", menu, open, row)
	mustContain(t, m, "> medium")
	wantShape(t, m, m.lay.mainX+menu.x+2, menu.y+1, pointerHand, "dropdown")
	clickAt(t, m, m.lay.mainX+menu.x+2, menu.y+1+2) // high
	noQueuedRequest(t, d)
	require.That(t, tb.nextThinking == "high" && tb.footer.menu == 0, tb.nextThinking, tb.footer.menu)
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
	require.That(t, tb.nextThinking == "high" && tb.snapshot.Meta.ActiveThinking == "medium", tb.nextThinking)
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

	// New drafts still show all backends grouped under non-clickable headings.
	d.on(proto.MethodModelsPreview, fixedReply(proto.ModelsPreviewResult{DefaultRoute: fixtureRoute().RouteID, Routes: []proto.ModelRoute{foreign, fixtureRoute()}}, nil))
	drain(t, m, m.newDraft())
	draft := m.cur
	m.previews[draft.cwd] = &proto.ModelsPreviewResult{DefaultRoute: fixtureRoute().RouteID, Routes: []proto.ModelRoute{foreign, fixtureRoute()}}
	openPanel(t, m)
	expect(t, d, proto.MethodModelsPreview, nil)
	press(t, m, key(tea.KeyTab)) // from the active backend to All
	box, start, count = m.footerGeom(draft)
	require.Thatf(t, start == 0 && count == 4, "draft panel %+v start %d count %d", box, start, count)
	first = box.y + 1 + box.header
	clickAt(t, m, m.lay.mainX+box.x+3, first)
	require.That(t, draft.draftRoute == "", "heading click changed draft route")
	clickAt(t, m, m.lay.mainX+box.x+3, first+1)
	require.That(t, draft.draftRoute == foreign.RouteID, draft.draftRoute)
	noQueuedRequest(t, d)
}

func piCodexRoute() proto.ModelRoute {
	r := fixtureRoute()
	r.RouteID, r.Model, r.Provider = "pi-gpt", "gpt-x", "openai-codex"
	r.Speeds = []string{"normal", "fast", "ultrafast"}
	return r
}

// Ported from internal/extensions/toolrender/cards/codex_test.go (MIT).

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
	mustContain(t, m, "▎ fixture", "‹ high ›")
	mustNotContain(t, m, "shared")
	// A disconnect forgets the panel and any request in flight.

	m.disconnected()
	require.That(t, !tb.footer.pinned && !tb.footer.loading, tb.footer)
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
	m.rememberSpeed(long, "fast")
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) {
		meta.ActiveRoute = long.RouteID
		meta.Model, meta.Speed = routeModel(long), "fast"
	})
	press(t, m, key('l', tea.ModCtrl))
	expect(t, d, proto.MethodSessionModels, nil)
	mustContain(t, m, "Fastmode", "‹ fast ›", "a-very-long-model")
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
