package tui

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/inbox"
	"github.com/yaocccc/mogu/internal/tui/input"
	"github.com/yaocccc/mogu/internal/tui/render"
)

// Coordinates are relative to the main pane (the existing sidebar stays put).
type inboxGeometry struct {
	listWidth, previewX, height         int
	host, group, open, next, mark, back hitRect
}

const inboxListY = 3
const inboxPreviewY = 1

func (b *inboxPage) hit(x, y int) string {
	g := b.geo
	switch {
	case g.host.contains(x, y):
		return "host"
	case g.group.contains(x, y):
		return "group"
	case g.open.contains(x, y):
		return "open"
	case g.next.contains(x, y):
		return "next"
	case g.mark.contains(x, y):
		return "mark"
	case g.back.contains(x, y):
		return "back"
	case x >= g.previewX && y >= inboxPreviewY && y < g.height:
		return "preview"
	case x >= 0 && x < g.listWidth:
		if y == 1 {
			return "search"
		}
		if y >= inboxListY && y < g.height && y-inboxListY+b.list.Offset < len(b.list.Rows) {
			return "list"
		}
	}
	return ""
}

// The subscription and the renderer use the same geometry, including
// during a resize before the next View has painted.
func (b *inboxPage) geometry(w, h int) inboxGeometry {
	g := inboxGeometry{height: max(0, h-2), listWidth: w, previewX: w}
	if w >= 82 {
		g.listWidth = min(65, w*46/100)
		g.previewX = g.listWidth + 1
	} else if b.focus {
		g.listWidth, g.previewX = 0, 0
	}
	return g
}

func (m *Model) inboxView(w, h int) []string {
	b := &m.board
	th := m.opts.Theme
	g := b.geometry(w, h)
	rows := make([]string, h)
	if g.listWidth > 0 {
		m.inboxList(&g, rows)
	}
	if g.previewX < w {
		width := w - g.previewX
		pane := m.inboxDetails(&g, width)
		divider := ""
		if g.listWidth > 0 {
			divider = paint("│", th.Muted)
		}
		for i := range g.height {
			rows[i] = fit(rows[i], g.listWidth) + divider + fit(render.At(pane, i), width)
		}
	}
	if h >= 2 {
		rows[h-2] = paint(strings.Repeat("─", w), th.Accent)
	}
	help := m.tr("j/k Move   / Search   Space Preview   Enter Open   n Next   Esc Back   h Host   g Group", "j/k 选择   / 搜索   Space 预览   Enter 打开会话   n 下一条   Esc 返回   h 主机   g 分组")
	if b.focus {
		help = m.tr("Esc List   Ctrl+n Next   PgUp/PgDn Scroll   Ctrl+Enter Submit", "Esc 列表   Ctrl+n 下一条   PgUp/PgDn 滚动   Ctrl+Enter 提交")
	} else if b.search {
		help = m.tr("Enter Apply   Esc Clear", "Enter 筛选   Esc 清空")
	} else {
		if t := b.current(); t != nil && g.mark.w > 0 && !b.preview.retryable() && !b.preview.retrying && !b.pending[t.Key] {
			if t.Read {
				help += m.tr("   r Unread", "   r 未读")
			} else {
				help += m.tr("   r Read", "   r 已读")
			}
		}
		help += m.tr("   z Fold", "   z 折叠")
	}
	if h > 0 {
		// Keep whole shortcuts: a cropped modifier or label can suggest the wrong key.
		for help != "" && ansi.StringWidth(help)+1 > w {
			help = help[:max(0, strings.LastIndex(help, "   "))]
		}
		rows[h-1] = paint(" "+help, th.Accent)
	}
	b.geo = g
	return fitRows(rows, w, h)
}

func (m *Model) groupLabels() []string {
	return []string{m.tr("By status", "按状态"), m.tr("By host", "按主机"), m.tr("By project", "按项目")}
}

