package tui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func routeRowsFixture() []proto.ModelRoute {
	return []proto.ModelRoute{{RouteID: "A", BackendID: "cx", BackendName: "main", Model: "shared", Available: true, Images: true, Thinking: []string{"low", "high"}}, {RouteID: "B", BackendID: "pi", BackendName: "main", Model: "shared", Available: true}}
}

func routedFixture(t *testing.T) (*Model, *fakeDaemon, *tab) {
	m, d := modelFixture(t)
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
	t.Parallel()
	x := &tab{id: 1, cwd: "/project"}
	m := &Model{daemonScope: daemonScope{cur: x, tabs: []*tab{x}}, conn: &client.Client{},
		previews: map[string]*proto.ModelsPreviewResult{x.cwd: {Routes: routeRowsFixture()}}}
	require.That(t, m.openFooter(x) != nil && x.footer.previewing && m.ensureFooter() == nil, "expected one draft refresh")
	x.footer.cursor = 1
	m.previewReady(request{tab: x.id, action: actFooter, cwd: x.cwd}, proto.ModelsPreviewResult{Routes: routeRowsFixture()})
	require.That(t, x.footer.cursor == 1, "refresh moved the cursor")
	m.dismissFooter(x)
	require.That(t, m.openFooter(x) != nil, "expected another refresh on reopen")
	m.filterBackend(x, "pi")
	m.previewReady(request{tab: x.id, action: actFooter, cwd: x.cwd}, proto.ModelsPreviewResult{Routes: routeRowsFixture()[1:]})
	require.That(t, len(m.routeRows(x)) == 1 && x.footer.backend == "pi" && m.ensureFooter() == nil && x.draftRoute == "", "preview not refreshed or automatically staged")
	m.dismissFooter(x)
	x.session, x.ready, x.footer.modelsFor = "h", true, "h"
	x.footer.models.Routes = routeRowsFixture()
	require.That(t, m.openFooter(x) != nil && x.footer.loading && m.ensureFooter() == nil, "expected one live catalog refresh")
}

func TestModelPanelEmptyPreview(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	d.on(proto.MethodModelsPreview, fixedReply(proto.ModelsPreviewResult{}, nil))
	openPanel(t, m)
	require.That(t, req(t, d).Method == proto.MethodModelsPreview, "expected a route preview")
	mustContain(t, m, "mogud doctor")
	mustNotContain(t, m, "正在加载", "pi 登录")
	noQueuedRequest(t, d)
}

func TestRoutePanelAndFirstSendWithoutModels(t *testing.T) {
	t.Parallel()
	m, d, x := routedFixture(t)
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
	noQueuedRequest(t, d)

	rows := routeRowsFixture()
	rows[1].Available = false
	m.previews[x.cwd].Routes = rows
	x.draftRoute = "B" // A usable alternative must not bypass a stale selection.
	m.send(false)
	require.That(t, strings.Contains(m.toast.text, "选择模型") && !strings.Contains(m.toast.text, "mogud doctor"), m.toast)
	noQueuedRequest(t, d)

	openRoutedPreview(t, m, d, rows)
	m.update(tea.WindowSizeMsg{Width: 100, Height: 28})
	m.filterBackend(x, rows[1].BackendID)
	mustContain(t, m, "切换筛选")
	mustNotContain(t, m, "mogud doctor")
	m.filterBackend(x, "")
	mustNotContain(t, m, "切换筛选")
}

func TestRoutePickerBackendFilters(t *testing.T) {
	t.Parallel()
	m, d, x := routedFixture(t)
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
	opts, _, _ := m.routeOptions(x)
	require.That(t, len(opts) == 2 && opts[0].detail == "" && opts[1].disabled && !strings.Contains(opts[1].detail, "\x1b"), opts)
	m.key(key(tea.KeyTab))
	require.That(t, x.footer.backend == "" && x.draftRoute == "" && len(m.lastRoute) == 0, "cycling groups changed selection")
	x.draftRoute = "B"
	m.dismissFooter(x)
	m.openFooter(x)
	require.That(t, x.footer.backend == "" && x.footer.cursor == 3, "not in All or current route not focused")
	mustContain(t, m, "│  ▎  shared", "✓    │")
	m.key(key(tea.KeyTab))
	require.That(t, x.footer.cursor == 0, "expected first filtered row")
	m.key(key(tea.KeyEnter))
	require.That(t, x.draftRoute == "A" && !x.footer.pinned, "Enter did not stage cursor route")
	m.previews[x.cwd].Routes = rows[:1]
	m.openFooter(x)
	mustNotContain(t, m, "tab 后端", " models")
	box, _, _ := m.footerGeom(x)
	require.That(t, box.w > 0 && box.header == 0, "single-backend draft should not have a header")
	noQueuedRequest(t, d)
}
func TestBackendTabsLayoutAndClicks(t *testing.T) {
	t.Parallel()
	m, d, x := routedFixture(t)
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
	noQueuedRequest(t, d)
}

