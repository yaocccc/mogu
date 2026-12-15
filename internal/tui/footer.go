package tui

import (
	"cmp"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/render"
	frames "github.com/yaocccc/mogu/internal/tui/render/frame"
	"github.com/yaocccc/mogu/internal/tui/toolviews/cards"
	"github.com/yaocccc/mogu/internal/view"
)

// The model panel follows pi-goui's footer_hover.go and footer_settings.go:
// one panel pinned above the footer's model(thinking) target, with the model
// list grouped by provider, a Thinking row and, for openai-codex models, a
// Fastmode row. Each row opens an upward dropdown on click; the wheel steps
// it. Drafts and sessions without a running Pi read models.preview and only
// stage choices (drafts.go); nothing here starts Pi.

const actFooter = "footer"

// footerPanel is a tab's panel state; only the focused tab shows it.
type footerPanel struct {
	pinned       bool
	all          bool // Tab: every available model instead of the enabled scope
	loading      bool // session.models in flight
	refresh      bool // rejected thinking choice; refresh once after handling the receipt
	previewing   bool // models.preview in flight
	setting      bool // a session.setModel/setThinking in flight
	failed       bool // the list could not be loaded; reopening retries
	version      uint64
	models       proto.ModelsResult
	modelsFor    string // handle the loaded list belongs to
	offset       int
	cursor       int
	backend      string // filter, not a staged selection
	backendReady bool
	menu         int // open dropdown: 0 none, 1 thinking, 2 Fastmode
	focus        int // keyboard row: 0 the model list, 1 thinking, 2 Fastmode
	// Live thinking levels belong to one session and model.
	levels        []string
	levelsFor     string
	levelsVersion uint64 // a request in flight; 0 none
}

// footerOption is a model row; headings name a provider and cannot be chosen.
type footerOption struct {
	route              string
	label              string
	detail             string
	selected, disabled bool
	model              view.ModelInfo
	heading            bool
}

// Rows around the model list: both borders, a blank row and the thinking
// row; the Fastmode row adds one.
const footerOverhead, footerExtraRows, footerMaxModels = 4, 1, 8
const footerInset = 3 // border, one cell of padding and the frame's text margin

func footerFixedRows(header int) int {
	return footerOverhead + header + min(1, header) // one shortcut hint with backend tabs
}

type footerRect struct{ x, y, w, h int }

func (r footerRect) contains(x, y int) bool {
	return r.w > 0 && x >= r.x && x < r.x+r.w && y >= r.y && y < r.y+r.h
}

// footerBlocked mirrors pi-goui's footerPopupKind conditions.
func (m *Model) footerBlocked(t *tab) bool {
	return t != m.cur || m.top() != nil || m.form != nil || m.picker != nil || m.sideFocus || (t.meta().ReadOnly && !m.canSelectUnbound(t)) || m.lay.fullSide
}

// footerVisible reports whether the focused tab's panel is on screen.
func (m *Model) footerVisible(t *tab) bool {
	return t.footer.pinned && !m.footerBlocked(t) && m.lay.model.w > 0
}

func (m *Model) dismissFooter(t *tab) {
	m.rememberInitialGroup(t)
	t.footer.pinned, t.footer.menu = false, 0
}

// openFooter pins the panel (the footer model target, the model key and
// /model). Reopening retries a failed list and re-reads the preview.
func (m *Model) openFooter(t *tab) tea.Cmd {
	if t.meta().ReadOnly && !m.canSelectUnbound(t) {
		if t.meta().Owner == "" {
			return m.warn(m.tr("Read-only; the model cannot be changed", "只读，不能切换模型"))
		}
		return m.warn(m.tr("Read-only ("+line(t.meta().Owner)+"); the model cannot be changed", "只读（"+line(t.meta().Owner)+"），不能切换模型"))
	}
	f := &t.footer
	refresh := m.routes && !f.pinned
	if !f.pinned {
		f.failed, f.all, f.menu, f.focus = false, false, 0, 0
		f.backend, f.backendReady = "", false
	}
	f.pinned = true
	m.sideFocus = false
	m.focusFooterModel(t)
	return m.loadFooter(refresh)
}

// Live thinking levels belong to the active model, not the project preview.
// Invalidate in-flight replies too, even when the handle and epoch survive.
func (f *footerPanel) invalidateModels() {
	f.modelsFor, f.loading, f.version, f.failed = "", false, 0, false
	f.menu = 0
}

