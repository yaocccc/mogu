package tui

import (
	"slices"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
)

// Park a real workspace with an indexed owner; keep the guest connected.
// Only dispatch the RPCs, never the watch's blocking event reader.
func parentWorkspace(t *testing.T, status proto.Status) (*Model, *fakeDaemon, watchMsg) {
	t.Helper()
	m, front := wideFixture(t)
	m.setLanguage("en")
	host, remote := modelFixture(t)
	msg := watchMsg{conn: host.conn, info: host.info}
	if status != "" {
		host.recent = []proto.SessionSummary{{LogicalID: "owner", Title: "Private", LastUserAt: 30}}
		msg.live = []proto.SessionInfo{{LogicalID: "child", Session: "worker", DelegatedBy: "owner", Status: status}}
		drain(t, host, host.acceptLive(msg.live))
	}
	s := host.parkScope()
	var targets []DaemonTarget
	switchConnect(m, map[string]proto.DaemonInfo{s.url: s.info}, nil, &targets)
	require.NoError(t, config.AddVerifiedDaemon(s.url, "Build", switchCredential, true))
	msg.watch = &daemonWatch{item: s.item(), online: true, conn: host.conn}
	m.workspace, m.parked[s.key], m.watches[s.key] = s, s, msg.watch
	remote.on(proto.MethodSessionsLive, liveRows(msg.live...))
	t.Cleanup(func() { noQueuedRequest(t, front) })
	noQueuedRequest(t, remote)
	return m, remote, msg
}

func parentRefresh(t *testing.T, m *Model, msg watchMsg) (head, titles tea.Cmd) {
	t.Helper()
	msg.recent = true
	batch := m.receiveWatch(msg)().(tea.BatchMsg)
	require.That(t, len(batch) == 3, "expected head, parent lookup and event reader", len(batch))
	return batch[0], batch[1]
}

func TestWatchWorkingParentFocus(t *testing.T) {
	m, remote, msg := parentWorkspace(t, proto.StatusWorking)
	require.That(t, slices.Equal(sessionNames(m), []string{"Private"}))
	move(m, 3, historyY(m, "owner"))
	box, ok := m.sidebarTooltipBox()
	_, remove := box.actions()
	require.That(t, ok && remove.w > 0)
	move(m, remove.x, remove.y)
	m.sideFocus, m.choice = true, sessionChoice(m, 0)
	head, lookup := parentRefresh(t, m, msg)
	if m.choice < sideList {
		t.Errorf("checking the working parent moved focus to %d", m.choice)
	}
	if cmd, handled := m.tooltipClick(remove.x, remove.y); cmd != nil || handled {
		t.Error("stale Delete hit while keyboard focus was on the checking parent")
	}
	press(t, m, key(tea.KeyEscape))
	if cmd, handled := m.tooltipClick(remove.x, remove.y); cmd != nil || handled {
		t.Error("leaving keyboard focus revived a stale Delete hit before View")
	}
	m.sideFocus = true
	mustNotContain(t, m, "Private", "Archive", "Delete")
	require.That(t, len(m.sidebarSessions()) == 1 && m.choice == sessionChoice(m, 0), "lost identity during check")
	guest := m.daemonKey()
	if m.sidebarPointer(3, historyY(m, "owner")) == pointerHand {
		t.Error("non-actionable parent had a hand pointer")
	}
	press(t, m, key(tea.KeyEnter), key(tea.KeyF2), key(tea.KeyDelete), key('d', tea.ModCtrl), key('1', tea.ModCtrl))
	require.That(t, m.sidebarClick(3, historyY(m, "owner")) == nil && m.top() == nil && m.daemonKey() == guest, "unverified parent was actionable")
	noQueuedRequest(t, remote)
	remote.on(proto.MethodSessionsList, fixedReply(proto.SessionsListResult{Sessions: []proto.SessionSummary{}, Next: "more"}, nil))
	m.watchRecentReady(head().(watchRecentMsg))
	answerActive(remote, proto.SessionSummary{LogicalID: "owner", Title: "Verified"})
	m.receiveWatch(watchStep(t, lookup))
	wantPages(t, remote, proto.SessionsListParams{ByLastUser: true}, proto.SessionsListParams{LogicalIDs: []string{"owner"}})
	require.That(t, slices.Equal(sessionNames(m), []string{"Verified"}), sessionNames(m))
	require.That(t, m.sideFocus && m.choice == sessionChoice(m, 0), "lost focus after successful recheck", m.choice)
	press(t, m, key(tea.KeyEnter))
	wantParentOpened(t, m, remote, msg)
}

