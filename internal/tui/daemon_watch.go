package tui

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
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
}

type watchMsg struct {
	watch    *daemonWatch
	conn     *client.Client // nil on failure
	info     proto.DaemonInfo
	skew     time.Duration // sampled at handshake, only on the initial list
	live     []proto.SessionInfo
	recent   bool
	projects *proto.ProjectsResult
	sidebar  bool
	refused  bool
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
			select {
			case <-life.Done():
				return nil
			case <-time.After(delay):
			}
		}
		if life.Err() != nil {
			return nil
		}
		ctx, done := context.WithTimeout(life, 10*time.Second)
		defer done()
		c, info, err := dial(ctx)
		if info.Protocol != 0 && info.Protocol != proto.Version {
			if c != nil {
				c.Close()
			}
			return watchMsg{watch: w, info: info}
		}
		if err != nil {
			return watchMsg{watch: w, refused: !it.local && (errors.Is(err, client.ErrUnauthorized) || errors.Is(err, client.ErrNotPaired))}
		}
		skew := daemonSkew(info)
		context.AfterFunc(life, c.Close)
		// Without negotiation, the daemon only advertises legacy Pi files.
		if slices.Contains(info.Features, proto.FeatureLogicalSessions) {
			features := proto.ClientFeatures{Features: []string{proto.FeatureLogicalSessions}}
			if c.Call(ctx, proto.MethodClientEnableFeatures, features, nil) != nil {
				return watchMsg{watch: w}
			}
		}
		// Use wire order, not wakeup order: discard broadcasts from before
		// the initial list response, never ones which followed it.
		if c.Ordered(ctx, proto.MethodSessionsLive, nil, proto.MethodSessionsLive) != nil {
			return watchMsg{watch: w}
		}
		v := watchNext(w, c, info, true, "")
		v.skew = skew
		return v
	}
}

