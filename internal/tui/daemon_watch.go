package tui

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
)

// Only parked hosts keep a live-list connection. Each attempt has
// a new identity; a late close cannot affect its replacement.
// The foreground uses the normal client instead of a second connection.
type daemonWatch struct {
	item         daemonItem
	cancel       context.CancelFunc
	retry        time.Duration
	refused      bool
	incompatible bool
	online       bool
	conn         *client.Client
	titleBusy    bool
	titleRefresh bool
}

type watchMsg struct {
	cache    map[string]int64
	listed   proto.SessionsListResult
	watch    *daemonWatch
	conn     *client.Client // nil on failure
	info     proto.DaemonInfo
	skew     time.Duration // sampled at handshake, only on the initial list
	live     []proto.SessionInfo
	titles   map[string]int // logical ID -> requesting tab, as in request.titleTabs
	recent   bool
	projects *proto.ProjectsResult
	sidebar  bool
	refused  bool
	mismatch bool
}

func (m *Model) nextWatchRetry(prev time.Duration) time.Duration {
	base := m.watchRetryBase
	if base <= 0 {
		base = time.Second
	}
	return min(15*base, max(base, 2*prev))
}

func (m *Model) stopWatch(key string) {
	if w := m.watches[key]; w != nil {
		if w.cancel != nil {
			w.cancel()
		}
		delete(m.watches, key)
	}
}

// Deleting or replacing a pairing invalidates both its monitor and any
// startup dialer which may have captured a stale credential.
func (m *Model) forgetWatch(key string) {
	m.stopWatch(key)
	if key == m.startKey {
		m.startDial = nil
	}
}

func (m *Model) startWatch(it daemonItem, delay time.Duration) tea.Cmd {
	s := m.parked[it.key]
	if s == nil || (!s.visited && !s.watchOnly) || it.key == m.daemonKey() {
		return nil
	}
	m.stopWatch(it.key)
	w := &daemonWatch{item: it, retry: delay}
	m.watches[it.key] = w
	dial, _, err := m.dialerFor(it)
	if err != nil || dial == nil {
		w.refused = true
		return nil
	}
	life, cancel := context.WithCancel(m.ctx)
	w.cancel = cancel
	restore := !s.openedLive
	store := m.stateStore()
	return func() tea.Msg {
		if delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-life.Done():
				timer.Stop()
				return nil
			case <-timer.C:
			}
		}
		if life.Err() != nil {
			return nil
		}
		ctx, done := context.WithTimeout(life, 10*time.Second)
		defer done()
		c, info, err := dial(ctx)
		// A dialer can return the incompatible version along with an error.
		// Only a failed dial can have no version to check.
		if errors.Is(err, client.ErrDaemonProtocol) || (err == nil || info.Protocol != 0) && info.Protocol != proto.Version {
			if c != nil {
				c.Close()
			}
			return watchMsg{watch: w, mismatch: true}
		}
		if err != nil {
			return watchMsg{watch: w, refused: !it.local && (errors.Is(err, client.ErrUnauthorized) || errors.Is(err, client.ErrNotPaired))}
		}
		skew := daemonSkew(info)
		stop := context.AfterFunc(life, c.Close)
		go func() { <-c.Done(); stop() }()
		// Use wire order, not wakeup order: discard broadcasts from before
		// the initial list response, never ones which followed it.
		if c.Ordered(ctx, proto.MethodSessionsLive, nil, proto.MethodSessionsLive) != nil {
			c.Close()
			return watchMsg{watch: w}
		}
		v := watchNext(w, c, info, true, false)
		v.skew = skew
		if restore && v.conn != nil {
			v.cache = store.ActiveSessions(it.key)
			if len(v.cache) > 0 && c.Call(ctx, proto.MethodSessionsList, activeQuery(v.cache), &v.listed) != nil {
				v.listed = proto.SessionsListResult{}
			}
		}
		return v
	}
}

