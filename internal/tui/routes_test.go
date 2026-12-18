package tui

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

func routeRowsFixture() []proto.ModelRoute {
	return []proto.ModelRoute{{RouteID: "A", BackendID: "cx", BackendName: "main", Model: "shared", Available: true, Images: true, Thinking: []string{"low", "high"}}, {RouteID: "B", BackendID: "pi", BackendName: "main", Model: "shared", Available: true}}
}

// routedFixture enables model routes (and optionally logical sessions).
func routedFixture(t *testing.T, logical bool) (*Model, *fakeDaemon, *tab) {
	m, d := modelFixture(t)
	m.routes, m.logical = true, logical
	return m, d, m.cur
}

func openRoutedPreview(t *testing.T, m *Model, d *fakeDaemon, rows []proto.ModelRoute) {
	t.Helper()
	d.on(proto.MethodModelsPreview, fixedReply(proto.ModelsPreviewResult{Routes: rows}, nil))
	openPanel(t, m)
	f := req(t, d)
	require.Thatf(t, f.Method == proto.MethodModelsPreview, "expected a read-only preview, got %s", f.Method)
}

func TestRoutePanelRefreshOnOpen(t *testing.T) {
	x := &tab{id: 1, cwd: "/project"}
	m := &Model{cur: x, tabs: []*tab{x}, routes: true, conn: &client.Client{},
		previews: map[string]*proto.ModelsPreviewResult{x.cwd: {Routes: routeRowsFixture()}}}
	require.That(t, m.openFooter(x) != nil && x.footer.previewing && m.ensureFooter() == nil, "expected one draft refresh")
	x.footer.cursor = 1
	m.previewReady(request{tab: x.id, action: actFooter, cwd: x.cwd}, proto.ModelsPreviewResult{Routes: routeRowsFixture()})
	require.That(t, x.footer.cursor == 1, "refresh moved the cursor")
	m.dismissFooter(x)
	require.That(t, m.openFooter(x) != nil, "expected another refresh on reopen")
	m.previewReady(request{tab: x.id, action: actFooter, cwd: x.cwd}, proto.ModelsPreviewResult{Routes: routeRowsFixture()[1:]})
	require.That(t, len(m.routeRows(x)) == 1 && m.ensureFooter() == nil && x.draftRoute == "", "preview not refreshed or automatically staged")
	m.dismissFooter(x)
	x.session, x.ready, x.footer.modelsFor = "h", true, "h"
	x.footer.models.Routes = routeRowsFixture()
	require.That(t, m.openFooter(x) != nil && x.footer.loading && m.ensureFooter() == nil, "expected one live catalog refresh")
}

func TestLegacyModelPanelWithoutModels(t *testing.T) {
	m, d := modelFixture(t)
	d.on(proto.MethodModelsPreview, fixedReply(proto.ModelsPreviewResult{}, nil))
	openPanel(t, m)
	require.That(t, req(t, d).Method == proto.MethodModelsPreview, "expected a legacy model preview")
	mustContain(t, m, "mogud doctor")
	mustNotContain(t, m, "正在加载", "pi 登录")
	noRequest(t, d)
}

func TestRoutePanelAndFirstSendWithoutModels(t *testing.T) {
	m, d, x := routedFixture(t, false)
	d.on(proto.MethodModelsPreview, fixedReply(proto.ModelsPreviewResult{}, nil))

	// Hold the preview while rendering the panel, then deliver an empty
	// catalog as the daemon does when no model route could be verified.
	preview := m.openFooter(x)
	mustContain(t, m, "正在加载")
	mustNotContain(t, m, "mogud doctor")
	drain(t, m, preview)
	require.That(t, req(t, d).Method == proto.MethodModelsPreview, "expected a model preview")
	m.update(tea.WindowSizeMsg{Width: 28, Height: 20})
	mustContain(t, m, "mogud doctor")
	mustNotContain(t, m, "正在加载")

	m.dismissFooter(x)
	x.editor.SetValue("unsent")
	m.send(false)
	require.That(t, x.editor.Value() == "unsent" && strings.Contains(m.toast.text, "mogud doctor") && !x.creating, m.toast)
	noRequest(t, d)

	rows := routeRowsFixture()
	rows[1].Available = false
	m.previews[x.cwd].Routes = rows
	m.send(false)
	require.That(t, strings.Contains(m.toast.text, "选择模型") && !strings.Contains(m.toast.text, "mogud doctor"), m.toast)
	noRequest(t, d)

	openRoutedPreview(t, m, d, rows)
	m.update(tea.WindowSizeMsg{Width: 100, Height: 28})
	m.filterBackend(x, rows[1].BackendID)
	mustContain(t, m, "切换筛选")
	mustNotContain(t, m, "mogud doctor")
	m.filterBackend(x, "")
	mustNotContain(t, m, "切换筛选")
}

func TestRoutePickerBackendFilters(t *testing.T) {
	m, d, x := routedFixture(t, false)
	rows := routeRowsFixture()
	rows = append(rows, proto.ModelRoute{RouteID: "C", BackendID: "pi", BackendName: "main", Model: "unsafe\x1b[31m", Reason: "denied\x1b[31m\nnow"})
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: rows[:1]}
	openRoutedPreview(t, m, d, rows)
	mustContain(t, m, "全部", "main (pi)", "main (cx)", "denied now", "tab/←→ 后端")
	mustNotContain(t, m, "[全部]")
	require.That(t, x.footer.cursor == 1 && x.footer.backend == "", "unselected draft should start in All")
	m.key(key(tea.KeyTab, tea.ModShift))
	require.That(t, x.footer.backend == "pi" && x.footer.cursor == 0, "reverse wrap")
	mustContain(t, m, "main (pi)", "main (cx)")
	opts, _, _ := m.footerOptionsFor(x)
	require.That(t, len(opts) == 2 && opts[0].detail == "" && opts[1].disabled && !strings.Contains(opts[1].detail, "\x1b"), opts)
	m.key(key(tea.KeyTab))
	require.That(t, x.footer.backend == "" && x.draftRoute == "", "cycling changed selection")
	x.draftRoute = "B"
	m.dismissFooter(x)
	m.openFooter(x)
	require.That(t, x.footer.backend == "" && x.footer.cursor == 3, "remembered All group lost or current route not focused")
	mustContain(t, m, "│  ▎  shared", "✓    │")
	m.key(key(tea.KeyTab))
	require.That(t, x.footer.cursor == 0, "expected first filtered row")
	m.key(key(tea.KeyEnter))
	require.That(t, x.draftRoute == "A" && !x.footer.pinned, "Enter did not stage cursor route")
	m.previews[x.cwd].Routes = rows[:1]
	m.openFooter(x)
	mustNotContain(t, m, "tab 后端", " models")
	require.That(t, m.filterChrome(x) == 0, "single backend should not have tabs")
	noRequest(t, d)
}
func TestBackendTabsLayoutAndClicks(t *testing.T) {
	m, d, x := routedFixture(t, false)
	rows := routeRowsFixture()
	rows[0].BackendName, rows[1].BackendName = "Pi", "Codex"
	openRoutedPreview(t, m, d, rows)
	box, _, _ := m.footerGeom(x)
	require.That(t, m.filterChrome(x) == 2 && box.w == 40 && box.x+box.w <= m.lay.mainW, box)
	mustContain(t, m, "全部   Pi   Codex", "2 models", "tab/←→ 后端 · 空格选中 · ⏎ 确认")
	require.That(t, strings.Contains(strings.Split(screen(m), "\n")[box.y+2], "│  "+strings.Repeat("─", box.w-6)+"  │"), "missing divider below backend tabs")
	clickAt(t, m, m.lay.mainX+box.x+3+7, box.y+2)
	require.That(t, x.footer.backend == "" && x.draftRoute == "", "divider click changed backend or model")
	clickAt(t, m, m.lay.mainX+box.x+3+7, box.y+1)
	require.That(t, x.footer.backend == "cx" && x.draftRoute == "", "left padding did not filter to Pi")
	mustContain(t, m, "1 model", "▎ shared")
	box, _, _ = m.footerGeom(x)
	clickAt(t, m, m.lay.mainX+box.x+box.w-4, box.y+1)
	require.That(t, x.footer.backend == "cx" && x.draftRoute == "", "clicking model count changed filter or route")
	clickAt(t, m, m.lay.mainX+box.x+3+18, box.y+1)
	require.That(t, x.footer.backend == "pi" && x.draftRoute == "", "right padding did not filter to Codex")
	tabs := m.backendTabs(x, 8)
	require.That(t, len(tabs) == 1 && tabs[0].id == "pi" && tabs[0].width == 7, tabs)
	m.update(tea.WindowSizeMsg{Width: 22, Height: 15})
	mustContain(t, m, "Codex", "Thinking")
	mustNotContain(t, m, "1 model")
	noRequest(t, d)
}