func TestModelGroupReopensAll(t *testing.T) {
	t.Parallel()
	m, d, x := routedFixture(t)
	openRoutedPreview(t, m, d, routeRowsFixture())
	m.key(key(tea.KeyTab))
	m.key(key(' '))
	require.That(t, x.footer.backend == "cx" && x.draftRoute == "A" && x.footer.pinned)
	m.dismissFooter(x)
	m.openFooter(x)
	require.That(t, x.footer.backend == "", "reopened on", x.footer.backend)
}

func TestBoundModelTitle(t *testing.T) {
	t.Parallel()
	m, x := nativeRouteFixture()
	m.lay.mainW = 80
	m.lay.model = hitRect{w: 10, y: 16}
	x.footer.pinned = true
	box, _, _ := m.footerGeom(x)
	rows := make([]string, 16)
	m.overlayFooter(x, rows, 80)
	require.That(t, strings.Contains(ansi.Strip(rows[box.y+1]), "Model") && strings.Contains(ansi.Strip(rows[box.y+2]), "──"), "expected Model above a divider")
	m.lay.model.y = footerOverhead + 2
	box, _, count := m.footerGeom(x)
	require.That(t, box.y >= 0 && count > 0 && box.header == 0, "short panel lost its model row")
	m.lay.model.y = 16
	x.snapshot.Meta.Source = "mixed"
	box, _, _ = m.footerGeom(x)
	require.That(t, box.header == 0, "mixed source has no concrete owner")
}

func TestModelPanelKeyboardSettings(t *testing.T) {
	t.Parallel()
	m, d, x := routedFixture(t)
	openRoutedPreview(t, m, d, routeRowsFixture())
	m.dismissFooter(x)
	m.key(key('l', tea.ModCtrl))
	require.That(t, x.footer.pinned && x.footer.backend == "" && x.footer.cursor == 1, "ctrl+l did not open the panel")
	m.key(key(' '))
	require.That(t, x.draftRoute == "A" && x.footer.pinned && x.draftThinking == "high", "space did not apply in place")
	m.key(key(tea.KeyDown))
	require.That(t, x.footer.cursor == 3 && x.footer.focus == 0, x.footer.cursor)
	m.key(key(tea.KeyDown))
	require.That(t, x.footer.focus == 1, "cursor did not reach Thinking")
	mustNotContain(t, m, "▎  shared")
	m.key(key(tea.KeyDown))
	require.That(t, x.footer.focus == 1, "moved past the last settings row")
	m.key(key(tea.KeyLeft))
	require.That(t, x.draftThinking == "low" && x.draftRoute == "A", x.draftThinking)
	m.key(key(' '))
	require.That(t, x.draftRoute == "A" && x.footer.pinned, "space on settings applied a model")
	m.key(key(tea.KeyUp))
	require.That(t, x.footer.focus == 0 && x.footer.cursor == 3, "up did not return to the list")
	m.key(key(tea.KeyDown))
	m.key(key(tea.KeyEnter))
	require.That(t, !x.footer.pinned && x.draftRoute == "A" && x.draftThinking == "low", "Enter on Thinking must only close")
	m.key(key('l', tea.ModCtrl))
	require.That(t, x.footer.focus == 0, "reopening kept the settings focus")
	m.key(key(tea.KeyUp))
	m.key(key(tea.KeyEscape))
	require.That(t, !x.footer.pinned && x.draftRoute == "A", "esc applied a model")
	noQueuedRequest(t, d)
}

func TestAllRoutesGroupedByBackend(t *testing.T) {
	t.Parallel()
	m, d, x := routedFixture(t)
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
	first := box.y + 1 + box.header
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
	noQueuedRequest(t, d)
}

func TestRouteCursorUsesSessionBackground(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	rows := routeRowsFixture()
	rows[0].Model, rows[1].Model = "alpha", "beta"
	x := m.cur
	x.draftRoute = "A"
	openRoutedPreview(t, m, d, rows)
	m.key(key(tea.KeyTab))
	mustContain(t, m, "│  Thinking", "‹ high ›  │", "│  ▎ alpha", "✓    │")
	m.key(key(tea.KeyTab, tea.ModShift)) // All
	m.key(key(tea.KeyDown))
	box, _, _ := m.footerGeom(x)
	first := box.y + 2 + box.header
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
	noQueuedRequest(t, d)
}

func TestInputFooterBackend(t *testing.T) {
	t.Parallel()
	m, _ := modelFixture(t)
	x := m.cur
	rows := routeRowsFixture()
	rows[0].BackendName, rows[1].BackendName = "Codex", "Pi"
	rows[1].Thinking = []string{"high"}
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: rows}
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
	x.snapshot.Meta.SessionInfo = proto.SessionInfo{Session: "h", ActiveRoute: "A", Source: "pi"}
	x.nextRouteID, x.nextThinking = "B", "high"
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

