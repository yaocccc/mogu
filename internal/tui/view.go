package tui

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/render"
	frames "github.com/yaocccc/mogu/internal/tui/render/frame"
	"github.com/yaocccc/mogu/internal/view"
)

// The main pane follows pi-goui's internal/core/ui/view.go: the transcript
// starts at row zero (no header) and includes queued messages. Widgets,
// completions, bottom todos, the working/status row and the editor follow.
// Coordinates below are relative to the main pane unless noted.

// layout is the geometry of the last frame, used by mouse hit tests.
type layout struct {
	sideW, mainX, mainW int
	// paneX/W is the whole main pane; mainX/W is the centered column
	// sized by mainColumnWidth inside it (messages, input, popups).
	paneX, paneW        int
	fullSide            bool
	bodyTop, bodyHeight int
	editorTop           int
	editorRows          int // visible text rows of the input box
	toast, plan         popupGeom
	todoMax             int
	popup, ask          popupGeom
	compY, compRows     int
	compFirst           int
	pending             hitRect // explicit queue or receipt action
	pendingKind         string
	latest              hitRect               // [↓ Latest] on the status row
	pluginButtons       []render.PluginButton // absolute screen cells, last frame only
	activityTip         popupGeom
	// detailX/W is the tool inspector pane in screen columns (inspector.go).
	detailX, detailW int
	model            hitRect // model(thinking) in the editor footer
}

const (
	mainFullWidth = 110
	maxMainWidth  = 180
)

// mainColumnWidth grows past mainFullWidth by 80% of the extra pane width.
func mainColumnWidth(paneW int) int {
	if paneW <= mainFullWidth {
		return paneW
	}
	return min(maxMainWidth, mainFullWidth+(paneW-mainFullWidth)*4/5)
}

// hitRect is a one-row target in main-pane coordinates.
type hitRect struct{ x, y, w int }

func (r hitRect) contains(x, y int) bool { return r.w > 0 && y == r.y && x >= r.x && x < r.x+r.w }

// sideWidth matches pi-goui's paneWidths: a 30-cell sidebar (or the width
// it was dragged to, panel_resize.go) once the terminal is at least 96×20
// (144 wide while the tool inspector is open, which then also needs its 20
// columns). Mogu adds a toggle and, on small terminals, a full-screen
// sidebar while it has keyboard focus.
func (m *Model) sideWidth(w, h int) (int, bool) {
	open := m.inspectorOpen()
	wide := w >= 96 && h >= 20 && (!open || w >= 144)
	reserved := 40
	if open && w >= 60 {
		reserved += 20
	}
	switch {
	case wide && (!m.sideHidden || m.sideFocus):
		return min(m.sidebarPreferred(), w-reserved), false
	case m.sideFocus:
		return w, true
	}
	return 0, false
}

func (m *Model) View() tea.View {
	if m.usageHover.on {
		defer m.usageValid()
	}
	if m.imageHover != nil {
		// Recheck after layout: streaming, overlays or a tab change may
		// have moved the marker even if the mouse has not moved.
		defer m.validateImageHover()
	}
	w, h := m.width, m.height
	v := tea.NewView("")
	v.AltScreen = true
	v.MouseMode = tea.MouseModeAllMotion
	if w < 1 || h < 1 {
		return v
	}
	title := "Mogu"
	if t := m.cur; t.meta().Title != "" {
		title = "pi · " + line(t.meta().Title)
	}
	v.WindowTitle = title
	// In pane mode don't render or update the covered editor and transcript.
	if m.terminalPaneVisible() {
		rows, cursor := m.terminalPane()
		v.Cursor = cursor
		v.SetContent(strings.Join(rows, "\n"))
		return v
	}
	m.lay = layout{}
	sideW, full := m.sideWidth(w, h)
	m.lay.sideW, m.lay.fullSide = sideW, full
	if full {
		rows := m.sidebarView(w, h)
		m.overlayProjects(rows)
		if m.terminalVisible() {
			v.Cursor = m.overlayTerminal(rows)
		}
		v.SetContent(strings.Join(rows, "\n"))
		return v
	}
	// The inspector sits right of the transcript, or replaces it below 60
	// columns (pi-goui paneWidths).
	detailW := m.detailWidth(w, sideW)
	paneW := w - sideW - detailW
	if m.sideLeft() {
		m.lay.paneX = sideW
	}
	m.lay.paneW = paneW
	mainW := mainColumnWidth(paneW)
	pad := (paneW - mainW) / 2
	m.lay.mainX, m.lay.mainW = m.lay.paneX+pad, mainW
	m.lay.detailX, m.lay.detailW = m.lay.paneX+paneW, detailW
	inspectFull := m.inspectorFullscreen()
	if inspectFull {
		m.lay.detailX, m.lay.detailW = 0, w
	}
	var left, right, detail []string
	if sideW > 0 {
		if m.sideLeft() {
			left = m.sidebarView(sideW, h)
		} else {
			right = m.sidebarView(sideW, h)
		}
	}
	rows, cursor := m.mainView(mainW, h)
	if inspectFull {
		rows, cursor = m.fullscreenInspector(w, h)
	} else if detailW > 0 {
		detail = m.inspectorView()
	}
	// Compose each row once, including optional side panes and centering.
	if !inspectFull && mainW != w {
		before, after := strings.Repeat(" ", pad), strings.Repeat(" ", paneW-pad-mainW)
		for i, line := range rows {
			rows[i] = rowAt(left, i) + before + line + after + rowAt(detail, i) + rowAt(right, i)
		}
	}
	m.overlayUsagePopup(rows)
	var tip sidebarTooltip
	if sideW > 0 {
		if !m.usageHover.shown {
			tip = m.overlayTooltip(rows)
		}
		m.overlayAnchoredPopup(rows)
	}
	formCursor := m.overlayProjects(rows)
	switch {
	case m.terminalVisible():
		v.Cursor = m.overlayTerminal(rows)
	case m.form != nil && m.top() == nil:
		v.Cursor = formCursor
	case m.picker != nil:
	case cursor != nil && !m.sideFocus:
		cursor.X += m.lay.mainX
		// The terminal paints the hardware cursor after the composed frame.
		if cursor.X >= 0 && cursor.X < w && cursor.Y >= 0 && cursor.Y < h && !tip.contains(cursor.X, cursor.Y) {
			v.Cursor = cursor
		}
	}
	v.SetContent(strings.Join(rows, "\n"))
	return v
}

