package tui

import (
	"cmp"
	"fmt"
	"slices"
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
// into a new session, which then opens cold in a new tab. The source
// tab, its writer and its draft are untouched. The button is only an overlay on
// the drawn rows, never part of the document, so copying a message never
// copies it. /fork and app.session.fork (unbound by default) offer the same
// through a list of turns.

func (m *Model) forkButton() string { return m.tr("[Fork from here]", "[从此轮fork]") }

// forkTarget returns the user item ID whose header button is revealed while
// the pointer is at screen cell (x, y), and the button in screen
// coordinates. Like pi-goui, hovering anywhere on the message reveals it.
func (m *Model) forkTarget(x, y int) (string, hitRect, bool) {
	t, l := m.cur, m.lay
	w := ansi.StringWidth(m.forkButton())
	_, row, ok := m.transcriptCell(x, y, true)
	if !ok || !t.actions().Fork || t.forking || m.sel.dragging || m.height < 8 || l.mainW < w+8 || m.inspectorContains(x, y) {
		return "", hitRect{}, false
	}
	if box, ok := m.sidebarTooltipBox(); ok && box.contains(x, y) {
		return "", hitRect{}, false
	}
	i := blockAtOrBefore(t.doc.Blocks, row)
	if i < 0 {
		return "", hitRect{}, false
	}
	b := t.doc.Blocks[i]
	if b.Role != "user" || row >= b.End || t.forkProblem(b.ID) != "" {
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
	if _, rect, ok := m.forkTarget(m.side.pointerX, m.side.pointerY); ok {
		m.overlayButton(rows, rect, m.forkButton(), true)
	}
}

// Use the exact user block on the current branch. Running output only
// fences its own turn. The daemon checks the native completion boundary.
func (t *tab) forkProblem(id string) string {
	i := slices.IndexFunc(t.snapshot.Items, func(it view.Item) bool { return it.ID == id })
	if i < 0 {
		return proto.ForkNoTurn
	}
	return t.forkTurn(i)
}

func (t *tab) forkTurn(i int) string {
	items, meta := t.snapshot.Items, &t.snapshot.Meta
	it := &items[i]
	if it.Role != "user" || it.ID == "" || it.ID == echoID || it.Source != "" && it.Source != meta.Source {
		return proto.ForkNoTurn
	}
	for j := i; j < len(items); j++ {
		if j > i && items[j].Role == "user" {
			return ""
		}
		if items[j].Running {
			return proto.ForkBusyTurn
		}
	}
	if meta.Busy && !meta.Compacting {
		return proto.ForkBusyTurn
	}
	return ""
}

// requestFork asks the daemon to fork t at user item entry. There is no
// confirmation (pi-goui); one request per tab is in flight at a time and a
// result that never arrives is not retried.
func (m *Model) requestFork(t *tab, entry string) tea.Cmd {
	if t == nil || t.forking {
		return nil
	}
	if t.session == "" {
		return m.warn(m.tr("A draft cannot be forked; send a message to create the session first", "草稿无法分叉，请先发送消息创建会话"))
	}
	if !t.actions().Fork {
		return m.warn(m.forkReason("unsupported_fork", ""))
	}
	if reason := t.forkProblem(entry); reason != "" {
		return m.warn(m.forkReason(reason, ""))
	}
	if m.conn == nil {
		return m.warn(m.tr("Not connected to the daemon · request not sent", "未连接 daemon · 请求未发送"))
	}
	t.forkVersion++
	t.forking = true
	meta := &t.snapshot.Meta
	return m.call(request{method: proto.MethodSessionFork, session: t.session, tab: t.id, version: t.forkVersion, logicalID: meta.LogicalID, file: meta.File},
		proto.SessionForkParams{Session: t.session, Entry: entry, Target: t.actionTarget()})
}

// forkOwner is the tab still waiting for this fork reply; nil drops it.
func (m *Model) forkOwner(r request) *tab {
	t := m.byID(r.tab)
	if t == nil || !t.forking || t.forkVersion != r.version || t.session != r.session {
		return nil
	}
	t.forking = false
	if r.logicalID != "" && (t.logicalID != r.logicalID || t.meta().LogicalID != r.logicalID) {
		return nil
	}
	return t
}

// forkReady opens the new session in a new tab and focuses it. A reply for
// a tab closed or rebound meanwhile only leaves the fork in the history,
// like pi-goui: no tab opens for a stale source.
func (m *Model) forkReady(r request, v proto.SessionForked) tea.Cmd {
	t := m.forkOwner(r)
	if t == nil {
		return nil
	}
	// The public result, not the shape of the source, selects the open path.
	if v.LogicalID != "" {
		if r.logicalID == "" || v.File != "" || v.ParentFile != "" || v.ParentLogicalID != r.logicalID || v.LogicalID == r.logicalID ||
			strings.TrimSpace(v.LogicalID) != v.LogicalID || v.NativeID == "" ||
			v.NativeID == t.meta().NativeID || v.Turn < 1 || v.Cwd != t.meta().Cwd {
			return m.warn(m.forkReason("delivery_unknown", ""))
		}
		if ex := m.byLogical(v.LogicalID); ex != nil && (ex.meta().ParentLogicalID != r.logicalID || ex.meta().NativeID != v.NativeID) {
			return m.warn(m.forkReason("delivery_unknown", ""))
		}
	} else if v.File == "" || v.File == r.file || v.ParentLogicalID != "" || v.Turn < 1 || v.ParentFile != "" && r.file != "" && v.ParentFile != r.file {
		return m.warn(m.forkReason("delivery_unknown", ""))
	}
	if v.Turn > 0 {
		m.notice(fmt.Sprintf(m.tr("Forked from turn %d", "已从第 %d 轮创建分支"), v.Turn))
	}
	return tea.Batch(m.openFork(t, v), m.refreshLater())
}

// openFork opens the fork cold or focuses its existing tab.
func (m *Model) openFork(source *tab, v proto.SessionForked) tea.Cmd {
	if ex := m.byLogical(v.LogicalID); ex != nil {
		return m.activate(ex)
	}
	cwd := cmp.Or(v.Cwd, source.cwd)
	nt := m.addTab(cwd)
	if v.LogicalID == "" {
		return m.importFile(nt, v.File)
	}
	nt.logicalID, nt.explicit = v.LogicalID, true
	nt.order = m.newOrder()
	m.saveTab(nt, 0)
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
	case proto.CodeReadOnly:
		m.warn(m.tr("This session is read-only; it cannot be forked now · ", "会话只读，暂时无法分叉 · ") + e.Message)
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
	case "unsupported_fork":
		return m.tr("Forking is unavailable for this session or backend version", "当前会话或后端版本不支持分叉")
	case "logical_session_required":
		return m.tr("Can't fork this session right now; reopen it from the history list and try again", "当前无法从此会话分叉，请从历史列表重新打开会话后再试")
	case "binding_changed":
		return m.tr("The session's backend binding changed; reopen it from the history list before forking", "会话绑定的后端已变化，请从历史列表重新打开后再分叉")
	case "identity_pending":
		return m.tr("The session is not saved yet; fork it after the first reply", "会话尚未保存，请在首轮回复后再分叉")
	case "read_only":
		return m.tr("This session is read-only here and cannot be forked", "该会话在此处为只读，无法分叉")
	case "delivery_unknown":
		return m.tr("Fork result unknown; not retried. Check the history list before trying again", "分叉结果未知，未自动重试；请先查看历史列表再决定是否重试")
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
func (t *tab) forkChoices() []forkChoice {
	var out []forkChoice
	turn, eligible := 0, false
	for i, it := range t.snapshot.Items {
		switch {
		case it.Role == "user":
			turn++
			eligible = t.forkTurn(i) == ""
			if eligible {
				out = append(out, forkChoice{id: it.ID, text: it.Text, turn: turn})
			}
		case eligible && it.Role == "assistant" && strings.TrimSpace(it.Text) != "":
			out[len(out)-1].reply = it.Text
		}
	}
	slices.Reverse(out)
	return out
}

// openForkPicker lists the focused session's turns (/fork and
// app.session.fork); choosing one forks it.
func (m *Model) openForkPicker() tea.Cmd {
	t := m.cur
	if t.session == "" {
		return m.warn(m.tr("A draft cannot be forked; send a message to create the session first", "草稿无法分叉，请先发送消息创建会话"))
	}
	if !t.actions().Fork {
		return m.warn(m.forkReason("unsupported_fork", ""))
	}
	if t.forking {
		return m.notice(m.tr("A fork is already being created", "正在创建分支"))
	}
	choices := t.forkChoices()
	if len(choices) == 0 {
		return m.warn(m.tr("No turn to fork from yet", "还没有可分叉的轮次"))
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
	id, session, version := t.id, t.session, t.forkVersion
	p.choose = func(m *Model, o option) tea.Cmd {
		tb := m.byID(id)
		if tb == nil || tb != m.cur || tb.session != session || tb.forkVersion != version {
			return nil
		}
		return m.requestFork(tb, o.value)
	}
	p.help = m.popupConfirmKey() + m.tr(" fork into a new tab · ", " 分叉到新标签 · ") + m.keyLabel("tui.select.cancel") + m.tr(" close", " 关闭")
	m.push(p)
	return nil
}
