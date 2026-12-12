package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

// "Fork from here" follows pi-goui internal/core/ui/fork_view.go and fork.go:
// hovering a user message reveals a button on its header; a click asks the
// daemon (session.fork) to copy the conversation up to the end of that turn
// into a new session file, which then opens cold in a new tab. The source
// tab, its Pi and its draft are untouched. The button is only an overlay on
// the drawn rows, never part of the document, so copying a message never
// copies it. /fork and app.session.fork (unbound by default) offer the same
// through a list of turns.

const actFork = "fork"

func (m *Model) forkButton() string { return m.tr("[Fork from here]", "[从此轮fork]") }

// forkTarget returns the user item ID whose header button is revealed while
// the pointer is at screen cell (x, y), and the button in screen
// coordinates. Like pi-goui, hovering anywhere on the message reveals it.
func (m *Model) forkTarget(x, y int) (string, hitRect, bool) {
	t, l := m.cur, m.lay
	w := ansi.StringWidth(m.forkButton())
	if t == nil || t.session == "" || t.forking || m.sel.dragging || !m.pointerInteractive() || m.height < 8 || l.mainW < w+8 ||
		l.fullSide || m.inspectorFullscreen() || m.showDashboard(t) {
		return "", hitRect{}, false
	}
	mx := x - l.mainX
	if mx < 0 || mx >= l.mainW || y < l.bodyTop || y >= l.bodyTop+l.bodyHeight {
		return "", hitRect{}, false
	}
	// Covered cells: the toast, the model panel, a sidebar tooltip that
	// reaches into the pane, and the tool inspector.
	if l.toast.contains(mx, y) || m.footerPointer(t, mx, y) || m.inspectorContains(x, y) {
		return "", hitRect{}, false
	}
	if box, ok := m.sidebarTooltipBox(); ok && box.contains(x, y) {
		return "", hitRect{}, false
	}
	row := t.offset + y - l.bodyTop
	i := blockAtOrBefore(t.doc.Blocks, row)
	if i < 0 {
		return "", hitRect{}, false
	}
	b := t.doc.Blocks[i]
	if b.Role != "user" || b.ID == echoID || row >= b.End {
		return "", hitRect{}, false
	}
	// The header is the bubble's top border (a narrow pane has none: the
	// first row then carries the button).
	header := b.Start
	_, _, minimal := render.MessageColumns(t.docWidth, m.opts.Theme)
	if !minimal {
		for r := b.Start; r < min(b.End, b.Start+2, t.doc.LineCount()); r++ {
			if strings.ContainsAny(ansi.Strip(t.doc.Line(r)), "╭┌") {
				header = r
				break
			}
		}
	}
	if header < t.offset || header >= t.offset+l.bodyHeight || header >= t.doc.LineCount() {
		return "", hitRect{}, false
	}
	// On short (right-aligned) bubbles use the empty left gutter; otherwise
	// cover the decorative top border right of the title.
	raw := t.doc.Line(header)
	line := ansi.Strip(raw)
	left := ansi.StringWidth(line) - ansi.StringWidth(strings.TrimLeft(line, " "))
	if minimal {
		// Borderless bubbles may start with painted padding spaces: only the
		// unstyled spaces before the row's first escape are outside it.
		left = len(raw) - len(strings.TrimLeft(raw, " "))
	}
	bx := l.mainW - w - 1
	if left >= w+1 {
		bx = left - w - 1
	} else if minimal {
		// No room outside: use the title row's free cells, keeping one cell
		// to the title and to the bubble's right edge.
		titleEnd := ansi.StringWidth(strings.TrimRight(line, " "))
		bx = ansi.StringWidth(line) - w - 1
		if bx <= titleEnd || bx < 0 {
			return "", hitRect{}, false
		}
	}
	rect := hitRect{x: l.mainX + bx, y: header - t.offset + l.bodyTop, w: w}
	if m.inspectorContains(rect.x, rect.y) || m.inspectorContains(rect.x+w-1, rect.y) {
		return "", hitRect{}, false
	}
	return b.ID, rect, true
}