// editorStyles keeps every editor surface transparent, like pi-goui: the
// default textarea styles paint the cursor line, which showed as a black
// band inside the input frame.
func (m *Model) editorStyles() textarea.Styles {
	s := textarea.DefaultLightStyles()
	s.Focused.Base = lipgloss.NewStyle().Foreground(lipgloss.Color(m.opts.Theme.Text))
	s.Focused.Text = s.Focused.Base
	s.Focused.CursorLine = lipgloss.NewStyle()
	s.Blurred = s.Focused
	return s
}

// editorPlaceholder is the initial input hint; mainView localizes it on
// every render.
const editorPlaceholder = "Message pi…  /command  @file"

// mainView renders the conversation pane of width w and height h.
func (m *Model) mainView(w, h int) ([]string, *tea.Cursor) {
	t := m.current()
	t.editor.Area.SetStyles(m.editorStyles())
	t.editor.Area.Placeholder = m.tr(editorPlaceholder, "给 pi 发消息…  /命令  @文件")
	if m.routes {
		t.editor.Area.Placeholder = m.tr("Message…  /command  @file", "输入消息…  /命令  @文件")
	}
	var hint []string
	if text := m.handoffHint(t); text != "" {
		hint = []string{paint(clip(" "+text, w), m.opts.Theme.Muted)}
	}
	if h < 8 {
		// Keep the input reachable when there is no room for chrome.
		t.editor.Resize(max(1, w), max(1, h-1))
		body := strings.Split(t.editor.View(), "\n")
		status := m.workingLine(t)
		if t.ask != nil {
			status = m.tr("? Pending question", "? 待答提问")
		}
		rows := append(hint, " "+status)
		rows = append(rows, body...)
		drop := max(0, len(rows)-h)
		rows = fitRows(rows[drop:], w, h)
		var cursor *tea.Cursor
		if c := t.editor.Area.Cursor(); c != nil && m.top() == nil {
			c.Y += len(hint) + 1 - drop
			if c.Y >= 0 && c.Y < h && c.X < w {
				cursor = c
			}
		}
		if p := m.top(); p != nil {
			return m.placePopup(rows, p, w, h, h)
		}
		return rows, cursor
	}
	t.editor.Resize(max(1, w-4), max(1, min(5, h-6-len(hint))))
	contentH := max(1, t.editor.Area.Height())
	frameH := contentH + 4
	editorTop := h - frameH
	m.lay.editorTop, m.lay.editorRows = editorTop, contentH
	extras := m.extraLines(t, w)
	if action := m.pendingAction(t); action != "" {
		label := render.Variant(action == pendingResume, m.tr("Resume unsent queue", "继续未发送队列"), m.tr("Review pending input", "处理未决输入"))
		label = "[" + m.keyLabel("mogu.session.pending") + " · " + label + "]"
		m.lay.pendingKind = action
		m.lay.pending = hitRect{x: 1, w: min(w-1, ansi.StringWidth(label))}
		extras = append(extras, paint(clip(" "+label, w), m.opts.Theme.Accent))
	}
	comp := m.completionRows(t, w)
	// Bottom todos sit directly above the status line, below completions
	// and hints, and take their rows from the transcript.
	var todos []string
	if !m.inspectorFullscreen() {
		room := max(1, editorTop-1-len(hint)-len(extras)-len(comp))
		// Align with the status line below, which starts after one cell.
		todos = m.todoPanel(t, w-2, room/2)
	}
	aboveHint := editorTop - 1 - len(hint) - len(todos)
	body := max(1, aboveHint-len(extras)-len(comp))
	m.lay.bodyTop, m.lay.bodyHeight = 0, body
	rows := m.transcript(t, w, body)
	rows = append(rows, extras...)
	m.lay.pending.y = len(rows) - 1
	if m.lay.pending.y >= aboveHint {
		m.lay.pending = hitRect{}
	}
	m.lay.compY, m.lay.compRows = len(rows), min(len(comp), max(0, aboveHint-len(rows)))
	rows = append(rows, comp...)
	rows = rows[:min(len(rows), max(0, aboveHint))]
	for len(rows) < aboveHint {
		rows = append(rows, "")
	}
	rows = append(rows, hint...)
	if len(todos) > 0 {
		m.lay.plan = popupGeom{x: 1, y: len(rows), w: w - 2, h: len(todos), active: true}
		for _, row := range todos {
			rows = append(rows, " "+row)
		}
	}
	rows = append(rows, m.statusLine(t, w, editorTop-1))
	rows = append(rows, m.editorFrame(t, w, contentH, editorTop)...)
	rows = fitRows(rows, w, h)
	m.overlayFooter(t, rows, w)

	m.overlayToast(rows, w, min(body, editorTop-1))
	if p := m.top(); p != nil {
		return m.placePopup(rows, p, w, h, editorTop)
	}
	if t.canAnswer() && t.askFocus {
		return rows, m.lay.ask.cursor(t.ask, body)
	}
	var cursor *tea.Cursor
	if c := t.editor.Area.Cursor(); c != nil && c.Y >= 0 && c.Y < contentH && c.X < max(1, w-4) {
		c.X += 2
		c.Y += editorTop + 1
		cursor = c
	}
	return rows, cursor
}