func watchNext(w *daemonWatch, c *client.Client, info proto.DaemonInfo, initial, changes bool) watchMsg {
	for msg := range c.Events() {
		data := msg.Data
		// Sidebar updates belong to the handshake snapshot, not the live
		// list. Keep updates that arrived while that list was in flight.
		if msg.Event == proto.EventPluginSidebarChanged {
			var v proto.PluginSidebar
			if json.Unmarshal(data, &v) == nil {
				info.PluginSidebar, info.PluginFooter = v.Items, v.Footer
				if !initial {
					return watchMsg{watch: w, conn: c, info: info, sidebar: true}
				}
			}
			continue
		}
		if initial {
			if msg.Tag != proto.MethodSessionsLive {
				continue
			}
			data = msg.Result
		} else if msg.Event != proto.EventSessionsLive {
			// A parked host can own RECENTS or pending startup titles.
			if msg.Event == proto.EventSessionsChanged && changes {
				return watchMsg{watch: w, conn: c, info: info, recent: true}
			}
			if msg.Event == proto.EventProjectsChanged {
				var list proto.ProjectsResult
				if json.Unmarshal(data, &list) == nil {
					return watchMsg{watch: w, conn: c, info: info, projects: &list}
				}
			}
			continue
		}
		var list proto.SessionsLive
		if msg.Error != nil || json.Unmarshal(data, &list) != nil {
			c.Close()
			break
		}
		return watchMsg{watch: w, conn: c, info: info, live: list.Sessions}
	}
	return watchMsg{watch: w}
}

func (m *Model) receiveWatch(v watchMsg) tea.Cmd {
	w := v.watch
	key := w.item.key
	s := m.parked[key]
	if s == nil || m.watches[key] != w || m.ctx.Err() != nil {
		if v.conn != nil {
			v.conn.Close()
		}
		return nil
	}
	// Title calls run alongside the event reader; never start a second reader.
	if v.titles != nil {
		w.titleBusy = false
		s.updateTitles(s.tabs, v.titles, v.listed)
		if w.titleRefresh {
			w.titleRefresh = false
			return m.watchTitles(s, w)
		}
		return nil
	}
	switch {
	case v.refused || v.mismatch:
		// A refusal is unauthenticated. Stop retrying, but retain the credential.
		m.stopWatch(key)
		m.watches[key] = &daemonWatch{item: w.item, refused: v.refused, incompatible: v.mismatch}
		return nil
	case v.conn == nil:
		return m.startWatch(w.item, m.nextWatchRetry(w.retry))
	}
	resume := !w.online && s.openedLive
	if !w.online {
		w.conn = v.conn
		s.recentPages.cancel()
		s.skew = v.skew
		if s.watchOnly && s.local {
			s.url = v.conn.URL()
		}
		// A previously visited host keeps its last foreground process identity,
		// while presentation metadata always reflects the latest handshake.
		s.info.PluginSidebar, s.info.PluginFooter = v.info.PluginSidebar, v.info.PluginFooter
		s.info.Backends = maps.Clone(v.info.Backends)
	}
	w.online, w.retry = true, 0
	var page, titles tea.Cmd
	switch {
	case v.sidebar:
		s.info.PluginSidebar, s.info.PluginFooter = v.info.PluginSidebar, v.info.PluginFooter
	case v.projects != nil:
		s.projects, s.projectsKnown = v.projects.Projects, true
		if i := findProject(s.projects, s.selected, true); i >= 0 {
			s.selected = refOf(s.projects[i])
		}
	case v.recent:
		titles = m.watchTitles(s, w)
		if s == m.workspace && s.cwd != "" {
			page = m.loadRecent(s, "")
		}
	default:
		m.updateSideChoices(func() {
			s.running = v.live
			m.updateParked(s, v.info, v.live, v.cache)
			if len(v.cache) > 0 {
				m.restoreActive(s, v.cache, v.listed)
			}
		})
		// A change may have been missed between connections.
		if resume {
			titles = m.watchTitles(s, w)
		}
	}
	changes := (s == m.workspace && s.cwd != "") || slices.ContainsFunc(s.tabs, s.pendingSummaryTitle)
	return tea.Batch(page, titles, func() tea.Msg { return watchNext(w, v.conn, v.info, false, changes) })
}

func (s *daemonScope) pendingSummaryTitle(t *tab) bool {
	return t.pendingTitle != nil && s.needsSummaryTitle(t)
}