// overlayFork draws the revealed button over the visible transcript rows
// (main-pane coordinates, starting at the body's first row).
func (m *Model) overlayFork(rows []string) {
	if !m.side.pointerKnown {
		return
	}
	_, rect, ok := m.forkTarget(m.side.pointerX, m.side.pointerY)
	if !ok {
		return
	}
	i := rect.y - m.lay.bodyTop
	if i < 0 || i >= len(rows) {
		return
	}
	x := rect.x - m.lay.mainX
	row := rows[i]
	label := paint(m.forkButton(), m.inspectorButtonColor(rect))
	// Over a painted bubble title row the covered cells are blank padding:
	// keep their own styling (its background) and only swap in the text.
	if cells := ansi.Cut(row, x, x+rect.w); ansi.Strip(cells) == strings.Repeat(" ", rect.w) && strings.Contains(cells, strings.Repeat(" ", rect.w)) {
		label = strings.Replace(cells, strings.Repeat(" ", rect.w), label, 1)
	}
	rows[i] = backdrop(row, 0, x) + label + backdrop(row, x+rect.w, max(x+rect.w, ansi.StringWidth(row)))
}

// forkClick forks when the click is on a revealed button.
func (m *Model) forkClick(x, y int) (tea.Cmd, bool) {
	id, rect, ok := m.forkTarget(x, y)
	if !ok || !rect.contains(x, y) {
		return nil, false
	}
	return m.requestFork(m.cur, id), true
}

// lastUserID is the newest user item of the transcript.
func lastUserID(items []view.Item) string {
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].Role == "user" {
			return items[i].ID
		}
	}
	return ""
}

// requestFork asks the daemon to fork t at user item entry. There is no
// confirmation (pi-goui); one request per tab is in flight at a time and a
// result that never arrives is not retried.
func (m *Model) requestFork(t *tab, entry string) tea.Cmd {
	if m.routes && t != nil && (t.meta().File == "" || t.meta().ActiveRoute != "" && t.meta().ActiveRoute != t.meta().SelectedRoute) {
		m.warn(m.tr("This binding does not support Pi fork", "当前绑定不支持 Pi 分叉"))
		return nil
	}
	if t == nil || t.forking {
		return nil
	}
	if t.session == "" {
		m.warn(m.tr("A draft cannot be forked; send a message to create the session first", "草稿无法分叉，请先发送消息创建会话"))
		return nil
	}
	if t.file == "" && t.meta().File == "" {
		m.warn(m.tr("This session is not saved yet and cannot be forked", "当前会话尚未保存，无法创建分支"))
		return nil
	}
	// The daemon checks this too; saying so here saves a round trip.
	if t.meta().Busy && entry == lastUserID(t.snapshot.Items) {
		m.warn(m.forkReason(proto.ForkBusyTurn, ""))
		return nil
	}
	if m.conn == nil {
		m.warn(m.tr("Not connected to the daemon · request not sent", "未连接 daemon · 请求未发送"))
		return nil
	}
	m.forkVersion++
	t.forking, t.forkVersion = true, m.forkVersion
	return m.call(request{method: proto.MethodSessionFork, session: t.session, tab: t.id, version: t.forkVersion, action: actFork},
		proto.SessionForkParams{Session: t.session, Entry: entry})
}

// forkOwner is the tab still waiting for this fork reply; nil drops it.
func (m *Model) forkOwner(r request) *tab {
	t := m.byID(r.tab)
	if t == nil || !t.forking || t.forkVersion != r.version || t.session != r.session {
		return nil
	}
	t.forking = false
	return t
}

// forkReady opens the new session in a new tab and focuses it. A reply for
// a tab closed or rebound meanwhile only leaves the file in the history,
// like pi-goui: no tab opens for a stale source.
func (m *Model) forkReady(r request, v proto.SessionForked) tea.Cmd {
	t := m.forkOwner(r)
	if t == nil || v.File == "" {
		return nil
	}
	if v.Turn > 0 {
		m.notice(fmt.Sprintf(m.tr("Forked from turn %d", "已从第 %d 轮创建分支"), v.Turn))
	}
	return tea.Batch(m.openFork(t, v), m.refreshLater())
}

// openFork opens the fork's file cold in a new tab (session.open starts no
// Pi). A tab already showing the file is focused instead.
func (m *Model) openFork(source *tab, v proto.SessionForked) tea.Cmd {
	if ex := m.byFile(v.File); ex != nil {
		return m.activate(ex)
	}
	cwd := v.Cwd
	if cwd == "" {
		cwd = source.cwd
	}
	nt := m.addTab(cwd)
	nt.file, nt.explicit = v.File, true
	m.resetView(nt)
	return tea.Batch(m.activate(nt), m.reopen(nt))
}

