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
	titleRefresh titleRefresh
}

type titleRefresh uint8

const (
	noTitles titleRefresh = iota
	missingTitles
	allTitles
)

type watchMsg struct {
	listed   proto.SessionsListResult
	watch    *daemonWatch
	conn     *client.Client // nil on failure
	info     proto.DaemonInfo
	skew     time.Duration // sampled at handshake, only on the initial list
	live     []proto.SessionInfo
	titles   map[string]int // logical ID -> requesting tab, as in request.titleTabs
	listID   uint64
	partial  []string // same-watch confirmations unaffected by a truncated ID batch
	recent   bool
	projects *proto.ProjectsResult
	footer   bool
	refused  bool
	mismatch bool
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
		return v
	}
}

func watchNext(w *daemonWatch, c *client.Client, info proto.DaemonInfo, initial, changes bool) watchMsg {
	for msg := range c.Events() {
		data := msg.Data
		// Quota footer updates belong to the handshake snapshot, not the live
		// list. Keep updates that arrived while that list was in flight.
		if msg.Event == proto.EventUsageFooterChanged {
			var v proto.UsageFooter
			if json.Unmarshal(data, &v) == nil {
				info.QuotaFooter = v.Footer
				if !initial {
					return watchMsg{watch: w, conn: c, info: info, footer: true}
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
			// A parked host can own recents, off-page parents or pending titles.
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
		defer m.restoreSideFocus()()
		w.titleBusy = false
		for _, id := range v.partial {
			if p := s.parents[id]; p != nil && p.version == v.listID {
				p.visibility = parentVisible
			}
		}
		s.currentTitles(v.titles, v.listID, v.listed.Sessions)
		s.updateTitles(s.tabs, v.titles, v.listed)
		if next := w.titleRefresh; next != noTitles {
			w.titleRefresh = noTitles
			return m.readWatchTitles(s, w, next, nil)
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
		return m.startWatch(w.item, min(15*time.Second, max(time.Second, 2*w.retry)))
	}
	resume := !w.online && s.openedLive
	if !w.online {
		w.conn = v.conn
		s.cancelRecent()
		s.skew = v.skew
		if s.watchOnly && s.local {
			s.url = v.conn.URL()
		}
		// A previously visited host keeps its last foreground process identity,
		// while presentation metadata always reflects the latest handshake.
		s.info.QuotaFooter = v.info.QuotaFooter
		s.info.Backends = maps.Clone(v.info.Backends)
	}
	w.online, w.retry = true, 0
	var page, titles tea.Cmd
	if resume && s == m.workspace && m.opts.SidebarByProject {
		// Reattach expanded groups that may have lost an in-flight page.
		page = m.refreshHistory(s)
	}
	switch {
	case v.footer:
		s.info.QuotaFooter = v.info.QuotaFooter
	case v.projects != nil:
		defer m.restoreSideFocus()()
		s.projects, s.projectsKnown = v.projects.Projects, true
		page = m.projectsChanged(s)
		if i := findProject(s.projects, s.selected, true); i >= 0 {
			s.selected = refOf(s.projects[i])
		}
	case v.recent:
		titles = m.watchTitles(s, w)
		if s == m.workspace {
			page = m.refreshHistory(s)
		}
	default:
		if s == m.workspace && page == nil && hasNewSend(s.running, v.live) {
			page = m.refreshHistory(s)
		}
		var needTitles bool
		m.updateSideChoices(func() {
			needTitles = m.updateParked(s, v.info, v.live)
			if resume {
				s.recheckParents()
			}
		})
		// A change may have been missed between connections.
		if resume {
			titles = m.readWatchTitles(s, w, allTitles, nil)
		} else if needTitles {
			titles = m.readWatchTitles(s, w, missingTitles, nil)
		}
	}
	changes := s == m.workspace || len(s.parents) != 0 || slices.ContainsFunc(s.tabs, s.pendingSummaryTitle)
	return tea.Batch(page, titles, func() tea.Msg { return watchNext(w, v.conn, v.info, false, changes) })
}

// A watched workspace needs new page boundaries after a send, not
// whenever a peer opens or closes a writer.
func hasNewSend(previous, live []proto.SessionInfo) bool {
	last := make(map[string]int64, len(previous))
	for _, r := range previous {
		last[r.LogicalID] = r.LastUserAt
	}
	for _, r := range live {
		if r.DelegatedBy == "" && r.LastUserAt > last[r.LogicalID] {
			return true
		}
	}
	return false
}

func (s *daemonScope) pendingSummaryTitle(t *tab) bool {
	return t.pendingTitle != nil && s.needsSummaryTitle(t)
}

func (m *Model) watchTitles(s *daemonScope, w *daemonWatch) tea.Cmd {
	// A never-visited host has no parked pages. Its last complete ID
	// result on this same connection survives a truncated (not failed)
	// reply. Never fall back to a cached workspace or a former connection.
	var confirmed []string
	if s.watchOnly && !w.titleBusy {
		for id, p := range s.parents {
			if p.visibility == parentVisible && !s.hasWriter(id) {
				confirmed = append(confirmed, id)
			}
		}
	}
	m.updateSideChoices(s.recheckParents)
	return m.readWatchTitles(s, w, allTitles, confirmed)
}

// Serialize only the reads. A new child needs missing titles, not a
// second check of every parent in the current batch.
func (m *Model) readWatchTitles(s *daemonScope, w *daemonWatch, refresh titleRefresh, confirmed []string) tea.Cmd {
	if w.titleBusy {
		w.titleRefresh = max(w.titleRefresh, refresh)
		return nil
	}
	tabs := s.parentLookups(refresh == allTitles)
	for _, t := range s.tabs {
		if s.pendingSummaryTitle(t) {
			tabs[t.logicalID] = t.id
		}
	}
	if len(tabs) == 0 {
		return nil
	}
	w.titleBusy = true
	listID := s.beginTitles(tabs)
	life, c := m.ctx, w.conn
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(life, 10*time.Second)
		defer cancel()
		ids := slices.Sorted(maps.Keys(tabs))
		fetched := make(map[string]int, len(tabs))
		v := watchMsg{watch: w, conn: c, titles: fetched, listID: listID}
		merged := proto.SessionsListResult{Sessions: []proto.SessionSummary{}}
		for batch := range slices.Chunk(ids, 200) {
			var page proto.SessionsListResult
			if c.Call(ctx, proto.MethodSessionsList, proto.SessionsListParams{LogicalIDs: batch, Indexed: true}, &page) != nil {
				break
			}
			if !completeTitleList(page) {
				for _, id := range confirmed {
					if _, ok := slices.BinarySearch(batch, id); ok {
						v.partial = append(v.partial, id)
					}
				}
				break
			}
			merged.Sessions = append(merged.Sessions, page.Sessions...)
			merged.Total += page.Total
			merged.TitlesPending = merged.TitlesPending || page.TitlesPending
			for _, id := range batch {
				fetched[id] = tabs[id]
			}
		}
		if len(fetched) > 0 {
			v.listed = merged
		}
		return v
	}
}

// Parked cards are display data only. Never consult the current daemon's
// history, model catalog or live handles for a card from another workspace.
type parkedCard struct {
	status, backend string
	backendLabel    string
	started         time.Time // current run, in this daemon's clock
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

func (m *Model) activateCard(s *daemonScope, t *tab) tea.Cmd {
	m.afterConnect = nil
	if s == &m.daemonScope {
		return m.activate(t)
	}
	cmd := m.followChat(s.item())
	// Loading the scope is synchronous, but an unavailable credential
	// can leave us on the original daemon with a pairing form instead.
	if m.daemonKey() == s.key && t.summary != nil {
		m.summaries = slices.DeleteFunc(m.summaries, func(card *tab) bool { return card == t })
		loaded := newTab()
		loaded.id, loaded.order = t.id, t.order
		loaded.session, loaded.logicalID, loaded.file, loaded.cwd, loaded.source, loaded.explicit = t.session, t.logicalID, t.file, t.cwd, sessionOwnerBackend(t.summary.Source, t.summary.BackendID), true
		*t = *loaded
		m.tabs = append(m.tabs, t)
	}
	if m.daemonKey() == s.key && m.byID(t.id) == t {
		m.cur, m.sideFocus, t.unread = t, false, false
		m.cwdChecked, m.startup = true, false
	}
	return cmd
}

func (m *Model) updateParked(s *daemonScope, info proto.DaemonInfo, live []proto.SessionInfo) bool {
	same := info.StartedAt != 0 && info.StartedAt == s.info.StartedAt && info.PID == s.info.PID
	// Only a never-visited host can adopt the watch's process identity.
	// Old handles cannot match in a new process and are pruned below.
	if s.watchOnly {
		s.info = info
	}
	canUseHandles := same || s.watchOnly && info.StartedAt != 0
	needParents := s.setLive(live, nil, 0)
	needTitles := m.mergeLive(s, live, same, canUseHandles)
	s.openedLive = true
	return needTitles || needParents
}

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