func TestModelGroupRemembered(t *testing.T) {
	m, d, x := routedFixture(t, false)
	x.draftRoute = "B"
	reopen := func(fresh bool) {
		t.Helper()
		m.dismissFooter(x)
		if fresh { // a new client reads tui.json again
			m.modelGroup, m.modelGroupRead = nil, false
		}
		m.openFooter(x)
	}
	// The catalog arrives after opening; the default waits for it.
	openRoutedPreview(t, m, d, routeRowsFixture())
	require.That(t, x.footer.backend == "pi", "unset group should follow the selected route")
	g, err := config.ModelGroup()
	require.Thatf(t, err == nil && g == nil, "opening alone saved a group: %v %v", g, err)
	m.key(key(tea.KeyTab))
	require.That(t, x.footer.backend == "", x.footer.backend)
	reopen(true)
	require.That(t, x.footer.backend == "" && x.footer.cursor == 3, "All not remembered")
	m.key(key(tea.KeyTab))
	m.key(key(' '))
	require.That(t, x.draftRoute == "A" && x.footer.pinned, "space should apply and stay open")
	x.draftRoute = "B"
	reopen(true)
	require.That(t, x.footer.backend == "cx", "remembered group must win over the selected route's backend")
	y := &tab{id: 2, cwd: x.cwd, draftRoute: "B"}
	m.tabs, m.cur = append(m.tabs, y), y
	m.openFooter(y)
	require.That(t, y.footer.backend == "cx", "group not shared across tabs")
	m.cur = x
	require.NoError(t, config.SaveModelGroup("gone"))
	reopen(true)
	require.That(t, x.footer.backend == "pi", "stale group should fall back to the selected route")
	g, _ = config.ModelGroup()
	require.Thatf(t, g != nil && *g == "gone", "fallback overwrote the saved group: %v", g)
}

func TestModelPanelKeyboardSettings(t *testing.T) {
	m, d, x := routedFixture(t, false)
	openRoutedPreview(t, m, d, routeRowsFixture())
	m.dismissFooter(x)
	m.key(key('l', tea.ModCtrl))
	require.That(t, x.footer.pinned && x.footer.backend == "" && x.footer.cursor == 1, "ctrl+l did not open the panel")
	m.key(key(' '))
	require.That(t, x.draftRoute == "A" && x.footer.pinned && x.staged.thinking == "high", "space did not apply in place")
	m.key(key(tea.KeyDown))
	require.That(t, x.footer.cursor == 3 && x.footer.focus == 0, x.footer.cursor)
	m.key(key(tea.KeyDown))
	require.That(t, x.footer.focus == 1, "cursor did not reach Thinking")
	mustNotContain(t, m, "▎  shared")
	m.key(key(tea.KeyDown))
	require.That(t, x.footer.focus == 1, "moved past the last settings row")
	m.key(key(tea.KeyLeft))
	require.That(t, x.staged.thinking == "low" && x.draftRoute == "A", x.staged)
	m.key(key(' '))
	require.That(t, x.draftRoute == "A" && x.footer.pinned, "space on settings applied a model")
	m.key(key(tea.KeyUp))
	require.That(t, x.footer.focus == 0 && x.footer.cursor == 3, "up did not return to the list")
	m.key(key(tea.KeyDown))
	m.key(key(tea.KeyEnter))
	require.That(t, !x.footer.pinned && x.draftRoute == "A" && x.staged.thinking == "low", "Enter on Thinking must only close")
	m.key(key('l', tea.ModCtrl))
	require.That(t, x.footer.focus == 0, "reopening kept the settings focus")
	m.key(key(tea.KeyUp))
	m.key(key(tea.KeyEscape))
	require.That(t, !x.footer.pinned && x.draftRoute == "A", "esc applied a model")
	noRequest(t, d)
}

func TestAllRoutesGroupedByBackend(t *testing.T) {
	m, d, x := routedFixture(t, false)
	rows := routeRowsFixture()
	rows[0].BackendName, rows[0].Model = "Codex", "alpha"
	rows[1].BackendName, rows[1].Model = "Pi", "beta"
	extra := rows[0]
	extra.RouteID, extra.Model = "C", "gamma"
	rows = append(rows, extra)
	openRoutedPreview(t, m, d, rows)
	mustContain(t, m, "3 models")
	box, _, count := m.footerGeom(x)
	lines := strings.Split(screen(m), "\n")
	first := box.y + 1 + m.filterChrome(x)
	require.That(t, count == 5, count)
	for i, want := range []string{"│  Codex ", "│  ▎  alpha ", "│     gamma ", "│  Pi ", "│     beta "} {
		require.Thatf(t, strings.Contains(lines[first+i], want), "expected %q in %q", want, lines[first+i])
	}
	m.key(key(tea.KeyDown))
	m.key(key(tea.KeyDown))
	require.That(t, x.footer.cursor == 4, "did not skip Pi heading")
	m.key(key(tea.KeyUp))
	m.key(key(tea.KeyEnter))
	require.That(t, x.draftRoute == "C", "model selection changed after grouping")
	noRequest(t, d)
}