// forkFailed explains a refused fork in the UI language. It never treats
// the error as a lost session: the source tab stays as it is.
func (m *Model) forkFailed(r request, e *proto.Error) {
	if m.forkOwner(r) == nil {
		return
	}
	switch e.Code {
	case proto.CodeUnknownMethod:
		m.warn(m.tr("This daemon does not support forking; upgrade mogud", "当前 daemon 不支持分叉，请升级 mogud"))
	case proto.CodeReadOnly:
		m.warn(m.tr("Another process is writing this session; it cannot be forked now · ", "会话正被其他进程写入，暂时无法分叉 · ") + e.Message)
	case proto.CodeUnknown:
		m.fail(m.tr("Fork result unknown; not retried. Check the history list before trying again · ", "分叉结果未知，未自动重试；请先查看历史列表再决定是否重试 · ") + e.Message)
	case proto.CodeUnavailable:
		m.fail(m.forkReason(e.Reason, e.Message))
	default:
		m.fail(m.tr("Fork failed ("+e.Code+"): ", "创建分支失败（"+e.Code+"）：") + e.Message)
	}
}

// forkReason is the localized text of a session.fork Error.Reason; the
// backend detail is kept untranslated where it helps.
func (m *Model) forkReason(reason, detail string) string {
	switch reason {
	case proto.ForkBusyTurn:
		return m.tr("That turn is still running; fork it after the run ends", "该轮仍在运行，请等本轮结束后再分叉")
	case proto.ForkIncompleteReply:
		return m.tr("The reply of that turn did not finish; it cannot be forked", "该轮的助手回复未完成，无法分叉")
	case proto.ForkChanged:
		return m.tr("The conversation changed meanwhile; choose the turn again", "对话已变化，请重新选择要分叉的轮次")
	case proto.ForkNoTurn:
		return m.tr("That turn is not in the current conversation", "当前对话中找不到该轮")
	}
	text := m.tr("Fork failed: reading or writing the session failed", "创建分支失败：读取或写入会话失败")
	if detail != "" {
		text += " · " + detail
	}
	return text
}

// forkChoice is one row of the /fork list.
type forkChoice struct {
	id, text, reply string
	turn            int
}

// forkChoices lists the user turns, newest first, each with the latest
// non-empty assistant reply of its turn (pi-goui forkChoices).
func forkChoices(items []view.Item) []forkChoice {
	var out []forkChoice
	for _, it := range items {
		switch {
		case it.Role == "user":
			out = append(out, forkChoice{id: it.ID, text: it.Text, turn: len(out) + 1})
		case it.Role == "assistant" && len(out) > 0 && strings.TrimSpace(it.Text) != "":
			out[len(out)-1].reply = it.Text
		}
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

// openForkPicker lists the focused session's turns (/fork and
// app.session.fork); choosing one forks it.
func (m *Model) openForkPicker() tea.Cmd {
	t := m.cur
	if t.session == "" {
		m.warn(m.tr("A draft cannot be forked; send a message to create the session first", "草稿无法分叉，请先发送消息创建会话"))
		return nil
	}
	if t.forking {
		m.notice(m.tr("A fork is already being created", "正在创建分支"))
		return nil
	}
	choices := forkChoices(t.snapshot.Items)
	if len(choices) == 0 {
		m.warn(m.tr("No turn to fork from yet", "还没有可分叉的轮次"))
		return nil
	}
	p := newPopup(kindList, m.tr("Fork from a turn", "从某一轮分叉"))
	p.tag, p.session, p.hasEdit, p.filter = "fork", t.session, true, true
	p.edit.Area.Placeholder = m.tr("Filter turns…", "筛选轮次…")
	for _, c := range choices {
		detail := m.tr("Reply: (no text)", "回复：（无文本）")
		if c.reply != "" {
			detail = m.tr("Reply: ", "回复：") + line(c.reply)
		}
		p.options = append(p.options, option{label: fmt.Sprintf(m.tr("Turn %d · %s", "第 %d 轮 · %s"), c.turn, line(c.text)), detail: detail, value: c.id})
	}
	id, session := t.id, t.session
	p.choose = func(m *Model, o option) tea.Cmd {
		tb := m.byID(id)
		if tb == nil || tb.session != session {
			return nil
		}
		return m.requestFork(tb, o.value)
	}
	p.help = m.tr("Enter fork into a new tab · Esc close", "Enter 分叉到新标签 · Esc 关闭")
	m.push(p)
	return nil
}