// A generic "todos" extension view shows on its own. Without one, an older
// daemon's meta.Plan needs a legacy placement; both use the same fixed panel
// above the status line.
func (m *Model) visiblePlan(t *tab) []view.PlanStep {
	if t == nil || !t.ready {
		return nil
	}
	plan, generic := t.todoPlan()
	p := m.info.PlanPlacement
	if !generic && ((p != "sidebar" && p != "floating") || !slices.Contains(m.info.Features, proto.FeaturePlugins)) {
		return nil
	}
	if t.planHidden && t.planKey == planKey(plan) {
		return nil // completed for planExpiry
	}
	return plan
}

func (m *Model) todosVisible() bool {
	return m.lay.plan.active && len(m.visiblePlan(m.cur)) > 0
}

// Completion temporarily folds a plan without changing the user's preference.
func (m *Model) todoOpen(t *tab, plan []view.PlanStep) bool {
	if render.TodoComplete(plan) {
		return t.todoReview
	}
	return t.todosExpanded
}

func (m *Model) toggleTodos() {
	t := m.cur
	t.todoRows = 0
	if render.TodoComplete(m.visiblePlan(t)) {
		t.todoReview = !t.todoReview
	} else {
		t.todosExpanded = !t.todosExpanded
	}
}

// Follow the active step on open, resize and step changes, but keep manual
// scrolling intact across animation frames and unrelated session updates.
func (t *tab) updateTodoOffset(plan []view.PlanStep, rows int) {
	focus := slices.IndexFunc(plan, func(step view.PlanStep) bool { return step.Status == "in_progress" })
	if focus != t.todoFocus || rows != t.todoRows {
		t.todoFocus, t.todoRows = focus, rows
		if focus >= 0 {
			t.todoScroll = focus - rows/2
		}
	}
	t.todoScroll = min(len(plan)-rows, max(0, t.todoScroll))
}

func (m *Model) scrollTodos(delta int) {
	if m.lay.todoMax > 0 && m.todosVisible() {
		t := m.cur
		t.todoScroll = min(m.lay.todoMax, max(0, t.todoScroll+delta))
	}
}

// todoPanel budgets only visible rows and never inserts them into the
// transcript document. The editor and status line stay anchored.
func (m *Model) todoPanel(t *tab, width, height int) []string {
	plan := m.visiblePlan(t)
	if width < 8 || height < 1 || len(plan) == 0 {
		return nil
	}
	theme := m.opts.Theme
	expanded := height > 1 && m.todoOpen(t, plan)
	rows := []string{render.TodoTitle(plan, theme, width, expanded)}
	if expanded {
		count := min(render.TodoRows, height-1, len(plan))
		m.lay.todoMax = len(plan) - count
		t.updateTodoOffset(plan, count)
		for row := range count {
			rows = append(rows, render.TodoRow(plan, theme, m.frame, width, t.todoScroll, count, row))
		}
	}
	return rows
}