func wantParentOpened(t *testing.T, m *Model, remote *fakeDaemon, msg watchMsg) {
	t.Helper()
	require.That(t, m.daemonKey() == msg.watch.item.key && m.cur.logicalID == "owner" && m.cur.ready && !m.cur.unread, "did not open the verified parent")
	var calls []string
	for _, f := range queued(remote) {
		switch f.Method {
		case proto.MethodSessionOpen:
			p, err := decode[proto.SessionOpenParams](f.Params)
			require.NoError(t, err)
			calls = append(calls, "open "+p.LogicalID)
		case proto.MethodSessionSubscribe:
			p, err := decode[proto.SessionRef](f.Params)
			require.NoError(t, err)
			calls = append(calls, "subscribe "+p.Session)
		case proto.MethodSessionNew, proto.MethodSessionsDelete, proto.MethodSessionsHide, proto.MethodSessionsRename:
			t.Fatal("unexpected mutation", f.Method)
		}
	}
	require.That(t, slices.Equal(calls, []string{"open owner", "subscribe owner"}), calls)
}

func TestWatchWorkingParentProjectFocus(t *testing.T) {
	m, remote, msg := parentWorkspace(t, proto.StatusWorking)
	s := m.workspace
	s.projects = []proto.Project{{Cwd: "/project", Name: "Build"}}
	owner := proto.SessionSummary{LogicalID: "owner", ProjectCwd: "/project", Cwd: "/private", File: "/private/history", Title: "Verified"}
	// Establish the parent's group from the ID result alone.
	confirm := func(head, lookup tea.Cmd) {
		t.Helper()
		remote.on(proto.MethodSessionsList, fixedReply(proto.SessionsListResult{Sessions: []proto.SessionSummary{}}, nil))
		m.watchRecentReady(head().(watchRecentMsg))
		answerActive(remote, owner)
		m.receiveWatch(watchStep(t, lookup))
		wantPages(t, remote, proto.SessionsListParams{ByLastUser: true}, proto.SessionsListParams{LogicalIDs: []string{"owner"}})
	}
	confirm(parentRefresh(t, m, msg))
	m.opts.SidebarByProject = true
	project := m.sidebarGroups()[0]
	m.opts.ExpandedProjects = []string{project.Key} // No project stays folded.
	require.That(t, slices.Equal(sessionNames(m), []string{"Verified"}))
	m.sideFocus, m.choice = true, sessionChoice(m, 0)
	head, lookup := parentRefresh(t, m, msg)
	rows := m.sidebarSessions()
	if len(rows) != 1 || rows[0].group.Key != project.Key || m.choice != sessionChoice(m, 0) {
		t.Errorf("checking the off-page parent moved it out of the focused project: %v choice=%d", sessionNames(m), m.choice)
	} else {
		require.That(t, rows[0].hidden && rows[0].entry.sum == (proto.SessionSummary{LogicalID: "owner"}))
		mustNotContain(t, m, "Verified", "/private", "Archive", "Delete")
	}
	confirm(head, lookup)
	require.That(t, m.sideFocus && m.choice == sessionChoice(m, 0), "lost focus on restore", m.choice)
	press(t, m, key(tea.KeyEnter))
	wantParentOpened(t, m, remote, msg)
}

