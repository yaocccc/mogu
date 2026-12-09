package tui

import (
	"slices"
	"sort"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/render"
	frames "github.com/yaocccc/mogu/internal/tui/render/frame"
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
	pinned     bool
	all        bool // Tab: every available model instead of the enabled scope
	loading    bool // session.models in flight
	previewing bool // models.preview in flight
	setting    bool // a session.setModel/setThinking in flight
	failed     bool // the list could not be loaded; reopening retries
	version    uint64
	models     proto.ModelsResult
	modelsFor  string // handle the loaded list belongs to
	offset     int
	cursor     int
	menu       int // open dropdown: 0 none, 1 thinking, 2 Fastmode
	// Live thinking levels belong to one session and model.
	levels        []string
	levelsFor     string
	levelsVersion uint64 // a request in flight; 0 none
}

// footerOption is a model row; headings name a provider and cannot be chosen.
type footerOption struct {
	label   string
	model   view.ModelInfo
	heading bool
}

// Rows around the model list: both borders, a blank row and the thinking
// row; the Fastmode row adds one.
const footerOverhead, footerExtraRows = 4, 1

type footerRect struct{ x, y, w, h int }

func (r footerRect) contains(x, y int) bool {
	return r.w > 0 && x >= r.x && x < r.x+r.w && y >= r.y && y < r.y+r.h
}

// footerBlocked mirrors pi-goui's footerPopupKind conditions.
func (m *Model) footerBlocked(t *tab) bool {
	return t != m.cur || m.top() != nil || m.form != nil || m.picker != nil || m.sideFocus || t.meta().ReadOnly || m.lay.fullSide
}

// footerVisible reports whether the focused tab's panel is on screen.
func (m *Model) footerVisible(t *tab) bool {
	return t.footer.pinned && !m.footerBlocked(t) && m.lay.model.w > 0
}

func (m *Model) dismissFooter(t *tab) {
	t.footer.pinned, t.footer.menu = false, 0
}

// openFooter pins the panel (the footer model target, the model key, /model
// and /thinking). Reopening retries a failed list and re-reads the preview.
func (m *Model) openFooter(t *tab) tea.Cmd {
	if t.meta().ReadOnly {
		m.warn(m.tr("Read-only: "+line(t.meta().Owner)+" is writing this session; the model cannot be changed", "只读：会话正被 "+line(t.meta().Owner)+" 写入，不能切换模型"))
		return nil
	}
	f := &t.footer
	if !f.pinned {
		f.failed, f.all, f.menu = false, false, 0
	}
	f.pinned = true
	m.sideFocus = false
	m.focusFooterModel(t)
	return m.ensureFooter()
}

// ensureFooter loads whatever the focused tab's open panel still lacks.
func (m *Model) ensureFooter() tea.Cmd {
	t := m.cur
	f := &t.footer
	if !f.pinned || m.conn == nil || f.failed || m.footerBlocked(t) {
		return nil
	}
	if t.offline() {
		if m.previewFor(t) == nil && !f.previewing {
			f.previewing = true
			return m.fetchPreview(t, actFooter, 0)
		}
		return nil
	}
	var cmds []tea.Cmd
	if f.modelsFor != t.session && !f.loading {
		m.footerVersion++
		f.loading, f.version = true, m.footerVersion
		cmds = append(cmds, m.call(request{method: proto.MethodSessionModels, session: t.session, tab: t.id, action: actFooter, version: f.version}, proto.SessionRef{Session: t.session}))
	}
	if key := levelsKey(t); f.levelsFor != key && f.levelsVersion == 0 {
		m.footerVersion++
		f.levelsVersion = m.footerVersion
		cmds = append(cmds, m.call(request{method: proto.MethodSessionThinkingLevels, session: t.session, tab: t.id, action: actFooter, version: f.levelsVersion, model: key}, proto.SessionRef{Session: t.session}))
	}
	return tea.Batch(cmds...)
}

func levelsKey(t *tab) string { return t.session + "\x00" + modelKey(t.meta().Model) }