func TestRouteCursorUsesSessionBackground(t *testing.T) {
	m, d := modelFixture(t)
	m.routes = true
	rows := routeRowsFixture()
	rows[0].Model, rows[1].Model = "alpha", "beta"
	x := m.cur
	x.draftRoute = "A"
	openRoutedPreview(t, m, d, rows)
	mustContain(t, m, "│  Thinking", "‹ high ›  │", "│  ▎ alpha", "✓    │")
	m.key(key(tea.KeyTab, tea.ModShift)) // All
	m.key(key(tea.KeyDown))
	box, _, _ := m.footerGeom(x)
	first := box.y + 2 + m.filterChrome(x)
	second := first + 2
	m.side.pointerX, m.side.pointerY, m.side.pointerKnown = m.lay.mainX+box.x+4, second, true
	raw := strings.Split(m.View().Content, "\n")
	require.That(t, strings.Contains(raw[box.y+1], "48;2;") && strings.Contains(raw[second], "\x1b[48;2;57;64;66m"), "missing tab fill or active session background", raw[box.y+1:second+1])
	lines := strings.Split(screen(m), "\n")
	if !strings.Contains(lines[first], "alpha") || !strings.Contains(lines[first], "✓    │") ||
		!strings.Contains(lines[second], "▎  beta") || strings.Contains(lines[second], "✓") {
		t.Fatal("cursor must move without moving selection", lines[first:second+1])
	}
	m.side.pointerY = first
	raw = strings.Split(m.View().Content, "\n")
	for i, name := range map[int]string{first: "alpha", second: "beta"} {
		require.Thatf(t, strings.Contains(raw[i], paint(name, m.opts.Theme.Text)) && strings.Contains(raw[i], "\x1b[48;2;57;64;66m"), "hover and cursor should preserve normal model text: %q", raw[i])
	}
	noRequest(t, d)
}

func TestInputFooterBackend(t *testing.T) {
	m, _ := modelFixture(t)
	m.routes = true
	x := m.cur
	rows := routeRowsFixture()
	rows[0].BackendName, rows[1].BackendName = "Codex", "Pi"
	rows[1].Thinking = []string{"high"}
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: rows, DefaultRoute: "A"}
	check := func(want string) {
		t.Helper()
		got := ansi.Strip(m.inputFooter(x, 80, 10))
		require.Thatf(t, strings.HasSuffix(got, want) && m.lay.model.w == ansi.StringWidth(want), "footer: %q, model hit width %d, want %q", got, m.lay.model.w, want)
	}
	check("Codex · shared high")
	// Three levels of emphasis: the backend recedes, the model stands out and
	// the thinking level is dimmer still.
	th := m.opts.Theme
	raw := m.inputFooter(x, 80, 10)
	require.That(t, strings.Contains(raw, paint("Codex · ", th.Muted)+paint("shared", th.Text)+paint(" high", th.Dim)), raw)
	m.chooseRoute(x, "B", "")
	check("Pi · shared high")
	x.session, x.ready = "h", true
	x.snapshot.Meta.SessionInfo = proto.SessionInfo{Session: "h", ActiveRoute: "A", SelectedRoute: "B", SelectedThinking: "high"}
	check("Pi · shared high")
	rows[1].BackendName = ""
	check("pi · shared high")
	// A single backend needs no name: every model belongs to it.
	m.previews[x.cwd].Routes = rows[1:]
	check("shared high")
	m.previews[x.cwd].Routes = rows
	rows[1].BackendName = "很长的后端名称"
	for width := 12; width <= 60; width++ {
		got := m.inputFooter(x, width, 10)
		require.Thatf(t, ansi.StringWidth(got) == width, "width %d: %q", width, got)
	}
}

func TestRouteThinkingDraft(t *testing.T) {
	m, d, x := routedFixture(t, false)
	rows := routeRowsFixture()
	rows[1].Thinking = []string{"low", "xhigh", "medium"}
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: rows, DefaultRoute: "A", Thinking: "low"}
	row := m.settingRow(x, false)
	require.That(t, row.values[row.index] == "high" && row.labels[row.index] == "high", row)
	mustContain(t, m, "main (cx) · shared high")
	m.routeLevel(x, "low")
	m.chooseRoute(x, "B", "")
	require.That(t, x.staged.thinking == "medium", x.staged)
	m.routeThinking = nil // reload from tui.json
	m.chooseRoute(x, "A", "")
	require.That(t, x.staged.thinking == "low", x.staged)
	mustContain(t, m, "main (cx) · shared low")
	rows[0].Thinking = []string{"xhigh"}
	m.chooseRoute(x, "A", "")
	require.That(t, x.staged.thinking == "xhigh", x.staged)
	rows[0].Thinking = []string{"low", "high", "xhigh"}
	x.staged, x.draftRoute = staged{}, ""
	d.on(proto.MethodSessionNew, fixedReply(nil, &proto.Error{Code: proto.CodeUnavailable}))
	drain(t, m, m.create(x, "first"))
	var p proto.SessionNewParams
	expect(t, d, proto.MethodSessionNew, &p)
	require.That(t, p.RouteID == "A" && p.Thinking == "low", p)
}

func TestRouteThinkingOnlyRemembersAcceptedSelection(t *testing.T) {
	m, d, x := routedFixture(t, false)
	x.session, x.ready = "h", true
	x.snapshot.Meta.SessionInfo = proto.SessionInfo{Session: "h", LogicalID: "L", SelectedRoute: "A"}
	rows := routeRowsFixture()
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: rows}
	d.on(proto.MethodSessionSelectRoute, fixedReply(proto.SelectionResult{SelectionVersion: 1}, nil))
	drain(t, m, m.routeLevel(x, "low"))
	expect(t, d, proto.MethodSessionSelectRoute, nil)
	d.on(proto.MethodSessionSelectRoute, fixedReply(nil, &proto.Error{Code: proto.CodeUnavailable}))
	drain(t, m, m.routeLevel(x, "high"))
	expect(t, d, proto.MethodSessionSelectRoute, nil)
	drain(t, m, m.chooseRoute(x, "A", ""))
	var p proto.SelectRouteParams
	expect(t, d, proto.MethodSessionSelectRoute, &p)
	require.That(t, p.Thinking == "low", p)
}

func TestRouteThinkingWithoutPreferredLevel(t *testing.T) {
	m, _ := modelFixture(t)
	m.routes = true
	x := m.cur
	rows := routeRowsFixture()
	rows[0].Provider = "openai-codex"
	rows[0].Thinking = []string{"off", "low"}
	pv := &proto.ModelsPreviewResult{Routes: rows[:1], Current: routeModel(rows[0]), Thinking: "low"}
	m.previews[x.cwd] = pv
	x.draftRoute = "A"
	row := m.settingRow(x, false)
	require.That(t, row.index >= 0 && row.values[row.index] == "low" && len(row.values) == 2 && x.staged.thinking == "", row)
	pv.Routes = rows
	label := m.settingRow(x, false)
	require.Thatf(t, label.index == -1 && label.enabled(), "borrowed ambiguous preview or disabled manual selection: %v", label)
	require.That(t, !strings.Contains(screen(m), "shared —"), "empty thinking placeholder in footer")
}

