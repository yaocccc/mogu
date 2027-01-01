package tui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/input"
	"github.com/yaocccc/mogu/internal/tui/render"
	frames "github.com/yaocccc/mogu/internal/tui/render/frame"
)

// Popup kinds. A list may have a filter editor; input and editor collect
// text; confirm offers yes/no; text only shows content (help).
const (
	kindList    = "list"
	kindInput   = "input"
	kindEditor  = "editor"
	kindConfirm = "confirm"
	kindText    = "text"
)

type option struct {
	label, short, detail, value string
	meta                        string // right-aligned column, e.g. the /resume time
	hint                        string // optional second line in the settings panel
	current, disabled           bool
	checked                     *bool // nil for rows without a checkbox
	color                       string
	data                        any
}

// popup is the single modal component for pickers, prompts, confirmations
// and extension dialogs.
type popup struct {
	kind, tag           string
	title               string
	quest               *questionnaire
	message             string
	warning             string
	messageTop          int  // scroll long messages independently of the options
	messageEnd          bool // the last render included the end of the message
	options             []option
	edit                input.Editor
	hasEdit             bool
	filter              bool // edit text filters options
	defaultFilter       bool // the placeholder is the localized default hint
	selected, top       int
	help                string
	session             string // bound session; "" for global popups
	dialog              string // extension dialog id
	deadline            time.Time
	version             uint64
	scopeAll, hidden    bool
	resumeCwd, nextPage string
	resumeBackend       string
	resumeSources       []string // retained across scopes and refreshes
	resumeRestart       bool
	resumeBusy          bool
	resumeDirty         bool
	resumeCheck         *resumeCheck
	resumePages         []sessionPage
	stash               any
	settings            *settingsState
	panel               *pluginPanel

	toggle func(value string) bool
	choose func(m *Model, o option) tea.Cmd
	submit func(m *Model, text string) tea.Cmd
	cancel func(m *Model) tea.Cmd
	extra  func(m *Model, p *popup, chord string) (tea.Cmd, bool)
	change func(m *Model, p *popup) tea.Cmd
	move   func(m *Model, p *popup)
}

func newPopup(kind, title string) *popup {
	p := &popup{kind: kind, title: title, edit: input.New()}
	p.edit.Area.Focus()
	return p
}

func (m *Model) push(p *popup) *popup {
	m.sideFocus = false
	m.modals = append(m.modals, p)
	return p
}

func (m *Model) top() *popup {
	if n := len(m.modals); n > 0 {
		return m.modals[n-1]
	}
	return nil
}

// hasOverlay reports whether a modal popup, project picker, or project form owns input.
func (m *Model) hasOverlay() bool { return m.top() != nil || m.form != nil || m.picker != nil }

func (m *Model) pop(p *popup) {
	m.modals = slices.DeleteFunc(m.modals, func(q *popup) bool { return q == p })
}

func (m *Model) dropModals(drop func(*popup) bool) {
	m.modals = slices.DeleteFunc(m.modals, drop)
}

func (m *Model) findPopup(tag string) *popup {
	return firstMatch(m.modals, func(p *popup) bool { return p.tag == tag })
}

// visible returns indices of options matching the filter text.
func (p *popup) visible() []int {
	q := strings.ToLower(strings.TrimSpace(p.edit.Value()))
	out := make([]int, 0, len(p.options))
	for i, o := range p.options {
		// Filtering must never turn a persistent grant into the default.
		if _, trust := o.data.(trustChoice); trust && p.filter && q != "" {
			continue
		}
		if !p.filter || q == "" || (p.tag == "resume" && o.disabled) || strings.Contains(strings.ToLower(o.label+" "+o.detail+" "+o.value+" "+o.meta), q) {
			out = append(out, i)
		}
	}
	return out
}

func (p *popup) chosen() (option, bool) {
	vis := p.visible()
	if p.selected < 0 || p.selected >= len(vis) {
		return option{}, false
	}
	return p.options[vis[p.selected]], true
}