func watchNext(w *daemonWatch, c *client.Client, info proto.DaemonInfo, initial bool, cwd string) watchMsg {
	for msg := range c.Events() {
		data := msg.Data
		// Sidebar updates belong to the handshake snapshot, not the live
		// list. Keep updates that arrived while that list was in flight.
		if msg.Event == proto.EventPluginSidebarChanged && slices.Contains(info.Features, proto.FeaturePlugins) {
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
			// A parked host can still own RECENTS. Only that host needs
			// history refreshes, and only in response to a change hint.
			if msg.Event == proto.EventSessionsChanged && cwd != "" {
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
		return nil
	}
	switch {
	case v.refused || v.info.Protocol != 0 && v.info.Protocol != proto.Version:
		// A refusal is unauthenticated. Stop retrying, but retain the credential.
		m.stopWatch(key)
		m.watches[key] = &daemonWatch{item: w.item, refused: v.refused, incompatible: !v.refused}
		return nil
	case v.conn == nil:
		return m.startWatch(w.item, min(15*time.Second, max(time.Second, 2*w.retry)))
	}
	if !w.online {
		w.conn = v.conn
		s.recentPages.cancel()
		s.skew = v.skew
		if s.watchOnly && s.local {
			s.url = v.conn.URL()
		}
		// A previously visited host keeps its last foreground identity.
		s.info.Features = v.info.Features
		s.info.PluginSidebar, s.info.PluginFooter = v.info.PluginSidebar, v.info.PluginFooter
	}
	w.online, w.retry = true, 0
	var cwd string
	var page tea.Cmd
	if s == m.workspace {
		cwd = s.cwd
	}
	switch {
	case v.sidebar:
		s.info.PluginSidebar, s.info.PluginFooter = v.info.PluginSidebar, v.info.PluginFooter
	case v.projects != nil:
		s.projects, s.projectsKnown = v.projects.Projects, true
		if i := findProject(s.projects, s.selected, true); i >= 0 {
			s.selected = refOf(s.projects[i])
		}
	case v.recent:
		if s == m.workspace {
			page = m.loadRecent(s, "")
		}
	default:
		m.updateSideChoices(func() {
			s.running = v.live
			m.updateParked(s, v.info, v.live)
		})
	}
	return tea.Batch(page, func() tea.Msg { return watchNext(w, v.conn, v.info, false, cwd) })
}

// Parked cards are display data only. Never consult the current daemon's
// history, model catalog or live handles for a card from another workspace.
type parkedCard struct {
	title, status, backend string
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
	rememberClosed(&s.closedLive, cmp.Or(historyKey(t.logicalID, t.file), t.session), s.cards[t].status)
	delete(s.cards, t)
	s.tabs = slices.Delete(s.tabs, i, i+1)
	if len(s.tabs) == 0 && !s.watchOnly {
		s.tabs = []*tab{m.allocTab(s.cwd)}
	}
	if s.cur == t && len(s.tabs) > 0 {
		s.cur = s.tabs[min(i, len(s.tabs)-1)]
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
	return cmp.Or(historyKey(r.LogicalID, r.File), r.Session)
}

func pruneClosed(closed map[string]string, live []proto.SessionInfo, same bool) {
	if len(closed) == 0 {
		return
	}
	if same {
		// A closed fileless row can gain a stable ID during the same run.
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
		if status == "" || status == "input" && last != "input" {
			delete(closed, key)
		} else {
			closed[key] = status
		}
	}
}

func (m *Model) updateParked(s *daemonScope, info proto.DaemonInfo, live []proto.SessionInfo) {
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
	// A restarted daemon may have reused a handle for unrelated work.
	// Keep the last foreground identity so retried can reattach safely.
	active := make(map[*tab]string)
	byKey := make(map[string]*tab)
	for _, t := range s.tabs {
		if key := historyKey(t.logicalID, t.file); key != "" {
			byKey[key] = t
		}
		if same && t.session != "" {
			byKey["handle:"+t.session] = t
		}
	}
	for _, r := range live {
		if r.Session == "" {
			continue
		}
		stable := historyKey(r.LogicalID, r.File)
		t := byKey[stable]
		if t == nil {
			t = byKey["handle:"+r.Session]
		}
		if r.Hidden {
			if s.watchOnly {
				delete(s.cards, t)
			}
			continue
		}
		status := runningStatus(r)
		if t == nil {
			if status == "" || s.closedLive[cmp.Or(stable, r.Session)] != "" || stable == "" && !canUseHandles {
				continue
			}
			t = m.allocTab(r.Cwd)
			t.explicit, t.logicalID, t.file = true, r.LogicalID, r.File
			// Only an unsaved session needs an ephemeral handle. All
			// other cards reopen by stable identity on the next visit.
			if stable == "" {
				t.session = r.Session
				byKey["handle:"+r.Session] = t
			}
			s.tabs = append(s.tabs, t)
		} else if t.logicalID == "" && t.file == "" && stable != "" {
			// A fileless session may have acquired a durable identity while
			// this daemon was parked. Retain it even after a subsequent restart.
			t.logicalID, t.file = r.LogicalID, r.File
			if s.watchOnly {
				delete(byKey, "handle:"+t.session)
				t.session = ""
			}
		}
		if stable != "" {
			byKey[stable] = t
		}
		card := s.cards[t]
		card.title = cmp.Or(line(liveTitle(r)), card.title, m.tr("Untitled session", "未命名会话"))
		card.backend = cmp.Or(r.Source, card.backend)
		card.started = time.Time{}
		if r.WorkingStartedAt > 0 {
			card.started = time.UnixMilli(r.WorkingStartedAt)
		}
		s.cards[t] = card
		active[t] = status
	}
	if s.watchOnly {
		// Only unopened summaries can be discarded. Visited hosts may
		// have local drafts or unresolved operations in these tabs.
		s.tabs = slices.DeleteFunc(s.tabs, func(t *tab) bool {
			if _, ok := s.cards[t]; !ok {
				return true
			}
			if _, present := active[t]; !present && historyKey(t.logicalID, t.file) == "" {
				delete(s.cards, t)
				return true
			}
			return false
		})
	}
	for t, card := range s.cards {
		status := active[t]
		if status == "" && (card.status == "working" || card.status == "input") {
			t.unread = true
		}
		if status == "" {
			card.started = time.Time{}
			status = m.cardStatus(t)
		}
		card.status = status
		s.cards[t] = card
	}
}