func TestTUIRouteSelectionAndUncertainAttachment(t *testing.T) {
	m, d, x := routedFixture(t, true)
	x.session, x.logicalID, x.ready = "h", "logical", true
	x.snapshot.Meta.SessionInfo = proto.SessionInfo{Session: "h", LogicalID: "logical", SelectedRoute: "A", ActiveRoute: "A", SelectionVersion: 7, BindingEpoch: 4}
	x.epoch = 4
	saved := x.snapshot
	d.on(proto.MethodSessionSubscribe, func(proto.Frame) (any, *proto.Error) { return saved, nil })
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: routeRowsFixture()}
	opts, _, _ := m.footerOptionsFor(x)
	require.Thatf(t, len(opts) == 4 && opts[0].heading && opts[2].heading && opts[0].label != opts[2].label, "indistinguishable routes: %v", opts)
	d.on(proto.MethodSessionSelectRoute, fixedReply(nil, &proto.Error{Code: proto.CodeUnavailable, Reason: "selection_conflict"}))
	_ = screen(m)
	m.filterBackend(x, "pi")
	drain(t, m, m.footerMove(x, 0))
	var selectRoute proto.SelectRouteParams
	expect(t, d, proto.MethodSessionSelectRoute, &selectRoute)
	require.That(t, selectRoute.RouteID == "B" && selectRoute.ExpectedSelectionVersion != nil && *selectRoute.ExpectedSelectionVersion == 7 && x.meta().SelectedRoute == "A", selectRoute)
	d.on(proto.MethodSessionSubmit, func(f proto.Frame) (any, *proto.Error) {
		p, _ := decode[proto.SubmitParams](f.Params)
		return proto.OperationStatus{OperationID: p.OperationID, LogicalID: "logical", State: "unknown", RouteID: p.RouteID}, nil
	})
	x.images = []view.Image{{MimeType: "image/png", Data: "AQID"}}
	x.editor.SetValue("draft [image1]")
	drain(t, m, m.send(false))
	var submit proto.SubmitParams
	expect(t, d, proto.MethodSessionSubmit, &submit)
	require.Thatf(t, submit.Intent == "next" && submit.OperationID != "" && submit.RouteID == "A" && len(submit.Images) == 1 && submit.Images[0].Data == "AQID" && *submit.ExpectedSelectionVersion == 7, "bad submit %+v", submit)
	body := x.uncertain[submit.OperationID]
	require.That(t, x.editor.Value() == "" && len(x.images) == 0 && body.draft == "draft [image1]" && len(body.images) == 1, "unknown lost or resent input")
	d.on(proto.MethodOperationsGet, fixedReply(proto.OperationStatus{OperationID: submit.OperationID, LogicalID: "logical", State: "unknown"}, nil))
	drain(t, m, m.queryOperations(x, true))
	var ref proto.OperationRef
	expect(t, d, proto.MethodOperationsGet, &ref)
	require.That(t, ref.OperationID == submit.OperationID, ref)
	noRequest(t, d)
}

// The public WebSocket contract is exercised on a second connection. The
// only legal recovery for the original ID is a status read, never submit.
func TestTUIRouteReconnectQuery(t *testing.T) {
	m, d := modelFixture(t)
	x := m.cur
	x.logicalID = "L"
	x.session = "old"
	x.editor.SetValue("new draft")
	x.operations = map[string]proto.OperationStatus{"written": {OperationID: "written", LogicalID: "L", State: "unknown"}}
	m.dropConnection()
	f := proto.ClientFeatures{Features: []string{proto.FeatureLogicalSessions, proto.FeatureModelRoutes}}
	d.on(proto.MethodClientEnableFeatures, func(proto.Frame) (any, *proto.Error) { return f, nil })
	d.on(proto.MethodOperationsGet, fixedReply(proto.OperationStatus{OperationID: "written", LogicalID: "L", State: "unknown"}, nil))
	d.on(proto.MethodSessionsLive, fixedReply(proto.SessionsLive{}, nil))
	d.on(proto.MethodSessionOpen, fixedReply(proto.SessionOpened{Session: proto.SessionInfo{Session: "new", LogicalID: "L"}}, nil))
	d.on(proto.MethodSessionSubscribe, fixedReply(proto.Snapshot{Meta: proto.SessionMeta{SessionInfo: proto.SessionInfo{Session: "new", LogicalID: "L"}, PendingOperations: []proto.OperationStatus{{OperationID: "written", LogicalID: "L", State: "unknown"}}}}, nil))
	c, info, err := m.dial(t.Context())
	require.NoError(t, err)
	defer c.Close()
	info.Features = f.Features
	info.PID++
	drain(t, m, m.retried(retryMsg{gen: m.generation, c: c, info: info}))
	require.That(t, x.session == "new" && x.editor.Value() == "new draft" && x.operations["written"].State == "unknown", "lost logical tab or receipt")
	first := req(t, d)
	require.That(t, first.Method == proto.MethodClientEnableFeatures, first)
	queries := 0
	for len(d.requests) > 0 {
		r := req(t, d)
		switch r.Method {
		case proto.MethodOperationsGet:
			var p proto.OperationRef
			json.Unmarshal(r.Params, &p)
			require.That(t, p.OperationID == "written", p)
			queries++
		case proto.MethodSessionSubmit, proto.MethodSessionPrompt, proto.MethodSessionNew:
			t.Fatal("reconnect dispatched", r)
		}
	}
	require.Thatf(t, queries == 1, "%d query calls", queries)
}

func TestTUIRouteMouseStagesWithoutWrite(t *testing.T) {
	m, d, x := routedFixture(t, true)
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: routeRowsFixture()}
	x.editor.SetValue("keep")
	openRoutedPreview(t, m, d, routeRowsFixture())
	box, start, count := m.footerGeom(x)
	require.That(t, start == 0 && count == 4, start, count)
	first := box.y + 1 + m.filterChrome(x)
	clickAt(t, m, m.lay.mainX+box.x+3, first+2)
	require.That(t, x.footer.cursor == 1 && x.footer.pinned && x.draftRoute == "", "clicking a backend heading must not move or apply the cursor")
	clickAt(t, m, m.lay.mainX+box.x+3, first+3)
	require.That(t, x.draftRoute == "B" && x.editor.Value() == "keep", "mouse did not stage exact second route")
	noRequest(t, d)
}

func TestTUILogicalIDsAndNegotiation(t *testing.T) {
	m, d := modelFixture(t)
	features := proto.ClientFeatures{Features: []string{proto.FeatureLogicalSessions, proto.FeatureModelRoutes}}
	m.info.Features = features.Features
	d.on(proto.MethodClientEnableFeatures, func(f proto.Frame) (any, *proto.Error) { return features, nil })
	d.on(proto.MethodSessionsLive, fixedReply(proto.SessionsLive{}, nil))
	d.on(proto.MethodSessionOpen, func(f proto.Frame) (any, *proto.Error) {
		v, _ := decode[proto.SessionOpenParams](f.Params)
		return proto.SessionOpened{Session: proto.SessionInfo{Session: "h:" + v.LogicalID, LogicalID: v.LogicalID, Cwd: "/project"}}, nil
	})
	d.on(proto.MethodSessionSubscribe, func(f proto.Frame) (any, *proto.Error) {
		v, _ := decode[proto.SessionRef](f.Params)
		return proto.Snapshot{Revision: 1, Meta: proto.SessionMeta{SessionInfo: proto.SessionInfo{Session: v.Session, LogicalID: strings.TrimPrefix(v.Session, "h:"), Cwd: "/project", Phase: proto.PhaseCold}}}, nil
	})
	drain(t, m, m.Init())
	f := req(t, d)
	require.That(t, f.Method == proto.MethodClientEnableFeatures && m.logical && m.routes, f.Method, m.logical, m.routes)
	a, b := proto.SessionSummary{LogicalID: "a", Cwd: "/project", Name: "same"}, proto.SessionSummary{LogicalID: "b", Cwd: "/project", Name: "same", ParentLogicalID: "a"}
	m.recent = []proto.SessionSummary{b, a}
	entries := m.sideEntries()
	require.That(t, len(entries) == 2 && entries[0].sum.LogicalID == "a", entries)
	for _, e := range entries {
		drain(t, m, m.selectEntry(e))
		m.cur.editor.SetValue("draft:" + e.sum.LogicalID)
	}
	old := m.byLogical("a")
	drain(t, m, m.lostQuiet(old))
	require.That(t, !old.draftOnly() && old.session == "h:a" && old.editor.Value() == "draft:a" && m.byLogical("b").editor.Value() == "draft:b", "reopen mixed tabs")
	s := m.parkScope()
	m.freshScope(false, "ws://other")
	require.That(t, m.byLogical("a") == nil, "other daemon received prior tab")
	m.cur.logicalID = "a"
	m.cur.editor.SetValue("other")
	m.loadScope(s)
	require.That(t, m.byLogical("a").editor.Value() == "draft:a", "alias scope collision")
}
func TestTUIRoutedIntentCannotOvertake(t *testing.T) {
	x := newTab()
	x.snapshot.Meta = proto.SessionMeta{Busy: true, Thinking: "low", SessionInfo: proto.SessionInfo{File: "/pi/file", Source: "pi", ActiveRoute: "A", SelectedRoute: "A", SelectedThinking: "low"}}
	require.That(t, routedIntent(x, false) == "steer" && routedIntent(x, true) == "followUp", "lost Pi native queue")
	x.snapshot.Meta.SelectedThinking = "high"
	require.That(t, routedIntent(x, false) == "next", "steered into old effort")
	x.snapshot.Meta.SelectedThinking = "low"
	x.operations = map[string]proto.OperationStatus{"first": {State: "queued", RouteID: "B"}}
	require.That(t, routedIntent(x, false) == "next", "overtook queued B on A")
	delete(x.operations, "first")
	x.snapshot.Meta.File = ""
	require.That(t, routedIntent(x, true) == "next", "guessed an unsupported native queue")
}