// footerModelsReady takes a live list for the panel; stale replies are dropped.
func (m *Model) footerModelsReady(r request, t *tab, v proto.ModelsResult) {
	if t == nil || t.footer.version != r.version {
		return
	}
	f := &t.footer
	f.loading, f.models, f.modelsFor = false, v, r.session
	m.focusFooterModel(t)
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

// footerSettle clears a panel request's in-flight flag when its tab has been
// rebound to another handle meanwhile; the reply itself is dropped.
func (m *Model) footerSettle(r request) {
	t := m.byID(r.tab)
	if t == nil {
		return
	}
	f := &t.footer
	switch r.method {
	case proto.MethodSessionModels:
		if f.version == r.version {
			f.loading = false
		}
	case proto.MethodSessionThinkingLevels:
		if f.levelsVersion == r.version {
			f.levelsVersion = 0
		}
	case proto.MethodSessionSetModel, proto.MethodSessionSetThinking:
		f.setting = false
	}
}

// footerFailed ends a failed list or setting request.
func (m *Model) footerFailed(r request, t *tab, e *proto.Error) {
	if t == nil {
		return
	}
	f := &t.footer
	switch r.method {
	case proto.MethodModelsPreview:
		f.previewing, f.failed = false, true
		return
	case proto.MethodSessionModels:
		if f.version == r.version {
			f.loading, f.failed = false, true // the panel says so
		}
		return
	case proto.MethodSessionThinkingLevels:
		if f.levelsVersion == r.version {
			f.levelsVersion, f.levelsFor, f.levels = 0, r.model, nil
		}
		return
	case proto.MethodSessionSetModel, proto.MethodSessionSetThinking:
		f.setting = false
	}
	m.fail(r.method + m.tr(" failed (", " 失败（") + e.Code + m.tr("): ", "）：") + e.Message)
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
		list := pv.Models
		if f.all && len(pv.Available) > 0 {
			list = pv.Available
		}
		for _, x := range list {
			models = append(models, x.ModelInfo)
		}
		return models, true
	}
	if f.modelsFor != t.session {
		return nil, false
	}
	if !f.all && len(f.models.Scoped) > 0 {
		return f.models.Scoped, true
	}
	return f.models.Models, true
}

// footerOptions groups models by provider (pi-goui footerModelOptions).
func footerOptions(models []view.ModelInfo) ([]footerOption, int) {
	models = slices.Clone(models)
	sort.SliceStable(models, func(i, j int) bool { return models[i].Provider < models[j].Provider })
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
	models, ready := m.footerModels(t)
	opts, width := footerOptions(models)
	return opts, width, ready
}

// focusFooterModel puts the cursor on the session's model.
func (m *Model) focusFooterModel(t *tab) {
	f := &t.footer
	f.offset, f.cursor = 0, 0
	shown, _ := m.shownSettings(t)
	opts, _, _ := m.footerOptionsFor(t)
	for i, o := range opts {
		if !o.heading && modelKey(o.model) == modelKey(shown) {
			_, _, count := m.footerGeom(t)
			f.cursor = i
			f.offset = max(0, i-max(1, count)+1)
			return
		}
	}
}

// footerGeom is the panel's box in main-pane coordinates, the first visible
// option and the number of list rows. Drawing and hit tests share it.
func (m *Model) footerGeom(t *tab) (footerRect, int, int) {
	anchor := m.lay.model
	if anchor.w == 0 {
		return footerRect{}, 0, 0
	}
	opts, optWidth, _ := m.footerOptionsFor(t)
	width := 30 // fits both setting rows; long model names widen it
	if len(opts) > 0 {
		width = max(width, optWidth)
	}
	width = min(width, 40, m.lay.mainW)
	overhead := footerOverhead
	if _, ok := m.fastRow(t); ok && anchor.y > footerOverhead+footerExtraRows {
		overhead += footerExtraRows // a short terminal keeps the list and omits the row
	}
	count := min(8, anchor.y-overhead)
	if width < 12 || count < 1 {
		return footerRect{}, 0, 0
	}
	count = min(count, max(1, len(opts)))
	start := min(t.footer.offset, max(0, len(opts)-count))
	height := count + overhead
	return footerRect{x: min(anchor.x, max(0, m.lay.mainW-width)), y: anchor.y - height, w: width, h: height}, start, count
}