func (p *popup) moveTo(m *Model, i int) {
	n := len(p.visible())
	if n == 0 {
		p.selected = 0
		return
	}
	if p.quest.reviewing() && p.selected != i {
		p.messageTop = 0
	}
	p.selected = min(max(0, i), n-1)
	if p.move != nil {
		p.move(m, p)
	}
}

// selectValue preselects the option with the given value.
func (p *popup) selectValue(v string) {
	for i, idx := range p.visible() {
		if p.options[idx].value == v {
			p.selected = i
			return
		}
	}
}

func (m *Model) confirm(session, title, message string, yes func(*Model) tea.Cmd) *popup {
	p := newPopup(kindConfirm, title)
	p.session, p.message, p.tag = session, message, "confirm"
	p.options = []option{{label: m.tr("OK", "确定"), value: "yes"}, {label: m.tr("Cancel", "取消"), value: "no"}}
	p.choose = func(m *Model, o option) tea.Cmd {
		if o.value == "yes" {
			return yes(m)
		}
		if p.cancel != nil {
			return p.cancel(m)
		}
		return nil
	}
	return m.push(p)
}

// Bookmarks and projects are removed from a list. Default to Cancel.
func (m *Model) confirmRemoval(tag, title, message string, yes func(*Model) tea.Cmd) *popup {
	p := m.confirm("", title, message, yes)
	p.tag, p.selected, p.options[0].label = tag, 1, m.tr("Delete", "删除")
	return p
}

func (m *Model) prompt(session, title, placeholder, value string, submit func(*Model, string) tea.Cmd) *popup {
	p := newPopup(kindInput, title)
	p.session, p.hasEdit, p.tag = session, true, "prompt"
	p.edit.Area.Placeholder = placeholder
	p.edit.SetValue(render.Clean(value))
	p.submit = submit
	return m.push(p)
}

func (m *Model) closePopup(p *popup) tea.Cmd {
	m.pop(p)
	if p.cancel != nil {
		return p.cancel(m)
	}
	return nil
}

func (m *Model) pairingBusy() bool {
	if p := m.findPopup(pairTag); p != nil {
		if f, ok := p.stash.(*daemonPairForm); ok {
			return f.busy()
		}
	}
	return false
}