func TestTUIDraftObserverReadOnly(t *testing.T) {
	m, d, x := routedFixture(t, true)
	x.session, x.logicalID, x.ready = "h", "L", true
	x.snapshot.Meta.SessionInfo = proto.SessionInfo{Session: "h", LogicalID: "L", ReadOnly: true, SelectedRoute: "A", Phase: proto.PhaseLive}
	x.editor.SetValue("keep")
	press(t, m, key(tea.KeyEnter))
	require.That(t, x.editor.Value() == "keep" && m.toast.text == "只读，不能发送 · 草稿已保留", m.toast)
	drain(t, m, m.openFooter(x))
	require.That(t, m.toast.text == "只读，不能切换模型" && !x.footer.pinned, m.toast)
	noQueuedRequest(t, d)
}

func TestTUIUnboundReadOnlyCanSelect(t *testing.T) {
	m, d, x := routedFixture(t, true)
	x.session, x.logicalID, x.ready = "h", "L", true
	x.snapshot.Meta.SessionInfo = proto.SessionInfo{Session: "h", LogicalID: "L", ReadOnly: true, Phase: proto.PhaseCold, Availability: "available"}
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: routeRowsFixture()}
	openRoutedPreview(t, m, d, routeRowsFixture())
	noRequest(t, d)
	require.That(t, m.canSelectUnbound(x), "cannot select initial route")
	x.snapshot.Meta.Owner = "someone else"
	require.That(t, !m.canSelectUnbound(x) && m.footerBlocked(x), "allowed a foreign writer")
}

func TestTUIRouteEpochAndFrozenQueue(t *testing.T) {
	m, d := modelFixture(t)
	x := m.cur
	m.routes = true
	x.ready = true
	x.session = "h"
	x.logicalID = "ID"
	x.epoch = 1
	x.commands = []proto.Command{{Name: "old"}}
	x.commandsLoaded = true
	x.snapshot.Meta.SessionInfo = proto.SessionInfo{Session: "h", LogicalID: "ID", BindingEpoch: 2, SelectedRoute: "B", ActiveRoute: "A", Source: "pi"}
	x.snapshot.Meta.PendingOperations = []proto.OperationStatus{{OperationID: "queued", LogicalID: "ID", State: "queued", RouteID: "A", Thinking: "high"}}
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: routeRowsFixture()}
	m.snapshotChanged(x, true)
	require.That(t, x.epoch == 2 && !x.commandsLoaded && len(x.commands) == 0, "cache survived epoch change")
	m.receive(client.Message{Frame: proto.Frame{Result: raw(proto.CommandsResult{Commands: []proto.Command{{Name: "late"}}})}, Tag: request{method: proto.MethodSessionCommands, tab: x.id, session: x.session, epoch: 1}})
	require.That(t, len(x.commands) == 0, "accepted late commands")
	x.editor.SetValue("safe")
	m.receive(client.Message{Frame: proto.Frame{Event: proto.EventSessionEditor, Data: raw(proto.EditorText{Session: "h", Text: "old writer"})}})
	require.That(t, x.editor.Value() == "safe", "unscoped editor replaced draft")
	lines := strings.Join(append(m.queueLines(x, 80), m.extraLines(x, 80)...), "\n")
	for _, s := range []string{"cx", "high", "pi"} {
		require.That(t, strings.Contains(lines, s), lines)
	}
	press(t, m, dequeueKey(m))
	var ref proto.OperationRef
	expect(t, d, proto.MethodSessionCancelPending, &ref)
	require.That(t, ref.Session == "h" && ref.OperationID == "queued", ref)
	x.snapshot.Items = []view.Item{{ID: "one", Role: "user", SegmentID: "s1", Source: "cx", Text: "first"}, {ID: "two", Role: "user", SegmentID: "s1", Source: "cx", Text: "second"}, {ID: "gap", Role: "history_gap", SegmentID: "s2", Source: "pi", HistoryGap: "missing"}}
	got, _ := m.historyDisplayItems(x)
	require.That(t, len(got) == 5 && slices.ContainsFunc(got, func(i view.Item) bool {
		return i.ID == "gap" && i.Role == "history" && strings.Contains(i.Text, "missing")
	}) && x.snapshot.Items[2].Role == "history_gap", got)
}

func TestDraftNeverSubstitutesSoleSurvivingBackend(t *testing.T) {
	rows := routeRowsFixture()[1:]
	pv := &proto.ModelsPreviewResult{Routes: rows, Current: routeModel(rows[0])}
	m := &Model{previews: map[string]*proto.ModelsPreviewResult{"/project": pv}}
	x := &tab{cwd: "/project"}
	for _, id := range []string{"", "missing"} {
		pv.DefaultRoute = id
		r, _ := m.selectedRoute(x)
		require.Thatf(t, r.RouteID == "", "used %q in place of unavailable default %q", r.RouteID, id)
	}
	x.draftRoute = rows[0].RouteID
	r, _ := m.selectedRoute(x)
	require.That(t, r.RouteID == x.draftRoute, "explicit selection lost")
}

func TestDraftReleasedAfterDefinitiveCreationResult(t *testing.T) {
	for _, state := range []string{"not_written", "discarded_empty", "create_unknown"} {
		x := &tab{id: 1, creationID: "op"}
		m := &Model{tabs: []*tab{x}}
		result, _ := json.Marshal(proto.OperationStatus{OperationID: "op", LogicalID: "L", State: state, Seq: 8})
		cmd, err := m.response(client.Message{Tag: request{method: proto.MethodOperationsGet, op: "op", tab: 1}, Frame: proto.Frame{Result: result}})
		require.Thatf(t, err == nil && cmd == nil && x.draftOnly() == (state != "create_unknown"), "state=%s creationID=%q err=%v", state, x.creationID, err)
	}
}