// ensureFooter also handles a refusal received while the panel was closed.
func (m *Model) ensureFooter() tea.Cmd {
	t := m.cur
	if t.footer.refresh && m.conn != nil {
		t.footer.refresh = false
		if t.offline() {
			if !t.footer.previewing {
				return m.fetchFooterPreview(t)
			}
		} else if t.meta().Phase == proto.PhaseLive && !t.footer.loading {
			return m.fetchFooterModels(t)
		}
	}
	return m.loadFooter(false)
}

// Refresh once per explicit open. Ordinary redraws reuse the last reply.
func (m *Model) loadFooter(refresh bool) tea.Cmd {
	t := m.cur
	f := &t.footer
	if !f.pinned || m.conn == nil || f.failed || m.footerBlocked(t) {
		return nil
	}
	if t.offline() {
		if (refresh || m.previewFor(t) == nil) && !f.previewing {
			return m.fetchFooterPreview(t)
		}
		return nil
	}
	var cmds []tea.Cmd
	if (refresh || f.modelsFor != t.session) && !f.loading {
		cmds = append(cmds, m.fetchFooterModels(t))
	}
	if key := levelsKey(t); !m.routes && f.levelsFor != key && f.levelsVersion == 0 {
		m.footerVersion++
		f.levelsVersion = m.footerVersion
		cmds = append(cmds, m.call(request{method: proto.MethodSessionThinkingLevels, session: t.session, tab: t.id, action: actFooter, version: f.levelsVersion, model: key}, proto.SessionRef{Session: t.session}))
	}
	return tea.Batch(cmds...)
}

func (m *Model) fetchFooterPreview(t *tab) tea.Cmd {
	t.footer.previewing, t.footer.failed = true, false
	return m.fetchPreview(t, actFooter, 0)
}

func (m *Model) fetchFooterModels(t *tab) tea.Cmd {
	m.footerVersion++
	f := &t.footer
	f.loading, f.failed, f.version = true, false, m.footerVersion
	r := request{method: proto.MethodSessionModels, session: t.session, tab: t.id, action: actFooter,
		version: f.version, model: t.meta().SelectedRoute}
	return m.call(r, proto.SessionRef{Session: t.session})
}

// Use the session's own project when cold or when a live lookup was
// incomplete. A stale session list would mask the project preview.
func (m *Model) fallbackRoutePreview(t *tab) tea.Cmd {
	id := t.meta().SelectedRoute
	if t != m.cur || !t.ready || t.cwd == "" || id == "" {
		return nil
	}
	if t.footer.modelsFor == t.session {
		if _, ok := routeByID(t.footer.models.Routes, id); ok {
			return nil
		}
		t.footer.modelsFor = ""
	}
	if _, ok := routeByID(m.routeRows(t), id); ok {
		return nil
	}
	return m.fetchFooterPreview(t)
}

func levelsKey(t *tab) string { return t.session + "\x00" + modelKey(t.meta().Model) }

// The closed footer only needs the selected route. An explicitly opened
// picker should show all available choices even when that route is missing.
func (m *Model) footerModelsReady(r request, t *tab, v proto.ModelsResult) tea.Cmd {
	f := &t.footer
	if !f.pinned && r.model != "" {
		if _, ok := routeByID(v.Routes, r.model); !ok {
			return m.fallbackRoutePreview(t)
		}
	}
	f.models, f.modelsFor = v, r.session
	if f.pinned {
		m.focusFooterModel(t)
	}
	return nil
}

// footerLevelsReady keeps levels only for the session and model asked about;
// the model may have changed meanwhile (pi-goui receiveLevels).
func (m *Model) footerLevelsReady(r request, t *tab, levels []string) {
	if t == nil || t.footer.levelsVersion != r.version {
		return
	}
	f := &t.footer
	f.levelsVersion = 0
	if levelsKey(t) != r.model {
		return
	}
	f.levelsFor, f.levels = r.model, nil
	for _, l := range levels {
		if strings.TrimSpace(l) != "" {
			f.levels = append(f.levels, l)
		}
	}
}

// Clear a panel request's in-flight flag after a failure or rebind. A nil
// error marks a stale reply; it cannot replace data on the new binding.
func (m *Model) finishFooter(r request, t *tab, e *proto.Error) {
	if t == nil {
		return
	}
	f := &t.footer
	switch r.method {
	case proto.MethodModelsPreview:
		if e != nil {
			f.previewing, f.failed = false, true
		}
		return
	case proto.MethodSessionModels:
		if f.version == r.version {
			f.loading = false
			f.failed = f.failed || e != nil
		}
		return
	case proto.MethodSessionThinkingLevels:
		if f.levelsVersion == r.version {
			f.levelsVersion = 0
			if e != nil {
				f.levelsFor, f.levels = r.model, nil
			}
		}
		return
	case proto.MethodSessionSetModel, proto.MethodSessionSetThinking:
		f.setting = false
	}
	if e != nil {
		m.fail(r.method + m.tr(" failed (", " 失败（") + e.Code + m.tr("): ", "）：") + e.Message)
	}
}