func (m *Model) footerHasFastRow(t *tab) bool {
	box, _, count := m.footerGeom(t)
	return box.w > 0 && box.h == count+footerOverhead+footerExtraRows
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

func (r settingRow) enabled() bool { return r.editable && len(r.values) >= 2 && r.index >= 0 }

// thinkingLevels lists the levels for the shown model: the live session's
// from Pi, otherwise from the preview plus the current value.
func (m *Model) thinkingLevels(t *tab) []string {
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
	model, current := m.shownSettings(t)
	var levels []string
	for _, x := range append(slices.Clone(pv.Models), pv.Available...) {
		if modelKey(x.ModelInfo) == modelKey(model) {
			levels = append(levels, x.Levels...)
		}
	}
	if current != "" {
		levels = append(levels, current)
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
		row := settingRow{name: "Fastmode", values: r.levels, index: slices.Index(r.levels, r.value), editable: r.editable && !busy}
		for _, l := range r.levels {
			row.labels = append(row.labels, codexModeLabel(l))
		}
		return row
	}
	_, current := m.shownSettings(t)
	levels := m.thinkingLevels(t)
	return settingRow{name: "Thinking", values: levels, labels: levels, index: slices.Index(levels, current), editable: !busy}
}

// settingRect is the row's text area inside the panel.
func (m *Model) settingRect(t *tab, fast bool) hitRect {
	box, _, count := m.footerGeom(t)
	if box.w == 0 {
		return hitRect{}
	}
	row := box.y + count + 2
	if fast {
		if !m.footerHasFastRow(t) {
			return hitRect{}
		}
		row += footerExtraRows
	}
	return hitRect{x: box.x + 2, y: row, w: max(0, box.w-4)}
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
		arrow = " ▾" // shown only where a click or the wheel changes the value
	}
	name := ansi.Truncate(r.name, max(0, inner-ansi.StringWidth(arrow)), "…")
	value = ansi.Truncate(value, max(0, inner-ansi.StringWidth(name)-ansi.StringWidth(arrow)-1), "…")
	gap := max(0, inner-ansi.StringWidth(name)-ansi.StringWidth(value)-ansi.StringWidth(arrow))
	return paint(name, th.Muted) + strings.Repeat(" ", gap) + paint(value, th.Text) + paint(arrow, th.Muted)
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
func (m *Model) footerKey(t *tab, match func(string) bool, esc bool) (tea.Cmd, bool) {
	if !m.footerVisible(t) {
		return nil, false
	}
	switch {
	case esc:
		if t.footer.menu != 0 {
			t.footer.menu = 0
		} else {
			m.dismissFooter(t)
		}
		return nil, true
	case match("tui.input.tab"):
		return m.toggleFooterScope(t), true
	case match("tui.editor.cursorWordLeft") && m.hasFastRow(t):
		return m.stepSetting(t, -1, true), true
	case match("tui.editor.cursorWordRight") && m.hasFastRow(t):
		return m.stepSetting(t, 1, true), true
	case match("tui.editor.cursorLeft"):
		return m.stepSetting(t, -1, false), true
	case match("tui.editor.cursorRight"):
		return m.stepSetting(t, 1, false), true
	case match("tui.select.up"):
		return m.footerMove(t, -1), true
	case match("tui.select.down"):
		return m.footerMove(t, 1), true
	case match("tui.select.confirm") || match("tui.input.submit"):
		return m.footerMove(t, 0), true
	}
	return nil, false
}

func (m *Model) hasFastRow(t *tab) bool { _, ok := m.fastRow(t); return ok }

// toggleFooterScope switches between the enabled scope and every model.
func (m *Model) toggleFooterScope(t *tab) tea.Cmd {
	f := &t.footer
	if f.setting {
		return nil
	}
	f.all = !f.all
	m.focusFooterModel(t)
	return nil
}

// footerMove moves the cursor (direction ±1) or applies it and closes the
// panel (0). A choice that cannot be applied right now keeps the panel open.
func (m *Model) footerMove(t *tab, direction int) tea.Cmd {
	f := &t.footer
	if f.loading || f.setting {
		return nil
	}
	opts, _, _ := m.footerOptionsFor(t)
	_, start, count := m.footerGeom(t)
	i := visibleModel(opts, f.cursor, start, count)
	if i < 0 {
		return nil
	}
	if direction == 0 {
		if t.sending || t.creating {
			return nil
		}
		cmd := m.applyModel(t, opts[i])
		m.dismissFooter(t)
		return cmd
	}
	for i += direction; i >= 0 && i < len(opts); i += direction {
		if opts[i].heading {
			continue
		}
		f.cursor = i
		f.offset = min(max(start, i-count+1), i)
		break
	}
	return nil
}

// applyModel stages the model offline or sets it on the running session.
func (m *Model) applyModel(t *tab, o footerOption) tea.Cmd {
	f := &t.footer
	if o.heading || f.setting || t.sending || t.creating {
		return nil
	}
	if t.offline() {
		shown, _ := m.shownSettings(t)
		if modelKey(o.model) != modelKey(shown) {
			t.staged.model = view.ModelInfo{Provider: o.model.Provider, ID: o.model.ID, Name: o.model.Name}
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
		return m.setFast(value)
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

// footerClick handles a click in main-pane coordinates while the panel is
// shown (or on the footer target). handled=false lets the click through.
func (m *Model) footerClick(t *tab, x, y int) (tea.Cmd, bool) {
	if !m.footerVisible(t) {
		return nil, false
	}
	if menu, open := m.settingMenu(t); open {
		t.footer.menu = 0
		if menu.contains(x, y) {
			if row := y - menu.y - 1; row >= 0 && row < menu.count {
				return m.applySetting(t, menu.row, menu.start+row, menu.fast), true
			}
			return nil, true
		}
		// Its own row closes it; the other row opens instead.
		if m.settingRect(t, menu.fast).contains(x, y) {
			return nil, true
		}
	}
	box, start, count := m.footerGeom(t)
	if !box.contains(x, y) {
		// Anywhere else, the footer target included, closes it (pi-goui).
		m.dismissFooter(t)
		return nil, true
	}
	for i, fast := range []bool{false, true} {
		if m.settingRect(t, fast).contains(x, y) {
			if m.settingRow(t, fast).enabled() {
				t.footer.menu = i + 1
			}
			return nil, true
		}
	}
	f := &t.footer
	opts, _, _ := m.footerOptionsFor(t)
	row := y - box.y - 1
	if f.loading || f.setting || row < 0 || row >= count || start+row >= len(opts) {
		return nil, true
	}
	f.cursor = start + row
	return m.applyModel(t, opts[f.cursor]), true
}

// footerWheel steps a setting under the pointer or scrolls the list; while
// the panel is shown the wheel never scrolls the transcript.
func (m *Model) footerWheel(t *tab, x, y, delta int) (tea.Cmd, bool) {
	if !m.footerVisible(t) {
		return nil, false
	}
	if menu, open := m.settingMenu(t); open && menu.contains(x, y) {
		return nil, true
	}
	for _, fast := range []bool{false, true} {
		if m.settingRect(t, fast).contains(x, y) {
			return m.stepSetting(t, delta, fast), true
		}
	}
	box, _, count := m.footerGeom(t)
	if box.contains(x, y) {
		opts, _, _ := m.footerOptionsFor(t)
		t.footer.offset = min(max(0, t.footer.offset+delta), max(0, len(opts)-count))
	}
	return nil, true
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
	opts, _, ready := m.footerOptionsFor(t)
	var body []string
	loading := f.loading || (!ready && !f.failed && (f.previewing || !t.offline()))
	switch {
	case loading:
		body = []string{m.tr("Loading…", "正在加载…")}
	case f.setting:
		body = []string{m.tr("Applying selection…", "正在应用…")}
	case t.meta().Phase == proto.PhaseStarting:
		body = []string{m.tr("Opening session…", "正在打开会话…")}
	case f.failed && !t.offline():
		body = []string{m.tr("Options unavailable", "选项不可用")}
	case t.offline() && len(opts) == 0:
		body = []string{m.tr("No local model preview", "没有本地模型预览")}
	default:
		cursor := visibleModel(opts, f.cursor, start, count)
		for row, o := range opts[start:min(len(opts), start+count)] {
			prefix := "    "
			if o.heading {
				prefix = ""
			} else if start+row == cursor {
				prefix = "  > "
			}
			body = append(body, prefix+ansi.Truncate(line(o.label), box.w-4-ansi.StringWidth(prefix), "…"))
		}
		if len(body) == 0 {
			body = []string{m.tr("No available options", "没有可用选项")}
		}
	}
	for len(body) < count {
		body = append(body, "")
	}
	details := []string{""}
	if box.h == count+footerOverhead+footerExtraRows {
		details = append(details, "")
	}
	frame := render.SidebarDetailFrame(body, details, box.w, th)
	px, py := m.side.pointerX-m.lay.mainX, m.side.pointerY
	menu, menuOpen := m.settingMenu(t)
	for i := range details {
		row := count + 2 + i
		frame[row] = ansi.Cut(frame[row], 0, 2) + m.settingLine(t, box.w-4, i > 0) + ansi.Cut(frame[row], box.w-2, box.w)
		if !menuOpen && m.side.pointerKnown && m.settingRect(t, i > 0).contains(px, py) && m.settingRow(t, i > 0).enabled() {
			frame[row] = hoverInner(frame[row], box.w, th)
		}
	}
	hover := py - box.y - 1
	if m.side.pointerKnown && !menuOpen && !f.loading && !f.setting && ready && box.contains(px, py) && hover >= 0 && hover < count && start+hover < len(opts) && !opts[start+hover].heading {
		frame[hover+1] = hoverInner(frame[hover+1], box.w, th)
	}
	overlay(rows, frame, box.x, box.y, w)
	if menuOpen {
		overlay(rows, m.settingMenuBox(menu, px, py), menu.x, menu.y, w)
	}
}

func (m *Model) settingMenuBox(menu settingMenu, px, py int) []string {
	th := m.opts.Theme
	inner := max(0, menu.w-4)
	rows := []string{"╭" + strings.Repeat("─", max(0, menu.w-2)) + "╮"}
	for i := menu.start; i < menu.start+menu.count; i++ {
		text := "  "
		if i == menu.row.index {
			text = "> "
		}
		text = ansi.Truncate(text+line(menu.row.labels[i]), inner, "…")
		rows = append(rows, "│ "+paint(text+strings.Repeat(" ", max(0, inner-ansi.StringWidth(text))), th.Text)+" │")
	}
	rows = append(rows, "╰"+strings.Repeat("─", max(0, menu.w-2))+"╯")
	box := frames.Gradient("sidebar", rows, menu.w, th)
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