func TestLastRouteAcrossClients(t *testing.T) {
	t.Parallel()
	m, d, x := routedFixture(t)
	rows := routeRowsFixture()
	rows[1].RouteID, rows[1].BackendID = "opaque/B:2", rows[0].BackendID
	openRoutedPreview(t, m, d, rows[1:])
	m.key(key(tea.KeyEnter))
	require.That(t, x.draftRoute == rows[1].RouteID, "confirmation did not stage the model")
	noQueuedRequest(t, d)

	other := &Model{opts: Options{StateDir: m.opts.StateDir}, daemonURL: m.daemonURL, previews: map[string]*proto.ModelsPreviewResult{x.cwd: {Routes: rows}}}
	draft := &tab{cwd: x.cwd}
	r, _ := other.nextRoute(draft)
	require.Thatf(t, r.RouteID == rows[1].RouteID, "fresh client got %q, want confirmed %q", r.RouteID, rows[1].RouteID)
	draft.handoffBackend = "cx"
	r, _ = other.nextRoute(draft)
	require.That(t, r.RouteID == rows[1].RouteID, "handoff ignored exact pick on its target")
	other.opts.DaemonLocal = true
	r, _ = other.nextRoute(draft)
	require.That(t, r.RouteID == "A", "pick leaked to another daemon")
}

func TestLastRouteSaveFailure(t *testing.T) {
	t.Parallel()
	m, _, x := routedFixture(t)
	path := filepath.Join(m.opts.StateDir, "tui.json")
	const invalid = `{"lastRoute":false,"theme":"keep"}`
	require.NoError(t, os.WriteFile(path, []byte(invalid), 0600))
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: routeRowsFixture()}
	m.chooseRoute(x, "B", "")
	r, _ := m.nextRoute(&tab{cwd: x.cwd})
	require.That(t, m.toast.level == levelWarning && r.RouteID == "B", "save failure lost the pick or warning")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.That(t, string(data) == invalid, "overwrote malformed preferences")
}

func TestRouteThinkingDraft(t *testing.T) {
	t.Parallel()
	m, d, x := routedFixture(t)
	rows := routeRowsFixture()
	rows[1].Thinking = []string{"low", "xhigh", "medium"}
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: rows, Thinking: "low"}
	row := m.settingRow(x, false)
	require.That(t, row.values[row.index] == "high" && row.labels[row.index] == "high", row)
	mustContain(t, m, "main (cx) · shared high")
	m.routeLevel(x, "low")
	m.chooseRoute(x, "B", "")
	require.That(t, x.draftThinking == "medium", x.draftThinking)
	m.routeThinking = nil // reload from tui.json
	m.chooseRoute(x, "A", "")
	require.That(t, x.draftThinking == "low", x.draftThinking)
	mustContain(t, m, "main (cx) · shared low")
	rows[0].Thinking = []string{"xhigh"}
	m.chooseRoute(x, "A", "")
	require.That(t, x.draftThinking == "xhigh", x.draftThinking)
	rows[0].Thinking = []string{"low", "high", "xhigh"}
	x.draftThinking, x.draftRoute = "", ""
	d.on(proto.MethodSessionNew, fixedReply(nil, &proto.Error{Code: proto.CodeUnavailable}))
	x.editor.SetValue("first")
	drain(t, m, m.send(false))
	var p proto.SessionNewParams
	expect(t, d, proto.MethodSessionNew, &p)
	require.That(t, p.RouteID == "A" && p.Thinking == "low", p)
}

func TestReconnectKeepsSpeedUntilModelsReady(t *testing.T) {
	t.Parallel()
	m, d, x := boundFixture(t)
	r := routeRowsFixture()[0]
	r.Speeds = []string{"normal", "fast"}
	require.NoError(t, m.rememberSpeed(r, "fast"))
	// Only the speed is saved; no staged effort or attachment requires a catalog.
	x.ready = false
	x.snapshot.Meta.Phase = proto.PhaseLive
	d.on(proto.MethodSessionModels, fixedReply(proto.ModelsResult{Routes: []proto.ModelRoute{r}}, nil))
	models, err := m.subscriptionReply(request{session: x.session}, x, raw(x.snapshot))
	require.NoError(t, err)
	require.That(t, x.ready && x.footer.loading, "expected a writable session before the model reply")

	x.editor.SetValue("keep me")
	drain(t, m, m.send(false))
	noQueuedRequest(t, d)
	require.That(t, !x.sending && x.editor.Value() == "keep me" && strings.Contains(m.toast.text, "稍后重试"), m.toast)
	drain(t, m, models)
	viewRequest(t, d, proto.MethodSessionModels, nil)
	noQueuedRequest(t, d)
	require.That(t, !x.sending && x.editor.Value() == "keep me", "model reply must not send the draft")
	drain(t, m, m.send(false))
	var p proto.SubmitParams
	viewRequest(t, d, proto.MethodSessionSubmit, &p)
	require.That(t, p.Text == "keep me" && p.Intent == "next" && p.RouteID == r.RouteID && p.Thinking == "high" && p.Speed == "fast", p)
}