// footerModels is the list the panel shows: the enabled scope by default,
// every available model after Tab.
func (m *Model) footerModels(t *tab) (models []view.ModelInfo, ready bool) {
	f := &t.footer
	if t.offline() {
		pv := m.previewFor(t)
		if pv == nil {
			return nil, false
		}
		return previewModels(pv, f.all), true
	}
	if f.modelsFor != t.session {
		return nil, false
	}
	return render.Variant(!f.all && len(f.models.Scoped) > 0, f.models.Scoped, f.models.Models), true
}

// footerOptions groups models by provider (pi-goui footerModelOptions).
func footerOptions(models []view.ModelInfo) ([]footerOption, int) {
	models = slices.Clone(models)
	slices.SortStableFunc(models, func(a, b view.ModelInfo) int { return cmp.Compare(a.Provider, b.Provider) })
	var out []footerOption
	width := 0
	for i, x := range models {
		if i == 0 || x.Provider != models[i-1].Provider {
			out = append(out, footerOption{label: x.Provider, heading: true})
			width = max(width, ansi.StringWidth(line(x.Provider))+6)
		}
		out = append(out, footerOption{label: x.ID, model: x})
		width = max(width, ansi.StringWidth(line(x.ID))+8)
	}
	return out, width
}

func (m *Model) footerOptionsFor(t *tab) ([]footerOption, int, bool) {
	if m.routes {
		return m.routeOptions(t)
	}
	models, ready := m.footerModels(t)
	opts, width := footerOptions(models)
	return opts, width, ready
}

// focusFooterModel puts the cursor on the session's model.
func (m *Model) focusFooterModel(t *tab) {
	m.focusFooterRoute(t, "")
}

func (m *Model) focusFooterRoute(t *tab, cursorRoute string) {
	f := &t.footer
	if m.routes && f.backend != "" && !slices.ContainsFunc(m.routeRows(t), func(r proto.ModelRoute) bool { return r.BackendID == f.backend }) {
		f.backend, f.backendReady = "", false
	}
	if m.routes && !f.backendReady {
		if rows := m.routeRows(t); len(rows) > 0 {
			f.backend, f.backendReady = m.initialGroup(t, rows), true
		}
	}
	f.offset, f.cursor = 0, 0
	shown, _ := m.shownSettings(t)
	opts, _, _ := m.footerOptionsFor(t)
	if cursorRoute != "" && !slices.ContainsFunc(opts, func(o footerOption) bool { return o.route == cursorRoute }) {
		cursorRoute = ""
	}
	if m.routes && len(opts) > 0 && opts[0].heading {
		f.cursor = 1
	}
	for i, o := range opts {
		focus := o.selected
		if !m.routes {
			focus = modelKey(o.model) == modelKey(shown)
		} else if cursorRoute != "" {
			focus = o.route == cursorRoute
		}
		if !o.heading && focus {
			_, _, count := m.footerGeom(t)
			f.cursor = i
			f.offset = max(0, i-max(1, count)+1)
			return
		}
	}
}

// The frame and all its hit tests use the very same option list. Keep the
// row counts with the box so looking up settings doesn't sort the catalog again.
type modelPanel struct {
	footerRect
	options                        []footerOption
	ready                          bool
	header, settings, firstSetting int
}

// footerGeom returns the panel in main-pane coordinates and the visible window.
func (m *Model) footerGeom(t *tab) (modelPanel, int, int) {
	anchor := m.lay.model
	if anchor.w == 0 {
		return modelPanel{}, 0, 0
	}
	opts, optWidth, ready := m.footerOptionsFor(t)
	header := m.filterChrome(t)
	width := min(40, max(30, optWidth))
	if m.routes {
		width = min(38, max(30, optWidth+8))
		if header > 0 {
			width = 38 // 40 with padding, stable across backend switches
		}
	}
	width = min(width+2, m.lay.mainW)
	overhead, settings := footerFixedRows(header), 1
	if _, ok := m.fastRow(t); ok && anchor.y > overhead+footerExtraRows {
		overhead += footerExtraRows // omit this row on short terminals
		settings++
	}
	count := min(footerMaxModels, anchor.y-overhead, max(1, len(opts)))
	if width < 12 || count < 1 {
		return modelPanel{}, 0, 0
	}
	start := min(t.footer.offset, max(0, len(opts)-count))
	if m.routes && count == 1 && start+1 < len(opts) && opts[start].heading {
		start++ // never leave a one-row viewport on a heading
	}
	height := count + overhead
	box := modelPanel{
		footerRect: footerRect{x: min(anchor.x, max(0, m.lay.mainW-width)), y: anchor.y - height, w: width, h: height},
		options:    opts, ready: ready, header: header, settings: settings, firstSetting: header + count + 2,
	}
	return box, start, count
}

