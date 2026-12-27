package tui

import (
	"cmp"
	"maps"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/input"
	"github.com/yaocccc/mogu/internal/tui/render"
)

const inboxListY = 2

type inboxRow struct {
	proto.InboxItem
	host, label, project string
	pid                  int
	started              int64
}

type inboxSelection struct {
	host, id, session string
	pid               int
	started           int64
}

func (r inboxRow) key() inboxSelection {
	if r.LogicalID != "" {
		return inboxSelection{host: r.host, id: r.LogicalID}
	}
	return inboxSelection{host: r.host, session: r.Session, pid: r.pid, started: r.started}
}

type inboxPage struct {
	open, search   bool
	query          *input.Editor
	host           string
	undo           inboxUndo
	selected       inboxSelection
	rows           []inboxRow
	cursor, offset int
}

func (b *inboxPage) current() *inboxRow {
	if b.cursor < 0 || b.cursor >= len(b.rows) {
		return nil
	}
	return &b.rows[b.cursor]
}

func (m *Model) projectInbox() {
	b := &m.board
	if !b.open {
		return
	}
	prev := b.selected
	if r := b.current(); r != nil {
		prev = r.key()
	}
	clear(b.rows)
	b.rows = b.rows[:0]
	names := m.inboxNames()
	if _, ok := names[b.host]; !ok {
		b.host = ""
	}
	var query string
	if b.query != nil {
		query = strings.ToLower(strings.TrimSpace(b.query.Value()))
	}
	for key, name := range names {
		if b.host != "" && b.host != key {
			continue
		}
		s, _ := m.inboxHost(key)
		for _, item := range s.inbox.items {
			if item.LogicalID == "" && item.Session == "" {
				continue
			}
			root := cmp.Or(item.ProjectCwd, item.Cwd)
			project := baseName(root)
			if n := workspaceProject(s.projects, root); n >= 0 {
				project = s.projects[n].Name
			}
			if tree := checkoutLabel(root, item.Cwd); tree != "" {
				project += "/" + tree
			}
			item.Title = line(cmp.Or(item.Title, item.LogicalID, item.Session))
			item.Summary = line(item.Summary)
			if query != "" && !strings.Contains(strings.ToLower(strings.Join([]string{name, project, item.Title, item.Summary, item.Cwd, item.BackendID, item.LogicalID, item.Kind}, " ")), query) {
				continue
			}
			if item.At > 0 {
				item.At -= s.inbox.skew.Milliseconds()
			}
			b.rows = append(b.rows, inboxRow{InboxItem: item, host: key, label: name, project: line(project), pid: s.inbox.pid, started: s.inbox.started})
		}
	}
	slices.SortFunc(b.rows, func(a, b inboxRow) int {
		priority := func(kind string) int {
			switch kind {
			case "waiting":
				return 0
			case "error":
				return 1
			case "unread":
				return 2
			}
			return 3
		}
		order := cmp.Compare(b.At, a.At)
		if a.Kind == "waiting" {
			order = -order
		}
		return cmp.Or(cmp.Compare(priority(a.Kind), priority(b.Kind)), order, cmp.Compare(a.host, b.host), cmp.Compare(a.LogicalID, b.LogicalID), cmp.Compare(a.Session, b.Session))
	})
	if i := slices.IndexFunc(b.rows, func(r inboxRow) bool { return r.key() == prev }); i >= 0 {
		b.offset += i - b.cursor
		b.cursor = i
	}
	m.inboxMove(0)
}

func (m *Model) inboxMove(delta int) {
	b := &m.board
	height := max(1, m.height-inboxListY-1)
	b.cursor = max(0, min(len(b.rows)-1, b.cursor+delta))
	b.offset = max(0, b.cursor-height+1, min(b.cursor, b.offset, len(b.rows)-height))
}

