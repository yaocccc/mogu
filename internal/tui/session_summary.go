package tui

import (
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/maputil"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

type summaryRefresh uint64

// Only presentation choices outlive a popup, never cards or requests.
type summaryPrefs struct {
	pinned, hidden, reopen bool
	folds                  map[string]bool
}

type summaryState struct {
	prefs *summaryPrefs
	popup *popup // read-only panel, not part of the modal stack
	owner request
	last  time.Time

	cards                              []view.PluginCard
	tasks, loading                     []proto.SessionSummary
	tasksDirty, taskError, pluginError bool

	pending, timer bool
	dirty, discard bool // one trailing read; a reload also rejects the pending result
}

func (m *Model) summaryWidget(w proto.PluginWidget) bool {
	return w.Kind == "summary" && pluginWidgetID.MatchString(w.ID) && m.widgetTitle(w) != ""
}

func (m *Model) hasSummary() bool {
	return slices.ContainsFunc(m.info.PluginWidgets, m.summaryWidget)
}

func (m *Model) summaryAvailable() bool {
	return m.hasSummary() || m.cur != nil && m.cur.logicalID != "" && !m.cur.isChild()
}

func (m *Model) summaryReady() bool {
	return m.cur != nil && m.cur.ready && m.cur.session != "" && m.conn != nil
}

// A draft owns its choices until its first send supplies a logical ID.
// Subsequent rebindings look up the destination's choices instead.
func (m *Model) summaryPreferences(t *tab) *summaryPrefs {
	if t.logicalID == "" {
		return t.draftSummary
	}
	if t.draftSummary != nil {
		if m.summaryByID[t.logicalID] == nil {
			maputil.Put(&m.summaryByID, t.logicalID, t.draftSummary)
		}
		t.draftSummary = nil
	}
	return m.summaryByID[t.logicalID]
}

// An unbound popup starts reading only after its own tab has subscribed.
func (m *Model) ensureSummary() tea.Cmd {
	if s := m.currentSummary(); s != nil {
		if s.owner.session == "" && m.summaryReady() {
			return m.refreshSummary(false)
		}
	} else if m.cur != nil {
		if p := m.summaryPreferences(m.cur); p != nil && (p.pinned && !p.hidden || p.reopen && m.summaryReady()) && m.summaryAvailable() {
			return m.openSummary()
		}
	}
	return nil
}

func (m *Model) openSummary() tea.Cmd {
	if !m.summaryAvailable() {
		return m.notice(m.tr("No summary plugins", "暂无摘要插件"))
	}
	if m.cur == nil {
		return nil
	}
	if m.currentSummary() == nil {
		p := m.summaryPreferences(m.cur)
		if p == nil {
			p = &summaryPrefs{folds: make(map[string]bool)}
			if m.cur.logicalID == "" {
				m.cur.draftSummary = p
			} else {
				maputil.Put(&m.summaryByID, m.cur.logicalID, p)
			}
		}
		p.hidden, p.reopen = false, false
		m.pluginSeq++
		m.summary = &summaryState{
			prefs: p,
			owner: request{method: proto.MethodSessionSummary, pluginSeq: m.pluginSeq, tab: m.cur.id},
		}
	}
	return m.refreshSummary(false)
}

func (m *Model) summaryMessage(message string) *popup {
	doc := view.PluginView{Blocks: []view.DisplayBlock{{Kind: "text", Text: message}}}
	return m.pluginViewPopup(m.cur, &doc, false)
}

// Only drafts and successful reads can supply empty sections.
func (m *Model) showSummary(s *summaryState, cards []view.PluginCard) {
	s.cards = cards
	allowEmpty := !s.pluginError && (s.owner.session != "" || m.cur.draftOnly())
	byID := make(map[string]view.PluginCard, len(cards))
	for _, card := range cards {
		byID[card.ID] = card
	}
	var doc view.PluginView
	counts := make(map[string]int)
	if s.owner.logicalID != "" && !m.cur.isChild() {
		if section := m.taskSection(s); len(section.Blocks) > 0 {
			counts[section.Key] = len(section.Blocks)
			doc.Blocks = append(doc.Blocks, section)
		}
	}
	for _, w := range m.info.PluginWidgets {
		if !m.summaryWidget(w) {
			continue
		}
		card, live := byID[w.ID]
		if !live {
			if !allowEmpty || w.EmptyText == "" {
				continue
			}
			card = view.PluginCard{Title: m.widgetTitle(w), Text: w.EmptyText}
			if w.CountRows {
				counts[w.ID] = 0
			}
		} else if w.CountRows && len(card.Blocks) == 1 && card.Blocks[0].Kind == "list" {
			list := card.Blocks[0]
			counts[w.ID] = len(list.Rows) + list.Omitted
		}
		blocks := card.Blocks
		if len(blocks) == 0 && card.Text != "" {
			blocks = []view.DisplayBlock{{Kind: "text", Text: card.Text}}
		}
		doc.Blocks = append(doc.Blocks, view.DisplayBlock{Kind: "section", Key: w.ID, Label: line(card.Title), Blocks: blocks})
	}
	if s.taskError || s.pluginError {
		text := m.tr("Summary unavailable\nReopen /summary to retry", "摘要加载失败\n重新打开 /summary 重试")
		doc.Blocks = append(doc.Blocks, view.DisplayBlock{Kind: "section", Key: ":error", Label: m.tr("Unavailable", "加载失败"), Blocks: []view.DisplayBlock{{Kind: "text", Text: text}}})
	}
	if len(doc.Blocks) == 0 {
		s.popup = m.summaryMessage(m.tr("No summary for this session", "当前会话暂无摘要"))
		return
	}
	next := m.pluginViewPopup(m.cur, &doc, false)
	next.panel.summaryCounts = counts
	if s.popup != nil {
		next.restorePanel(s.popup)
	}
	next.panel.bindSummaryFolds(s.prefs.folds)
	s.popup = next
}

func (m *Model) clearSummary(t *tab) {
	if s := m.summary; s != nil && s.owner.tab == t.id {
		// A draft's first handle and epoch don't invalidate local sections.
		if s.owner.session == "" && t.session != "" {
			return
		}
		m.summary = nil
	}
}

func (m *Model) currentSummary() *summaryState {
	if s := m.summary; s != nil {
		r, t := s.owner, m.cur
		if t == nil || m.requestTab(r) != t || s.prefs != m.summaryPreferences(t) ||
			r.session != "" && (!m.summaryReady() || t.epoch != r.epoch || t.logicalID != r.logicalID) {
			m.summary = nil
		}
	}
	return m.summary
}

// Overlay only transcript rows. Leave the header, inline question and
// completions reachable; a tiny viewport can hide the panel without closing it.
func (m *Model) overlaySummary(rows []string, w int) {
	s := m.currentSummary()
	if s == nil || m.inspectorFullscreen() {
		return
	}
	l := &m.lay
	bottom := l.bodyTop + l.bodyHeight
	if l.ask.active && l.ask.y+l.ask.h > l.bodyTop {
		bottom = min(bottom, l.ask.y)
	}
	width, height := min(36, w), min(len(rows)/2, bottom-1)
	if width < 3 || height < 3 {
		return
	}
	// Keep one content cell even if the terminal can only fit the borders.
	pad := " "
	if width < 5 {
		pad = ""
	}
	inset := 1 + len(pad)
	d := s.popup.panel
	m.layoutPanelBlocks(d, width-2*inset, time.Now().Add(m.skew), true)
	d.height = max(1, min(height-2, len(d.blocks)))
	d.scrollList(0)
	d.restoreFocus()
	if render.TimerVisible(d.blocksLive, d.top, d.height) {
		l.pluginTimer = true
	}
	w = max(w, l.paneX+l.paneW-l.mainX)
	g := popupGeom{x: w - width, y: 1, w: width, h: d.height + 2, active: true,
		optionLeft: inset, optionRight: width - inset, optionY: 1, rows: d.height}
	l.summary = g
	dim := m.opts.Theme.Dim
	content := make([]string, d.height)
	for i := range d.height {
		content[i] = render.At(d.blocks, d.top+i)
	}
	if b, ok := d.currentControl(); ok && d.focused {
		content[b.Y-d.top] = fit("› "+content[b.Y-d.top], width-2*inset)
	}
	box := plainBox(content, width, pad, dim)
	if m.side.pointerKnown && m.pointerInteractive() && g.contains(m.side.pointerX-l.mainX, m.side.pointerY) {
		label := render.Variant(s.prefs.pinned, "unpin", "pin")
		if ansi.StringWidth(label)+4 > width {
			label = render.Variant(s.prefs.pinned, "−", "+")
		}
		if width >= 5 {
			label = " " + label + " "
		}
		n := ansi.StringWidth(label)
		l.summaryPin = hitRect{x: w - n - 1, y: g.y, w: n}
		box[0] = paint("╭"+strings.Repeat("─", width-2-n), dim) + paint(label, m.opts.Theme.Accent) + paint("╮", dim)
	}
	overlay(rows, box, g.x, g.y, w)
}

// plugins.changed can mean a reload even without new widget metadata.
// Ordinary patches only dirty the next read, never restart the timer.
func (m *Model) refreshSummary(reload bool) tea.Cmd {
	s := m.currentSummary()
	if s == nil {
		return nil
	}
	if reload && !m.summaryAvailable() {
		m.summary = nil
		return m.notice(m.tr("No summary plugins", "暂无摘要插件"))
	}
	if !m.summaryReady() {
		if s.popup == nil || reload {
			m.showSummary(s, nil)
		}
		return nil
	}
	if reload || s.owner.session == "" {
		s.tasksDirty = s.tasksDirty || s.owner.session == ""
		t := m.cur
		s.owner.session, s.owner.epoch, s.owner.logicalID = t.session, t.epoch, t.logicalID
		loading := m.summaryMessage(m.tr("Loading…", "加载中…"))
		if s.popup != nil {
			loading.panel.state.Folds = s.popup.panel.state.Folds
		}
		s.popup = loading
		s.discard = s.pending
		if !m.hasSummary() {
			s.pluginError, s.timer = false, false
			m.showSummary(s, nil)
			return m.readSummaryTasks()
		}
	}
	if !m.hasSummary() {
		return nil
	}
	if s.pending {
		s.dirty = true
		return nil
	}
	if s.timer {
		return nil
	}
	if wait := time.Until(s.last.Add(250 * time.Millisecond)); wait > 0 {
		s.timer = true
		id := summaryRefresh(s.owner.pluginSeq)
		return tea.Tick(wait, func(time.Time) tea.Msg { return id })
	}
	return m.readSummary(s)
}

func (m *Model) readSummary(s *summaryState) tea.Cmd {
	r := s.owner
	s.pending, s.last = true, time.Now()
	s.timer, s.dirty, s.discard = false, false, false
	r.version = m.cur.snapshot.Revision
	return m.call(r, proto.SessionSummaryParams{Session: r.session, BindingEpoch: &r.epoch})
}

func (m *Model) summaryReply(r request, msg client.Message) tea.Cmd {
	s := m.currentSummary()
	if s == nil || s.owner.pluginSeq != r.pluginSeq {
		return nil
	}
	s.pending = false
	if !s.discard {
		// Compare against the revision at dispatch, not the moving stream
		// head. Patches during this read already guarantee one trailing read.
		result, err := decode[proto.SessionSummaryResult](msg.Result)
		s.pluginError = msg.Error != nil || err != nil || result.Revision < r.version
		m.showSummary(s, result.Cards)
	}
	if s.dirty && s.discard {
		return m.refreshSummary(false)
	}
	if s.dirty {
		return tea.Batch(m.readSummaryTasks(), m.refreshSummary(false))
	}
	return m.readSummaryTasks()
}
