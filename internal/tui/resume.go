package tui

import (
	"maps"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/render"
)

func (m *Model) resumeRow(o option, width int, cursor bool, shortCols ...int) string {
	th := m.opts.Theme
	label := line(o.label)
	if o.disabled {
		return "  " + paint(clip(label, width-2), th.Muted)
	}

	// The cursor follows navigation; the check stays on the viewed session.
	tail := ""
	if width >= 10 {
		tail = render.Variant(o.current, paint(" ✓", th.Accent), "  ") + "  "
	}
	space := width - 2 - ansi.StringWidth(tail)
	// Keep six title cells before showing a complete timestamp.
	if o.meta != "" && space >= 6+2+ansi.StringWidth(o.meta) {
		tail = "  " + paint(o.meta, th.Muted) + tail
		space -= 2 + ansi.StringWidth(o.meta)
	}
	shortCol := 0
	if len(shortCols) > 0 {
		shortCol = shortCols[0]
	} else if o.short != "" {
		shortCol = min(3, ansi.StringWidth(line(o.short)))
	}
	prefix := ""
	if shortCol > 0 && space >= shortCol+1+6 {
		short := ansi.Truncate(line(o.short), shortCol, "")
		pad := max(0, shortCol-ansi.StringWidth(short)) + 1
		if short != "" {
			prefix = paint(short, th.Muted)
		}
		prefix += strings.Repeat(" ", pad)
		space -= shortCol + 1
	}
	text := ansi.Truncate(label, space, "…")
	title := paint(text, th.Text)
	if left := space - ansi.StringWidth(text) - 2; left >= 3 && o.detail != "" {
		title += "  " + paint(ansi.Truncate(line(o.detail), left, "…"), th.Muted)
	}
	content := prefix + fit(title, space) + tail
	if cursor {
		return render.ActiveSessionRow(content, width, th)
	}
	return "  " + content
}

const resumeGap = "   "

func (m *Model) resumeActions(p *popup) (enter, action, remove string) {
	remove = m.tr("^D delete", "^D 删除")
	if p.hidden {
		return m.tr("⏎ restore+open", "⏎ 恢复并打开"), m.tr("^R restore", "^R 恢复"), remove
	}
	return m.tr("⏎ open", "⏎ 打开"), m.tr("^R rename", "^R 重命名"), remove
}

func (m *Model) resumeHint(p *popup) string {
	// A filtered-out page with a cursor is not the end of the list.
	if n := len(p.resumePages); n > 0 && !p.resumePages[n-1].waiting && p.nextPage != "" && len(p.options) == 1 && p.options[0].disabled {
		p.options[0].label = m.tr("Scroll down to load more", "向下滚动加载更多")
	}
	enter, action, remove := m.resumeActions(p)
	keys := []string{enter, m.tr("tab scope", "tab 范围"), action, remove, m.tr("esc close", "esc 关闭")}
	return strings.Join(keys, resumeGap)
}

// All scopes use the same shortcuts row. Fit it before measuring the clickable
// archive actions so the text and hit areas also agree on narrow screens.
func (m *Model) resumeHelp(p *popup, g *popupGeom, width, y int) string {
	enter, action, remove := m.resumeActions(p)
	prefix := ""
	available := width
	if len(p.resumePages) != 0 {
		for _, page := range p.resumePages {
			if page.pending {
				if strings.TrimSpace(p.edit.Value()) == "" {
					prefix += m.tr("Loading titles…  ", "加载标题中…  ")
				} else {
					prefix += m.tr("Searching…  ", "搜索中…  ")
				}
				break
			}
		}
		width -= ansi.StringWidth(prefix)
	}
	text := p.help
	if ansi.StringWidth(text) > width {
		text = enter + "  tab  " + action + "  " + remove + "  esc"
		if ansi.StringWidth(text) > width {
			text = action + resumeGap + remove
		}
		if ansi.StringWidth(text) > width {
			action, remove = "^R", "^D"
			text = action + resumeGap + remove
		}
	}
	text = clip(prefix+text, available)
	if g.archiveSelection != nil {
		hit := func(label string) hitRect {
			before, _, found := strings.Cut(text, label)
			if !found {
				return hitRect{}
			}
			return hitRect{2 + ansi.StringWidth(before), y, ansi.StringWidth(label)}
		}
		g.restore, g.remove = hit(action), hit(remove)
	}
	return text
}

