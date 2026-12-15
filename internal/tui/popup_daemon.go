package tui

import (
	"cmp"
	"fmt"
	"net/url"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/render"
)

// The daemon menu (sidebar footer "● name ›") lists daemons like the project
// list: two-line cards (name, then address and status), a "⋯" on the
// focused or hovered card for Name and Delete, and a separate "+ Add daemon"
// button below the list, which opens the pairing form (daemon_pair.go).
// Choosing another daemon switches to it (daemon_switch.go). A daemon
// without a credential here opens the pairing form
// instead. Names live in tui.json ("daemonAliases"), read when the client
// starts, when the menu opens and after a change, never per frame.

// daemonMenu is the menu's state. Entry 0 is the current daemon, entries
// 1..len(items) the other daemons; selected == entries() is the add
// button. top, count and inner describe the last drawn card window, which
// clicks map against.
type daemonMenu struct {
	items []daemonItem
	cardSelection
	top, count, inner    int
	hovered, moreHovered int       // pointer targets of the last frame (-1 none)
	geom                 popupGeom // where the last frame placed the box
}

func (st *daemonMenu) entries() int { return 1 + len(st.items) }

// rememberDaemon records the credential-free address this client dialed. It
// survives disconnects, so the menu and the name stay while reconnecting.
func (m *Model) rememberDaemon(c *client.Client) {
	if c != nil {
		if u := c.URL(); u != "" {
			m.daemonURL = u
		}
	}
}

// daemonKey is the alias key of this connection: "local" for local
// discovery, otherwise the canonical WebSocket address ("" when unknown).
func (m *Model) daemonKey() string {
	return config.DaemonAliasKey(m.daemonURL, m.opts.DaemonLocal)
}

// daemonName names the workspace, not a chat opened from another daemon.
func (m *Model) daemonName() string {
	if k := m.sidebarScope().key; k != "" {
		return line(m.daemonAliases[k])
	}
	return ""
}

// hostPort is the host:port of a WebSocket address for display.
func hostPort(raw string) string {
	if u, err := url.Parse(raw); err == nil && u.Host != "" {
		return line(u.Host)
	}
	return ""
}

// sameEndpoint reports whether a saved address is the daemon of this
// connection, which is then not listed a second time.
func (m *Model) sameEndpoint(saved string) bool {
	k := config.DaemonAliasKey(saved, false)
	s := m.sidebarScope()
	return k != "" && (k == s.key || k == config.DaemonAliasKey(s.url, false))
}

func (m *Model) workspaceOnline() bool {
	if s := m.workspace; s != nil {
		w := m.watches[s.key]
		return w != nil && w.online
	}
	return m.conn != nil
}

// daemonCard is the name and the address/status line of entry i. A long
// address is shortened so the status always shows.
func (m *Model) daemonCard(st *daemonMenu, i int) (name, detail string) {
	withStatus := func(addr, status string) string {
		return ansi.Truncate(addr, max(1, st.inner-2-ansi.StringWidth(" · "+status)), "…") + " · " + status
	}
	if i == 0 {
		s := m.sidebarScope()
		name = cmp.Or(m.daemonName(), line(s.info.Hostname), m.tr("Current daemon", "当前 daemon"))
		addr := cmp.Or(hostPort(s.url), m.tr("local", "本机"))
		status := m.tr("online", "在线")
		switch {
		case m.workspaceOnline():
		case m.workspace != nil:
			if w := m.watches[s.key]; w != nil && w.refused {
				status = m.tr("pair again", "需重新配对")
			} else {
				status = m.tr("connecting", "连接中")
			}
		case m.link.authFailed:
			status = m.tr("pair again", "需重新配对")
		case m.link.switching:
			status = m.tr("connecting", "连接中")
		default:
			status = m.tr("offline", "离线")
		}
		return name, withStatus(addr, status)
	}
	it := st.items[i-1]
	name = line(m.daemonAliases[it.key])
	addr := line(strings.TrimPrefix(it.url, "ws://"))
	if it.local {
		addr = m.tr("local", "本机")
		if name == "" {
			name = m.tr("This machine", "本机")
		}
	}
	if name == "" {
		name = hostPort(it.url)
	}
	status := render.Variant(it.ready, m.tr("not connected", "未连接"), m.tr("needs pairing", "需配对"))
	if it.key == m.daemonKey() && m.conn != nil {
		status = m.tr("online", "在线")
	} else if w := m.watches[it.key]; w != nil {
		switch {
		case w.refused:
			status = m.tr("pair again", "需重新配对")
		case w.online:
			status = m.tr("online", "在线")
		default:
			status = m.tr("connecting…", "连接中…")
		}
	}
	return name, withStatus(addr, status)
}