func TestUnconfirmedCreationChecksReceiptOnce(t *testing.T) {
	for _, state := range []string{"not_written", "discarded_empty", "create_unknown", "creating", "bound", "acknowledged", "lookup_failed"} {
		t.Run(state, func(t *testing.T) {
			m, d := modelFixture(t)
			m.routes, m.logical = true, true
			x := m.cur
			x.draftRoute = "A"
			x.creationState = "create_unknown" // left over from an earlier creation
			m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: routeRowsFixture()}
			d.on(proto.MethodSessionNew, fixedReply(nil, &proto.Error{Code: proto.CodeUnavailable, Reason: "creation_unconfirmed"}))
			d.on(proto.MethodOperationsGet, func(f proto.Frame) (any, *proto.Error) {
				ref, _ := decode[proto.OperationRef](f.Params)
				if state == "lookup_failed" {
					return nil, &proto.Error{Code: proto.CodeUnavailable, Message: "offline"}
				}
				return proto.OperationStatus{OperationID: ref.OperationID, LogicalID: "L", State: state, Seq: 2}, nil
			})
			d.on(proto.MethodSessionOpen, fixedReply(proto.SessionOpened{Session: proto.SessionInfo{Session: "h", LogicalID: "L", Cwd: "/project"}}, nil))
			x.editor.SetValue("hi [image1]")
			x.images = []view.Image{imgA}
			queued(d)
			drain(t, m, m.send(false))
			var p proto.SessionNewParams
			var ref proto.OperationRef
			var creates, lookups int
			for _, f := range queued(d) {
				switch f.Method {
				case proto.MethodSessionNew:
					creates++
					require.NoError(t, json.Unmarshal(f.Params, &p))
				case proto.MethodOperationsGet:
					require.That(t, creates > 0, "operations.get before session.new")
					lookups++
					require.NoError(t, json.Unmarshal(f.Params, &ref))
				case proto.MethodSessionSubmit, proto.MethodSessionPrompt, proto.MethodOperationsAcknowledge:
					t.Fatalf("automatic %s", f.Method)
				case proto.MethodSessionOpen:
					require.That(t, state == "bound", "unexpected session.open", state)
				}
			}
			require.Thatf(t, creates == 1 && lookups == 1, "got %d session.new, %d operations.get; want one each", creates, lookups)
			require.That(t, ref.OperationID == p.CreationID && p.CreationID != "", ref)
			require.That(t, x.editor.Value() == "hi [image1]" && slices.Equal(x.images, []view.Image{imgA}) && len(x.uncertain) == 0, x.editor.Value(), x.images, x.uncertain)
			toast := m.toast.text
			switch state {
			case "not_written", "discarded_empty":
				require.That(t, x.creationID == "" && m.pendingAction(x) == "" && strings.Contains(toast, "可重新发送"), toast)
				// A late receipt for the old ID must not touch the next creation.
				drain(t, m, m.send(false))
				var again proto.SessionNewParams
				expect(t, d, proto.MethodSessionNew, &again)
				require.That(t, again.CreationID != p.CreationID, again)
				x.creationID, x.creationState, x.creating = again.CreationID, "creating", false
				m.toast.text = ""
				late, _ := json.Marshal(proto.OperationStatus{OperationID: p.CreationID, State: "create_unknown", Seq: 3})
				_, err := m.response(client.Message{Tag: request{method: proto.MethodOperationsGet, tab: x.id, op: p.CreationID, action: actCreateCheck}, Frame: proto.Frame{Result: late}})
				require.That(t, err == nil && x.creationID == again.CreationID && x.creationState == "creating" && m.toast.text == "", x.creationState, m.toast.text)
			case "bound":
				require.That(t, x.creationID == "" && x.logicalID == "L" && strings.Contains(toast, "会话已创建"), toast)
			case "acknowledged":
				require.That(t, x.creationID == "" && strings.Contains(toast, "可能已创建"), toast)
			default:
				require.That(t, x.creationID == p.CreationID && m.pendingAction(x) == pendingInspect, x.creationID)
				require.That(t, strings.Contains(toast, "未确认") && strings.Contains(toast, m.keyLabel("mogu.session.pending")), toast)
				require.That(t, (state == "lookup_failed") == (x.creationState == "") && (state != "lookup_failed" || strings.Contains(toast, "查询失败")), x.creationState, toast)
				drain(t, m, m.send(false))
				noQueuedRequest(t, d)
				require.That(t, x.editor.Value() == "hi [image1]", "send consumed the held draft")
			}
		})
	}
}

func TestModelGroupInitialAllRemembered(t *testing.T) {
	m, d, x := routedFixture(t, false)
	openRoutedPreview(t, m, d, routeRowsFixture())
	require.That(t, x.footer.backend == "", "no selection should open All")
	g, _ := config.ModelGroup()
	require.That(t, g == nil, "opening alone saved a group:", g)
	// Choosing the cx model without touching the groups keeps All.
	m.key(key(' '))
	require.That(t, x.draftRoute == "A" && x.footer.pinned, "space did not apply in place")
	g, _ = config.ModelGroup()
	require.Thatf(t, g != nil && *g == "", "initial All not saved: %v", g)
	m.dismissFooter(x)
	m.modelGroup, m.modelGroupRead = nil, false
	m.openFooter(x)
	require.That(t, x.footer.backend == "", x.footer.backend)
	// An existing choice is never overwritten by closing or picking.
	m.key(key(tea.KeyTab))
	m.key(key(tea.KeyEnter))
	g, _ = config.ModelGroup()
	require.Thatf(t, g != nil && *g == "cx", "explicit group lost: %v", g)
}

func TestModelGroupSwitchReturnsFocusToList(t *testing.T) {
	m, d, x := routedFixture(t, false)
	openRoutedPreview(t, m, d, routeRowsFixture())
	for _, k := range []tea.KeyPressMsg{key(tea.KeyTab), key(tea.KeyTab, tea.ModShift)} {
		m.key(key(tea.KeyDown))
		m.key(key(tea.KeyDown))
		m.key(key(tea.KeyDown))
		require.That(t, x.footer.focus > 0, "cursor did not reach the settings rows")
		m.key(k)
		require.That(t, x.footer.focus == 0, "switching groups left focus on a setting")
	}
	m.key(key(' '))
	require.That(t, x.draftRoute == "A" && x.footer.pinned, "space after switching groups did not apply")
}

func TestModelPanelArrowsSwitchGroups(t *testing.T) {
	m, d, x := routedFixture(t, false)
	x.draftRoute = "B"
	openRoutedPreview(t, m, d, routeRowsFixture())
	start, staged := x.footer.backend, x.staged
	groups := []string{start}
	for range 3 {
		m.key(key(tea.KeyRight))
		groups = append(groups, x.footer.backend)
	}
	require.That(t, groups[3] == start && groups[1] != start && groups[2] != groups[1], groups)
	m.key(key(tea.KeyLeft))
	require.That(t, x.footer.backend == groups[2], "← did not cycle back", x.footer.backend)
	require.That(t, x.draftRoute == "B" && x.staged == staged && x.footer.focus == 0, "switching groups changed the selection")
	g, _ := config.ModelGroup()
	require.Thatf(t, g != nil && *g == groups[2], "group not remembered: %v", g)
	// On Thinking, ←/→ adjust the row and keep the group.
	m.filterBackend(x, "cx")
	m.key(key(tea.KeyDown))
	m.key(key(tea.KeyDown))
	require.That(t, x.footer.focus == 1, x.footer.focus)
	m.key(key(tea.KeyRight))
	require.That(t, x.footer.backend == "cx" && x.footer.focus == 1, "→ on Thinking switched the group")
	noRequest(t, d)
}