func (b modelPanel) setting(i int) hitRect {
	if i >= b.settings {
		return hitRect{}
	}
	return hitRect{x: b.x + footerInset, y: b.y + b.firstSetting + i, w: b.w - 2*footerInset}
}

// visibleModel resolves the cursor within the visible rows.
func visibleModel(opts []footerOption, cursor, start, count int) int {
	end := min(len(opts), start+count)
	if cursor >= start && cursor < end && !opts[cursor].heading {
		return cursor
	}
	for i := start; i < end; i++ {
		if !opts[i].heading {
			return i
		}
	}
	return -1
}

// ---- settings rows ----

// settingRow is the Thinking or Fastmode row: a name, the value and, when a
// click or the wheel can change it, a dropdown arrow.
type settingRow struct {
	name     string
	values   []string
	labels   []string
	index    int
	editable bool
}

func (r settingRow) enabled() bool {
	// With no current selection, even a single offered level is actionable.
	return r.editable && (len(r.values) >= 2 || r.index < 0 && len(r.values) == 1)
}

// thinkingLevels lists the levels for the shown model: the live session's
// from Pi, otherwise from the preview. Displayed values aren't capabilities.
func (m *Model) thinkingLevels(t *tab) []string {
	if m.routes {
		if t.meta().Phase == proto.PhaseLive && t.footer.modelsFor != t.session {
			return nil
		}
		r, _ := m.selectedRoute(t)
		return r.Thinking
	}
	if !t.offline() {
		if t.footer.levelsFor != levelsKey(t) {
			return nil
		}
		return t.footer.levels
	}
	pv := m.previewFor(t)
	if pv == nil {
		return nil
	}
	model, _ := m.shownSettings(t)
	var levels []string
	key := modelKey(model)
	for _, list := range [][]proto.ModelPreview{pv.Models, pv.Available} {
		for _, x := range list {
			if modelKey(x.ModelInfo) == key {
				levels = append(levels, x.Levels...)
			}
		}
	}
	return sortLevels(levels)
}

func (m *Model) settingRow(t *tab, fast bool) settingRow {
	busy := t.footer.setting || t.footer.loading
	if fast {
		r, ok := m.fastRow(t)
		if !ok {
			return settingRow{name: "Fastmode", index: -1}
		}
		index := slices.Index(r.levels, r.value)
		row := settingRow{name: "Fastmode", values: r.levels, index: index, editable: r.editable && !busy && index >= 0}
		for _, l := range r.levels {
			if r.native && l == "auto" {
				row.labels = append(row.labels, m.tr("auto · inherit", "auto · 跟随会话"))
			} else if r.native {
				row.labels = append(row.labels, l)
			} else {
				row.labels = append(row.labels, cards.CodexModeLabel(l))
			}
		}
		return row
	}
	_, current := m.shownSettings(t)
	levels := m.thinkingLevels(t)
	current = m.displayThinking(t, current)
	index := slices.Index(levels, current)
	return settingRow{name: "Thinking", values: levels, labels: levels, index: index, editable: !busy && (m.routes || t.offline() || index >= 0)}
}

// Display a daemon-reported effective level without turning an implicit
// default into a staged choice. A legacy preview cannot distinguish two
// backend instances, so never borrow its level in a mixed catalog.
func (m *Model) displayThinking(t *tab, level string) string {
	if level != "" || !m.routes {
		return level
	}
	r, _ := m.selectedRoute(t)
	if r.RouteID == "" {
		return ""
	}
	if t.session != "" {
		meta := t.meta()
		if r.RouteID != meta.ActiveRoute {
			return ""
		}
		// A session may report an effective level but no selectable ones.
		// Keep the active hint distinct from an explicit local choice.
		if r.Thinking == nil && t.localRoute == "" {
			return line(cmp.Or(meta.Thinking, meta.SelectedThinking))
		}
		if meta.SelectedThinking == "" || slices.Contains(r.Thinking, meta.Thinking) {
			return line(meta.Thinking)
		}
		return ""
	}
	pv := m.previewFor(t)
	if pv != nil && pv.Current.Provider == r.Provider && pv.Current.ID == r.Model && slices.Contains(r.Thinking, pv.Thinking) && !slices.ContainsFunc(pv.Routes, func(other proto.ModelRoute) bool { return other.BackendID != r.BackendID }) {
		return line(pv.Thinking)
	}
	return ""
}