func TestWatchRetiredParentOrder(t *testing.T) {
	m, remote, msg := parentWorkspace(t, proto.StatusWaiting)
	head, lookup := parentRefresh(t, m, msg)
	answerActive(remote, proto.SessionSummary{LogicalID: "owner", Title: "Verified"})
	owner := watchStep(t, lookup)
	m.watchRecentReady(head().(watchRecentMsg))
	wantPages(t, remote, proto.SessionsListParams{LogicalIDs: []string{"owner"}}, proto.SessionsListParams{ByLastUser: true})

	// A new child needs its own lookup. It does not invalidate the
	// completed head or the previous owner's in-flight lookup.
	msg.live = []proto.SessionInfo{{LogicalID: "next", DelegatedBy: "other", Status: proto.StatusWaiting}}
	m.receiveWatch(msg)
	answerActive(remote, proto.SessionSummary{LogicalID: "other", Title: "Other"})
	next := m.receiveWatch(owner)
	require.That(t, next != nil, "missing second parent lookup")
	m.receiveWatch(watchStep(t, next))
	wantPages(t, remote, proto.SessionsListParams{LogicalIDs: []string{"other"}})
	require.That(t, slices.Equal(sessionNames(m), []string{"Other", "Verified"}), "confirmed owner stayed hidden", sessionNames(m))
}

func TestWatchParentListOrder(t *testing.T) {
	for _, older := range []string{"head", "lookup"} {
		t.Run(older, func(t *testing.T) {
			m, remote, msg := parentWorkspace(t, proto.StatusWaiting)
			s := m.workspace
			readHead := func() watchRecentMsg {
				answerActive(remote, proto.SessionSummary{LogicalID: "owner", Title: "Restored"})
				reply := m.loadRecent(s, "", "")().(watchRecentMsg)
				wantPages(t, remote, proto.SessionsListParams{ByLastUser: true})
				return reply
			}
			readLookup := func() watchMsg {
				remote.on(proto.MethodSessionsList, fixedReply(proto.SessionsListResult{Sessions: []proto.SessionSummary{}}, nil))
				reply := watchStep(t, m.watchTitles(s, msg.watch))
				wantPages(t, remote, proto.SessionsListParams{LogicalIDs: []string{"owner"}})
				return reply
			}
			// The watch has a single connection but separate completion
			// paths for the raw page and the indexed visibility check.
			if older == "head" {
				head := readHead()
				m.receiveWatch(readLookup())
				m.watchRecentReady(head)
				require.That(t, slices.Equal(sessionNames(m), []string{"Subtask waiting"}), "late head undid archive", sessionNames(m))
			} else {
				lookup := readLookup()
				m.watchRecentReady(readHead())
				m.receiveWatch(lookup)
				require.That(t, slices.Equal(sessionNames(m), []string{"Restored"}), "late lookup hid current row", sessionNames(m))
			}
			noQueuedRequest(t, remote)
		})
	}
}

func TestWatchParentAfterRetirement(t *testing.T) {
	for _, outcome := range []string{"archive", "rename"} {
		t.Run(outcome, func(t *testing.T) {
			m, remote, msg := parentWorkspace(t, proto.StatusWaiting)
			answerActive(remote, proto.SessionSummary{LogicalID: "owner", Title: "Older"})
			old := m.loadRecent(m.workspace, "", "")().(watchRecentMsg)
			list := proto.SessionsListResult{Sessions: []proto.SessionSummary{}}
			var want []string
			if outcome == "rename" {
				list.Sessions, list.Total = []proto.SessionSummary{{LogicalID: "owner", Title: "Renamed"}}, 1
				want = []string{"Renamed"}
			}
			remote.on(proto.MethodSessionsList, fixedReply(list, nil))
			m.receiveWatch(watchStep(t, m.watchTitles(m.workspace, msg.watch)))
			wantPages(t, remote, proto.SessionsListParams{ByLastUser: true}, proto.SessionsListParams{LogicalIDs: []string{"owner"}})
			msg.live = nil
			m.receiveWatch(msg)
			if got := sessionNames(m); !slices.Equal(got, want) {
				t.Errorf("retirement discarded current evidence: %v", got)
			}
			m.watchRecentReady(old)
			m.receiveWatch(msg)
			require.That(t, slices.Equal(sessionNames(m), want), "late head after retirement", sessionNames(m))
			answerActive(remote, proto.SessionSummary{LogicalID: "owner", Title: "Fresh"})
			m.watchRecentReady(m.loadRecent(m.workspace, "", "")().(watchRecentMsg))
			wantPages(t, remote, proto.SessionsListParams{ByLastUser: true})
			require.That(t, slices.Equal(sessionNames(m), []string{"Fresh"}), sessionNames(m))
		})
	}
}