func TestClientLocalTurnSettings(t *testing.T) {
	t.Parallel()
	m, d, x := boundFixture(t)
	other, peer, y := boundFixture(t)
	r := routeRowsFixture()[0]
	r.Speeds = []string{"normal", "fast"}
	r2 := r
	r2.RouteID, r2.Model = "C", "second"
	for _, client := range []*Model{m, other} {
		client.previews[client.cur.cwd] = &proto.ModelsPreviewResult{Routes: []proto.ModelRoute{r, r2}}
		client.cur.snapshot.Meta.Thinking = "high"
		client.cur.snapshot.Meta.Speed = "normal"
	}
	drain(t, m, m.chooseRoute(x, "C", "low"))
	drain(t, m, m.setNativeSpeed(x, "fast"))
	noQueuedRequest(t, d)
	noQueuedRequest(t, peer)
	require.That(t, other.turnSettings(y, "next").route == "A" && y.meta().ActiveRoute == x.meta().ActiveRoute && x.meta().Thinking == "high" && x.meta().Speed == "normal", "picker affected session or peer")
	steer := m.submitStep(x, m.turnSettings(x, "steer"), "steer", "message", "message", nil).p.(proto.SubmitParams)
	require.That(t, steer.RouteID == "A" && steer.Thinking == "" && steer.Speed == "", steer)
	x.snapshot.Meta.ActiveThinking = "low"
	require.That(t, m.turnSettings(x, "steer").thinking == "low", "observed thinking replaced accepted level")
	d.on(proto.MethodSessionSubmit, replyToSubmit("queued", ""))
	x.editor.SetValue("next")
	drain(t, m, m.send(false))
	var p proto.SubmitParams
	viewRequest(t, d, proto.MethodSessionSubmit, &p)
	require.That(t, p.RouteID == "C" && p.Thinking == "low" && p.Speed == "fast" && p.Intent == "next", p)
	m.chooseRoute(x, "A", "high")
	m.operationUpdate(x, proto.OperationStatus{OperationID: p.OperationID, LogicalID: x.logicalID, State: "unknown", Seq: 2})
	held := x.uncertain[p.OperationID]
	require.That(t, held.settings == (turnSettings{route: "C", backend: "cx", thinking: "low", speed: "fast"}) && held.draft == "next", held)
	noQueuedRequest(t, d)
}

func TestRouteThinkingOnlyRemembersAcceptedSelection(t *testing.T) {
	t.Parallel()
	m, d, x := routedFixture(t)
	x.session, x.ready = "h", true
	x.snapshot.Meta.SessionInfo = proto.SessionInfo{Session: "h", LogicalID: "L", Source: "cx", ActiveRoute: "A"}
	rows := routeRowsFixture()
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: rows}
	drain(t, m, m.routeLevel(x, "low"))
	require.That(t, x.nextThinking == "low" && m.preferredThinking(rows[0]) == "low")
	drain(t, m, m.routeLevel(x, "bad"))
	require.That(t, x.nextThinking == "low" && m.preferredThinking(rows[0]) == "low")
	drain(t, m, m.chooseRoute(x, "A", ""))
	require.That(t, x.nextThinking == "low" && x.snapshot.Meta.ActiveThinking == "")
	noQueuedRequest(t, d)
}

func TestRouteThinkingWithoutPreferredLevel(t *testing.T) {
	t.Parallel()
	m, _ := modelFixture(t)
	x := m.cur
	rows := routeRowsFixture()
	rows[0].Provider = "openai-codex"
	rows[0].Thinking = []string{"off", "low"}
	pv := &proto.ModelsPreviewResult{Routes: rows[:1], Current: routeModel(rows[0]), Thinking: "low"}
	m.previews[x.cwd] = pv
	x.draftRoute = "A"
	row := m.settingRow(x, false)
	require.That(t, row.index >= 0 && row.values[row.index] == "low" && len(row.values) == 2 && x.draftThinking == "", row)
	pv.Routes = rows
	label := m.settingRow(x, false)
	require.Thatf(t, label.index == -1 && label.enabled(), "borrowed ambiguous preview or disabled manual selection: %v", label)
	require.That(t, !strings.Contains(screen(m), "shared —"), "empty thinking placeholder in footer")
}

func TestTUIRouteSelectionAndUncertainAttachment(t *testing.T) {
	t.Parallel()
	m, d, x := routedFixture(t)
	x.session, x.logicalID, x.ready = "h", "logical", true
	x.snapshot.Meta.SessionInfo = proto.SessionInfo{Session: "h", LogicalID: "logical", Source: "cx", ActiveRoute: "A", BindingEpoch: 4}
	x.epoch = 4
	saved := x.snapshot
	d.on(proto.MethodSessionSubscribe, func(proto.Frame) (any, *proto.Error) { return saved, nil })
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: routeRowsFixture()}
	opts, _, _ := m.routeOptions(x)
	require.That(t, len(opts) == 1 && opts[0].route == "A", opts)
	drain(t, m, m.chooseRoute(x, "B", ""))
	noQueuedRequest(t, d)
	require.That(t, x.nextRouteID == "" && x.snapshot.Meta.ActiveRoute == "A")
	drain(t, m, m.chooseRoute(x, "A", ""))
	d.on(proto.MethodSessionSubmit, func(f proto.Frame) (any, *proto.Error) {
		p, _ := decode[proto.SubmitParams](f.Params)
		return proto.OperationStatus{OperationID: p.OperationID, LogicalID: "logical", State: "unknown", RouteID: p.RouteID}, nil
	})
	x.images = []view.Image{{MimeType: "image/png", Data: "AQID"}}
	x.editor.SetValue("draft [image1]")
	drain(t, m, m.send(false))
	var submit proto.SubmitParams
	expect(t, d, proto.MethodSessionSubmit, &submit)
	require.Thatf(t, submit.Intent == "next" && submit.OperationID != "" && submit.RouteID == "A" && len(submit.Images) == 1 && submit.Images[0].Data == "AQID" && submit.Thinking == "high", "bad submit %+v", submit)
	body := x.uncertain[submit.OperationID]
	require.That(t, x.editor.Value() == "" && len(x.images) == 0 && body.draft == "draft [image1]" && len(body.images) == 1, "unknown lost or resent input")
	d.on(proto.MethodOperationsGet, fixedReply(proto.OperationStatus{OperationID: submit.OperationID, LogicalID: "logical", State: "unknown"}, nil))
	drain(t, m, m.queryOperations(x, true))
	var ref proto.OperationRef
	expect(t, d, proto.MethodOperationsGet, &ref)
	require.That(t, ref.OperationID == submit.OperationID, ref)
	noQueuedRequest(t, d)
}