// settingRect is the row's text area inside the panel.
func (m *Model) settingRect(t *tab, fast bool) hitRect {
	box, _, _ := m.footerGeom(t)
	return box.setting(render.Variant(fast, 1, 0))
}

func (m *Model) settingLine(t *tab, inner int, fast bool) string {
	th := m.opts.Theme
	r := m.settingRow(t, fast)
	value := "—"
	if r.index >= 0 && r.index < len(r.labels) {
		value = line(r.labels[r.index])
	}
	arrow := ""
	if r.enabled() {
		if m.routes {
			value = "‹ " + value + " ›"
		} else {
			arrow = " ▾"
		}
	}
	name := ansi.Truncate(r.name, max(0, inner-ansi.StringWidth(arrow)), "…")
	value = ansi.Truncate(value, max(0, inner-ansi.StringWidth(name)-ansi.StringWidth(arrow)-1), "…")
	gap := max(0, inner-ansi.StringWidth(name)-ansi.StringWidth(value)-ansi.StringWidth(arrow))
	return paint(name, th.Muted) + strings.Repeat(" ", gap) + paint(value, th.Accent) + paint(arrow, th.Muted)
}

// settingMenu is the open dropdown: upward from its row, right-aligned with
// the row's text; a short terminal shows a window around the current value.
type settingMenu struct {
	footerRect
	start, count int
	fast         bool
	row          settingRow
}

func (m *Model) settingMenu(t *tab) (settingMenu, bool) {
	if t.footer.menu == 0 || !m.footerVisible(t) {
		return settingMenu{}, false
	}
	fast := t.footer.menu == 2
	rect, r := m.settingRect(t, fast), m.settingRow(t, fast)
	count := min(len(r.values), rect.y-2)
	if rect.w == 0 || count < 1 || !r.enabled() {
		return settingMenu{}, false
	}
	width := 0
	for _, l := range r.labels {
		width = max(width, ansi.StringWidth(line(l)))
	}
	width = min(width+6, rect.w)
	return settingMenu{
		footerRect: footerRect{x: max(0, rect.x+rect.w-width), y: rect.y - count - 2, w: width, h: count + 2},
		start:      min(max(0, r.index-count+1), len(r.values)-count), count: count, fast: fast, row: r,
	}, true
}

// ---- input ----

// footerKey handles keys while the panel is shown; false lets them through
// to the editor (pi-goui keys.go).
func (m *Model) footerKey(t *tab, match func(string) bool, chord string, esc bool) (tea.Cmd, bool) {
	if !m.footerVisible(t) {
		return nil, false
	}
	switch step := selectionStep(match); {
	case esc:
		if t.footer.menu != 0 {
			t.footer.menu = 0
		} else {
			m.dismissFooter(t)
		}
		return nil, true
	case (chord == "tab" || chord == "shift+tab" || match("tui.input.tab")) && m.filterChrome(t) > 0:
		dir := render.Variant(chord == "shift+tab", -1, 1)
		m.cycleBackend(t, dir)
		return nil, true
	case match("tui.input.tab"):
		return m.toggleFooterScope(t), true
	case t.footer.focus > 0 && (match("tui.editor.cursorLeft") || match("tui.editor.cursorWordLeft")):
		return m.stepSetting(t, -1, m.footerFocus(t) == 2), true
	case t.footer.focus > 0 && (match("tui.editor.cursorRight") || match("tui.editor.cursorWordRight")):
		return m.stepSetting(t, 1, m.footerFocus(t) == 2), true
	case match("tui.editor.cursorWordLeft") && m.hasFastRow(t):
		return m.stepSetting(t, -1, true), true
	case match("tui.editor.cursorWordRight") && m.hasFastRow(t):
		return m.stepSetting(t, 1, true), true
	case match("tui.editor.cursorLeft") || match("tui.editor.cursorRight"):
		// On the model list ←/→ switch the group like shift+tab / tab.
		if !m.routes {
			return m.toggleFooterScope(t), true
		}
		m.cycleBackend(t, render.Variant(match("tui.editor.cursorLeft"), -1, 1))
		return nil, true
	case step != 0:
		return m.footerMove(t, step), true
	case chord == "space":
		// Choose without closing, so thinking and Fastmode can follow.
		if t.footer.focus == 0 {
			return m.footerPick(t, false), true
		}
		return nil, true
	case match("tui.select.confirm") || match("tui.input.submit"):
		if t.footer.focus > 0 {
			m.dismissFooter(t) // settings apply as they change
			return nil, true
		}
		return m.footerMove(t, 0), true
	}
	return nil, false
}