// daemonActions is the ⋯ menu of entry i: a saved address can be named and
// deleted, any other daemon only named.
func (m *Model) daemonActions(st *daemonMenu, i int) []string {
	if i <= 0 || i > len(st.items) || !st.items[i-1].saved {
		return []string{m.tr("Name", "命名")}
	}
	return []string{m.tr("Name", "命名"), m.tr("Delete", "删除")}
}

// openDaemonMenu opens the menu on the current daemon.
func (m *Model) openDaemonMenu() { m.openDaemonMenuAt(0) }

// openDaemonMenuAt opens the menu with entry sel selected; the names and
// saved addresses are read here.
func (m *Model) openDaemonMenuAt(sel int) *daemonMenu {
	if p := m.findPopup("daemon"); p != nil {
		st, _ := p.stash.(*daemonMenu)
		return st
	}
	prefs := config.ReadPreferences()
	aliases, namesErr := prefs.DaemonAliases()
	if namesErr == nil {
		m.daemonAliases = aliases
	}
	saved, err := prefs.DaemonBookmarks()
	if err != nil || namesErr != nil {
		// The error may quote the file; keep the toast fixed.
		m.warn(m.tr("Saved daemon addresses or names could not be read (tui.json)", "无法读取已保存的 daemon 地址或名称（tui.json）"))
	}
	st := &daemonMenu{cardSelection: cardSelection{more: -1}, hovered: -1, moreHovered: -1, items: m.daemonItems(saved)}
	st.selected = min(max(0, sel), st.entries())
	p := newPopup(kindList, "DAEMON")
	p.tag, p.stash = "daemon", st
	m.push(p)
	return st
}

func (m *Model) closeDaemonMenu() {
	if p := m.findPopup("daemon"); p != nil {
		m.pop(p)
	}
}

// chooseDaemon acts on entry i (the add button when i == entries()).
func (m *Model) chooseDaemon(st *daemonMenu, i int) tea.Cmd {
	m.closeDaemonMenu()
	switch {
	case i >= st.entries():
		m.openPairForm("", "")
	case i > 0:
		return m.useDaemon(st.items[i-1])
	case m.workspace != nil:
		return m.useDaemon(m.workspace.item())
	case m.conn == nil && m.link.authFailed && !m.opts.DaemonLocal:
		// The current daemon refused its credential: pair again.
		m.openPairForm(m.daemonURL, m.tr("This device's pairing was refused: run mogud --pair on the host and pair again.",
			"配对已失效：请在主机运行 mogud --pair 后重新配对。"))
	}
	return nil // the current daemon: just close
}

// chooseDaemonAction runs ⋯ action a of the entry whose actions are open.
func (m *Model) chooseDaemonAction(st *daemonMenu, a int) tea.Cmd {
	i := st.more
	st.more = -1
	if i < 0 || i >= st.entries() || a < 0 || a >= len(m.daemonActions(st, i)) {
		return nil
	}
	m.closeDaemonMenu()
	if a == 0 {
		key := m.sidebarScope().key
		if i > 0 {
			key = st.items[i-1].key
		}
		m.promptDaemonName(key, i)
		return nil
	}
	u := st.items[i-1].url
	message := fmt.Sprintf(m.tr("Only removes %s and its name from this client; the daemon and its sessions are not affected.",
		"仅从本客户端移除 %s 及其名称，不影响该 daemon 和其中的会话。"), line(u))
	if s := m.parked[st.items[i-1].key]; s != nil {
		message += m.tr(" Its tabs and unsent drafts on this client will be discarded.", " 该主机在本客户端的标签和未发送草稿也会被移除。")
	}
	c := m.confirmRemoval("daemon-delete", m.tr("Delete saved daemon?", "删除已保存的 daemon？"), message, func(m *Model) tea.Cmd {
		if err := config.RemoveDaemonBookmark(u); err != nil {
			m.warn(m.tr("Not deleted: saved daemon addresses could not be updated (tui.json)", "未删除：无法更新已保存的 daemon 地址（tui.json）"))
		} else {
			key := st.items[i-1].key
			m.forgetWatch(key)
			delete(m.parked, key)
			m.notice(m.tr("Saved daemon deleted", "已删除保存的 daemon"))
		}
		m.openDaemonMenuAt(i)
		return nil
	})
	c.cancel = func(m *Model) tea.Cmd { m.openDaemonMenuAt(i); return nil }
	return nil
}