func TestWatchNextChildRechecksRetiredParent(t *testing.T) {
	m, remote, msg := parentWorkspace(t, proto.StatusWaiting)
	old := msg.live
	msg.live = nil
	m.receiveWatch(msg)
	require.That(t, slices.Equal(sessionNames(m), []string{"Private"}))

	// The ID is still on the cached page but its previous child finished.
	// A new child must not inherit the old activation's verification.
	msg.live = old
	cmd := m.receiveWatch(msg)
	require.That(t, slices.Equal(sessionNames(m), []string{"Subtask waiting"}), sessionNames(m))
	answerActive(remote, proto.SessionSummary{LogicalID: "owner", Title: "Verified again"})
	m.receiveWatch(watchStep(t, cmd().(tea.BatchMsg)[0]))
	wantPages(t, remote, proto.SessionsListParams{LogicalIDs: []string{"owner"}})
	require.That(t, slices.Equal(sessionNames(m), []string{"Verified again"}), sessionNames(m))
}

func TestWatchOnlyParentLookupFails(t *testing.T) {
	m, _ := wideFixture(t)
	m.setLanguage("en")
	host, remote := modelFixture(t)
	s := &daemonScope{key: host.daemonKey(), watchOnly: true, cards: make(map[*tab]parkedCard)}
	w := &daemonWatch{item: s.item(), online: true, conn: host.conn}
	m.parked[s.key], m.watches[s.key] = s, w
	msg := watchMsg{watch: w, conn: host.conn, info: host.info, live: []proto.SessionInfo{{LogicalID: "child", DelegatedBy: "owner", Status: proto.StatusWaiting}}}
	answerActive(remote, proto.SessionSummary{LogicalID: "owner", Title: "Private"})
	m.receiveWatch(watchStep(t, m.receiveWatch(msg)().(tea.BatchMsg)[0]))
	require.That(t, slices.Equal(sessionNames(m), []string{"Private"}))
	msg.recent = true
	remote.on(proto.MethodSessionsList, fixedReply(nil, &proto.Error{Code: proto.CodeUnavailable}))
	batch := m.receiveWatch(msg)().(tea.BatchMsg)
	if got := sessionNames(m); !slices.Equal(got, []string{"Subtask waiting"}) {
		t.Errorf("checking exposed watch-only title: %v", got)
	}
	m.receiveWatch(watchStep(t, batch[0]))
	lookup := proto.SessionsListParams{LogicalIDs: []string{"owner"}}
	wantPages(t, remote, lookup, lookup)
	require.That(t, slices.Equal(sessionNames(m), []string{"Subtask waiting"}), "failed lookup exposed watch-only title", sessionNames(m))
}

func TestForegroundRetainedParent(t *testing.T) {
	m, d := wideFixture(t)
	m.setLanguage("en")
	head := recentPage(0, "more")
	d.on(proto.MethodSessionsList, fixedReply(head, nil))
	drain(t, m, m.history())
	answerActive(d, proto.SessionSummary{LogicalID: "owner", Title: "Private"})
	drain(t, m, m.moreRecent())
	wantPages(t, d, proto.SessionsListParams{ByLastUser: true}, proto.SessionsListParams{ByLastUser: true, Cursor: "more"})
	drain(t, m, m.acceptLive([]proto.SessionInfo{{LogicalID: "child", DelegatedBy: "owner", Status: proto.StatusWaiting}}))
	require.That(t, sessionNames(m)[0] == "Private")
	noQueuedRequest(t, d)

	// An unchanged cursor retains the tail, not the authority of its old titles.
	d.on(proto.MethodSessionsList, func(f proto.Frame) (any, *proto.Error) {
		q, _ := decode[proto.SessionsListParams](f.Params)
		if len(q.LogicalIDs) > 0 {
			return proto.SessionsListResult{Sessions: []proto.SessionSummary{{LogicalID: "owner", Title: "Renamed"}}, Total: 1}, nil
		}
		return head, nil
	})
	drain(t, m, m.update(historyTick(t, m)))
	if got := sessionNames(m); got[0] != "Renamed" {
		t.Errorf("retained page prevented confirmation: %v", got)
	}
	wantRefresh(t, d, proto.SessionsListParams{LogicalIDs: []string{"owner"}})
}

