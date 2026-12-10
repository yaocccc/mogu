package tui

import (
	"fmt"
	"net/url"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/tui/config"
)

// The daemon menu (sidebar footer "● name ›") lists daemons like the project
// list: two-line cards (name, then address and status), a "⋯" on the
// focused or hovered card for Name and Delete, and a separate "+ Add daemon"
// button below the list, which opens the pairing form (daemon_pair.go).
// Mogu connects one daemon per TUI: saved addresses are never dialed from
// this menu and the current connection's credential is never read. Names live in
// tui.json ("daemonAliases"), read when the client starts, when the menu
// opens and after a change, never per frame. Drawing, hits and keys are in
// daemon_picker.go.

// daemonMenu is the menu's state. Entry 0 is the current daemon, entries
// 1..len(saved) the saved addresses; selected == entries() is the add
// button. top, count and inner describe the last drawn card window, which
// clicks map against.
type daemonMenu struct {
	saved                []string
	selected             int
	more, moreAction     int // entry whose ⋯ actions are open (-1 none)
	top, count, inner    int
	hovered, moreHovered int       // pointer targets of the last frame (-1 none)
	geom                 popupGeom // where the last frame placed the box
}

func (st *daemonMenu) entries() int { return 1 + len(st.saved) }

// rememberDaemon records the credential-free address this client dialed. It
// survives disconnects, so the menu and the name stay while reconnecting.
func (m *Model) rememberDaemon(c *client.Client) {
	if c != nil {
		if u := c.URL(); u != "" {
			m.daemonURL = u
		}
	}
}

// loadDaemonAliases reads the saved names. It reports whether they could be
// read; the caller decides whether to say so.
func (m *Model) loadDaemonAliases() bool {
	aliases, err := config.DaemonAliases()
	if err != nil {
		return false
	}
	m.daemonAliases = aliases
	return true
}

// daemonKey is the alias key of this connection: "local" for local
// discovery, otherwise the canonical WebSocket address ("" when unknown).
func (m *Model) daemonKey() string {
	return config.DaemonAliasKey(m.daemonURL, m.opts.DaemonLocal)
}

// daemonName is the user's name for the current daemon, or "".
func (m *Model) daemonName() string {
	if k := m.daemonKey(); k != "" {
		return line(m.daemonAliases[k])
	}
	return ""
}

// savedName is the user's name for a saved address, or "".
func (m *Model) savedName(u string) string {
	if k := config.DaemonAliasKey(u, false); k != "" {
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
	return k != "" && (k == m.daemonKey() || k == config.DaemonAliasKey(m.daemonURL, false))
}

// daemonCard is the name and the address/status line of entry i. A long
// address is shortened so the status always shows.
func (m *Model) daemonCard(st *daemonMenu, i int) (name, detail string) {
	withStatus := func(addr, status string) string {
		return ansi.Truncate(addr, max(1, st.inner-2-ansi.StringWidth(" · "+status)), "…") + " · " + status
	}
	if i == 0 {
		name = m.daemonName()
		if name == "" {
			name = line(m.info.Hostname)
		}
		if name == "" {
			name = m.tr("Current daemon", "当前 daemon")
		}
		addr := hostPort(m.daemonURL)
		if addr == "" {
			addr = m.tr("local", "本机")
		}
		status := m.tr("online", "在线")
		if m.conn == nil {
			status = m.tr("offline", "离线")
		}
		return name, withStatus(addr, status)
	}
	u := st.saved[i-1]
	name = m.savedName(u)
	if name == "" {
		name = hostPort(u)
	}
	return name, withStatus(line(strings.TrimPrefix(u, "ws://")), m.tr("not connected", "未连接"))
}

// daemonActions is the ⋯ menu of entry i: the current daemon can only be
// named; a saved address can also be deleted.
func (m *Model) daemonActions(i int) []string {
	if i == 0 {
		return []string{m.tr("Name", "命名")}
	}
	return []string{m.tr("Name", "命名"), m.tr("Delete", "删除")}
}

// openDaemonMenu opens the menu on the current daemon.
func (m *Model) openDaemonMenu() { m.openDaemonMenuAt(0) }

// openDaemonMenuAt opens the menu with entry sel selected; the names and
// saved addresses are read here.
func (m *Model) openDaemonMenuAt(sel int) {
	if m.findPopup("daemon") != nil {
		return
	}
	ok := m.loadDaemonAliases()
	saved, err := config.DaemonBookmarks()
	if err != nil || !ok {
		// The error may quote the file; keep the toast fixed.
		m.warn(m.tr("Saved daemon addresses or names could not be read (tui.json)", "无法读取已保存的 daemon 地址或名称（tui.json）"))
	}
	st := &daemonMenu{more: -1, hovered: -1, moreHovered: -1}
	for _, u := range saved {
		if !m.sameEndpoint(u) {
			st.saved = append(st.saved, u)
		}
	}
	st.selected = min(max(0, sel), st.entries())
	p := newPopup(kindList, "DAEMON")
	p.tag, p.stash = "daemon", st
	m.push(p)
}

// closeDaemonMenu removes the menu, returning its selection.
func (m *Model) closeDaemonMenu() int {
	p := m.findPopup("daemon")
	if p == nil {
		return 0
	}
	sel := 0
	if st, ok := p.stash.(*daemonMenu); ok {
		sel = st.selected
	}
	m.pop(p)
	return sel
}

// chooseDaemon acts on entry i (the add button when i == entries()).
func (m *Model) chooseDaemon(st *daemonMenu, i int) tea.Cmd {
	m.closeDaemonMenu()
	switch {
	case i >= st.entries():
		m.openPairForm("", "")
	case i > 0:
		m.openSavedDaemon(st.saved[i-1])
	}
	return nil // the current daemon: just close
}

// chooseDaemonAction runs ⋯ action a of the entry whose actions are open.
func (m *Model) chooseDaemonAction(st *daemonMenu, a int) tea.Cmd {
	i := st.more
	st.more = -1
	if i < 0 || i >= st.entries() || a < 0 || a >= len(m.daemonActions(i)) {
		return nil
	}
	m.closeDaemonMenu()
	if a == 0 {
		key := m.daemonKey()
		if i > 0 {
			key = config.DaemonAliasKey(st.saved[i-1], false)
		}
		m.promptDaemonName(key, i)
		return nil
	}
	u := st.saved[i-1]
	c := newPopup(kindConfirm, m.tr("Delete saved daemon?", "删除已保存的 daemon？"))
	c.tag = "daemon-delete"
	c.message = fmt.Sprintf(m.tr("Only removes %s and its name from this client; the daemon and its sessions are not affected.",
		"仅从本客户端移除 %s 及其名称，不影响该 daemon 和其中的会话。"), line(u))
	c.options = []option{{label: m.tr("Delete", "删除"), value: "yes"}, {label: m.tr("Cancel", "取消"), value: "no"}}
	c.selected = 1
	c.choose = func(m *Model, o option) tea.Cmd {
		if o.value != "yes" {
			m.openDaemonMenuAt(i)
			return nil
		}
		if err := config.RemoveDaemonBookmark(u); err != nil {
			m.warn(m.tr("Not deleted: saved daemon addresses could not be updated (tui.json)", "未删除：无法更新已保存的 daemon 地址（tui.json）"))
		} else {
			m.notice(m.tr("Saved daemon deleted", "已删除保存的 daemon"))
		}
		m.openDaemonMenuAt(i)
		return nil
	}
	c.cancel = func(m *Model) tea.Cmd { m.openDaemonMenuAt(i); return nil }
	m.push(c)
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