// placePopup draws p above the editor (bottom-aligned at row avail), centred
// in the main pane like pi-goui, and returns the popup's input cursor.
func (m *Model) placePopup(rows []string, p *popup, w, h, avail int) ([]string, *tea.Cursor) {
	if m.anchoredPopup() {
		return rows, nil // drawn over the whole screen by overlayAnchoredPopup
	}
	if p.panel != nil && avail < 8 {
		avail = h
	}
	box, g := m.renderPopup(p, w, max(1, avail))
	if len(box) == 0 {
		return rows, nil
	}
	g.x = max(0, (w-g.w)/2)
	g.y = max(0, avail-g.h)
	if p.tag == "setting" || p.panel != nil {
		g.y /= 2 // center the panel above the editor
	}
	if len(g.filters) > 0 {
		hover := -1
		if m.side.pointerKnown && m.side.pointerY == g.y+1 {
			hover = m.side.pointerX - m.lay.mainX - g.x - 2
		}
		overlay(box, []string{m.filterRow(g.filters, p.resumeFilter(), hover)}, 2, 1, g.w)
	}
	overlay(rows, box, g.x, g.y, w)
	m.lay.popup = g
	if st, ok := p.stash.(*daemonMenu); ok {
		st.geom = g // hover tracking of the next frame
	}
	return rows, g.cursor(p, h)
}

func (g popupGeom) cursor(p *popup, height int) *tea.Cursor {
	if !g.editable {
		return nil
	}
	c := p.edit.Area.Cursor()
	if c == nil || c.Y < 0 || c.Y >= g.editRows || c.X >= g.editW {
		return nil
	}
	c.X += g.x + g.editX
	c.Y += g.y + g.editY
	if c.Y < 0 || c.Y >= height {
		return nil
	}
	return c
}

// transcript renders the visible part of the conversation.
func (m *Model) transcript(t *tab, w, h int) []string {
	if h <= 0 {
		return nil
	}
	queue := m.queueLines(t, w)
	card := m.askRows(t, w, h)
	t.queueHeight, t.askHeight = len(queue), len(card)
	if m.showDashboard(t) {
		m.lay.ask.y = h - len(card)
		return append(m.dashboardRows(t, w, m.lay.ask.y), card...)
	}
	meta := t.meta()
	// The document under a held selection is frozen (selection.go); while a
	// divider is dragged the built document is clipped or padded and
	// reflows on release (panel_resize.go).
	frozen := (m.freezing(selTranscript, t.id) && t.docWidth == w) || (m.resizing() && t.docWidth > 0)
	if (t.needsLayout() || t.docWidth != w) && !frozen {
		// The current model does not identify the author of a historical item.
		// historyDisplayItems already shows authenticated segment sources.
		items, unchanged := m.historyDisplayItems(t)
		t.cache.Update(&t.doc, items, m.opts.Theme, render.Options{
			Width: w, MessageCount: meta.MessageCount,
			AssistantStats:   t.assistantStats,
			ShowToolActivity: meta.Busy && !meta.Compacting, ShowThinking: t.thinking, ExpandTools: t.expanded, Expanded: t.folds,
			Tools: m.tools,
		}, unchanged)
		t.indexHistoryMarkers()
		t.restoreHistoryAnchor(h)
		t.docWidth = w
		t.dirty, t.patched = false, false
	}
	m.adoptRows(selTranscript, t.doc.DocumentRows)
	last := max(0, t.transcriptLines()-h)
	if t.follow {
		t.offset, t.historyPadding = last, 0
	} else {
		t.offset = min(t.offset, last+t.historyPadding, max(0, t.transcriptLines()-1))
	}
	if (!t.hasItems() || t.doc.ByteLen() == 0) && t.transcriptLines() <= h {
		// Keep the welcome/error above the queue if there's room for both.
		m.lay.ask.y = h - len(card)
		rows := m.welcome(t, w, m.lay.ask.y-len(queue))
		rows = append(rows, queue...)
		return append(rows, card...)
	}
	docEnd := t.doc.LineCount()
	rows := t.doc.Range(min(t.offset, docEnd), min(t.offset+h, docEnd))
	for _, r := range t.doc.ActivityRows {
		if r >= t.offset && r < t.offset+len(rows) {
			rows[r-t.offset] = render.AnimateToolActivity(rows[r-t.offset], m.opts.Theme, m.frame)
		}
	}
	for i := range rows {
		rows[i] = m.docHighlight(selTranscript, t.doc.DocumentRows, t.offset+i, rows[i])
	}
	// The queue scrolls with the document, but is not part of its cached
	// rows, selection or message targets. The viewport can start inside it.
	for i := max(0, t.offset-docEnd); i < len(queue) && len(rows) < h; i++ {
		rows = append(rows, queue[i])
	}
	if len(card) > 0 {
		m.lay.ask.y = docEnd + len(queue) - t.offset
		if t.transcriptLines() < h {
			m.lay.ask.y = h - len(card)
		}
		for len(rows) < min(h, m.lay.ask.y) {
			rows = append(rows, "")
		}
		for i := max(0, -m.lay.ask.y); i < len(card) && len(rows) < h; i++ {
			rows = append(rows, card[i])
		}
	}
	for len(rows) < h {
		rows = append(rows, "")
	}
	// Buttons are drawn after the scrollbar, so it never covers them.
	m.overlayScrollbar(t, rows, w, time.Now())
	m.overlayToolInspect(rows)
	m.overlayFork(rows)
	m.overlayCopy(rows)
	return rows
}