// Startup is read-only. Neither the first connection nor reconnect should
// need a separate negotiation before these requests.
func checkStartupRead(t *testing.T, method string) {
	t.Helper()
	switch method {
	case proto.MethodSessionsLive, proto.MethodProjectsList,
		proto.MethodSessionsList, proto.MethodSessionsDirs, proto.MethodFSGit, proto.MethodModelsPreview:
	default:
		t.Fatalf("unexpected startup request %s", method)
	}
}

// The public WebSocket contract is exercised on a second connection. The
// only legal recovery for the original ID is a status read, never submit.
func TestTUIRouteReconnectQuery(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	x := m.cur
	x.logicalID = "L"
	x.session = "old"
	x.editor.SetValue("new draft")
	x.operations = map[string]proto.OperationStatus{"written": {OperationID: "written", LogicalID: "L", State: "unknown"}}
	m.dropConnection()
	d.on(proto.MethodOperationsGet, fixedReply(proto.OperationStatus{OperationID: "written", LogicalID: "L", State: "unknown"}, nil))
	d.on(proto.MethodSessionsLive, fixedReply(proto.SessionsLive{}, nil))
	d.on(proto.MethodSessionOpen, fixedReply(proto.SessionOpened{Session: proto.SessionInfo{Session: "new", LogicalID: "L"}}, nil))
	d.on(proto.MethodSessionSubscribe, fixedReply(proto.Snapshot{Meta: proto.SessionMeta{SessionInfo: proto.SessionInfo{Session: "new", LogicalID: "L"}, PendingOperations: []proto.OperationStatus{{OperationID: "written", LogicalID: "L", State: "unknown"}}}}, nil))
	c, info, err := m.dial(t.Context())
	require.NoError(t, err)
	defer c.Close()
	info.PID++
	drain(t, m, m.retried(retryMsg{gen: m.generation, c: c, info: info}))
	require.That(t, x.session == "new" && x.editor.Value() == "new draft" && x.operations["written"].State == "unknown", "lost logical tab or receipt")
	queries := 0
	for len(d.requests) > 0 {
		r := req(t, d)
		switch r.Method {
		case proto.MethodOperationsGet:
			var p proto.OperationRef
			require.NoError(t, json.Unmarshal(r.Params, &p))
			require.That(t, p.OperationID == "written", p)
			queries++
		case proto.MethodSessionOpen:
			var p proto.SessionOpenParams
			require.NoError(t, json.Unmarshal(r.Params, &p))
			require.That(t, p.LogicalID == "L" && p.File == "", p)
		case proto.MethodSessionSubscribe, proto.MethodSessionCommands:
		default:
			checkStartupRead(t, r.Method)
		}
	}
	require.Thatf(t, queries == 1, "%d query calls", queries)
}

func TestTUIRouteMouseStagesWithoutWrite(t *testing.T) {
	t.Parallel()
	m, d, x := routedFixture(t)
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: routeRowsFixture()}
	x.editor.SetValue("keep")
	openRoutedPreview(t, m, d, routeRowsFixture())
	box, start, count := m.footerGeom(x)
	require.That(t, start == 0 && count == 4, start, count)
	first := box.y + 1 + box.header
	clickAt(t, m, m.lay.mainX+box.x+3, first+2)
	require.That(t, x.footer.cursor == 1 && x.footer.pinned && x.draftRoute == "", "clicking a backend heading must not move or apply the cursor")
	clickAt(t, m, m.lay.mainX+box.x+3, first+3)
	require.That(t, x.draftRoute == "B" && x.editor.Value() == "keep", "mouse did not stage exact second route")
	noQueuedRequest(t, d)
}

