package tui

import (
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

type summaryRefresh uint64

type summaryState struct {
	popup *popup // read-only panel, not part of the modal stack
	owner request
	last  time.Time

	pending, timer bool
	dirty, discard bool // one trailing read; a reload also rejects the pending result
}

func (m *Model) hasSummary() bool {
	return m.summaryRegistered("")
}

// An empty ID checks availability rather than a particular card.
func (m *Model) summaryRegistered(id string) bool {
	return slices.ContainsFunc(m.info.PluginWidgets, func(w proto.PluginWidget) bool {
		return w.Kind == "summary" && (id == "" || id == w.ID) &&
			config.IsPluginWidget(config.CardPrefix+w.ID) && m.widgetTitle(w) != ""
	})
}

func (m *Model) openSummary() tea.Cmd {
	if !m.hasSummary() {
		return m.notice(m.tr("No summary plugins", "暂无摘要插件"))
	}
	if !m.requireSession() {
		return nil
	}
	t := m.cur
	if !t.ready || m.conn == nil {
		return m.warn(m.tr("Syncing the session, please wait", "正在同步会话，请稍候"))
	}
	if m.currentSummary() != nil {
		return m.refreshSummary(false)
	}
	m.pluginSeq++
	m.summary = &summaryState{
		popup: m.summaryPopup(nil, m.tr("Loading…", "加载中…")),
		owner: request{method: proto.MethodSessionSummary, pluginSeq: m.pluginSeq,
			tab: t.id, session: t.session, epoch: t.epoch, logicalID: t.logicalID},
	}
	return m.readSummary(m.summary)
}

func (m *Model) summaryPopup(cards []view.PluginCard, message string) *popup {
	var doc view.PluginView
	for _, card := range cards {
		blocks := card.Blocks
		if len(blocks) == 0 && card.Text != "" {
			blocks = []view.DisplayBlock{{Kind: "text", Text: card.Text}}
		}
		doc.Blocks = append(doc.Blocks, view.DisplayBlock{Kind: "section", Key: card.ID, Label: line(card.Title), Blocks: blocks})
	}
	if len(doc.Blocks) == 0 {
		doc.Blocks = []view.DisplayBlock{{Kind: "text", Text: message}}
	}
	return m.pluginViewPopup(m.cur, &doc, false)
}

func (m *Model) clearSummary(t *tab) {
	if m.summary != nil && m.summary.owner.tab == t.id {
		m.summary = nil
	}
}

func (m *Model) currentSummary() *summaryState {
	if s := m.summary; s != nil {
		r, t := s.owner, m.cur
		if t == nil || m.requestTab(r) != t || !t.ready || t.epoch != r.epoch || t.logicalID != r.logicalID || m.conn == nil {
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
	if render.TimerVisible(d.blocksLive, d.top, d.height) {
		l.pluginTimer = true
	}
	g := popupGeom{x: w - width, y: 1, w: width, h: d.height + 2, active: true,
		optionLeft: inset, optionRight: width - inset, optionY: 1, rows: d.height}
	l.summary = g
	box := make([]string, g.h)
	dim := m.opts.Theme.Dim
	rule, edge := strings.Repeat("─", width-2), paint("│", dim)
	box[0], box[g.h-1] = paint("╭"+rule+"╮", dim), paint("╰"+rule+"╯", dim)
	for i := range d.height {
		line := rowAt(d.blocks, d.top+i)
		if m.cur.snapshot.Meta.Busy {
			line = render.AnimateLoadingRow(d.blocksLoading, d.top+i, line, m.frame)
		}
		box[i+1] = edge + pad + fit(line, d.width) + pad + edge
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
	if reload {
		if !m.hasSummary() {
			m.summary = nil
			return m.notice(m.tr("No summary plugins", "暂无摘要插件"))
		}
		s.popup = m.summaryPopup(nil, m.tr("Loading…", "加载中…"))
		s.discard = s.pending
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
		message := m.tr("No summary for this session", "当前会话暂无摘要")
		if msg.Error != nil || err != nil || result.Revision < r.version {
			result.Cards = nil
			message = m.tr("Summary unavailable\nReopen /summary to retry", "摘要加载失败\n重新打开 /summary 重试")
		}
		result.Cards = slices.DeleteFunc(result.Cards, func(card view.PluginCard) bool {
			return card.ID == "" || !m.summaryRegistered(card.ID)
		})
		next := m.summaryPopup(result.Cards, message)
		if len(result.Cards) != 0 {
			next.restorePanel(s.popup)
		}
		s.popup = next
	}
	if s.dirty {
		return m.refreshSummary(false)
	}
	return nil
}