// promptDaemonName asks for a daemon's name; an empty name restores the
// default. sel is the menu entry to return to.
func (m *Model) promptDaemonName(key string, sel int) {
	if key == "" {
		m.warn(m.tr("This daemon's address is unknown; it cannot be named", "无法确定该 daemon 的地址，不能命名"))
		m.openDaemonMenuAt(sel)
		return
	}
	m.promptDaemonNameValue(key, line(m.daemonAliases[key]), sel)
}

// promptDaemonNameValue reopens on invalid names; toasts never repeat the
// input. Cancel returns to the menu.
func (m *Model) promptDaemonNameValue(key, value string, sel int) {
	p := m.prompt("", m.tr("Name daemon (empty restores the default)", "命名 daemon（留空恢复默认）"), m.tr("Name", "名称"), value, func(m *Model, name string) tea.Cmd {
		if err := config.SetDaemonAlias(key, name); err != nil {
			m.warn(m.tr("Not saved: names have at most 40 characters, without control or formatting characters",
				"未保存：名称最多 40 个字符，不能含控制或格式字符"))
			m.promptDaemonNameValue(key, name, sel)
			return nil
		}
		m.notice(m.tr("Daemon name saved", "已保存 daemon 名称"))
		m.openDaemonMenuAt(sel) // reloads aliases after the save
		return nil
	})
	p.cancel = func(m *Model) tea.Cmd { m.openDaemonMenuAt(sel); return nil }
}

// Layout of the daemon menu box, in rows from its top border:
//
//	0              border
//	1              "DAEMON" and the count
//	2 … 2+2n-1     n two-line cards (scrolled window)
//	2+2n           separator
//	3+2n           "+ Add daemon"
//	4+2n           border
//
// Content starts two cells in (border and padding), as in the project list.
const (
	daemonCardTop   = 2
	daemonBoxChrome = 5 // border, title, separator, add button, border
	daemonMaxCards  = 6
)

// daemonMenuWidth is the box width for an available width.
func daemonMenuWidth(avail int) int { return max(1, min(44, avail)) }

// renderDaemonMenu draws the menu at width w (the whole box) and at most
// avail rows. Geometry is relative to the box; the caller places it.
func (m *Model) renderDaemonMenu(p *popup, w, avail int) ([]string, popupGeom) {
	st, ok := p.stash.(*daemonMenu)
	if !ok || w < 8 || avail < 4 {
		return nil, popupGeom{}
	}
	th := m.opts.Theme
	n := st.entries()
	st.selected = min(max(0, st.selected), n)
	st.inner = max(0, w-4)
	st.count = min(n, daemonMaxCards, max(0, (avail-daemonBoxChrome)/2))
	if st.selected < n {
		st.top = max(st.selected-st.count+1, min(st.top, st.selected))
	}
	st.top = min(max(0, st.top), max(0, n-st.count))
	if st.more >= 0 && (st.more < st.top || st.more >= st.top+st.count || render.ProjectMoreWidth(st.inner, true) == 0) {
		st.more = -1
	}
	height := min(avail, daemonBoxChrome+2*st.count)
	b := st.cardBox()
	b.width, b.height = w, height

	count := fmt.Sprint(n)
	title := "\x1b[1m" + paint("DAEMON", th.Text) + "\x1b[22m"
	body := []string{title + strings.Repeat(" ", max(1, st.inner-6-ansi.StringWidth(count))) + paint(count, th.Muted)}
	for i := st.top; i < st.top+st.count; i++ {
		name, detail := m.daemonCard(st, i)
		focused := i == st.selected
		reveal := focused || i == st.hovered || i == st.more
		body = append(body, render.ProjectCard(name, detail, st.inner, i == 0, focused, reveal, i == st.moreHovered || i == st.more, th)...)
	}
	rows := m.cardFrame(body, b, m.tr("  + Add daemon…", "  + 添加 daemon…"), st.selected == n || st.hovered == n)
	if st.more >= 0 {
		m.paintCardActions(b, rows[:len(rows)-1], st.cardSelection, m.daemonActions(st, st.more))
	}
	return rows, popupGeom{w: w, h: len(rows), active: true}
}

