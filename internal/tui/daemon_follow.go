package tui

import (
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/tui/config"
)

// Init runs after the workspace handshake. Never repeat startup discovery
// on a reconnect or take a foreground credential to another host.
func (m *Model) followOnStartup() tea.Cmd {
	if m.conn == nil || m.opts.Connect == nil {
		return nil
	}
	prefs := config.ReadPreferences()
	keys, err := prefs.DaemonFollowAtStartup()
	if err != nil {
		if m.opts.Notice == "" {
			m.warn(m.tr("Cannot read startup follow settings (tui.json)", "无法读取启动关注设置（tui.json）"))
		}
		return nil
	}
	if len(keys) == 0 {
		return nil
	}
	saved, _ := prefs.DaemonBookmarks()
	bookmarks := make(map[string]string, len(saved))
	for _, u := range saved {
		bookmarks[config.DaemonAliasKey(u, false)] = u
	}
	// The public URL can also be bookmarked or passed through --url.
	// Prefer local discovery when both background targets are opted in.
	foreground := config.DaemonAliasKey(m.daemonURL, false)
	var localKey string
	if !m.opts.DaemonLocal && m.opts.LocalAddress != nil && slices.Contains(keys, config.LocalDaemonAliasKey) {
		localKey = config.DaemonAliasKey(m.opts.LocalAddress(), false)
	}
	var cmds []tea.Cmd
	for _, key := range keys {
		if key == m.startKey || key == foreground || key == localKey || m.parked[key] != nil {
			continue
		}
		local := key == config.LocalDaemonAliasKey
		url := bookmarks[key]
		if local && (m.opts.DaemonLocal || localKey != "" && localKey == foreground) {
			continue
		}
		if !local && (url == "" || !client.AddressAllowed(url)) {
			continue
		}
		s := &daemonScope{
			key: key, url: url, local: local, needCwd: true, startup: true,
			watchOnly: true, cards: make(map[*tab]parkedCard),
		}
		m.parked[key] = s
		if !local && key == m.opts.RefusedDaemon {
			m.watches[key] = &daemonWatch{item: s.item(), refused: true}
			continue
		}
		if cmd := m.startWatch(s.item(), 0); cmd != nil {
			cmds = append(cmds, cmd)
		} else {
			// A missing or unusable pairing is not a reason to dial.
			m.stopWatch(key)
			delete(m.parked, key)
		}
	}
	return tea.Batch(cmds...)
}