func (m *Model) hasFastRow(t *tab) bool { _, ok := m.fastRow(t); return ok }

// footerFocus is the focused row, limited to the settings rows on screen
// (Fastmode can disappear with the model or on a short terminal).
func (m *Model) footerFocus(t *tab) int {
	if t.footer.focus == 0 {
		return 0
	}
	box, _, _ := m.footerGeom(t)
	return min(t.footer.focus, box.settings)
}

// toggleFooterScope switches between the enabled scope and every model.
func (m *Model) toggleFooterScope(t *tab) tea.Cmd {
	f := &t.footer
	if f.setting {
		return nil
	}
	f.all, f.focus = !f.all, 0
	m.focusFooterModel(t)
	return nil
}

// footerMove moves the cursor (direction ±1) or applies it and closes the
// panel (0). Below the last model the cursor continues onto the settings
// rows. A choice that cannot be applied right now keeps the panel open.
func (m *Model) footerMove(t *tab, direction int) tea.Cmd {
	f := &t.footer
	if direction == 0 {
		return m.footerPick(t, true)
	}
	if f.loading || f.setting {
		return nil
	}
	box, start, count := m.footerGeom(t)
	if focus := min(f.focus, box.settings); focus > 0 {
		f.focus, f.menu = max(0, min(focus+direction, box.settings)), 0
		return nil
	}
	opts := box.options
	i := visibleModel(opts, f.cursor, start, count)
	if i < 0 {
		i = len(opts)
	}
	for i += direction; ; i += direction {
		if i < 0 {
			return nil
		}
		if i >= len(opts) {
			if direction > 0 && box.settings > 0 {
				f.focus = 1
			}
			return nil
		}
		if opts[i].heading {
			continue
		}
		f.cursor = i
		f.offset = min(max(start, i-count+1), i)
		if count > 1 && i > 0 && opts[i-1].heading && f.offset == i {
			f.offset--
		}
		return nil
	}
}

// footerPick applies the model under the cursor, closing the panel for Enter.
func (m *Model) footerPick(t *tab, close bool) tea.Cmd {
	f := &t.footer
	if f.loading || f.setting {
		return nil
	}
	box, start, count := m.footerGeom(t)
	opts := box.options
	i := visibleModel(opts, f.cursor, start, count)
	if i < 0 || t.sending || t.creating || opts[i].disabled {
		return nil
	}
	m.rememberInitialGroup(t)
	cmd := m.applyModel(t, opts[i])
	if close {
		m.dismissFooter(t)
	}
	return cmd
}

// applyModel stages the model offline or sets it on the running session.
func (m *Model) applyModel(t *tab, o footerOption) tea.Cmd {
	f := &t.footer
	if o.heading || f.setting || t.sending || t.creating {
		return nil
	}
	if m.routes {
		return m.chooseRoute(t, o.route, "")
	}
	if t.offline() {
		shown, _ := m.shownSettings(t)
		if t.draftRoute != "" || modelKey(o.model) != modelKey(shown) {
			t.draftRoute = ""
			t.staged = staged{model: view.ModelInfo{Provider: o.model.Provider, ID: o.model.ID, Name: o.model.Name}}
		}
		return nil
	}
	if modelKey(o.model) == modelKey(t.meta().Model) {
		return nil
	}
	f.setting = true
	return m.call(request{method: proto.MethodSessionSetModel, session: t.session, tab: t.id, action: actFooter}, proto.SetModelParams{Session: t.session, Provider: o.model.Provider, ID: o.model.ID})
}

// applySetting chooses value index idx of the thinking or Fastmode row.
func (m *Model) applySetting(t *tab, r settingRow, idx int, fast bool) tea.Cmd {
	t.footer.menu = 0
	if idx < 0 || idx >= len(r.values) || idx == r.index || !r.enabled() {
		return nil
	}
	value := r.values[idx]
	if fast {
		if state, ok := m.fastRow(t); ok && state.native {
			return m.setNativeSpeed(t, value)
		}
		return m.setFast(value)
	}
	if m.routes {
		return m.routeLevel(t, value)
	}
	if t.offline() {
		t.staged.thinking = value
		return nil
	}
	t.footer.setting = true
	return m.call(request{method: proto.MethodSessionSetThinking, session: t.session, tab: t.id, action: actFooter}, proto.SetThinkingParams{Session: t.session, Level: value})
}