func (m *Model) inboxList(g *inboxGeometry, rows []string) {
	b, th := &m.board, m.opts.Theme
	w := g.listWidth
	l := &b.list
	title := m.tr("Inbox", "收件箱")
	group := m.groupLabels()[l.Mode] + " ⌄"
	host := m.tr("All hosts", "全部主机")
	if l.Host != "" {
		host = b.hosts[l.Host].label
	}
	if w < 32 {
		host, group = m.tr("Host", "主机"), m.tr("Group", "分组")
	}
	gw := ansi.StringWidth(group)
	hw := max(0, min(w-ansi.StringWidth(title)-gw-5, ansi.StringWidth(host)+2))
	g.group = hitRect{w - gw - 1, 0, gw}
	g.host = hitRect{g.group.x - hw - 2, 0, hw}
	rows[0] = fit(" "+bold(title, th.Text), g.host.x) + clip(host, hw-2) + paint(" ⌄  "+group, th.Text)
	if g.host.x < 1 {
		g.host, g.group = hitRect{}, hitRect{}
		rows[0] = bold(title, th.Text)
	}
	if len(rows) > 1 {
		text := paint(m.tr("Search tasks, projects or hosts", "搜索会话、项目或主机"), th.Dim)
		if b.search {
			s, n := b.query.ValueAndCursor()
			runes := []rune(s)
			head, tail := string(runes[:n]), string(runes[n:])
			right := max(0, ansi.StringWidth(head)-w+7)
			text = ansi.Cut(head, right, ansi.StringWidth(head)) + paint("▏", th.Accent) + tail
		} else if l.Query != "" {
			text = l.Query
		}
		rows[1] = " " + bold("/  ", th.Accent) + text
	}
	height := g.height - inboxListY
	if height < 1 {
		return
	}
	if len(l.Rows) == 0 {
		msg := m.tr("Inbox is empty", "收件箱为空")
		if l.Host != "" || l.Query != "" {
			msg = m.tr("No matching tasks", "没有匹配的任务")
		}
		rows[inboxListY] = paint("  "+msg, th.Muted)
		return
	}
	now := time.Now()
	l.Offset = min(l.Offset, max(0, len(l.Rows)-height))
	end := min(len(l.Rows), l.Offset+height)
	for i := l.Offset; i < end; i++ {
		r := l.Rows[i]
		y := inboxListY + i - l.Offset
		icon, color := "", th.Accent
		switch r.Group.Kind {
		case "waiting":
			icon, color = "? ", th.Warning
		case "error":
			icon, color = "! ", th.Error
		case "unread":
			icon, color = "✓ ", th.Success
		case "working":
			icon = "◌ "
		}
		if r.Index < 0 {
			fold := render.Variant(l.Folded[r.Group.ID], "› ", "⌄ ")
			rows[y] = " " + fold + bold(icon+r.Group.Title+"  "+strconv.Itoa(r.Group.Count), color)
			continue
		}
		task := l.Tasks[r.Index]
		selected := b.undo == nil && l.Selected == task.Key
		symbol := cmp.Or(task.Icon, "·")
		if l.Mode != inbox.ByStatus {
			switch task.Kind {
			case "waiting":
				symbol = paint("?", th.Warning)
			case "error":
				symbol = paint("!", th.Error)
			case "unread":
				symbol = paint("✓", th.Success)
			case "working":
				symbol = paint("◌", th.Accent)
			}
		}
		content := ""
		if r.Summary {
			content = "   " + paint(clip(task.Summary, w-6), th.Muted)
		} else {
			age := m.recentAge(now, task.At)
			if task.Kind == "draft" {
				age = m.tr("Draft", "草稿")
			}
			if task.Offline {
				age = m.tr("Offline", "离线")
			}
			right := max(0, w-7-ansi.StringWidth(age))
			detail := task.Host
			if task.Project != "" {
				detail = task.Project + " · " + detail
			}
			label := bold(task.Title, th.Text) + paint("  "+detail, th.Muted)
			content = fit(symbol, 2) + " " + clip(label, right) + " " + paint(age, th.Muted)
		}
		if selected {
			rows[y] = render.ActiveSessionRow(fit(content, w-2), w, th)
		} else {
			rows[y] = "  " + content
		}
	}
}