func (m *Model) watchTitles(s *daemonScope, w *daemonWatch) tea.Cmd {
	if w.titleBusy {
		w.titleRefresh = true
		return nil
	}
	tabs := make(map[string]int)
	for _, t := range s.tabs {
		if s.pendingSummaryTitle(t) {
			tabs[t.logicalID] = t.id
		}
	}
	if len(tabs) == 0 {
		return nil
	}
	w.titleBusy = true
	life, c := m.ctx, w.conn
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(life, 10*time.Second)
		defer cancel()
		ids := slices.Sorted(maps.Keys(tabs))
		fetched := make(map[string]int, len(tabs))
		merged := proto.SessionsListResult{Sessions: []proto.SessionSummary{}}
		for batch := range slices.Chunk(ids, 200) {
			var page proto.SessionsListResult
			if c.Call(ctx, proto.MethodSessionsList, proto.SessionsListParams{LogicalIDs: batch, Indexed: true}, &page) != nil || !completeActiveList(page) {
				break
			}
			merged.Sessions = append(merged.Sessions, page.Sessions...)
			merged.Total += page.Total
			merged.TitlesPending = merged.TitlesPending || page.TitlesPending
			for _, id := range batch {
				fetched[id] = tabs[id]
			}
		}
		v := watchMsg{watch: w, conn: c, titles: fetched}
		if len(fetched) > 0 {
			v.listed = merged
		}
		return v
	}
}

func (s *daemonScope) updateTitles(tabs []*tab, requested map[string]int, list proto.SessionsListResult) {
	if len(tabs) == 0 || !completeActiveList(list) {
		return
	}
	names := make(map[string]string)
	for _, row := range list.Sessions {
		if row.Session == "" && (row.Status == "" || row.Status == proto.StatusIdle) {
			names[row.LogicalID] = summaryText(row)
		}
	}
	for _, t := range tabs {
		if id, ok := requested[t.logicalID]; !ok || id != t.id || t.pendingTitle == nil {
			continue
		}
		if name := names[t.logicalID]; name != "" && s.needsSummaryTitle(t) {
			t.summary.Title = name
			if card, ok := s.cards[t]; ok {
				card.title = line(name)
				s.cards[t] = card
			}
		} else if list.TitlesPending {
			continue
		}
		t.pendingTitle = nil
	}
}

// Parked cards are display data only. Never consult the current daemon's
// history, model catalog or live handles for a card from another workspace.
type parkedCard struct {
	title, status, backend string
	backendLabel           string
	started                time.Time // current run, in this daemon's clock
}

func (s *daemonScope) item() daemonItem {
	return daemonItem{key: s.key, url: s.url, local: s.local}
}

// hostLabel prefers the user's name for the daemon, then its reported
// hostname (sanitized), then "local" or the address.
func (m *Model) hostLabel(key, url, hostname string, local bool) string {
	if name := line(m.daemonAliases[key]); name != "" {
		return name
	}
	if name := line(hostname); name != "" {
		return name
	}
	if local {
		return m.tr("local", "本机")
	}
	return hostPort(url)
}

// hostNames labels the foreground daemon and every parked one in Active.
// Daemons with the same label are told apart by their address.
func (m *Model) hostNames(parked []*daemonScope, foreground bool) map[string]string {
	// Even the only visible row needs a host label if it came from a
	// startup watch, or the selected chat is outside the workspace.
	if m.workspace == nil && (len(parked) == 0 || len(parked) == 1 && !foreground && !parked[0].watchOnly) {
		return nil
	}
	type host struct {
		url, hostname string
		local         bool
	}
	hosts := map[string]host{}
	if key := m.daemonKey(); foreground && key != "" {
		hosts[key] = host{m.daemonURL, m.info.Hostname, m.opts.DaemonLocal}
	}
	for _, s := range parked {
		hosts[s.key] = host{s.url, s.info.Hostname, s.local}
	}
	names, count := map[string]string{}, map[string]int{}
	for key, h := range hosts {
		names[key] = m.hostLabel(key, h.url, h.hostname, h.local)
		count[names[key]]++
	}
	for key, h := range hosts {
		if count[names[key]] > 1 {
			names[key] += " (" + cmp.Or(hostPort(h.url), m.tr("local", "本机")) + ")"
		}
	}
	return names
}