type resumeSearch struct{ version uint64 }

func resumeEdited(m *Model, p *popup) tea.Cmd {
	// Invalidate the previous query immediately, not when the timer fires.
	m.popupVersion++
	p.version = m.popupVersion
	p.resumePages, p.nextPage, p.resumeCheck = nil, "", nil
	p.resumeBusy, p.resumeDirty, p.resumeRestart = true, false, false
	p.options = []option{{label: m.tr("Searching…", "搜索中…"), disabled: true}}
	p.help = m.resumeHint(p)
	msg := resumeSearch{p.version}
	return tea.Tick(180*time.Millisecond, func(time.Time) tea.Msg { return msg })
}

// resumeAhead is how close to the last loaded row downward navigation
// must come before the next page is requested.
const resumeAhead = 3

// resumeScrolled fetches the next page after moving down near the end of the
// loaded rows. A request in flight absorbs further scrolling; nothing is
// queued, so repeated wheel events cannot chain several pages.
func (m *Model) resumeScrolled(p *popup, delta int) tea.Cmd {
	if delta <= 0 || p == nil || p.tag != "resume" || p.nextPage == "" || p.resumeBusy || p.selected < len(p.visible())-resumeAhead {
		return nil
	}
	if n := len(p.resumePages); n > 0 && p.resumePages[n-1].waiting {
		return nil
	}
	p.resumeRestart = false
	return m.resumePage(p, p.nextPage)
}

// Live writers own their visibility; other sessions may carry an archive
// overlay until a fresh list confirms a restore.
func (m *Model) resumeHiddenIDs() map[string]bool {
	ids := make(map[string]bool, len(m.hidden))
	maps.Copy(ids, m.hidden)
	for id, p := range m.parents {
		if p.visibility != parentVisible {
			ids[id] = true
		}
	}
	for _, row := range m.running {
		if row.Hidden && row.LogicalID != "" {
			ids[row.LogicalID] = true
		}
	}
	return ids
}

// A live snapshot or parent lookup can confirm an archive after the picker
// has moved on. Compact the displayed pages without changing their cursors.
func (m *Model) pruneResume() {
	p := m.findPopup("resume")
	if p == nil || p.hidden || len(p.options) == 0 {
		return
	}
	hidden := m.resumeHiddenIDs()
	archived := func(o option) bool {
		row, ok := o.data.(proto.SessionSummary)
		return ok && hidden[row.LogicalID]
	}
	if len(hidden) == 0 || !slices.ContainsFunc(p.options, archived) {
		return
	}
	selected, _ := p.chosen()
	options := p.options
	p.options = options[:0]
	start := 0
	for i, page := range p.resumePages {
		p.options = append(p.options, slices.DeleteFunc(options[start:page.start], archived)...)
		p.resumePages[i].start = len(p.options)
		start = page.start
	}
	p.options = append(p.options, slices.DeleteFunc(options[start:], archived)...)
	m.showResumeOptions(p, selected.value)
}

// A change event can be a title update for a different client. Revalidate
// the last cursor rather than losing the user's place or replaying every
// page. A changed membership invalidates that cursor (list_changed).
func (m *Model) refreshChangedResume() tea.Cmd {
	p := m.findPopup("resume")
	if p == nil || !p.resumeDirty || p.resumeBusy || p.resumeCheck != nil {
		return nil
	}
	p.resumeDirty = false
	if len(p.resumePages) == 0 {
		return m.refreshResume()
	}
	m.popupVersion++
	p.version = m.popupVersion
	return m.resumePage(p, p.resumePages[len(p.resumePages)-1].cursor)
}