func (m *Model) inboxDetails(g *inboxGeometry, w int) []string {
	b, th := &m.board, m.opts.Theme
	t := b.current()
	if t == nil || g.height < inboxPreviewY {
		return nil
	}
	compact := w < 34
	action := render.Variant(compact, "↗", m.tr("Open ↗", "打开会话 ↗"))
	next := render.Variant(compact, "→", m.tr("Next", "下一条"))
	mark := ""
	if t.Version != "" && t.LogicalID != "" && !t.Offline {
		switch {
		case b.pending[t.Key]:
			mark = render.Variant(compact, "…", m.tr("Updating…", "更新中…"))
		case t.Read:
			mark = render.Variant(compact, m.tr("Unread", "未读"), m.tr("Mark unread", "标为未读"))
		default:
			mark = render.Variant(compact, m.tr("Read", "已读"), m.tr("Mark read", "标为已读"))
		}
	}
	// Place whole actions from the right. Reserve the left edge for the
	// back button on compact screens; never clip a button's hit target.
	prefix := " "
	if g.previewX == 0 {
		g.back = hitRect{0, 0, min(w, 2)}
		prefix = fit("‹", g.back.w)
	}
	margin := ansi.StringWidth(prefix)
	start, actions := w, ""
	button := func(label string, hit *hitRect) {
		n := ansi.StringWidth(label)
		if n == 0 || start-n < margin+2 {
			return
		}
		start -= n
		*hit = hitRect{g.previewX + start, 0, n}
		actions = " " + label + actions
		start--
	}
	button(action, &g.open)
	button(next, &g.next)
	button(mark, &g.mark)

	width := start - margin
	label := strings.TrimSpace(t.Icon + " " + t.Title)
	if ansi.StringWidth(label) > width {
		label = t.Title
	}
	left := bold(label, th.Text)
	if width > ansi.StringWidth(label)+4 {
		detail := t.Host
		if t.Project != "" {
			detail = t.Project + " · " + detail
		}
		if t.Backend != "" {
			detail += " · " + t.Backend
		}
		if t.Offline {
			detail = m.tr("Offline", "离线") + " · " + detail
		}
		left += paint("  "+detail, th.Muted)
	}
	header := prefix + clip(left, width) + paint(actions, th.Accent)
	return append([]string{header}, b.preview.view(m, w, g.height-inboxPreviewY, b.focus && !m.sideFocus)...)
}

func (m *Model) inboxFilter(group bool) tea.Cmd {
	b := &m.board
	p := newPopup(kindList, m.tr("Host", "主机"))
	if group {
		p.title = m.tr("Group by", "分组方式")
		for i, label := range m.groupLabels() {
			p.options = append(p.options, option{label: label, data: i})
		}
		p.selected = b.list.Mode
	} else {
		p.options = []option{{label: m.tr("All hosts", "全部主机")}}
		for id, h := range b.hosts {
			label := h.label
			if h.conn == nil {
				label += m.tr(" · Offline", " · 离线")
			}
			p.options = append(p.options, option{label: label, value: id})
		}
		slices.SortFunc(p.options[1:], func(a, b option) int { return cmp.Compare(a.label, b.label) })
		p.selectValue(b.list.Host)
	}
	p.choose = func(m *Model, o option) tea.Cmd {
		if group {
			b.list.Mode = o.data.(int)
		} else {
			b.list.Host = o.value
		}
		b.dropReadAnchor()
		b.list.Offset = 0
		m.projectInbox()
		m.inboxReveal()
		return nil
	}
	m.push(p)
	return nil
}

func (m *Model) inboxReveal() {
	l := &m.board.list
	l.Reveal(max(1, m.board.geo.height-inboxListY))
}

func (m *Model) inboxMove(delta int, attention bool) {
	b := &m.board
	if b.undo != nil && (b.list.Current() == nil || b.undo.Key != b.list.Selected) {
		b.undo = nil
		if attention && b.list.Current() != nil && !b.list.Current().NeedsAttention() {
			b.list.Move(delta, true)
		}
	} else {
		b.undo = nil
		b.list.Move(delta, attention)
	}
	m.inboxReveal()
}

func (m *Model) inboxSearch() {
	b := &m.board
	if b.query == nil {
		editor := input.New()
		editor.Area.Focus()
		b.query = &editor
	}
	b.search = true
	b.focus = false
}

func (m *Model) inboxEdit(action string, msg tea.Msg) tea.Cmd {
	b := &m.board
	cmd := b.query.Update(action, msg)
	b.list.Query = b.query.Value()
	b.undo = nil
	b.list.Offset = 0
	m.projectInbox()
	m.inboxReveal()
	return cmd
}

func (m *Model) inboxPaste(msg tea.PasteMsg) tea.Cmd {
	b := &m.board
	if m.sideFocus {
		return nil
	}
	if b.focus {
		_, cmd := b.preview.input(m, msg)
		return cmd
	}
	if b.search {
		msg.Content = line(msg.Content)
		return m.inboxEdit("", msg)
	}
	return nil
}