// A focused setting row only gains a background: same text and columns.
func TestSettingFocusOnlyBackground(t *testing.T) {
	m, d, x := routedFixture(t, false)
	x.draftRoute = "A"
	rows := routeRowsFixture()
	rows[0].Speeds = []string{"normal", "fast"}
	openRoutedPreview(t, m, d, rows)
	box, _, _ := m.footerGeom(x)
	before := strings.Split(m.View().Content, "\n")
	for i, name := range []string{"Thinking", "Fastmode"} {
		m.key(key(tea.KeyDown))
		require.That(t, x.footer.focus == i+1, "cursor did not reach "+name)
		y := box.setting(i).y
		after := strings.Split(m.View().Content, "\n")[y]
		require.That(t, strings.Contains(ansi.Strip(after), name), "missing "+name)
		require.That(t, ansi.Strip(after) == ansi.Strip(before[y]), "focused row moved or changed text", name)
		require.That(t, after != before[y], "missing background on "+name)
	}
}

func TestModelPanelKeyboardFastmode(t *testing.T) {
	m, d, x := routedFixture(t, false)
	native := proto.ModelRoute{RouteID: "c", BackendID: "cx", Provider: "codex", Model: "gpt-x", Available: true, Thinking: []string{"low", "high"}, Speeds: []string{"normal", "fast"}}
	x.draftRoute = "c"
	openRoutedPreview(t, m, d, []proto.ModelRoute{native})
	thinking := x.staged.thinking
	m.key(key(tea.KeyDown))
	m.key(key(tea.KeyDown))
	require.That(t, x.footer.focus == 2, x.footer.focus)
	mustContain(t, m, "Fastmode")
	m.key(key(tea.KeyRight))
	row, ok := m.fastRow(x)
	require.That(t, ok && row.native && row.value == "normal", row)
	m.key(key(tea.KeyLeft))
	row, _ = m.fastRow(x)
	require.That(t, row.value == "auto" && x.staged.thinking == thinking && x.draftRoute == "c", "Fastmode keys changed more than the speed")
	noRequest(t, d)
}

func thinkingFixture(t *testing.T) (*Model, *fakeDaemon, *tab) {
	t.Helper()
	m, d, x := boundFixture(t)
	m.info.Features = []string{proto.FeatureNativeHandoff}
	x.snapshot.Meta.Source, x.snapshot.Meta.ActiveRoute, x.snapshot.Meta.SelectedThinking = "pi", "A", "high"
	x.snapshot.Meta.Phase = proto.PhaseLive
	r := proto.ModelRoute{RouteID: "A", BackendID: "pi", Model: "astra", Available: true, Images: true, Thinking: []string{"low", "high", "xhigh"}}
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: []proto.ModelRoute{r}}
	r.Thinking = []string{"low", "high"}
	d.on(proto.MethodSessionModels, fixedReply(proto.ModelsResult{Routes: []proto.ModelRoute{r}}, nil))
	return m, d, x
}

func TestLiveThinkingReplacesProjectLevels(t *testing.T) {
	m, d, x := thinkingFixture(t)
	x.snapshot.Meta.Phase = proto.PhaseCold
	drain(t, m, m.activate(x))
	noRequest(t, d)
	meta := x.meta()
	meta.Phase = proto.PhaseLive
	cmd := event(m, proto.EventSessionPatch, proto.Patch{Session: x.session, Revision: 1, Meta: &meta})
	press(t, m, key(tea.KeyTab, tea.ModShift))
	require.That(t, x.localThinking == "", "used preview while live levels were loading")
	drain(t, m, cmd)
	expect(t, d, proto.MethodSessionModels, nil)
	press(t, m, key(tea.KeyTab, tea.ModShift))
	require.That(t, x.localThinking == "low", "Shift+Tab used stale levels", x.localThinking)
	drain(t, m, event(m, proto.EventSessionPatch, proto.Patch{Session: x.session, Revision: 2, Meta: &meta}))
	noRequest(t, d)
}

func TestThinkingDraftRevalidatedAtCreation(t *testing.T) {
	m, d, x := routedFixture(t, false)
	r := proto.ModelRoute{RouteID: "A", BackendID: "pi", Model: "astra", Available: true, Thinking: []string{"xhigh"}}
	pv := &proto.ModelsPreviewResult{Current: routeModel(r), Thinking: "xhigh", Routes: []proto.ModelRoute{r}}
	m.previews[x.cwd] = pv
	m.chooseRoute(x, "A", "xhigh")
	pv.Routes[0].Thinking = []string{"low", "medium"}
	_, level := m.shownSettings(x)
	require.That(t, level == "medium", level)
	pv.Routes[0].Thinking = []string{"off", "low"}
	row := m.settingRow(x, false)
	require.That(t, row.index == -1 && row.enabled(), row)
	require.That(t, !strings.Contains(m.inputFooter(x, 100, 20), "xhigh"), "borrowed unsupported preview default")
	// Missing routes during a reload are not proof that a level is invalid.
	pv.Routes = nil
	_, level = m.selectedRoute(x)
	require.That(t, level == "xhigh", "lost selection during reload")
	r.Thinking = nil // known route offering no selectable levels
	pv.Routes = []proto.ModelRoute{r}
	d.on(proto.MethodSessionNew, fixedReply(nil, &proto.Error{Code: proto.CodeUnavailable}))
	drain(t, m, m.create(x, "first"))
	var p proto.SessionNewParams
	expect(t, d, proto.MethodSessionNew, &p)
	require.That(t, p.RouteID == "A" && p.Thinking == "", p)
}

func TestThinkingRevalidatedBeforeBusySend(t *testing.T) {
	for _, native := range []bool{true, false} {
		m, d, x := thinkingFixture(t)
		if !native {
			m.info.Features = nil
		}
		x.snapshot.Meta.Busy, x.snapshot.Meta.Thinking, x.snapshot.Meta.SelectedThinking = true, "xhigh", "xhigh"
		x.snapshot.Meta.Intents = []string{"next", "steer", "followUp"}
		m.previews[x.cwd].Routes[0].Thinking = []string{"medium"}
		_, level := m.selectedRoute(x)
		require.That(t, level == "xhigh", "preview overrode a live selection")
		drain(t, m, m.fetchFooterModels(x))
		expect(t, d, proto.MethodSessionModels, nil)
		d.on(proto.MethodSessionSelectRoute, fixedReply(proto.SelectionResult{SelectionVersion: 8}, nil))
		d.on(proto.MethodSessionSubmit, replyToSubmit("queued", ""))
		x.editor.SetValue("next")
		drain(t, m, m.send(false))
		if !native {
			var p proto.SelectRouteParams
			expect(t, d, proto.MethodSessionSelectRoute, &p)
			require.That(t, p.Thinking == "high" && p.RouteID == "A", p)
		}
		var p proto.SubmitParams
		expect(t, d, proto.MethodSessionSubmit, &p)
		require.That(t, p.Intent == "next" && p.LocalRoute == native, p)
		if native {
			require.That(t, p.Thinking == "high", p)
		} else {
			require.That(t, p.ExpectedSelectionVersion != nil && *p.ExpectedSelectionVersion == 8, p)
		}
		require.That(t, x.snapshot.Meta.SelectedThinking == "xhigh", "changed shared snapshot")
	}
}