func TestWatchParentWrongLookupIdentity(t *testing.T) {
	m, remote, msg := parentWorkspace(t, proto.StatusWorking)
	// A full-looking result for another ID cannot prove the requested
	// parent's absence. Its checking row must not become an archive.
	answerActive(remote, proto.SessionSummary{LogicalID: "unrelated", Title: "Wrong"})
	m.receiveWatch(watchStep(t, m.watchTitles(m.workspace, msg.watch)))
	wantPages(t, remote, proto.SessionsListParams{LogicalIDs: []string{"owner"}})
	rows := m.sidebarSessions()
	require.That(t, len(rows) == 1 && rows[0].hidden && rows[0].entry.sum.LogicalID == "owner", sessionNames(m))
	mustNotContain(t, m, "Private", "Wrong")
}

func TestWatchArchivedParentNotRequeried(t *testing.T) {
	m, remote, msg := parentWorkspace(t, "")
	msg.live = []proto.SessionInfo{{LogicalID: "a", DelegatedBy: "owner", Status: proto.StatusWaiting}}
	remote.on(proto.MethodSessionsList, fixedReply(proto.SessionsListResult{Sessions: []proto.SessionSummary{}}, nil))
	m.receiveWatch(watchStep(t, m.receiveWatch(msg)().(tea.BatchMsg)[0]))
	wantPages(t, remote, proto.SessionsListParams{LogicalIDs: []string{"owner"}})
	msg.live = append(msg.live, proto.SessionInfo{LogicalID: "b", DelegatedBy: "other", Status: proto.StatusWaiting})
	answerActive(remote, proto.SessionSummary{LogicalID: "other", Title: "Other"})
	m.receiveWatch(watchStep(t, m.receiveWatch(msg)().(tea.BatchMsg)[0]))
	wantPages(t, remote, proto.SessionsListParams{LogicalIDs: []string{"other"}})
	require.That(t, slices.Equal(sessionNames(m), []string{"Subtask waiting", "Other"}), sessionNames(m))
}

func TestWatchParentCardRename(t *testing.T) {
	m, remote, msg := parentWorkspace(t, "")
	msg.live = []proto.SessionInfo{{LogicalID: "owner", Session: "main", Status: proto.StatusWorking, IndexName: "Old", Title: "Old"}}
	m.receiveWatch(msg)
	msg.live = []proto.SessionInfo{{LogicalID: "child", DelegatedBy: "owner", Status: proto.StatusWaiting}}
	answerActive(remote, proto.SessionSummary{LogicalID: "owner", IndexName: "Current", Title: "Current"})
	m.receiveWatch(watchStep(t, m.receiveWatch(msg)().(tea.BatchMsg)[0]))
	wantPages(t, remote, proto.SessionsListParams{LogicalIDs: []string{"owner"}})
	require.That(t, slices.Equal(sessionNames(m), []string{"Current"}), "retained the card's older alias", sessionNames(m))
}

func TestWatchUnreadParentTitle(t *testing.T) {
	m, remote, msg := parentWorkspace(t, "")
	msg.live = []proto.SessionInfo{{LogicalID: "owner", Session: "main", Status: proto.StatusWorking}}
	m.receiveWatch(msg)
	// Retiring the writer leaves an unread card needing a title. The
	// same ID is also the parent of the new child awaiting input.
	msg.live = []proto.SessionInfo{{LogicalID: "child", DelegatedBy: "owner", Status: proto.StatusWaiting}}
	batch := m.receiveWatch(msg)().(tea.BatchMsg)
	answerActive(remote, proto.SessionSummary{LogicalID: "owner", Title: "Unread"})
	reply := watchStep(t, batch[0])
	wantPages(t, remote, proto.SessionsListParams{LogicalIDs: []string{"owner"}})
	msg.live = nil
	m.receiveWatch(msg)
	m.receiveWatch(reply)
	rows := m.sidebarSessions()
	if len(rows) != 1 || rows[0].row.Name != "Unread" || rows[0].tab == nil || !rows[0].tab.unread || rows[0].hidden {
		t.Fatal("title and visibility did not resolve for the same unread owner", sessionNames(m))
	}
	noQueuedRequest(t, remote)
	// This card remains actionable after its child is gone. A peer can
	// archive and restore it without ever starting another writer.
	for _, archived := range []bool{true, false} {
		head, lookup := parentRefresh(t, m, msg)
		mustNotContain(t, m, "Unread", "Archive", "Delete")
		remote.on(proto.MethodSessionsList, fixedReply(proto.SessionsListResult{Sessions: []proto.SessionSummary{}}, nil))
		m.watchRecentReady(head().(watchRecentMsg))
		if !archived {
			answerActive(remote, proto.SessionSummary{LogicalID: "owner", Title: "Restored", IndexName: "Restored"})
		}
		m.receiveWatch(watchStep(t, lookup))
		wantPages(t, remote, proto.SessionsListParams{ByLastUser: true}, proto.SessionsListParams{LogicalIDs: []string{"owner"}})
		if archived {
			require.That(t, len(m.sidebarSessions()) == 0, "archived unread card remained actionable")
		} else {
			require.That(t, slices.Equal(sessionNames(m), []string{"Restored"}) && m.sidebarSessions()[0].tab.unread, sessionNames(m))
		}
	}
	clickAt(t, m, 3, historyY(m, "owner"))
	wantParentOpened(t, m, remote, msg)
}