func TestTUILogicalIDsWithoutNegotiation(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	d.on(proto.MethodSessionsLive, fixedReply(proto.SessionsLive{}, nil))
	d.on(proto.MethodSessionOpen, func(f proto.Frame) (any, *proto.Error) {
		v, _ := decode[proto.SessionOpenParams](f.Params)
		require.That(t, v.LogicalID != "" && v.File == "", "must reopen by logical ID")
		return proto.SessionOpened{Session: proto.SessionInfo{Session: "h:" + v.LogicalID, LogicalID: v.LogicalID, Cwd: "/project"}}, nil
	})
	d.on(proto.MethodSessionSubscribe, func(f proto.Frame) (any, *proto.Error) {
		v, _ := decode[proto.SessionRef](f.Params)
		return proto.Snapshot{Revision: 1, Meta: proto.SessionMeta{SessionInfo: proto.SessionInfo{Session: v.Session, LogicalID: strings.TrimPrefix(v.Session, "h:"), Cwd: "/project", Phase: proto.PhaseCold}}}, nil
	})
	drain(t, m, m.Init())
	startup := queued(d)
	require.That(t, len(startup) > 0, "no startup reads")
	for _, f := range startup {
		checkStartupRead(t, f.Method)
	}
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
func TestTUIDraftObserverReadOnly(t *testing.T) {
	t.Parallel()
	m, d, x := routedFixture(t)
	x.session, x.logicalID, x.ready = "h", "L", true
	x.snapshot.Meta.SessionInfo = proto.SessionInfo{Session: "h", LogicalID: "L", ReadOnly: true, Phase: proto.PhaseLive}
	x.editor.SetValue("keep")
	press(t, m, key(tea.KeyEnter))
	require.That(t, x.editor.Value() == "keep" && m.toast.text == "只读，不能发送 · 草稿已保留", m.toast)
	drain(t, m, m.openFooter(x))
	require.That(t, m.toast.text == "只读，不能切换模型" && !x.footer.pinned, m.toast)
	noQueuedRequest(t, d)
}

func TestColdRouteChoiceDoesNotBypassReadOnly(t *testing.T) {
	t.Parallel()
	m, d, x := routedFixture(t)
	x.session, x.logicalID, x.ready = "h", "L", true
	x.snapshot.Meta.SessionInfo = proto.SessionInfo{Session: "h", LogicalID: "L", Source: "cx", Phase: proto.PhaseCold, Availability: "available"}
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: routeRowsFixture()}
	drain(t, m, m.chooseRoute(x, "A", "high"))
	require.That(t, x.nextRouteID == "A" && !m.footerBlocked(x), "cannot select initial owner route")
	x.snapshot.Meta.ReadOnly = true
	x.editor.SetValue("keep")
	drain(t, m, m.send(false))
	noQueuedRequest(t, d)
	require.That(t, m.footerBlocked(x) && x.editor.Value() == "keep", "local choice bypassed read-only")
}

func TestTUIRouteEpochAndFrozenQueue(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	x := m.cur
	x.ready = true
	x.session = "h"
	x.logicalID = "ID"
	x.epoch = 1
	x.commands = []proto.Command{{Name: "old"}}
	x.commandsLoaded = true
	piSecond := proto.ModelRoute{RouteID: "B2", BackendID: "pi", BackendName: "main", Provider: "p", Model: "second", Available: true, Thinking: []string{"high"}}
	x.snapshot.Meta.SessionInfo = proto.SessionInfo{Session: "h", LogicalID: "ID", BindingEpoch: 2, ActiveRoute: "B", Source: "pi", File: "/pi/file"}
	x.nextRouteID = "B2"
	x.snapshot.Meta.PendingOperations = []proto.OperationStatus{{OperationID: "queued", LogicalID: "ID", State: "queued", RouteID: "B", Thinking: "high"}}
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: append(routeRowsFixture(), piSecond)}
	m.snapshotChanged(x, true)
	require.That(t, x.epoch == 2 && !x.commandsLoaded && len(x.commands) == 0, "cache survived epoch change")
	m.receive(client.Message{Frame: proto.Frame{Result: raw(proto.CommandsResult{Commands: []proto.Command{{Name: "late"}}})}, Tag: request{method: proto.MethodSessionCommands, tab: x.id, session: x.session, epoch: 1}})
	require.That(t, len(x.commands) == 0, "accepted late commands")
	x.editor.SetValue("safe")
	m.receive(client.Message{Frame: proto.Frame{Event: proto.EventSessionEditor, Data: raw(proto.EditorText{Session: "h", Text: "old writer"})}})
	require.That(t, x.editor.Value() == "safe", "unscoped editor replaced draft")
	lines := strings.Join(append(m.queueLines(x, 80), m.extraLines(x, 80)...), "\n")
	for _, s := range []string{"shared", "second", "high", "pi"} {
		require.That(t, strings.Contains(lines, s), lines)
	}
	press(t, m, key(tea.KeyUp, tea.ModAlt))
	var ref proto.OperationRef
	expect(t, d, proto.MethodSessionCancelPending, &ref)
	require.That(t, ref.Session == "h" && ref.OperationID == "queued", ref)
}