func (m *Model) inboxView(w, h int) []string {
	b, th := &m.board, m.opts.Theme
	m.inboxMove(0)
	title := m.tr("Inbox", "收件箱")
	if b.host != "" {
		title += " · " + m.inboxNames()[b.host]
	}
	if b.query != nil && (b.search || b.query.Value() != "") {
		title += "   / " + line(b.query.Value())
		if b.search {
			title += "▏"
		}
	}
	multi := len(m.parked) > 0
	col := min(22, max(6, (w-18)/5))
	hostCol := col
	if multi {
		hostCol = max(col, min(12, w/3))
	}
	columns := func(age, host, project string) string {
		s := fit(age, 5)
		if multi || w >= 42 {
			s += clip(host, hostCol) + " "
		}
		if w >= 42 {
			s += clip(project, col) + "  "
		}
		return s
	}
	header := fit(m.tr("Status", "状态"), 8) + columns(m.tr("Age", "时间"), m.tr("Host", "主机"), m.tr("Project", "项目"))
	room := max(0, w-3-ansi.StringWidth(header))
	rows := []string{"  " + bold(title, th.Accent), paint("  "+header+m.tr("Session", "会话"), th.Muted)}
	if len(b.rows) == 0 {
		rows = append(rows, "  "+m.tr("No tasks", "没有任务"))
	}
	now := time.Now()
	for i := b.offset; i < len(b.rows) && len(rows) < h-1; i++ {
		r := b.rows[i]
		status, color := m.tr("Working", "进行中"), th.Accent
		switch r.Kind {
		case "waiting":
			status, color = m.tr("Waiting", "待处理"), th.Warning
		case "error":
			status, color = m.tr("Error", "异常"), th.Error
		case "unread":
			status, color = m.tr("Unread", "未读"), th.Success
		}
		host := r.label
		if !m.inboxOnline(r.host) {
			offline := m.tr("Offline", "离线")
			if multi && hostCol < ansi.StringWidth(offline)+7 {
				offline = "×"
			}
			host = offline + " " + host
		}
		age := m.recentAge(now, r.At)
		prefix := paint(fit(status, 8), color) + paint(columns(age, host, r.project), th.Muted)
		label := bold(r.Title, th.Text)
		if r.Summary != "" {
			label = bold(render.Truncate(r.Title, max(1, room*2/3), "…"), th.Text) + paint(" · "+r.Summary, th.Muted)
		}
		if w < 42 {
			if !multi {
				label += " · " + host
			}
			label += " · " + r.project
		}
		content := prefix + clip(label, room)
		if i == b.cursor {
			rows = append(rows, render.ActiveSessionRow(fit(content, w-2), w, th))
		} else {
			rows = append(rows, "  "+content)
		}
	}
	if len(rows) < h {
		for len(rows) < h-1 {
			rows = append(rows, "")
		}
		hint := m.tr("/ search · h host · Esc back", "/ 搜索 · h 主机 · Esc 返回")
		if b.search {
			hint = m.tr("Enter apply · Esc clear", "Enter 确认 · Esc 清空")
		} else {
			if r := b.current(); r != nil && m.inboxOnline(r.host) {
				if inboxMarkable(r.InboxItem) {
					hint = m.tr("r mark read · ", "r 已读 · ") + hint
				}
				hint = m.tr("Enter open · ", "Enter 打开 · ") + hint
			}
			if b.undo.version != "" && m.inboxOnline(b.undo.host) {
				hint = m.tr("u unread · ", "u 未读 · ") + hint
			}
		}
		rows = append(rows, paint("  "+hint, th.Muted))
	}
	return fitRows(rows, w, h)
}

func (m *Model) inboxNames() map[string]string {
	if len(m.parked) == 0 {
		return map[string]string{m.daemonKey(): m.daemonLabel()}
	}
	names := m.hostNames(slices.Collect(maps.Values(m.parked)), true)
	// Keep the discriminator ahead of the alias: both the popup and the
	// host column can clip the address that hostNames appends.
	ports := map[string]int{}
	port := func(key string) string {
		_, p, _ := net.SplitHostPort(hostPort(key))
		return p
	}
	for key := range names {
		ports[port(key)]++
	}
	for i, key := range slices.Sorted(maps.Keys(names)) {
		s, _ := m.inboxHost(key)
		if names[key] != m.hostLabel(key, s.url, s.info.Hostname, s.local) {
			tag := port(key)
			if tag == "" || ports[tag] > 1 {
				tag = "#" + strconv.Itoa(i+1)
			}
			names[key] = tag + " " + names[key]
		}
	}
	return names
}

func (m *Model) inboxFilter() tea.Cmd {
	p := newPopup(kindList, m.tr("Host", "主机"))
	p.options = []option{{label: m.tr("All hosts", "全部主机")}}
	for key, name := range m.inboxNames() {
		p.options = append(p.options, option{label: name, value: key})
	}
	slices.SortFunc(p.options[1:], func(a, b option) int { return cmp.Compare(a.label, b.label) })
	p.selectValue(m.board.host)
	p.choose = func(m *Model, o option) tea.Cmd {
		m.board.host = o.value
		m.projectInbox()
		return nil
	}
	m.push(p)
	return nil
}

func (m *Model) inboxEdit(action string, msg tea.Msg) tea.Cmd {
	if !m.board.search || m.sideFocus {
		return nil
	}
	cmd := m.board.query.Update(action, msg)
	m.projectInbox()
	return cmd
}

func (m *Model) inboxKey(k tea.KeyPressMsg, ch string) tea.Cmd {
	b := &m.board
	if b.search {
		switch ch {
		case "escape":
			b.query.SetValue("")
			m.projectInbox()
		case "enter":
		default:
			return m.inboxEdit(m.opts.Keys.EditorAction(ch, false), k)
		}
		b.search = false
		return nil
	}
	switch ch {
	case "up", "k":
		m.inboxMove(-1)
	case "down", "j":
		m.inboxMove(1)
	case "enter":
		return m.openInboxChat()
	case "escape":
		m.leaveInbox()
	case "r":
		if r := b.current(); r != nil && inboxMarkable(r.InboxItem) {
			return m.markInbox(r.host, proto.InboxMarkParams{LogicalID: r.LogicalID, Version: r.Version})
		}
	case "u":
		u := b.undo
		return m.markInbox(u.host, proto.InboxMarkParams{LogicalID: u.id, Version: u.version, Unread: true})
	case "/":
		if b.query == nil {
			q := input.New()
			q.Area.Focus()
			b.query = &q
		}
		b.search = true
	case "h":
		return m.inboxFilter()
	}
	return nil
}

func (m *Model) inboxHit(y int) bool {
	i := m.board.offset + y - inboxListY
	if y < inboxListY || y >= m.height-1 || i >= len(m.board.rows) {
		return false
	}
	return m.inboxOnline(m.board.rows[i].host)
}

func (m *Model) inboxMouse(v tea.Mouse, delta int) tea.Cmd {
	if delta != 0 {
		m.inboxMove(delta)
		return nil
	}
	if m.inboxHit(v.Y) {
		m.board.cursor = m.board.offset + v.Y - inboxListY
		return m.openInboxChat()
	}
	return nil
}