// dismissModals closes open modal popups in order, honouring p.cancel hooks
// and refusing to discard an in-progress daemon pairing attempt.
func (m *Model) dismissModals() (tea.Cmd, bool) {
	if m.pairingBusy() {
		return nil, false
	}
	var cmds []tea.Cmd
	for range len(m.modals)*2 + 4 {
		p := m.top()
		if p == nil {
			break
		}
		if cmd := m.closePopup(p); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	m.modals = nil
	return tea.Batch(cmds...), true
}

// Popups accept the composer submit binding as well as selection confirm.
func (m *Model) popupConfirmKey() string {
	if key := m.keyLabel("tui.select.confirm"); key != "—" {
		return key
	}
	return m.keyLabel("tui.input.submit")
}

func (m *Model) selectionMoveKeys() string {
	up, down := m.keyLabel("tui.select.up"), m.keyLabel("tui.select.down")
	if up == "↑" && down == "↓" {
		return "↑↓"
	}
	return up + "/" + down
}

func (m *Model) chooseOption(p *popup, o option) tea.Cmd {
	if o.disabled {
		return nil
	}
	if p.toggle != nil && p.toggle(o.value) {
		return nil
	}
	m.pop(p)
	return p.choose(m, o)
}

func (m *Model) popupKey(p *popup, k tea.KeyPressMsg) tea.Cmd {
	ch := config.KeyChord(k)
	if p.panel != nil {
		return m.pluginPanelKey(p, k, ch)
	}
	if st, ok := p.stash.(*daemonMenu); ok && p.tag == "daemon" {
		return m.daemonMenuKey(p, st, ch)
	}
	if f, ok := p.stash.(*daemonPairForm); ok && p.tag == pairTag {
		return m.daemonPairKey(p, f, k, ch)
	}
	if p.extra != nil {
		if cmd, ok := p.extra(m, p, ch); ok {
			return cmd
		}
	}
	if p.settings != nil {
		if ch == "tab" || ch == "shift+tab" {
			return m.cycleSettings(p, render.Variant(ch == "tab", 1, -1))
		}
		if field := p.delegateInput(); field != nil {
			return m.delegateInputKey(p, field, k, ch)
		}
		if ch == "left" {
			return m.backSettings(p, nil)
		}
	}
	match := m.opts.Keys.Matcher(ch)
	rows := render.Variant(m.cur != nil && m.cur.ask == p, m.lay.ask.rows, m.lay.popup.rows)
	step, page := selectionStep(match), pageDelta(match, rows-1)
	n := len(p.visible())
	switch {
	case match("tui.select.cancel"):
		if p.quest != nil && p.quest.input {
			p.quest.input = false
			p.edit.SetValue("")
			p.quest.refresh(m, p)
			return nil
		}
		if p.settings != nil && settingDetail(p) {
			return m.backSettings(p, nil)
		}
		return m.closePopup(p)
	case p.reviewActions() && (ch == "left" || ch == "right"):
		p.moveTo(m, render.Variant(ch == "left", n-2, n-1))
		return nil
	case p.toggle != nil && ch == "space":
		if o, ok := p.chosen(); ok {
			p.toggle(o.value)
		}
		return nil
	case (p.dialog != "" || p.reviewActions()) && p.message != "" && (ch == "shift+up" || ch == "shift+down"):
		p.messageTop = max(0, p.messageTop+render.Variant(ch == "shift+up", -1, 1))
		return nil
	case p.quest != nil:
		return m.questKey(p, k)
	case p.kind == kindConfirm && (ch == "y" || ch == "n"):
		for _, o := range p.options {
			if o.value == render.Variant(ch == "y", "yes", "no") {
				return m.chooseOption(p, o)
			}
		}
		return nil
	case p.kind == kindEditor && ch == "ctrl+s":
		m.pop(p)
		return p.submit(m, p.edit.Value())
	case p.kind == kindEditor && (match("tui.input.submit") || match("tui.input.newLine")):
		return p.edit.Update("tui.input.newLine", tea.KeyPressMsg{Code: tea.KeyEnter})
	case p.kind == kindText && (step != 0 || page != 0):
		p.top = max(0, p.top+cmp.Or(step, page))
		return nil
	case p.kind != kindEditor && n > 0 && step != 0:
		p.moveTo(m, (p.selected+step+n)%n)
		return nil
	case page != 0:
		p.moveTo(m, p.selected+page)
		return nil
	case match("tui.select.confirm") || match("tui.input.submit"):
		if p.kind == kindText {
			m.pop(p)
			return nil
		}
		if o, ok := p.chosen(); ok && p.choose != nil && p.kind != kindInput {
			return m.chooseOption(p, o)
		}
		if p.submit != nil {
			m.pop(p)
			return p.submit(m, strings.TrimSpace(p.edit.Value()))
		}
		return nil
	}
	if !p.hasEdit {
		return nil
	}
	return m.editPopup(p, m.opts.Keys.EditorAction(ch, false), k)
}

func (m *Model) editPopup(p *popup, action string, msg tea.Msg) tea.Cmd {
	before := p.edit.Value()
	cmd := p.edit.Update(action, msg)
	if p.edit.Value() != before {
		return tea.Batch(cmd, m.popupChanged(p))
	}
	return cmd
}

func (m *Model) popupChanged(p *popup) tea.Cmd {
	p.selected, p.top = 0, 0
	if p.change != nil {
		return p.change(m, p)
	}
	if p.move != nil {
		p.move(m, p)
	}
	return nil
}

// popupGeom records the last drawn popup for mouse hit tests and the cursor.
type popupGeom struct {
	x, y, w, h       int
	screen           bool // x, y are screen cells (anchored to the sidebar), not main-pane cells
	optionY, rows    int
	optionLines      []int // wrapped screen row to visible option ordinal (inline cards)
	optionLeft       int   // first clickable column relative to x
	optionRight      int   // exclusive right edge relative to x; zero uses the full box
	first            int   // first visible option ordinal
	editX, editY     int
	editRows, editW  int
	active, editable bool
	settingTabs      []filterTab
	catalogRows      []*option // visible catalog entries beside an active settings detail; nil for gaps
	pluginRows       []option  // visible switches in the editor or its preview
	previewEntry     *option   // catalog entry that owns the preview
	previewLeft      int
	filters          []filterTab // /resume scope row, relative to the inner left edge
	archiveSelection *option
	restore, remove  hitRect // archive actions, relative to the frame
	actionButtons    [2]hitRect
}

// renderPopup lays out p with a gradient "popup" frame, bold title,
// muted message, filter/input rows, "› " selection, a position hint and
// a help row. avail is the height above the editor; the caller bottom-aligns
// the box there.
func (m *Model) renderPopup(p *popup, w, avail int) ([]string, popupGeom) {
	if p.panel != nil {
		return m.renderPluginPanel(p, w, avail)
	}
	if w >= 32 && avail >= 9 && p.tag == "setting" {
		return m.renderSettings(p, w, avail)
	}
	th := m.opts.Theme
	if p.tag == "daemon" {
		m.trackDaemonHover(p)
		return m.renderDaemonMenu(p, daemonMenuWidth(w-4), avail)
	}
	if f, ok := p.stash.(*daemonPairForm); ok && p.tag == pairTag {
		return m.renderPairForm(p, f, w, avail)
	}
	styles := m.editorStyles()
	if p.tag == "resume" {
		styles.Focused.Placeholder = lipgloss.NewStyle().Foreground(lipgloss.Color(m.opts.Theme.Muted))
		styles.Blurred = styles.Focused
	}
	p.edit.Area.SetStyles(styles)
	vis := p.visible()
	if p.selected >= len(vis) {
		p.selected = max(0, len(vis)-1)
	}
	p.messageEnd = false
	if p.reviewActions() {
		return m.renderReviewActions(p, w, avail)
	}
	if w < 12 || avail < 7 || (m.cur.ask == p && avail == 7 && p.hasEdit && p.message != "") {
		return m.compactPopup(p, w, avail, vis)
	}
	inline := m.cur.ask == p
	maxWidth := render.Variant(inline, 100, 72)
	pw := min(maxWidth, max(1, w-4))
	inner := pw - 4
	maxH := avail
	var head []string
	head = append(head, bold(m.askTitle(p), th.Text))
	var filters []filterTab
	if p.tag == "resume" {
		filters = m.resumeTabs(p, inner)
		head[0] = "" // tabs are painted after placement to account for pointer position
	} else if inline && p.quest != nil {
		if tabs := p.quest.tabs(inner); tabs != "" {
			head = append(head, paint(tabs, th.Accent))
		}
	}
	var msg []string
	if p.tag == "help" {
		msg = wrapHelp(p.message, inner)
	} else if p.message != "" {
		msg = p.wrapMessage(inner)
	}
	if !p.deadline.IsZero() {
		left := max(0, time.Until(p.deadline))
		msg = append(msg, paint(fmt.Sprintf(m.tr("%ds left", "剩余 %ds"), int(left.Round(time.Second)/time.Second)), th.Warning))
	}
	editRows := 0
	if p.hasEdit {
		editRows = render.Variant(p.kind == kindEditor, min(10, max(3, maxH/3)), 1)
		p.edit.Resize(inner, editRows)
	}
	listed := p.kind != kindText && p.kind != kindEditor && (p.kind != kindInput || len(p.options) > 0)
	help := p.help
	if help == "" {
		switch p.kind {
		case kindText:
			help = m.selectionMoveKeys() + m.tr(" scroll · ", " 滚动 · ") + m.keyLabel("tui.select.cancel") + m.tr(" close", " 关闭")
		default:
			help = m.popupConfirmKey() + m.tr(" confirm · ", " 确定 · ") + m.keyLabel("tui.select.cancel") + m.tr(" cancel", " 取消")
		}
	}
	// /resume uses a scrollbar in the frame margin instead of a position row.
	showPosition := listed && p.tag != "resume"
	fixed := 2 + len(head) + editRows + 1 + render.Variant(showPosition, 1, 0)
	// /resume adds a rule below the tabs, a rule above the shortcuts and a
	// blank row below the search. Short screens drop the blank row first,
	// then the lower rule.
	rule, rules := "", 0
	if p.tag == "resume" && maxH > fixed+1 {
		rule = paint(strings.Repeat("─", inner), th.Border)
		rules = min(3, maxH-fixed-1)
		fixed += rules
	}
	msgBudget := max(0, maxH-fixed-1)
	var wrapped [][]string
	if inline {
		reserve := 0
		if listed {
			reserve = 1
			for _, idx := range vis {
				label := p.options[idx].displayLabel()
				if p.quest.reviewing() {
					label = p.options[idx].label // preserve answer and paragraph boundaries
				}
				wrapped = append(wrapped, wrapText(label, inner-2))
			}
			if len(wrapped) > 0 {
				// A long review row must remain readable all the way to the
				// end. Move its text into the scrollable message, keeping the
				// same edit target and never moving the selection to Submit.
				if p.quest.reviewing() && p.selected < len(p.quest.Questions) && len(wrapped[p.selected]) > maxH-fixed {
					msg = append(msg, wrapped[p.selected]...)
					wrapped[p.selected] = []string{m.tr("Edit answer", "修改答案")}
				}
				reserve = len(wrapped[p.selected])
			}
		}
		// Preserve the selected option when the combined text exceeds the viewport.
		keep := max(1, len(head)+maxH-fixed-reserve-render.Variant(len(msg) > 0, 1, 0))
		if keep < len(head) {
			fixed -= len(head) - keep
			head = head[:keep]
		}
		msgBudget = max(0, maxH-fixed-reserve)
	} else if p.kind == kindText {
		msgBudget = max(0, maxH-fixed)
	} else if listed {
		msgBudget = min(msgBudget, max(1, maxH/3))
	}
	p.messageEnd = len(msg) <= msgBudget
	if p.messageEnd {
		p.messageTop = 0
	}
	if len(msg) > msgBudget {
		if p.kind == kindText {
			p.top = min(p.top, len(msg)-msgBudget)
			p.messageEnd = msgBudget > 0 && p.top+msgBudget == len(msg)
			msg = msg[p.top : p.top+msgBudget]
		} else if inline && msgBudget > 0 {
			msg = p.visibleMessage(msg, msgBudget)
		} else if msgBudget > 0 {
			msg = append(msg[:msgBudget-1], "…")
		} else {
			msg = nil
		}
	}
	budget := max(0, maxH-fixed-len(msg))
	optRows := render.Variant(listed, min(8, budget), 0)
	// Reserve the entire list viewport for /resume, even while loading.
	if p.tag != "resume" {
		optRows = min(optRows, max(1, len(vis)))
	}
	if len(wrapped) > 0 && budget > 0 {
		p.top, optRows = optionWindow(wrapped, p.selected, p.top, budget)
	} else if optRows > 0 {
		p.top = max(0, min(p.selected-optRows/2, len(vis)-optRows))
	}
	body := head
	for _, s := range msg {
		body = append(body, paint(s, th.Muted))
	}
	g := popupGeom{w: pw, active: true, filters: filters}
	if rules > 0 {
		body = append(body, rule)
	}
	if p.hasEdit {
		if p.filter && (p.edit.Area.Placeholder == "" || p.defaultFilter) {
			// The default hint follows the language; a caller's hint stays.
			p.edit.Area.Placeholder, p.defaultFilter = m.tr("Type to filter…", "输入以筛选…"), true
		}
		g.editable, g.editY, g.editX, g.editRows, g.editW = true, 1+len(body), 2, editRows, inner
		body = append(body, fitRows(strings.Split(p.edit.View(), "\n"), inner, editRows)...)
	}
	if rules == 3 {
		body = append(body, "")
	}
	g.optionY, g.rows, g.first = 1+len(body), optRows, p.top
	resumeShortCol := 0
	if p.tag == "resume" {
		for i := 0; i < optRows; i++ {
			n := p.top + i
			if n >= len(vis) {
				break
			}
			if w := ansi.StringWidth(line(p.options[vis[n]].short)); w > resumeShortCol {
				resumeShortCol = min(3, w)
			}
		}
	}
	for i := 0; i < optRows; i++ {
		n := p.top + i
		if n >= len(vis) {
			if len(vis) == 0 && i == 0 {
				body = append(body, paint(m.tr("No matches", "无匹配项"), th.Muted))
			} else {
				body = append(body, "")
			}
			continue
		}
		o := p.options[vis[n]]
		mark, c := "  ", cmp.Or(o.color, th.Text)
		if o.disabled {
			c = th.Muted
		}
		if n == p.selected {
			mark, c = "› ", th.Accent
		}
		if inline {
			for j, s := range wrapped[n][:min(budget, len(wrapped[n]))] {
				if j == budget-1 && len(wrapped[n]) > budget {
					s = ansi.Truncate(s, inner-3, "") + "…"
				}
				body = append(body, paint(mark+s, c))
				g.optionLines = append(g.optionLines, n)
				mark = "  "
			}
		} else if p.tag == "resume" {
			body = append(body, m.resumeRow(o, inner, n == p.selected, resumeShortCol))
		} else {
			body = append(body, paint(ansi.Truncate(mark+o.checkbox(th)+o.displayLabel(), inner, "…"), c))
		}
	}
	if showPosition {
		hint := ""
		if total := len(vis); total > 0 {
			hint = fmt.Sprintf("%d–%d / %d", p.top+1, min(total, p.top+max(1, optRows)), total)
			if p.top > 0 {
				hint = "↑ " + hint
			}
			if p.top+optRows < total {
				hint += " ↓"
			}
		}
		body = append(body, paint(hint, th.Muted))
	}
	if rules >= 2 {
		body = append(body, rule)
	}
	if p.tag == "resume" && p.help != "" {
		if p.hidden && len(vis) > 0 && !p.options[vis[p.selected]].disabled {
			g.archiveSelection = &p.options[vis[p.selected]]
		}
		body = append(body, paint(m.resumeHelp(p, &g, inner, 1+len(body)), th.Muted))
	} else {
		body = append(body, paint(clip(m.askHelp(p, help), inner), th.Muted))
	}
	rows := m.boxFrame(body, pw, min(len(body)+2, maxH), false)
	if p.tag == "resume" && len(vis) > optRows {
		start, size := render.ScrollThumb(len(vis), optRows, p.top)
		for i := 0; i < optRows; i++ {
			mark := render.Variant(i >= start && i < start+size, "┃", "│")
			overlay(rows, []string{render.ScrollbarMark(mark)}, pw-2, g.optionY+i, pw)
		}
	}
	g.h = len(rows)
	if g.editY+g.editRows > g.h-1 {
		g.editRows = max(0, g.h-1-g.editY)
		g.editable = g.editRows > 0
	}
	return rows, g
}

func (p *popup) wrapMessage(width int) []string {
	if p.tag != "tool-hook" {
		return wrapText(p.message, width)
	}
	// Both the review and read-only details start with the literal host and path.
	// Word wrapping could discard significant spaces in the path.
	target, message, _ := strings.Cut(p.message, "\n\n")
	rows := strings.Split(ansi.Hardwrap(render.Clean(target), width, true), "\n")
	return append(rows, wrapText(message, width)...)
}

func (p *popup) reviewActions() bool {
	return p.toggle != nil || p.kind == kindConfirm && (p.tag == "tool-hook" || p.tag == "worktree")
}

// Keep the choices and both actions visible while long details scroll.
func (m *Model) renderReviewActions(p *popup, w, avail int) ([]string, popupGeom) {
	th := m.opts.Theme
	checks := len(p.options) - 2
	cancel, remove := p.options[checks], &p.options[checks+1]
	buttons := ansi.StringWidth(cancel.label) + ansi.StringWidth(remove.label) + 7
	width := min(68, max(w-4, min(w, buttons+4)))
	inner := width - 4
	budget := avail - checks - 4 // frame, title and actions
	remove.disabled = true
	if inner < buttons || budget < 1 {
		return m.compactPopup(p, w, avail, p.visible())
	}
	msg := p.wrapMessage(inner)
	for i, row := range msg {
		msg[i] = paint(row, th.Muted)
	}
	var choices []string
	for i, o := range p.options[:checks] {
		mark, color := "  ", th.Text
		if i == p.selected {
			mark, color = "› ", th.Accent
		}
		row := paint(mark+o.label, color)
		if o.detail != "" {
			if ansi.StringWidth(row)+2+ansi.StringWidth(o.detail) <= inner {
				row += paint("  "+o.detail, th.Muted)
			} else {
				msg = paintWrapped(msg, o.detail, inner, th.Muted)
			}
		}
		choices = append(choices, clip(row, inner))
	}
	body := []string{bold(clip(p.title, inner), th.Text)}
	// Keep warnings next to the controls. On short screens the whole
	// explanation scrolls together, never displacing the buttons.
	var warning []string
	if p.warning != "" {
		warning = paintWrapped(nil, p.warning, inner, th.Warning)
	}
	if len(msg)+len(warning) > budget {
		msg = append(msg, warning...)
		warning = nil
	}
	body = append(body, p.visibleMessage(msg, budget)...)
	remove.disabled = !p.messageEnd
	if checks > 0 && budget > len(msg)+len(warning) {
		body = append(body, "")
	}
	g := popupGeom{w: width, active: true, optionY: 1 + len(body), rows: checks + 1}
	body = append(body, choices...)
	body = append(body, warning...)
	if len(body)+4 <= avail {
		body = append(body, "")
	}
	for i := range len(body) + 1 - g.optionY {
		g.optionLines = append(g.optionLines, render.Variant(i < checks, i, -1))
	}
	g.optionLines = append(g.optionLines, checks)
	hint := ""
	if !p.messageEnd || p.messageTop > 0 {
		hint = m.tr("Shift+↑↓ scroll", "Shift+↑↓ 滚动")
		if (p.tag == "tool-hook" || p.tag == "worktree") && inner-buttons < ansi.StringWidth(hint) {
			keys := "Shift+↑↓"
			if ansi.StringWidth(p.title+" "+keys) > inner {
				keys = "⇧↑↓"
			}
			body[0] = fit(body[0], inner-ansi.StringWidth(keys)) + paint(keys, th.Muted)
			hint = ""
		}
	} else if checks > 0 {
		hint = m.selectionMoveKeys() + m.tr(" move · Space toggle", " 移动 · Space 切换")
	}
	left := inner - buttons
	row := paint(fit(hint, left), th.Muted)
	for i, action := range p.options[checks:] {
		mark, color := "  ", render.Variant(i == 0, th.Text, th.Error)
		if p.selected == checks+i {
			mark, color = "› ", th.Accent
		}
		if action.disabled {
			color = th.Muted
		}
		g.actionButtons[i] = hitRect{x: 2 + ansi.StringWidth(row), y: len(body) + 1, w: ansi.StringWidth(action.label) + 2}
		row += bold(mark+action.label, color)
		if i == 0 {
			row += "   "
		}
	}
	body = append(body, row)
	g.h = len(body) + 2
	return m.boxFrame(body, width, g.h, false), g
}

func (m *Model) boxFrame(body []string, width, height int, sidebar bool) []string {
	kind := render.Variant(sidebar, "sidebar", "popup")
	return frames.Panel{Kind: kind, Width: width, Height: height, Rounded: !sidebar}.Rows(body, m.opts.Theme)
}

func (o option) checkbox(th config.Theme) string {
	if o.checked == nil {
		return ""
	}
	if *o.checked {
		return paint("[✓] ", th.Text)
	}
	return paint("[ ] ", th.Muted)
}

func (o option) displayLabel() string {
	label := line(o.label)
	if o.current {
		label += " ✓"
	}
	for _, d := range []string{line(o.detail), line(o.meta)} {
		if d != "" {
			label += " · " + d
		}
	}
	return label
}

// optionWindow keeps whole options around the selection, retaining the scroll
// position until the selection would leave the viewport.
func optionWindow(lines [][]string, selected, top, budget int) (first, count int) {
	first, end := selected, selected+1
	left := budget - len(lines[selected])
	for first > top && first > 0 && len(lines[first-1]) <= left {
		first--
		left -= len(lines[first])
	}
	for end < len(lines) && len(lines[end]) <= left {
		left -= len(lines[end])
		end++
	}
	for first > 0 && len(lines[first-1]) <= left {
		first--
		left -= len(lines[first])
	}
	return first, end - first
}

// Reading a long question must not change the selected answer.
func (p *popup) visibleMessage(msg []string, budget int) []string {
	n := min(len(msg), budget)
	p.messageTop = min(p.messageTop, len(msg)-n)
	p.messageEnd = p.messageTop+n == len(msg)
	return msg[p.messageTop : p.messageTop+n]
}

// compactPopup omits the frame in tiny panes and shows the filter or
// input, then the selected option (or the title).
func (m *Model) compactPopup(p *popup, w, avail int, vis []int) ([]string, popupGeom) {
	th := m.opts.Theme
	inline := m.cur.ask == p
	h := render.Variant(inline, avail, min(avail, 3))
	if w < 1 || h < 1 {
		return nil, popupGeom{}
	}
	g := popupGeom{w: w, h: h, active: true}
	var rows []string
	if p.hasEdit {
		p.edit.Resize(w, 1)
		g.editable, g.editRows, g.editW = true, 1, w
		rows = append(rows, fit(strings.Split(p.edit.View(), "\n")[0], w))
	}
	reviewRow := p.quest.reviewing() && p.selected < len(p.quest.Questions)
	if inline && p.message != "" && h-len(rows) >= 2 {
		budget := max(1, h-len(rows)-2) // reserve the selected action and help
		msg := p.message
		if reviewRow {
			msg = p.options[p.selected].label
		}
		rows = append(rows, p.visibleMessage(wrapText(msg, w), budget)...)
	}
	text := m.askTitle(p)
	if p.selected < len(vis) && p.kind != kindInput && p.kind != kindEditor && p.kind != kindText {
		o := p.options[vis[p.selected]]
		text = "› " + o.checkbox(th) + line(o.label)
		g.optionY, g.rows, g.first = len(rows), 1, p.selected
	}
	if inline && g.rows == 1 && w > 2 && len(rows) < h {
		parts := wrapText(p.options[vis[p.selected]].displayLabel(), w-2)
		if reviewRow {
			parts = []string{m.tr("Edit answer", "修改答案")}
		}
		n := min(len(parts), max(1, h-len(rows)-1))
		for j, s := range parts[:n] {
			mark := render.Variant(j == 0, "› ", "  ")
			if j+1 == n && n < len(parts) {
				s = ansi.Truncate(s, w-3, "") + "…"
			}
			rows = append(rows, paint(mark+s, th.Accent))
			g.optionLines = append(g.optionLines, p.selected)
		}
	} else {
		rows = append(rows, paint(clip(text, w), th.Accent))
	}
	if inline && len(rows) < h {
		rows = append(rows, paint(clip(m.askHelp(p, ""), w), th.Muted))
	}
	if inline {
		h = min(h, len(rows))
		g.h = h
	}
	return fitRows(rows, w, h), g
}