func (st *daemonMenu) cardBox() projBox {
	return projBox{headerRows: daemonCardTop - 1, morePadding: 1, width: st.inner + 4, inner: st.inner, start: st.top, count: st.count}
}

// daemonHitAt gives the card (or Add row), ⋯ button or open action.
func (m *Model) daemonHitAt(st *daemonMenu, x, y int) (entry int, more bool, action int) {
	b := st.cardBox()
	if st.more >= 0 {
		if i := b.actionAt(st.more, x, y, len(m.daemonActions(st, st.more))); i >= 0 {
			return -1, false, i
		}
	}
	if y == daemonCardTop+2*b.count+1 {
		return st.entries(), false, -1
	}
	i, more := b.cardAt(x, y)
	return i, more, -1
}

// trackDaemonHover records the pointer's card and ⋯ for the next frame,
// from the geometry of the last one.
func (m *Model) trackDaemonHover(p *popup) {
	st, ok := p.stash.(*daemonMenu)
	if !ok {
		return
	}
	st.hovered, st.moreHovered = -1, -1
	g, s := st.geom, m.side
	if !s.pointerKnown || !g.active {
		return
	}
	x := s.pointerX
	if !g.screen {
		x -= m.lay.mainX
	}
	if !g.contains(x, s.pointerY) {
		return
	}
	entry, more, _ := m.daemonHitAt(st, x-g.x, s.pointerY-g.y)
	st.hovered = entry
	if more {
		st.moreHovered = entry
	}
}

// daemonMenuClick handles a click at (x, y) in the coordinates of g.
func (m *Model) daemonMenuClick(p *popup, st *daemonMenu, g popupGeom, x, y int) tea.Cmd {
	if !g.contains(x, y) {
		return m.closePopup(p)
	}
	entry, more, action := m.daemonHitAt(st, x-g.x, y-g.y)
	switch {
	case action >= 0:
		return m.chooseDaemonAction(st, action)
	case st.more >= 0:
		st.more = -1
	case more:
		st.selected, st.more, st.moreAction = entry, entry, 0
	case entry >= 0:
		st.selected = entry
		return m.chooseDaemon(st, entry)
	}
	return nil
}

// daemonMenuKey: ↑↓ select, → or the ⋯ opens a card's actions, ← or Esc
// closes them, Enter chooses; Esc closes the menu.
func (m *Model) daemonMenuKey(p *popup, st *daemonMenu, ch string) tea.Cmd {
	match := m.opts.Keys.Matcher(ch)
	n := st.entries()
	if st.more >= 0 {
		if a := st.actionKey(match, ch, len(m.daemonActions(st, st.more))); a >= 0 {
			return m.chooseDaemonAction(st, a)
		}
		return nil
	}
	switch {
	case match("tui.select.cancel"):
		return m.closePopup(p)
	case ch == "right" && st.selected < n:
		// Before the first frame the width is unknown; the frame drops a
		// menu that cannot show.
		if st.inner == 0 || render.ProjectMoreWidth(st.inner, true) > 0 {
			st.more, st.moreAction = st.selected, 0
		}
	case match("tui.select.confirm"):
		return m.chooseDaemon(st, st.selected)
	default:
		if step := selectionStep(match); step != 0 {
			st.selected = (st.selected + step + n + 1) % (n + 1)
		} else if page := pageDelta(match, st.count); page != 0 {
			st.selected = max(0, min(n, st.selected+page))
		}
	}
	return nil
}

// daemonMenuWheel moves the selection through the cards.
func (st *daemonMenu) wheel(delta int) {
	st.more = -1
	d := render.Variant(delta < 0, -1, 1)
	st.selected = min(max(0, st.selected+d), st.entries()-1)
}