func TestDraftPartialCatalogFallback(t *testing.T) {
	t.Parallel()
	m, d, x := routedFixture(t)
	rows := routeRowsFixture()
	rows[0].Speeds = []string{"normal", "fast"}
	pv := &proto.ModelsPreviewResult{Routes: rows}
	m.previews[x.cwd] = pv
	m.cycleRoute(x, 1)
	require.That(t, x.draftRoute == "B", "cycle did not pick B")

	draft := &tab{cwd: x.cwd}
	pv.Routes = rows[:1]
	r, _ := m.nextRoute(draft)
	require.That(t, r.RouteID == "A" && draft.draftRoute == "", "partial catalog did not suggest A")
	m.routeLevel(draft, "low")
	m.setNativeSpeed(draft, "fast")
	pv.Routes = rows
	r, _ = m.nextRoute(draft)
	require.That(t, r.RouteID == "A" && draft.draftThinking == "low" && m.preferredSpeed(r) == "fast", "lost staged settings")
	m.lastRoute = nil // reload after changing settings on the fallback
	r, _ = m.nextRoute(&tab{cwd: x.cwd})
	require.That(t, r.RouteID == "B", "settings or fallback replaced the last model pick")
	x.setDraft("keep me")
	pv.Routes = rows[:1]
	drain(t, m, m.send(false))
	noQueuedRequest(t, d)
	require.That(t, x.draftRoute == "B" && x.editor.Value() == "keep me", "missing pinned route rerouted the draft")
}

func TestDraftReleasedAfterDefinitiveCreationResult(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"not_written", "discarded_empty", "create_unknown"} {
		x := &tab{id: 1, creationID: "op"}
		m := &Model{daemonScope: daemonScope{tabs: []*tab{x}}}
		result, _ := json.Marshal(proto.OperationStatus{OperationID: "op", LogicalID: "L", State: state, Seq: 8})
		cmd, err := m.response(client.Message{Tag: request{method: proto.MethodOperationsGet, op: "op", tab: 1}, Frame: proto.Frame{Result: result}})
		require.Thatf(t, err == nil && cmd == nil && x.draftOnly() == (state != "create_unknown"), "state=%s creationID=%q err=%v", state, x.creationID, err)
	}
}