func (m *Model) inboxKey(k tea.KeyPressMsg, ch string) tea.Cmd {
	b := &m.board
	match := m.opts.Keys.Matcher(ch)
	if m.sideFocus {
		return m.sidebarKey(ch)
	}
	if ch == "ctrl+n" || ch == "ctrl+down" {
		m.inboxMove(1, true)
		return nil
	}
	if ch == "tab" || ch == "shift+tab" {
		b.search = false
		b.focus = !b.focus && b.current() != nil
		return nil
	}
	if b.focus {
		if ok, cmd := b.preview.input(m, k); ok {
			return cmd
		}
		if ch == "escape" {
			b.focus = false
		}
		return nil
	}
	if b.search {
		switch ch {
		case "escape":
			b.query.SetValue("")
			b.list.Query = ""
			m.projectInbox()
			m.inboxReveal()
		case "enter", "down":
		default:
			return m.inboxEdit(m.opts.Keys.EditorAction(ch, false), k)
		}
		b.search = false
		return nil
	}
	switch {
	case match("mogu.sidebar.focus") || ch == "left":
		m.sideFocus, m.choice = true, sideInbox
	case match("mogu.sidebar.toggle"):
		m.sideHidden = !m.sideHidden
	case match("mogu.session.home"):
		return m.goHome()
	case match("app.exit"):
		return m.requestExit()
	case match("app.session.resume"):
		return m.openResume(false)
	case match("mogu.settings.open"):
		return m.openSettings("")
	case ch == "escape" || match("app.clear"):
		m.leaveInbox()
	case ch == "/":
		m.inboxSearch()
	case ch == "enter":
		return m.openInboxChat()
	case ch == "space" || ch == "right":
		b.focus = b.current() != nil
	case ch == "n":
		m.inboxMove(1, true)
	case ch == "j" || ch == "down":
		m.inboxMove(1, false)
	case ch == "k" || ch == "up":
		m.inboxMove(-1, false)
	case ch == "pageup":
		m.inboxMove(-max(1, (b.geo.height-inboxListY)/2), false)
	case ch == "pagedown":
		m.inboxMove(max(1, (b.geo.height-inboxListY)/2), false)
	case ch == "h":
		return m.inboxFilter(false)
	case ch == "g":
		return m.inboxFilter(true)
	case ch == "r":
		if b.preview.retryable() || b.preview.retrying {
			_, cmd := b.preview.input(m, k)
			return cmd
		}
		return m.markInbox(b.current(), false)
	case ch == "shift+z":
		b.list.Folded = nil
		m.projectInbox()
		m.inboxReveal()
	case ch == "z":
		b.undo = nil
		if b.list.Current() != nil {
			b.list.Toggle(b.list.Rows[b.list.Cursor].Group.ID)
		} else {
			b.list.Folded = nil
		}
		m.projectInbox()
		m.inboxReveal()
	}
	return nil
}

func (m *Model) inboxMouse(v tea.Mouse, delta int) tea.Cmd {
	b := &m.board
	g := b.geo
	x, y := v.X-m.lay.mainX, v.Y
	if delta != 0 {
		if x >= g.previewX {
			v.X, v.Y = x-g.previewX, y-inboxPreviewY
			_, cmd := b.preview.input(m, tea.MouseWheelMsg(v))
			return cmd
		}
		b.list.Offset = max(0, min(b.list.Offset+delta, len(b.list.Rows)-max(1, g.height-inboxListY)))
		return nil
	}
	m.sideFocus = false
	b.search = false
	switch b.hit(x, y) {
	case "open":
		return m.openInboxChat()
	case "next":
		m.inboxMove(1, true)
	case "back":
		b.focus = false
	case "mark":
		return m.markInbox(b.current(), false)
	case "host":
		return m.inboxFilter(false)
	case "group":
		return m.inboxFilter(true)
	case "preview":
		if b.current() != nil {
			b.focus = true
			v.X, v.Y = x-g.previewX, y-inboxPreviewY
			_, cmd := b.preview.input(m, tea.MouseClickMsg(v))
			return cmd
		}
	case "search":
		m.inboxSearch()
	case "list":
		b.dropReadAnchor()
		idx := b.list.Offset + y - inboxListY
		row := b.list.Rows[idx]
		if row.Index < 0 {
			b.list.Toggle(row.Group.ID)
			m.projectInbox()
		} else {
			b.list.Select(idx)
			b.focus = g.previewX == g.listWidth
		}
		m.inboxReveal()
	}
	return nil
}
