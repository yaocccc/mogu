package tui

import (
	"cmp"
	"fmt"
	"net/url"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/tui/sidebar"
)

// The daemon menu (sidebar footer "● name ›") lists daemons like the project
// list: two-line cards (name, then address and status), a "⋯" on the
// focused or hovered card for naming, removal and startup following,
// and "+ Add daemon" below to open the pairing form (daemon_pair.go).
// Choosing another daemon switches to it (daemon_switch.go). A daemon
// without a credential here opens the pairing form
// instead. Names live in tui.json ("daemonAliases"), read when the client
// starts, when the menu opens and after a change, never per frame.

// daemonMenu is the menu's state. Entry 0 is the current daemon, entries
// 1..len(items) the other daemons; selected == entries() is the add
// button. top, count and inner describe the last drawn card window, which
// clicks map against.
type daemonMenu struct {
	items            []daemonItem
	paired, followed map[string]bool // canonical identities only, never credentials
	cardSelection
	top, count, inner    int
	hovered, moreHovered int       // pointer targets of the last frame (-1 none)
	geom                 popupGeom // where the last frame placed the box
}

func (st *daemonMenu) entries() int { return 1 + len(st.items) }

func (m *Model) menuDaemon(st *daemonMenu, i int) daemonItem {
	if i == 0 {
		return m.sidebarScope().item()
	}
	return st.items[i-1]
}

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

func (m *Model) daemonActivity(live []proto.SessionInfo) string {
	working, waiting := 0, 0
	for _, row := range live {
		if row.Session == "" {
			continue
		}
		switch sidebar.VisibleStatus(row) {
		case "working":
			working++
		case "input":
			waiting++
		}
	}
	status := m.tr("online", "在线")
	if working > 0 {
		status += fmt.Sprintf(" · ▶ %d", working)
	}
	if waiting > 0 {
		status += fmt.Sprintf(" · ? %d", waiting)
	}
	return status
}

// daemonCard is the name and the address/status line of entry i. A long
// address is shortened so the status always shows.
func (m *Model) daemonCard(st *daemonMenu, i int) (string, string) {
	it := m.menuDaemon(st, i)
	format := func(name, addr, status string) (string, string) {
		if st.followed[it.key] {
			name = "★ " + name
		}
		return name, ansi.Truncate(addr, max(1, st.inner-2-ansi.StringWidth(" · "+status)), "…") + " · " + status
	}
	if i == 0 {
		s := m.sidebarScope()
		name := cmp.Or(m.daemonName(), line(s.info.Hostname), m.tr("Current daemon", "当前 daemon"))
		addr := cmp.Or(hostPort(s.url), m.tr("local", "本机"))
		var status string
		switch {
		case m.workspaceOnline():
			status = m.daemonActivity(s.running)
		case m.workspace != nil:
			if w := m.watches[s.key]; w != nil && w.refused {
				status = m.tr("pair again", "需重新配对")
			} else if w != nil && w.incompatible {
				status = m.tr("incompatible", "协议不兼容")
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
		return format(name, addr, status)
	}
	name := line(m.daemonAliases[it.key])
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
		status = m.daemonActivity(m.running)
	} else if w := m.watches[it.key]; w != nil {
		switch {
		case w.refused:
			status = m.tr("pair again", "需重新配对")
		case w.incompatible:
			status = m.tr("incompatible", "协议不兼容")
		case w.online && m.parked[it.key] != nil:
			status = m.daemonActivity(m.parked[it.key].running)
		default:
			status = m.tr("connecting…", "连接中…")
		}
	}
	return format(name, addr, status)
}

// Keep Name and Delete in their existing positions. An old opt-in can
// always be removed, including after the credential has gone missing.
func (m *Model) daemonActions(st *daemonMenu, i int) []string {
	it := m.menuDaemon(st, i)
	labels := []string{m.tr("Name", "命名")}
	if it.saved {
		labels = append(labels, m.tr("Delete", "删除"))
	}
	if st.followed[it.key] {
		labels = append(labels, m.tr("Unfollow on startup", "取消启动时关注"))
	} else if it.local || st.paired[it.key] {
		labels = append(labels, m.tr("Follow on startup", "启动时关注"))
	}
	return labels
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
	follows, followErr := prefs.DaemonFollowAtStartup()
	if err != nil || namesErr != nil || followErr != nil {
		// The error may quote the file; keep the toast fixed.
		m.warn(m.tr("Saved daemon preferences could not be read (tui.json)", "无法读取保存的 daemon 设置（tui.json）"))
	}
	st := &daemonMenu{cardSelection: cardSelection{more: -1}, hovered: -1, moreHovered: -1,
		paired: make(map[string]bool), followed: make(map[string]bool)}
	for _, key := range follows {
		st.followed[key] = true
	}
	st.items = m.daemonItems(st, saved)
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
	it := m.menuDaemon(st, i)
	if a == 0 {
		m.closeDaemonMenu()
		m.promptDaemonName(it.key, i)
		return nil
	}
	if !it.saved || a != 1 {
		on := !st.followed[it.key]
		if err := config.SetDaemonFollowAtStartup(it.key, on); err != nil {
			m.closeDaemonMenu()
			return m.warn(m.tr("Could not save startup follow setting. Check the pairing and tui.json.",
				"无法保存启动关注设置，请检查配对和 tui.json。"))
		}
		st.followed[it.key] = on
		if s := m.parked[it.key]; !on && s != nil && s.watchOnly {
			m.stopWatch(it.key)
			m.updateSideChoices(func() { delete(m.parked, it.key) })
		}
		return nil
	}
	m.closeDaemonMenu()
	u := it.url
	message := fmt.Sprintf(m.tr("Remove %s, its saved pairing and startup preference from this client. The daemon and its sessions are unaffected.",
		"从本客户端移除 %s 及其配对凭据和启动关注设置，不影响该 daemon 和其中的会话。"), line(u))
	if s := m.parked[it.key]; s != nil && !s.watchOnly {
		message += m.tr(" Its tabs and unsent drafts on this client will be discarded.", " 该主机在本客户端的标签和未发送草稿也会被移除。")
	}
	c := m.confirmRemoval("daemon-delete", m.tr("Delete saved daemon?", "删除已保存的 daemon？"), message, func(m *Model) tea.Cmd {
		if err := config.RemoveDaemonBookmark(u); err != nil {
			m.warn(m.tr("Not deleted: saved daemon addresses could not be updated (tui.json)", "未删除：无法更新已保存的 daemon 地址（tui.json）"))
		} else {
			key := it.key
			m.forgetWatch(key)
			m.updateSideChoices(func() { delete(m.parked, key) })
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
	title := bold("DAEMON", th.Text)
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
	// Cover the underlying labels completely, including Add when the
	// final card has three actions. Keep the same inset as the card text.
	return projBox{headerRows: daemonCardTop - 1, morePadding: 1, actionWidth: st.inner - 2,
		width: st.inner + 4, inner: st.inner, start: st.top, count: st.count}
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