// Only the first collision gets an immediate retry. If another hint
// overtakes it, publish the page and rendezvous with the debounced history
// head. Either reply can arrive first; neither waits for a quiet daemon.
type resumeCheck struct {
	cursor  string
	version uint64
	head    []proto.SessionSummary
	omitted map[string]bool // confirmed hides already removed from the picker
}

func (m *Model) recheckResume(p *popup, cursor string) tea.Cmd {
	cmd := m.resumePage(p, cursor)
	p.resumeCheck = &resumeCheck{cursor: cursor}
	return cmd
}

func (m *Model) resumeHead(rows []proto.SessionSummary) tea.Cmd {
	p := m.findPopup("resume")
	if p == nil || !p.resumeDirty || p.resumeCheck == nil {
		return nil
	}
	p.resumeCheck.version, p.resumeCheck.head = m.historyVersion, rows
	return m.finishResumeCheck(p)
}

func (m *Model) finishResumeCheck(p *popup) tea.Cmd {
	c := p.resumeCheck
	if p.resumeBusy || c.version != m.historyVersion {
		return nil
	}
	p.resumeCheck, p.resumeDirty = nil, false
	// Only the original cursor can authenticate a continuation's prefix.
	// A search may gain matches even if every current hit has a title.
	if c.cursor != "" || len(p.resumePages) != 1 || p.resumePages[0].waiting ||
		p.hidden || p.resumeBackend != "" || strings.TrimSpace(p.edit.Value()) != "" {
		return m.recheckResume(p, c.cursor)
	}
	// A matching ordinary head can save a read. Compare both directions:
	// a missing or additional row calls for a refresh, not an archive.
	hidden := m.resumeHiddenIDs()
	visible := 0
	for _, current := range c.head {
		if hidden[current.LogicalID] || c.omitted[current.LogicalID] {
			continue
		}
		visible++
		if current.LogicalID == "" || !slices.ContainsFunc(p.options, func(o option) bool {
			row, ok := o.data.(proto.SessionSummary)
			row.LastUserAt = current.LastUserAt // only ByLastUser supplies it
			return ok && row == current
		}) {
			return m.recheckResume(p, c.cursor)
		}
	}
	if visible != len(p.options) {
		return m.recheckResume(p, c.cursor)
	}
	return nil
}

// Replace a refreshed page in place. Only revisit earlier pages that still
// lack titles; a query's pending flag covers its entire search scope.
func (p *popup) mergeResumePage(cursor string, v proto.SessionsListResult, options []option) int {
	at := slices.IndexFunc(p.resumePages, func(page sessionPage) bool { return page.cursor == cursor })
	// An invalid cursor must not duplicate a page on further scrolling.
	if v.Next != "" {
		prior := p.resumePages
		if at >= 0 {
			prior = prior[:at]
		}
		if v.Next == cursor || slices.ContainsFunc(prior, func(page sessionPage) bool { return page.cursor == v.Next }) {
			v.Next = ""
		}
	}
	waiting := waitingForTitles(v)
	if waiting {
		// Keep the cursor so sessions.changed can retry it, but expose
		// neither the incomplete options nor a route to a further page.
		options, v.Next = nil, cursor
	}
	existed := at >= 0
	var truncated bool
	at, truncated = mergeSessionPage(&p.resumePages, &p.options, at, cursor, v.Next, v.TitlesPending, waiting, options)
	if truncated {
		p.nextPage = v.Next
	}
	if !existed {
		return -1
	}
	if !v.TitlesPending || strings.TrimSpace(p.edit.Value()) == "" {
		for i := at - 1; i >= 0; i-- {
			if p.resumePages[i].pending {
				return i
			}
		}
	}
	return -1
}