func (m *Model) stepSetting(t *tab, dir int, fast bool) tea.Cmd {
	r := m.settingRow(t, fast)
	if dir == 0 || !r.enabled() {
		return nil
	}
	return m.applySetting(t, r, r.index+dir, fast)
}

// footerMouse handles clicks (delta 0) and wheel steps in main-pane
// coordinates. An open panel consumes both, even outside its frame.
func (m *Model) footerMouse(t *tab, x, y, delta int) (tea.Cmd, bool) {
	if !m.footerVisible(t) {
		return nil, false
	}
	f := &t.footer
	box, start, count := m.footerGeom(t)
	if menu, open := m.settingMenu(t); open {
		if delta == 0 {
			f.menu = 0
		}
		if menu.contains(x, y) {
			if row := y - menu.y - 1; delta == 0 && row >= 0 && row < menu.count {
				return m.applySetting(t, menu.row, menu.start+row, menu.fast), true
			}
			return nil, true
		}
		// A click on its row closes it; the other row opens instead.
		if delta == 0 && box.setting(render.Variant(menu.fast, 1, 0)).contains(x, y) {
			return nil, true
		}
	}
	if !box.contains(x, y) {
		if delta == 0 {
			// Anywhere else, the footer target included, closes it (pi-goui).
			m.dismissFooter(t)
		}
		return nil, true
	}
	for i := range box.settings {
		if box.setting(i).contains(x, y) {
			if delta != 0 {
				return m.stepSetting(t, delta, i > 0), true
			}
			f.focus = i + 1
			if m.settingRow(t, i > 0).enabled() {
				f.menu = i + 1
			}
			return nil, true
		}
	}
	opts := box.options
	if delta != 0 {
		f.offset = min(max(0, f.offset+delta), max(0, len(opts)-count))
		return nil, true
	}
	if box.header > 0 && y == box.y+1 && !f.setting {
		col := x - box.x - footerInset
		for _, b := range m.backendTabs(t, box.w-2*footerInset) {
			if col >= b.x && col < b.x+b.width {
				m.filterBackend(t, b.id)
				break
			}
		}
		return nil, true
	}
	row := y - box.y - 1 - box.header
	if f.loading || f.setting || row < 0 || row >= count || start+row >= len(opts) || opts[start+row].heading {
		return nil, true
	}
	f.cursor, f.focus = start+row, 0
	if opts[f.cursor].disabled {
		return nil, true
	}
	m.rememberInitialGroup(t)
	return m.applyModel(t, opts[f.cursor]), true
}

// footerPointer is true over the panel and its dropdown.
func (m *Model) footerPointer(t *tab, x, y int) bool {
	if !m.footerVisible(t) {
		return false
	}
	box, _, _ := m.footerGeom(t)
	menu, open := m.settingMenu(t)
	return box.contains(x, y) || (open && menu.contains(x, y))
}

// ---- drawing ----