func TestForegroundRetiredChildDoesNotBorrowTabActivity(t *testing.T) {
	m, d := wideFixture(t)
	parent := focusLive(t, m, d, "owner")
	require.That(t, parent.cardStatus() == "working")
	m.recent = []proto.SessionSummary{{LogicalID: "owner", Title: "Private"}}
	drain(t, m, m.acceptLive([]proto.SessionInfo{{LogicalID: "child", DelegatedBy: "owner", Status: proto.StatusWorking}}))
	tick := historyTick(t, m)
	require.That(t, len(m.sidebarSessions()) == 1 && m.sidebarSessions()[0].hidden)
	drain(t, m, m.acceptLive(nil))
	require.That(t, len(m.sidebarSessions()) == 0 && parent.cardStatus() == "working", "retired child inherited the tab's activity", sessionNames(m))
	answerActive(d, proto.SessionSummary{LogicalID: "owner", Title: "Verified"})
	drain(t, m, m.update(tick))
	wantRefresh(t, d)
	rows := m.sidebarSessions()
	require.That(t, len(rows) == 1 && rows[0].tab == parent && !rows[0].hidden, "verified tab did not return")
}

func TestForegroundParentAfterFailedRefresh(t *testing.T) {
	m, d := wideFixture(t)
	m.setLanguage("en")
	answerActive(d, proto.SessionSummary{LogicalID: "owner", Title: "Private"})
	drain(t, m, m.history())
	wantPages(t, d, proto.SessionsListParams{ByLastUser: true})
	d.on(proto.MethodSessionsList, fixedReply(nil, &proto.Error{Code: proto.CodeUnavailable}))
	drain(t, m, m.update(historyTick(t, m)))
	wantRefresh(t, d)
	// The old page predates the change. The parent is discovered only
	// after the refresh failed; there was no parent check to invalidate.
	drain(t, m, m.acceptLive([]proto.SessionInfo{{LogicalID: "child", DelegatedBy: "owner", Status: proto.StatusWaiting}}))
	require.That(t, slices.Equal(sessionNames(m), []string{"Subtask waiting"}), sessionNames(m))
	wantPages(t, d, proto.SessionsListParams{LogicalIDs: []string{"owner"}})
}