// fullscreenInspector replaces the main pane below 60 columns. Its targets
// leave the layout; toasts and popups still draw on top.
func (m *Model) fullscreenInspector(w, h int) ([]string, *tea.Cursor) {
	rows := m.inspectorView()
	m.lay.toast, m.lay.model, m.lay.latest = popupGeom{}, hitRect{}, hitRect{}
	m.lay.compRows, m.lay.bodyHeight, m.lay.editorTop = 0, 0, 0
	m.overlayToast(rows, w, h)
	if p := m.top(); p != nil {
		return m.placePopup(rows, p, w, h, h)
	}
	return rows, nil
}

func (m *Model) welcome(t *tab, w, h int) []string {
	th := m.opts.Theme
	meta := t.meta()
	var lines []string
	switch {
	case m.conn == nil && t.draftOnly():
		lines = []string{m.tr("Connecting to the daemon…", "正在连接 daemon…")}
	case t.draftOnly():
		lines = []string{
			bold(m.tr("A quiet place to work.", "安静工作的地方。"), th.Text),
			m.displayPath(t.cwd),
			"",
			m.tr("Type a message to start a session · /resume to resume · /help for help", "输入消息开始新会话 · /resume 恢复 · /help 帮助"),
		}
	case !t.ready:
		lines = []string{m.tr("Syncing the session…", "正在同步会话…")}
	case meta.Phase == proto.PhaseFailed:
		lines = append([]string{bold(m.tr("Backend error", "后端错误"), th.Error)}, wrapText(meta.Error, max(10, w-8))...)
		if m.routes {
			lines = append(lines, "", m.tr("Check delivery and the selected route before sending", "发送前请核对送达状态和所选路由"))
		} else {
			lines = append(lines, "", m.tr("Send a message to start Pi again", "发送消息以重试启动 Pi"))
		}
	default:
		return make([]string, h)
	}
	top := max(0, (h-len(lines))/2)
	out := make([]string, h)
	for i, l := range lines {
		if top+i >= h {
			break
		}
		pad := max(0, (w-ansi.StringWidth(l))/2)
		out[top+i] = strings.Repeat(" ", pad) + paint(l, th.Muted)
	}
	return out
}

// A receipt alone has no body. Prefer the author's copy, including on
// older daemons, then the subscribed preview for another client's input.
func (m *Model) queueLines(t *tab, w int) []string {
	meta := t.meta()
	native := append(append([]string{}, meta.Steering...), meta.FollowUp...)
	key := m.keyLabel("app.message.dequeue")
	height := max(4, min(9, m.height/3))
	var entries []render.QueueEntry
	hint := ""
	if m.routes {
		for _, op := range meta.PendingOperations {
			op = t.pendingStatus(op)
			if op.State != "queued" || op.LogicalID != "" && !t.matchesOperation(op) {
				continue
			}
			preview := meta.QueuedPreviews[op.OperationID]
			text := preview.Text
			body, own := t.unsent[op.OperationID]
			if !own {
				body, own = t.uncertain[op.OperationID]
			}
			if own {
				text = body.draft
			} else if preview.ImageCount > 0 {
				text += fmt.Sprintf(m.tr(" [%d image(s)]", " [%d 张图片]"), preview.ImageCount)
			}
			if text == "" {
				text = m.tr("Message preview unavailable", "暂无消息预览")
			}
			if hint == "" {
				hint = key + render.Variant(own, m.tr(" · edit first", " · 编辑首条"), m.tr(" · cancel first", " · 撤回首条"))
			}
			detail := line(op.Thinking)
			if _, known := routeByID(m.routeRows(t), op.RouteID); known {
				detail = m.routeLabel(t, op.RouteID) + " " + detail
			}
			entries = append(entries, render.QueueEntry{Text: text, Detail: detail})
		}
	}
	if len(entries) == 0 {
		return render.Queued(native, key, w, height, m.opts.Theme)
	}
	if len(native) > 0 {
		first := make([]render.QueueEntry, len(native), len(native)+len(entries))
		for i, text := range native {
			first[i].Text = text
		}
		entries = append(first, entries...)
		if hint != "" {
			hint = key + m.tr(" · cancel first next turn", " · 撤回首条下轮输入")
		}
	}
	return render.QueuedInputs(entries, hint, w, height, m.opts.Theme)
}