func (m *Model) overlayFooter(t *tab, rows []string, w int) {
	if !m.footerVisible(t) {
		return
	}
	box, start, count := m.footerGeom(t)
	if box.w == 0 {
		return
	}
	th := m.opts.Theme
	f := &t.footer
	opts, ready, header := box.options, box.ready, box.header
	cursor := visibleModel(opts, f.cursor, start, count)
	focus := m.footerFocus(t)
	if focus > 0 {
		cursor = -1 // the highlight moves to a settings row
	}
	body := make([]string, header+count)
	loading := f.loading || (!ready && !f.failed && (f.previewing || !t.offline()))
	switch {
	case loading:
		body[header] = m.tr("Loading…", "正在加载…")
	case f.setting:
		body[header] = m.tr("Applying selection…", "正在应用…")
	case t.meta().Phase == proto.PhaseStarting:
		body[header] = m.tr("Opening session…", "正在打开会话…")
	case f.failed && m.conn != nil:
		body[header] = m.tr("mogud doctor · load failed", "mogud doctor · 加载失败")
	case len(opts) == 0 && !ready:
		body[header] = m.tr("No model preview", "没有模型预览")
	case len(opts) == 0:
		body[header] = m.emptyModelList(t)
	default:
		for row, o := range opts[start:min(len(opts), start+count)] {
			prefix := "    "
			if o.heading {
				prefix = ""
			} else if start+row == cursor {
				prefix = "  ▎ "
			}
			body[header+row] = prefix + line(o.label)
		}
	}
	inner := box.w - 2*footerInset
	for i, l := range body {
		body[i] = " " + ansi.Truncate(l, inner, "…")
	}
	details := make([]string, box.settings+min(header, 1)) // shortcuts when tabbed
	frame := render.SidebarDetailFrame(body, details, box.w, th)
	px, py := m.side.pointerX-m.lay.mainX, m.side.pointerY
	menu, menuOpen := m.settingMenu(t)
	if header > 0 {
		hover := render.Variant(m.side.pointerKnown && !menuOpen && !f.setting && py == box.y+1, px-box.x-footerInset, -1)
		models := 0
		for _, o := range opts {
			if !o.heading {
				models++
			}
		}
		m.paintBackendTabs(t, frame, box.w, models, hover)
		hint := m.tr("tab/←→ backend · space pick · ", "tab/←→ 后端 · 空格选中 · ") + m.popupConfirmKey() + m.tr(" apply", " 确认")
		footerFrameRow(frame, len(frame)-2, box.w, paint(hint, th.Dim))
	}
	if m.routes {
		divider := paint(strings.Repeat("─", inner), th.Border)
		if header == 2 {
			footerFrameRow(frame, 2, box.w, divider)
		}
		if ready && !loading && !f.failed && !f.setting && len(opts) > 0 &&
			!slices.ContainsFunc(opts, func(o footerOption) bool { return !o.heading && !o.disabled }) {
			divider = paint(m.emptyModelList(t), th.Muted)
		}
		footerFrameRow(frame, 1+header+count, box.w, divider)
	}
	if m.routes && ready && !loading && !f.setting && t.meta().Phase != proto.PhaseStarting && !f.failed {
		m.paintRouteRows(frame, opts, box.w, header, start, count, cursor)
	}
	for i := range box.settings {
		row := box.firstSetting + i
		if focus == i+1 {
			footerFrameRow(frame, row, box.w, render.SidebarHoverRow(m.settingLine(t, inner, i > 0), inner, th))
			continue
		}
		footerFrameRow(frame, row, box.w, m.settingLine(t, inner, i > 0))
		if !menuOpen && m.side.pointerKnown && box.setting(i).contains(px, py) && m.settingRow(t, i > 0).enabled() {
			frame[row] = hoverInner(frame[row], box.w, th)
		}
	}
	hover := py - box.y - 1 - header
	if m.side.pointerKnown && !menuOpen && !f.loading && !f.setting && ready && box.contains(px, py) && hover >= 0 && hover < count && start+hover < len(opts) && !opts[start+hover].heading {
		i := hover + 1 + header
		if !m.routes {
			frame[i] = hoverInner(frame[i], box.w, th)
		} else if start+hover != cursor {
			row := frame[i]
			content := ansi.Cut(row, footerInset, box.w-footerInset)
			footerFrameRow(frame, i, box.w, render.SidebarHoverRow(content, inner, th))
		}
	}
	overlay(rows, frame, box.x, box.y, w)
	if menuOpen {
		overlay(rows, m.settingMenuBox(menu, px, py), menu.x, menu.y, w)
	}
}

// Keep the diagnostic command visible before any description is clipped.
func (m *Model) emptyModelList(t *tab) string {
	if m.routes && m.hasUsableRoutes(t) {
		return m.tr("No models here · change filter", "当前后端无可用模型 · 切换筛选")
	}
	return m.tr("mogud doctor · no models", "mogud doctor · 无可用模型")
}

func (m *Model) settingMenuBox(menu settingMenu, px, py int) []string {
	th := m.opts.Theme
	rows := make([]string, menu.count)
	for i := range rows {
		rows[i] = render.Variant(menu.start+i == menu.row.index, "> ", "  ") + line(menu.row.labels[menu.start+i])
	}
	box := frames.Panel{Kind: "sidebar", Width: menu.w, Height: menu.count + 2, Rounded: true, Ellipsis: "…", Style: func(i int, s string) string {
		return paint(s, render.Variant(menu.start+i == menu.row.index, th.Accent, th.Text))
	}}.Rows(rows, th)
	if hover := py - menu.y; m.side.pointerKnown && menu.contains(px, py) && hover >= 1 && hover <= menu.count {
		box[hover] = hoverInner(box[hover], menu.w, th)
	}
	return box
}

// hoverInner styles a framed row's inside after framing, so the frame's text
// style cannot override it.
func hoverInner(row string, width int, th config.Theme) string {
	return ansi.Cut(row, 0, 1) + render.SidebarHoverText(ansi.Strip(ansi.Cut(row, 1, width-1)), th) + ansi.Cut(row, width-1, width)
}