func (m *Model) activateCard(list sideChoices, t *tab) tea.Cmd {
	m.afterConnect = nil
	s := list.remote[t]
	if s == nil {
		return m.activate(t)
	}
	cmd := m.followChat(s.item())
	// Loading the scope is synchronous, but an unavailable credential
	// can leave us on the original daemon with a pairing form instead.
	if m.daemonKey() == s.key && t.summary != nil {
		delete(m.closedLive, liveKey(*t.summary))
		m.summaries = slices.DeleteFunc(m.summaries, func(card *tab) bool { return card == t })
		loaded := newTab()
		loaded.id, loaded.order, loaded.cachedID = t.id, t.order, t.cachedID
		loaded.session, loaded.logicalID, loaded.file, loaded.cwd, loaded.source, loaded.explicit = t.session, t.logicalID, t.file, t.cwd, sessionOwnerBackend(t.summary.Source, t.summary.BackendID), true
		*t = *loaded
		m.tabs = append(m.tabs, t)
		m.saveTab(t, 0)
	}
	if m.daemonKey() == s.key && m.byID(t.id) == t {
		m.cur, m.sideFocus, t.unread = t, false, false
		m.askedSetup, m.startup = true, false
	}
	return cmd
}

// Parked tabs have no subscription. The only action on close is local.
func (m *Model) closeParked(s *daemonScope, t *tab) tea.Cmd {
	i := slices.Index(s.tabs, t)
	if i < 0 || m.parked[s.key] != s {
		return nil
	}
	m.forgetActive(s.key, t)
	rememberClosed(&s.closedLive, cmp.Or(historyKey(t.logicalID, ""), t.session), s.cards[t].status)
	delete(s.cards, t)
	s.tabs = slices.Delete(s.tabs, i, i+1)
	if s.cur == t {
		s.cur = firstMatch(s.tabs, func(tab *tab) bool { return tab.summary == nil })
		if s.cur == nil && !s.watchOnly {
			s.cur = m.allocTab(s.cwd)
			s.tabs = append(s.tabs, s.cur)
		}
	}
	return nil
}

// Closing an Active row must not immediately add it back on the next
// sessions.live. A new question needs attention even within the same run.
func rememberClosed(closed *map[string]string, key, status string) {
	if key != "" {
		if *closed == nil {
			*closed = make(map[string]string)
		}
		(*closed)[key] = cmp.Or(status, "working")
	}
}

func liveKey(r proto.SessionInfo) string {
	return cmp.Or(historyKey(r.LogicalID, ""), r.Session)
}

func pruneClosed(closed map[string]string, live []proto.SessionInfo, same bool) {
	if len(closed) == 0 {
		return
	}
	if same {
		// A closed handle can gain a stable ID during the same run.
		for _, r := range live {
			if status := closed[r.Session]; status != "" {
				closed[liveKey(r)] = status
			}
		}
	}
	for key, last := range closed {
		i := slices.IndexFunc(live, func(r proto.SessionInfo) bool { return key == liveKey(r) })
		if i < 0 {
			delete(closed, key)
			continue
		}
		status := runningStatus(live[i])
		switch {
		case status == "":
			delete(closed, key)
		case status == "input" && last != "input":
			// Show a question without reopening the closed task or caching it.
			closed[key] = "reminder"
		default:
			closed[key] = status
		}
	}
}

func (m *Model) updateParked(s *daemonScope, info proto.DaemonInfo, live []proto.SessionInfo, cache map[string]int64) {
	same := info.StartedAt != 0 && info.StartedAt == s.info.StartedAt && info.PID == s.info.PID
	// Only a never-visited host can adopt the watch's process identity.
	// Old handles cannot match in a new process and are pruned below.
	if s.watchOnly {
		if !same {
			s.closedLive = nil
		}
		s.info = info
	}
	canUseHandles := same || s.watchOnly && info.StartedAt != 0
	pruneClosed(s.closedLive, live, same)
	m.mergeLive(s, live, same, canUseHandles, cache)
	s.openedLive = true
}

// Init runs after the workspace handshake. Never repeat startup discovery
// on a reconnect or take a foreground credential to another host.
func (m *Model) followOnStartup() tea.Cmd {
	if m.conn == nil || m.opts.Connect == nil {
		return nil
	}
	prefs := m.stateStore().ReadPreferences()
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