func TestUnconfirmedCreationChecksReceiptOnce(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"not_written", "discarded_empty", "create_unknown", "creating", "bound", "acknowledged", "lookup_failed"} {
		t.Run(state, func(t *testing.T) {
			m, d := modelFixture(t)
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
				case proto.MethodSessionSubmit, proto.MethodOperationsAcknowledge:
					t.Fatalf("automatic %s", f.Method)
				case proto.MethodSessionOpen:
					var open proto.SessionOpenParams
					require.NoError(t, json.Unmarshal(f.Params, &open))
					require.That(t, state == "bound" && open.LogicalID == "L" && open.File == "", "unexpected session.open", state, open)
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
				require.That(t, x.creationID == "" && x.logicalID == "L" && x.session == "h" && x.ready && strings.Contains(toast, "会话已创建"), x.creationID, x.logicalID, x.session, x.ready, toast)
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

func TestModelGroupSwitchReturnsFocusToList(t *testing.T) {
	t.Parallel()
	m, d, x := routedFixture(t)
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
	t.Parallel()
	m, d, x := routedFixture(t)
	x.draftRoute = "B"
	openRoutedPreview(t, m, d, routeRowsFixture())
	require.That(t, x.footer.backend == "" && x.footer.cursor == 3, "expected All focused on B")
	start, staged := x.footer.backend, x.draftThinking
	groups := []string{start}
	for range 3 {
		m.key(key(tea.KeyRight))
		groups = append(groups, x.footer.backend)
	}
	require.That(t, groups[3] == start && groups[1] != start && groups[2] != groups[1], groups)
	m.key(key(tea.KeyLeft))
	require.That(t, x.footer.backend == groups[2], "← did not cycle back", x.footer.backend)
	require.That(t, x.draftRoute == "B" && x.draftThinking == staged && x.footer.focus == 0, "switching groups changed the selection")
	// On Thinking, ←/→ adjust the row and keep the group.
	m.filterBackend(x, "cx")
	m.key(key(tea.KeyDown))
	m.key(key(tea.KeyDown))
	require.That(t, x.footer.focus == 1, x.footer.focus)
	m.key(key(tea.KeyRight))
	require.That(t, x.footer.backend == "cx" && x.footer.focus == 1, "→ on Thinking switched the group")
	noQueuedRequest(t, d)
}

// A focused setting row only gains a background: same text and columns.
func TestSettingFocusOnlyBackground(t *testing.T) {
	t.Parallel()
	m, d, x := routedFixture(t)
	x.draftRoute = "A"
	rows := routeRowsFixture()
	rows[0].Speeds = []string{"normal", "fast"}
	openRoutedPreview(t, m, d, rows)
	m.key(key(tea.KeyTab))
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
	t.Parallel()
	m, d, x := routedFixture(t)
	native := proto.ModelRoute{RouteID: "c", BackendID: "cx", Provider: "codex", Model: "gpt-x", Available: true, Thinking: []string{"low", "high"}, Speeds: []string{"normal", "fast"}}
	x.draftRoute = "c"
	openRoutedPreview(t, m, d, []proto.ModelRoute{native})
	thinking := x.draftThinking
	m.key(key(tea.KeyDown))
	m.key(key(tea.KeyDown))
	require.That(t, x.footer.focus == 2, x.footer.focus)
	mustContain(t, m, "Fastmode")
	m.key(key(tea.KeyRight))
	row, ok := m.fastRow(x)
	require.That(t, ok && row.value == "normal", row)
	m.key(key(tea.KeyLeft))
	row, _ = m.fastRow(x)
	require.That(t, row.value == "auto" && x.draftThinking == thinking && x.draftRoute == "c", "Fastmode keys changed more than the speed")
	noQueuedRequest(t, d)
}

func thinkingFixture(t *testing.T) (*Model, *fakeDaemon, *tab) {
	t.Helper()
	m, d, x := boundFixture(t)
	x.snapshot.Meta.Source, x.snapshot.Meta.ActiveRoute, x.snapshot.Meta.ActiveThinking = "pi", "A", "high"
	x.snapshot.Meta.Phase = proto.PhaseLive
	r := proto.ModelRoute{RouteID: "A", BackendID: "pi", Model: "astra", Available: true, Images: true, Thinking: []string{"low", "high", "xhigh"}}
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: []proto.ModelRoute{r}}
	r.Thinking = []string{"low", "high"}
	d.on(proto.MethodSessionModels, fixedReply(proto.ModelsResult{Routes: []proto.ModelRoute{r}}, nil))
	return m, d, x
}

func TestLiveThinkingReplacesProjectLevels(t *testing.T) {
	t.Parallel()
	m, d, x := thinkingFixture(t)
	x.snapshot.Meta.Phase = proto.PhaseCold
	drain(t, m, m.activate(x))
	noQueuedRequest(t, d)
	meta := x.meta()
	meta.Phase = proto.PhaseLive
	cmd := event(m, proto.EventSessionPatch, proto.Patch{Session: x.session, Revision: 1, Meta: &meta})
	press(t, m, key(tea.KeyTab, tea.ModShift))
	require.That(t, x.nextThinking == "", "used preview while live levels were loading")
	drain(t, m, cmd)
	expect(t, d, proto.MethodSessionModels, nil)
	press(t, m, key(tea.KeyTab, tea.ModShift))
	require.That(t, x.nextThinking == "low", "Shift+Tab used stale levels", x.nextThinking)
	drain(t, m, event(m, proto.EventSessionPatch, proto.Patch{Session: x.session, Revision: 2, Meta: &meta}))
	noQueuedRequest(t, d)
}

func TestThinkingDraftRevalidatedAtCreation(t *testing.T) {
	t.Parallel()
	m, d, x := routedFixture(t)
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
	_, level = m.nextRoute(x)
	require.That(t, level == "xhigh", "lost selection during reload")
	r.Thinking = nil // known route offering no selectable levels
	pv.Routes = []proto.ModelRoute{r}
	x.editor.SetValue("first")
	drain(t, m, m.send(false))
	noQueuedRequest(t, d)
	require.That(t, x.editor.Value() == "first" && x.draftThinking == "xhigh", "silently substituted withdrawn draft effort")
}

func TestThinkingRevalidatedBeforeBusySend(t *testing.T) {
	t.Parallel()
	m, d, x := thinkingFixture(t)
	x.snapshot.Meta.Busy, x.snapshot.Meta.Thinking, x.snapshot.Meta.ActiveThinking = true, "xhigh", "xhigh"
	x.snapshot.Meta.Intents = []string{"next", "steer"}
	x.nextRouteID, x.nextThinking = "A", "xhigh"
	m.previews[x.cwd].Routes[0].Thinking = []string{"medium"}
	_, level := m.nextRoute(x)
	require.That(t, level == "xhigh", "preview overrode a live selection")
	drain(t, m, m.fetchFooterModels(x))
	expect(t, d, proto.MethodSessionModels, nil)
	d.on(proto.MethodSessionSubmit, replyToSubmit("queued", ""))
	x.editor.SetValue("next")
	drain(t, m, m.send(false))
	var p proto.SubmitParams
	expect(t, d, proto.MethodSessionSubmit, &p)
	require.That(t, p.Intent == "next" && p.RouteID == "A", p)
	require.That(t, p.Thinking == "high", p)
	require.That(t, x.snapshot.Meta.ActiveThinking == "xhigh", "changed shared snapshot")
}

func TestLiveThinkingDropsOldModelLookup(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
	for _, mode := range []string{"refusal", "receipt"} {
		t.Run(mode, func(t *testing.T) {
			m, d, x := thinkingFixture(t)
			x.footer.modelsFor, x.footer.models.Routes = x.session, m.previews[x.cwd].Routes
			press(t, m, key(tea.KeyTab, tea.ModShift))
			require.That(t, x.nextThinking == "xhigh", "expected the stale choice")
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
			require.That(t, x.nextRouteID == "A" && x.nextThinking == "xhigh" && !slices.Contains(m.thinkingLevels(x), "xhigh"), "changed choice or kept stale levels")
			row := m.settingRow(x, false)
			require.That(t, row.index >= 0 && row.values[row.index] == "high", row)
			noQueuedRequest(t, d)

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
	t.Parallel()
	setup := func(t *testing.T, state string) (*Model, *fakeDaemon, *tab) {
		m, d, x := boundWithModels(t)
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
		drain(t, m, m.send(true))
		var p proto.SubmitParams
		expect(t, d, proto.MethodSessionSubmit, &p)
		require.That(t, p.Intent == "steer" && x.echo == nil, "steer extended the echo")
	})
}

// fixedReply answers every request with the same result or error.
func fixedReply(v any, e *proto.Error) handler {
	return func(proto.Frame) (any, *proto.Error) { return v, e }
}