func TestLiveThinkingDropsOldModelLookup(t *testing.T) {
	m, old := startupSessionModel(t)
	x := m.cur
	meta := x.meta()
	meta.Model = view.ModelInfo{Provider: "test", ID: "astra"}
	cmd := event(m, proto.EventSessionPatch, proto.Patch{Session: x.session, Revision: 2, Meta: &meta})
	require.That(t, cmd != nil && x.footer.version != old.version, "missing lookup for new model")
	stale := proto.ModelsResult{Routes: []proto.ModelRoute{{RouteID: old.model, Thinking: []string{"xhigh"}}}}
	m.receive(client.Message{Tag: old, Frame: proto.Frame{Result: raw(stale)}})
	require.That(t, x.footer.loading && x.footer.modelsFor == "", "old model replaced the new lookup")
}

func TestUnsupportedThinkingRestoresAndRefreshes(t *testing.T) {
	for _, mode := range []string{"refusal", "receipt"} {
		t.Run(mode, func(t *testing.T) {
			m, d, x := thinkingFixture(t)
			x.footer.modelsFor, x.footer.models.Routes = x.session, m.previews[x.cwd].Routes
			press(t, m, key(tea.KeyTab, tea.ModShift))
			require.That(t, x.localThinking == "xhigh", "expected the stale choice")
			if mode == "receipt" {
				d.on(proto.MethodSessionSubmit, replyToSubmit("failed", "unsupported_thinking"))
			} else {
				d.on(proto.MethodSessionSubmit, fixedReply(nil, &proto.Error{Code: proto.CodeUnavailable, Reason: "unsupported_thinking"}))
			}
			const draft = "keep [image1]"
			x.editor.SetValue(draft)
			x.images = []view.Image{imgA}
			drain(t, m, m.send(false))
			require.That(t, req(t, d).Method == proto.MethodSessionSubmit && req(t, d).Method == proto.MethodSessionModels, "expected submit then refresh")
			require.That(t, x.editor.Value() == draft && slices.Equal(x.images, []view.Image{imgA}) && x.echo == nil && !x.sending, "input not restored")
			require.That(t, strings.Contains(m.toast.text, "草稿已恢复") && strings.Contains(m.toast.text, "/model") && strings.Contains(m.toast.text, "思考档位"), m.toast.text)
			require.That(t, x.localRoute == "A" && x.localThinking == "xhigh" && !slices.Contains(m.thinkingLevels(x), "xhigh"), "changed choice or kept stale levels")
			row := m.settingRow(x, false)
			require.That(t, row.index >= 0 && row.values[row.index] == "high", row)
			noRequest(t, d)

			// Only a new send may use the fallback, never an automatic retry.
			d.on(proto.MethodSessionSubmit, replyToSubmit("accepted", ""))
			drain(t, m, m.send(false))
			var p proto.SubmitParams
			expect(t, d, proto.MethodSessionSubmit, &p)
			require.That(t, p.Thinking == "high" && p.Text == draft && slices.Equal(p.Images, []view.Image{imgA}), p)
		})
	}
}

// A routed next input into an existing transcript keeps its echo from the
// ACK until its native user item arrives, without counting older equal text.
func TestRoutedEchoBridgesAcceptedToNativeUser(t *testing.T) {
	setup := func(t *testing.T, state string) (*Model, *fakeDaemon, *tab) {
		m, d, x := boundFixture(t)
		x.snapshot.Meta.Intents = []string{"next", "steer"}
		x.snapshot.ItemBase = 10
		x.snapshot.Items = []view.Item{{ID: "u0", Role: "user", Text: "hello"}, {ID: "a0", Role: "assistant", Text: "hi"}}
		d.on(proto.MethodSessionSubmit, func(f proto.Frame) (any, *proto.Error) {
			p, _ := decode[proto.SubmitParams](f.Params)
			return proto.OperationStatus{LogicalID: "L", OperationID: p.OperationID, RouteID: p.RouteID, Intent: p.Intent, State: state}, nil
		})
		x.editor.SetValue("hello")
		return m, d, x
	}
	users := func(x *tab) (n int) {
		for _, it := range x.items() {
			if it.Role == "user" && it.Text == "hello" {
				n++
			}
		}
		return
	}
	native := func(m *Model, x *tab) {
		x.snapshot.Items = append(x.snapshot.Items, view.Item{ID: "u1", Role: "user", Text: "hello"})
		m.snapshotChanged(x, false)
	}

	t.Run("native after ACK, older equal text paged in between", func(t *testing.T) {
		m, _, x := setup(t, "accepted")
		drain(t, m, m.send(false))
		require.That(t, x.echo != nil && x.echo.acceptedOp != "" && users(x) == 2, "echo dropped at acceptance")
		x.snapshot.ItemBase = 9
		x.snapshot.Items = append([]view.Item{{ID: "u-old", Role: "user", Text: "hello"}}, x.snapshot.Items...)
		m.snapshotChanged(x, false)
		require.That(t, x.echo != nil && users(x) == 3, "older history settled the echo")
		native(m, x)
		require.That(t, x.echo == nil && users(x) == 3, "duplicated or missing user item")
	})

	t.Run("native before ACK", func(t *testing.T) {
		m, _, x := setup(t, "accepted")
		_ = m.send(false)() // the reply waits in the event queue
		native(m, x)
		require.That(t, x.echo == nil && users(x) == 2, "native-first send duplicated")
		select {
		case msg := <-m.conn.Events():
			drain(t, m, m.receive(msg))
		case <-time.After(2 * time.Second):
			t.Fatal("no submit reply")
		}
		require.That(t, x.echo == nil && users(x) == 2, "late ACK revived the echo")
	})

	t.Run("operation leaves pending without a native item", func(t *testing.T) {
		m, _, x := setup(t, "accepted")
		drain(t, m, m.send(false))
		require.That(t, x.echo != nil, "no echo")
		m.reconcileOperations(x)
		require.That(t, x.echo == nil, "echo outlived its operation")
	})

	t.Run("window moved past the send point", func(t *testing.T) {
		m, _, x := setup(t, "accepted")
		drain(t, m, m.send(false))
		x.snapshot.ItemBase, x.snapshot.Items = 13, []view.Item{{ID: "a1", Role: "assistant", Text: "x"}}
		m.snapshotChanged(x, false)
		require.That(t, x.echo == nil, "echo kept past its window")
	})

	for _, state := range []string{"queued", "cancelled"} {
		t.Run(state, func(t *testing.T) {
			m, _, x := setup(t, state)
			drain(t, m, m.send(false))
			require.That(t, x.echo == nil && users(x) == 1, "echo remained")
		})
	}

	t.Run("accepted steer", func(t *testing.T) {
		m, d, x := setup(t, "accepted")
		x.snapshot.Meta.Busy = true
		drain(t, m, m.send(false))
		var p proto.SubmitParams
		expect(t, d, proto.MethodSessionSubmit, &p)
		require.That(t, p.Intent == "steer" && x.echo == nil, "steer extended the echo")
	})
}

// fixedReply answers every request with the same result or error.
func fixedReply(v any, e *proto.Error) handler {
	return func(proto.Frame) (any, *proto.Error) { return v, e }
}