func TestWatchParentAppearsAtHandoff(t *testing.T) {
	for _, previousWriter := range []bool{false, true} {
		m, remote, msg := parentWorkspace(t, "")
		s := m.workspace
		s.recent = []proto.SessionSummary{{LogicalID: "owner", Title: "Private"}}
		child := proto.SessionInfo{LogicalID: "child", DelegatedBy: "owner", Status: proto.StatusWaiting}
		if previousWriter {
			// The writer may leave during the gap between connections.
			m.updateParked(s, msg.info, []proto.SessionInfo{{LogicalID: "owner", Session: "before"}, child})
		}
		remote.on(proto.MethodSessionsLive, liveRows(child))
		remote.on(proto.MethodSessionsList, fixedReply(nil, &proto.Error{Code: proto.CodeUnavailable}))
		drain(t, m, m.followChat(s.item()))
		if got := sessionNames(m); !slices.Equal(got, []string{"Subtask waiting"}) {
			t.Errorf("prior writer=%v: failed foreground bootstrap exposed %v", previousWriter, got)
		}
		for _, f := range queued(remote) {
			require.That(t, f.Method != proto.MethodSessionOpen && f.Method != proto.MethodSessionSubscribe, "handoff opened a stale parent")
		}
		answerActive(remote, proto.SessionSummary{LogicalID: "owner", Title: "Fresh"})
		drain(t, m, m.update(historyTick(t, m)))
		wantRefresh(t, remote)
		require.That(t, slices.Equal(sessionNames(m), []string{"Fresh"}), sessionNames(m))
	}
}

func TestWatchUnverifiedParent(t *testing.T) {
	for _, action := range []string{"failure", "incomplete", "foreground"} {
		t.Run(action, func(t *testing.T) {
			m, remote, msg := parentWorkspace(t, proto.StatusWaiting)
			head, lookup := parentRefresh(t, m, msg)
			check := func() {
				t.Helper()
				require.That(t, slices.Equal(sessionNames(m), []string{"Subtask waiting"}), "unverified owner visible", sessionNames(m))
				move(m, 3, historyY(m, "owner"))
				mustNotContain(t, m, "Private", "Archive", "Delete")
				_, ok := m.sidebarTooltipBox()
				require.That(t, !ok, "neutral entry exposed parent controls")
			}
			check()
			if action == "foreground" {
				answerActive(remote, proto.SessionSummary{LogicalID: "owner", Title: "Private"})
				oldHead, oldLookup := head().(watchRecentMsg), watchStep(t, lookup)
				wantPages(t, remote, proto.SessionsListParams{ByLastUser: true}, proto.SessionsListParams{LogicalIDs: []string{"owner"}})
				cmd := m.followChat(m.workspace.item())
				require.That(t, m.daemonKey() == msg.watch.item.key && m.workspace == nil)
				check()
				m.watchRecentReady(oldHead)
				m.receiveWatch(oldLookup)
				check()
				remote.on(proto.MethodSessionsList, fixedReply(proto.SessionsListResult{Sessions: []proto.SessionSummary{}}, nil))
				drain(t, m, cmd)
				check()
				var reads []string
				for _, f := range queued(remote) {
					switch f.Method {
					case proto.MethodSessionNew, proto.MethodSessionOpen, proto.MethodSessionSubscribe:
						t.Fatal("handoff opened a stale target", f.Method)
					case proto.MethodSessionsList:
						p, err := decode[proto.SessionsListParams](f.Params)
						require.NoError(t, err)
						require.That(t, p.Indexed && p.Cursor == "")
						if p.ByLastUser {
							reads = append(reads, "history")
						} else {
							reads = append(reads, p.LogicalIDs...)
						}
					}
				}
				require.That(t, slices.Equal(reads, []string{"history", "owner"}), reads)
				return
			}

			remote.on(proto.MethodSessionsList, fixedReply(nil, &proto.Error{Code: proto.CodeUnavailable}))
			if action == "incomplete" {
				remote.on(proto.MethodSessionsList, fixedReply(proto.SessionsListResult{Sessions: []proto.SessionSummary{}, Total: 1, Next: "more"}, nil))
			}
			m.watchRecentReady(head().(watchRecentMsg))
			m.receiveWatch(watchStep(t, lookup))
			wantPages(t, remote, proto.SessionsListParams{ByLastUser: true}, proto.SessionsListParams{LogicalIDs: []string{"owner"}})
			check()
			head, lookup = parentRefresh(t, m, msg)
			answerActive(remote, proto.SessionSummary{LogicalID: "owner", Title: "Restored"})
			m.watchRecentReady(head().(watchRecentMsg))
			m.receiveWatch(watchStep(t, lookup))
			wantPages(t, remote, proto.SessionsListParams{ByLastUser: true}, proto.SessionsListParams{LogicalIDs: []string{"owner"}})
			require.That(t, slices.Equal(sessionNames(m), []string{"Restored"}), sessionNames(m))
		})
	}
}