// extraLines are the fixed route hints and pi-goui extension widgets
// (at most three widget rows) between the transcript and status.
func (m *Model) extraLines(t *tab, w int) []string {
	th := m.opts.Theme
	meta := t.meta()
	var widgets []string
	for _, wd := range meta.Widgets {
		widgets = append(widgets, wd.Lines...)
	}
	if len(widgets) > 3 {
		widgets = append(widgets[:2], fmt.Sprintf(m.tr("… %d more widget lines", "… 还有 %d 行组件内容"), len(widgets)-2))
	}
	for i, l := range widgets {
		widgets[i] = paint(clip(" "+render.Clean(l), w), th.Muted)
	}
	var out []string
	if meta.SwitchState != "" && !(meta.SwitchState == "blocked" && meta.QueuePaused && t.hasQueuedNext()) {
		var state string
		switch meta.SwitchState {
		case "waiting":
			state = m.tr("waiting", "等待")
		case "preparing":
			state = m.tr("preparing", "准备中")
		case "transferring":
			state = m.tr("transferring", "移交中")
		case "dispatching":
			state = m.tr("dispatching", "派发中")
		case "blocked":
			state = m.tr("blocked", "受阻")
		default:
			state = m.tr("unknown", "未知")
		}
		out = append(out, paint(clip(" "+m.tr("Route switch: ", "路由切换：")+state, w), th.Muted))
	}
	if m.routes && meta.ActiveRoute != "" && meta.SelectedRoute != "" {
		_, next := m.selectedRoute(t)
		if meta.ActiveRoute != meta.SelectedRoute || meta.Thinking != "" && next != "" && meta.Thinking != next {
			out = append(out, paint(clip(" "+m.tr("Current: ", "本轮：")+m.routeLabel(t, meta.ActiveRoute)+" "+line(meta.Thinking)+m.tr(" · Next: ", " · 下轮：")+m.routeLabel(t, meta.SelectedRoute)+" "+line(next), w), th.Muted))
		}
	}
	return append(out, widgets...)
}

// completionRows is pi-goui's four-row completion list above the status row.
func (m *Model) completionRows(t *tab, w int) []string {
	c := &t.comp
	if !c.visible() || m.top() != nil || m.sideFocus {
		return nil
	}
	th := m.opts.Theme
	if len(c.items) == 0 {
		return []string{paint(clip("  "+m.tr("Finding files…", "正在查找文件…"), w), th.Muted)}
	}
	first := max(0, min(c.index-2, len(c.items)-4))
	m.lay.compFirst = first
	var rows []string
	for i := first; i < min(len(c.items), first+4); i++ {
		it := c.items[i]
		prefix, color := "  ", th.Muted
		if i == c.index {
			prefix, color = "› ", th.Accent
		}
		rows = append(rows, paint(clip(prefix+line(it.label)+"  "+line(it.detail), w), color))
	}
	return rows
}

// latestButton is pi-goui's [↓ Latest] target while scrolled back.
func (m *Model) latestButton(t *tab, w, y int) (string, hitRect, bool) {
	if m.showDashboard(t) || t.follow || len(m.modals) > 0 || t.offset >= max(0, t.transcriptLines()-m.lay.bodyHeight) {
		return "", hitRect{}, false
	}
	label := m.tr("[↓ Latest]", "[↓ 最新]")
	if w < ansi.StringWidth(label)+2 {
		label = "↓"
	}
	lw := ansi.StringWidth(label)
	return label, hitRect{x: max(0, w-lw-1), y: y, w: lw}, true
}

func (m *Model) scrollProgress(t *tab) string {
	total := t.doc.MessageCount
	if total <= 0 {
		return ""
	}
	end := t.offset + m.lay.bodyHeight
	current := 0
	for _, b := range t.doc.Blocks {
		if b.Start < end {
			current = max(current, b.MessageIndex)
		}
	}
	if current == 0 && end > 0 {
		for _, b := range t.doc.Blocks {
			if b.MessageIndex > 0 {
				current = b.MessageIndex
				break
			}
		}
	}
	return fmt.Sprintf("%d/%d", min(current, total), total)
}

// statusLine is the working row, with the Latest button when scrolled.
func (m *Model) statusLine(t *tab, w, y int) string {
	status := m.workingLine(t)
	if t.canAnswer() && !t.askFocus && (m.lay.ask.y >= m.lay.bodyHeight || m.lay.ask.y+m.lay.ask.h <= 0) {
		status = paint(m.tr("? Pending question", "? 待答提问")+" · "+m.askHint(t), "#ddbe70")
	}
	label, rect, visible := m.latestButton(t, w, y)
	if !visible {
		return clip(" "+status, w)
	}
	m.lay.latest = rect
	leftWidth := rect.x
	progress := m.scrollProgress(t)
	if progress != "" && ansi.StringWidth(progress)+1 < leftWidth {
		leftWidth -= ansi.StringWidth(progress) + 1
	} else {
		progress = ""
	}
	left := ""
	if leftWidth > 0 {
		left = clip(" "+status, leftWidth)
	}
	if progress != "" {
		left += paint(progress, m.opts.Theme.Muted) + " "
	}
	button := lipgloss.NewStyle().Foreground(lipgloss.Color(m.opts.Theme.Accent)).Underline(true).Render(label)
	return left + button + strings.Repeat(" ", max(0, w-rect.x-rect.w))
}

// workingLine follows pi-goui's working_line.go: run metrics while working
// (animated), "✓ …" once settled, otherwise a muted session state, then
// extension statuses. Connection and ownership states replace the metrics.
func (m *Model) workingLine(t *tab) string {
	th := m.opts.Theme
	meta := t.meta()
	if m.conn == nil && m.link.authFailed {
		return paint(m.tr("⚠ This device's pairing was refused · pair again, or switch daemons from the bottom-left menu · drafts kept", "⚠ 配对已失效 · 请重新配对，或从左下角切换 daemon · 草稿已保留"), th.Error)
	}
	if m.conn == nil && m.link.switching {
		return paint(fmt.Sprintf(m.tr("Connecting to %s… (attempt %d)", "正在连接 %s…（第 %d 次）"), m.daemonLabel(), m.attempts), th.Muted)
	}
	if m.conn == nil {
		wait := max(0, time.Until(m.retryAt))
		return paint(fmt.Sprintf(m.tr("⚠ Disconnected from the daemon · reconnecting in %.0fs (attempt %d) · drafts and scroll kept", "⚠ 与 daemon 断开 · %.0fs 后重连（第 %d 次）· 草稿与滚动已保留"), wait.Seconds(), m.attempts), th.Error)
	}
	var out string
	wk := meta.Working
	switch {
	case t.creating || (t.sending && !t.ready):
		out = render.AnimateWorkingLine("1 turn · 0s", m.frame)
	case t.session == "" || !t.ready:
	case meta.ReadOnly && m.canSelectUnbound(t):
		return paint(m.tr("Choose a route · /model", "选择路由 · /model"), th.Muted)
	case meta.ReadOnly:
		status := m.tr("Read-only", "只读")
		if meta.Owner != "" {
			status += " · " + line(meta.Owner)
		} else if m.routes && meta.Availability != "" && meta.Availability != "available" {
			status += " · " + line(meta.Availability)
		}
		if meta.Busy {
			out = render.AnimateWorkingLine(status, m.frame)
		} else {
			out = paint(status, th.Muted)
		}
	case meta.Phase == proto.PhaseFailed:
		out = paint(m.tr("Pi exited: ", "Pi 已退出：")+line(meta.Error)+m.tr(" · send a message to retry", " · 发送消息以重试"), th.Error)
	case meta.Compacting:
		out = render.AnimateWorkingLine(m.tr("Compacting…", "正在压缩…"), m.frame)
	case wk.Active:
		out = render.AnimateWorkingLine(workingText(wk, time.Now(), true), m.frame)
	case t.sending || meta.Busy || meta.Phase == proto.PhaseStarting:
		label := render.Variant(t.sending, "1 turn · 0s", m.tr("working", "运行中"))
		out = render.AnimateWorkingLine(label, m.frame)
	case wk.Present:
		out = paint("✓", th.Success) + " " + paint(workingText(wk, wk.Ended, true), th.Muted)
	}
	keys := slices.Sorted(maps.Keys(meta.Statuses))
	for _, k := range keys {
		out += "  " + paint(render.Clean(line(meta.Statuses[k])), th.Muted)
	}
	return out
}

// editorFrame draws the input box: editable rows, a spacer and the footer.
func (m *Model) editorFrame(t *tab, w, contentH, top int) []string {
	inner := max(1, w-4)
	body := fitRows(strings.Split(t.editor.View(), "\n"), inner, contentH)
	m.editorHighlight(t, body)
	body = append(body, "", m.inputFooter(t, inner, top+contentH+2))
	rows := frames.Box("input", body, w, m.opts.Theme)
	if offset, total, _ := t.editor.ScrollPosition(); total > contentH && w >= 4 {
		thumb := max(1, contentH*contentH/total)
		start := offset * (contentH - thumb) / (total - contentH)
		for i := 0; i < contentH && i+1 < len(rows); i++ {
			if i >= start && i < start+thumb {
				edge := ansi.Cut(rows[i+1], w-1, w)
				rows[i+1] = ansi.Cut(rows[i+1], 0, w-1) + strings.Replace(edge, "│", "┃", 1)
			}
		}
	}
	return rows
}

// y is the footer's row, recorded for the model click target.
func (m *Model) inputFooter(t *tab, width, y int) string {
	th := m.opts.Theme
	meta := t.meta()
	help := m.compactKey("tui.input.submit", "") + " " + m.tr("send", "发送") + "  " + m.compactKey("tui.input.newLine", "ctrl+j") + " " + m.tr("newline", "换行")
	shown, level := m.shownSettings(t)
	model := cmp.Or(shown.ID, shown.Name)
	if model == "" {
		switch {
		case m.routes && (t.subscribing || meta.SelectedRoute != "" && (t.footer.loading || t.footer.previewing)):
			model = m.tr("loading model…", "加载模型中…")
		case m.routes && meta.SelectedRoute != "":
			model = m.tr("model unknown", "模型未知")
		default:
			model = m.tr("select model", "选择模型")
		}
	}
	model = line(model)
	thinking := line(m.displayThinking(t, level))
	if thinking == "" && !m.routes {
		thinking = "—"
	}
	budget := max(1, width-min(24, width/2)-1)
	backend := m.footerBackend(t)
	reserve := 20
	if backend != "" {
		backend += " · "
		// Drop secondary metadata before squeezing the backend and model.
		reserve = max(reserve, ansi.StringWidth(backend+model)+ansi.StringWidth(thinking)+2)
		budget = max(budget, width-ansi.StringWidth(help)-1)
	}
	usage := ""
	if label := render.ContextLabel(meta); label != "" && budget-ansi.StringWidth(label)-3 >= reserve {
		usage = label + " · "
		budget -= ansi.StringWidth(usage)
	}
	branch := ""
	if git := m.branch(t); git != nil && budget >= 20 {
		name := line(git.Branch)
		label := ansi.Truncate(name, min(24, budget/3), "…") + " · "
		need := min(reserve, ansi.StringWidth(backend+model)+ansi.StringWidth(thinking)+2)
		if name != "" && budget-ansi.StringWidth(label) >= need {
			branch = label
			budget -= ansi.StringWidth(branch)
		}
	}
	var right string
	if budget >= 7 {
		thinking = ansi.Truncate(thinking, min(8, max(1, budget/3)), "…")
		// The Fastmode multiplier follows the level when it fits (pi-goui).
		if r, ok := m.fastRow(t); ok {
			suffix := fastSuffix(r.value)
			if r.native && suffix != "" {
				suffix = r.value
			}
			if suffix != "" && ansi.StringWidth(thinking)+ansi.StringWidth(suffix)+4 <= budget {
				thinking = strings.TrimSpace(thinking + " " + suffix)
			}
		}
		if thinking != "" {
			thinking = "(" + thinking + ")"
		}
		available := max(1, budget-ansi.StringWidth(thinking))
		if backend != "" && ansi.StringWidth(backend)+min(8, ansi.StringWidth(model)) <= available {
			model = backend + model
		}
		right = ansi.Truncate(model, available, "…") + thinking
	} else {
		right = ansi.Truncate(model, budget, "…")
	}
	x := width - ansi.StringWidth(usage+branch+right)
	help = ansi.Truncate(help, max(0, x-1), "…")
	padding := strings.Repeat(" ", max(0, x-ansi.StringWidth(help)))
	m.lay.model = hitRect{x: 2 + x + ansi.StringWidth(usage+branch), y: y, w: ansi.StringWidth(right)}
	return paint(help+padding+usage+branch, th.Muted) + paint(right, th.Text)
}

// workingText formats run metrics like pi-goui's workingState.formatLine.
func workingText(v view.Working, end time.Time, detailed bool) string {
	elapsed := max(0, end.Sub(v.Started))
	seconds := int(elapsed / time.Second)
	dur := fmt.Sprintf("%ds", seconds)
	if seconds >= 60 {
		dur = fmt.Sprintf("%dm%ds", seconds/60, seconds%60)
	}
	var parts []string
	if detailed {
		turns := "1 turn"
		if v.Turn > 1 {
			turns = fmt.Sprintf("%d turns", v.Turn)
		}
		parts = append(parts, turns)
	}
	var usage []string
	if v.Input > 0 {
		usage = append(usage, "↑"+tokens(v.Input))
	}
	if v.Output > 0 {
		usage = append(usage, "↓"+tokens(v.Output))
	}
	if len(usage) > 0 {
		parts = append(parts, strings.Join(usage, " "))
	}
	if detailed && elapsed > 0 && v.Output > 0 {
		parts = append(parts, fmt.Sprintf("%.1f TPS", v.Output/elapsed.Seconds()))
	}
	return strings.Join(append(parts, dur), " · ")
}

// The transcript scrollbar is ported from pi-goui
// internal/core/ui/transcript_scrollbar.go (MIT, Copyright (c) 2026
// cavaldos): while the conversation overflows and the user has just scrolled
// it (wheel, keys, [↓ Latest] or dragging a selection past the edge), the
// last column of the visible rows shows a track (│) and a thumb (┃) for a
// short while. It is drawn over the screen rows only, so it is never part of
// a copied selection, and it is not a click target. Streaming that follows
// the end does not show it.

// scrollbarShown is how long the bar stays after the last scroll.
const scrollbarShown = 800 * time.Millisecond

// noteScroll shows the bar for a while after a manual scroll.
func (t *tab) noteScroll() { t.scrollbarUntil = time.Now().Add(scrollbarShown) }

// scrollbarVisible reports whether t's bar is still shown at now.
func (t *tab) scrollbarVisible(now time.Time) bool { return now.Before(t.scrollbarUntil) }

// transcriptThumb places a thumb of at least one row; its position follows
// offset over the scrollable range. size is zero when nothing overflows.
func transcriptThumb(total, height, offset int) (start, size int) {
	if height <= 0 || total <= height {
		return 0, 0
	}
	size = max(1, height*height/total)
	start = min(max(0, offset), total-height) * (height - size) / (total - height)
	return start, size
}

// overlayScrollbar draws the bar over the last column of the visible
// transcript rows (main-pane coordinates, w cells wide).
func (m *Model) overlayScrollbar(t *tab, rows []string, w int, now time.Time) {
	if w < 2 || !t.scrollbarVisible(now) {
		return
	}
	start, size := transcriptThumb(t.transcriptLines(), len(rows), t.offset)
	if size == 0 {
		return
	}
	for i := range rows {
		mark := render.Variant(i >= start && i < start+size, "┃", "│")
		// Overlay one terminal cell; a wide glyph split by the edge becomes
		// a space so nothing shifts.
		rows[i] = backdrop(rows[i], 0, w-1) + render.ScrollbarMark(mark)
	}
}
