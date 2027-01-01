package tui

import (
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

func sessionLines(m *Model) []render.SessionRow {
	var rows []render.SessionRow
	for _, i := range m.sidebarSessions() {
		rows = append(rows, i.row)
	}
	return rows
}

func sessionNames(m *Model) []string {
	var names []string
	for _, i := range m.sidebarSessions() {
		names = append(names, i.row.Name)
	}
	return names
}

func sessionTabs(m *Model) []*tab {
	var tabs []*tab
	for _, i := range m.sidebarSessions() {
		if i.tab != nil {
			tabs = append(tabs, i.tab)
		}
	}
	return tabs
}

func sessionEntries(m *Model) []sideEntry {
	var entries []sideEntry
	for _, i := range m.sidebarSessions() {
		entries = append(entries, i.entry)
	}
	return entries
}

func sessionChoice(m *Model, index int) int {
	for n, item := range m.sideChoices().items {
		if item.row.Kind != "" {
			continue
		}
		if index == 0 {
			return sideList + n
		}
		index--
	}
	panic("missing sidebar session")
}

func historyY(m *Model, id string) int {
	screen(m)
	_, s, l := m.sidebarLayout(m.height)
	for n, item := range s.items {
		if item.scope == m.sidebarScope() && (item.entry.sum.LogicalID == id || item.entry.sum.File == id) {
			return l.HistoryStart + n - l.HistoryOffset
		}
	}
	panic("missing sidebar row " + id)
}

func sessionY(m *Model, index int) int {
	_, l := sideLayout(m)
	return l.HistoryStart + sessionChoice(m, index) - sideList - l.HistoryOffset
}

func TestUnifiedSidebarFailedFileImport(t *testing.T) {
	m := New(t.Context(), &client.Client{}, proto.DaemonInfo{}, nil, Options{Cwd: "/project"})
	m.update(tea.WindowSizeMsg{Width: 120, Height: 36})
	h := proto.SessionSummary{LogicalID: "saved", File: "/child.jsonl", Title: "Child", Cwd: "/project"}
	m.recent = []proto.SessionSummary{h}
	child := m.cur
	m.importFile(child, h.File)
	child.editor.SetValue("child draft")
	if rows := m.sidebarSessions(); len(rows) != 1 || rows[0].tab != child {
		t.Fatal("pending import did not match its history row")
	}

	m.receive(client.Message{
		Tag:   request{method: proto.MethodSessionOpen, tab: child.id, file: h.File},
		Frame: proto.Frame{Error: &proto.Error{Code: proto.CodeUnavailable, Reason: "binding_changed"}},
	})
	m.update(tea.MouseClickMsg{X: 3, Y: historyY(m, h.LogicalID), Button: tea.MouseLeft})
	if m.cur == child || !m.cur.opening || m.cur.logicalID != h.LogicalID {
		t.Fatalf("history click: failed tab=%v, opening=%v, logical ID=%q", m.cur == child, m.cur.opening, m.cur.logicalID)
	}
	if !slices.Contains(sessionTabs(m), child) || child.file != h.File || child.logicalID != "" || child.editor.Value() != "child draft" {
		t.Fatal("failed import tab or draft was lost")
	}
}

func TestUnifiedSidebarOpenInPlace(t *testing.T) {
	for _, mouse := range []bool{false, true} {
		m, d := wideFixture(t)
		info := proto.SessionInfo{Session: "live", LogicalID: "three", Status: proto.StatusIdle, Title: "Reopened"}
		d.on(proto.MethodSessionOpen, fixedReply(proto.SessionOpened{Session: info}, nil))
		d.on(proto.MethodSessionSubscribe, fixedReply(proto.Snapshot{Meta: proto.SessionMeta{SessionInfo: info}}, nil))
		for i, id := range []string{"one", "two", "three", "four", "five", "six"} {
			m.recent = append(m.recent, proto.SessionSummary{LogicalID: id, IndexName: "Topic " + id, Title: "Topic " + id, Modified: int64(10 - i)})
		}
		m.recent[2].ParentLogicalID = "two"
		m.running = []proto.SessionInfo{{Session: "live", LogicalID: "three", Modified: time.Now().UnixMilli()}}
		screen(m)
		_, choices, l := m.sidebarLayout(m.height)
		for i, item := range choices.items {
			if item.entry.sum.LogicalID == "three" {
				if mouse {
					clickAt(t, m, 3, l.HistoryStart+i)
				} else {
					m.sideFocus, m.choice = true, sideList+i
					press(t, m, key(tea.KeyEnter))
				}
				break
			}
		}
		var opened proto.SessionOpenParams
		expect(t, d, proto.MethodSessionOpen, &opened)
		var subscribed proto.SessionRef
		expect(t, d, proto.MethodSessionSubscribe, &subscribed)
		if opened.LogicalID != "three" || subscribed.Session != "live" {
			t.Fatal(opened, subscribed)
		}
		s := m.sidebarSessions()
		if len(s) != 5 || s[2].tab != m.cur || !s[2].row.Selected || s[2].entry.sum.ParentLogicalID != "two" || s[2].row.Indented || s[2].row.Name != "Topic three" || s[2].row.Age != m.tr("now", "刚刚") {
			t.Fatalf("mouse=%v: opened %s in %v", mouse, m.cur.logicalID, sessionNames(m))
		}
	}
}

func TestUnifiedSidebarReplyAgeAndActivity(t *testing.T) {
	m, _ := wideFixture(t)
	now := time.Now()
	m.recent = []proto.SessionSummary{{LogicalID: "saved", Title: "saved", Modified: now.Add(-time.Hour).UnixMilli()}}
	x := m.addTab("/other")
	x.logicalID, x.ready, x.unread = "saved", true, true
	meta := &x.snapshot.Meta
	meta.Modified = now.Add(-30 * time.Minute).UnixMilli()
	meta.Working = view.Working{Present: true, Ended: now.Add(-7 * time.Minute)}
	check := func(status, age string) {
		t.Helper()
		s := m.sidebarSessions()
		if len(s) != 1 || s[0].row.Status != status || s[0].row.Age != age {
			t.Fatalf("want %s/%s, got %+v", status, age, s)
		}
	}
	check("done", "30m")
	x.snapshot.Items = []view.Item{{Role: "assistant", Text: "answer"}}
	check("done", "7m")
	x.snapshot.Items[0].Error = true
	check("done", "30m")
	x.snapshot.Items[0].Error = false
	meta.Working.LineOnly = true
	check("done", "30m")
	meta.Working.LineOnly = false
	meta.Status = proto.StatusError
	check("error", "30m")
	meta.Status = proto.StatusWorking
	check("working", "")
	meta.Status = proto.StatusWaiting
	check("input", "")
}

func TestUnifiedSidebarNonTextReply(t *testing.T) {
	m, _ := wideFixture(t)
	x := m.addTab("/work")
	x.logicalID, x.ready = "saved", true
	m.recent = []proto.SessionSummary{{LogicalID: x.logicalID, Modified: 1}}
	x.snapshot.Meta.Working = view.Working{Present: true, Ended: time.UnixMilli(42)}
	for _, item := range []view.Item{{Role: "assistant", DeferredBytes: 100}, {Role: "assistant", Images: []view.Image{{}}}} {
		x.snapshot.Items = []view.Item{item}
		rows := m.sidebarSessions()
		if len(rows) != 1 || rows[0].tab != x || rows[0].entry.sum.Modified != 42 {
			t.Errorf("reply time for deferred=%d images=%d: %+v", item.DeferredBytes, len(item.Images), rows)
		}
	}
}

func TestUnifiedSidebarWatchRestart(t *testing.T) {
	m, _ := wideFixture(t)
	x := newTab()
	x.logicalID, x.session = "saved", "reused"
	x.editor.SetValue("keep")
	s := &daemonScope{key: "remote", tabs: []*tab{x}, cards: map[*tab]parkedCard{x: {status: "idle"}}, info: proto.DaemonInfo{StartedAt: 1}}
	w := &daemonWatch{item: s.item(), online: true}
	m.parked[s.key], m.watches[s.key] = s, w
	v := watchMsg{watch: w, conn: m.conn, info: proto.DaemonInfo{StartedAt: 2}, live: []proto.SessionInfo{
		{Session: "reused", Status: proto.StatusWorking, Title: "unrelated"},
		{Session: "unknown", Status: proto.StatusWaiting},
	}}
	m.receiveWatch(v)
	for _, workspace := range []*daemonScope{nil, s} {
		m.workspace = workspace
		rows := m.sidebarSessions()
		if len(rows) != 1 || rows[0].tab != x || rows[0].row.Status != "idle" || rows[0].row.Name == "unrelated" {
			t.Errorf("workspace=%v: rejected handles reached sidebar: %v", m.workspace == s, sessionLines(m))
		}
	}
	v.live = []proto.SessionInfo{{Session: "new", LogicalID: "saved", ProjectCwd: "/owner", Modified: 42, Status: proto.StatusWaiting}}
	m.receiveWatch(v)
	rows := m.sidebarSessions()
	if len(rows) != 1 || rows[0].tab != x || rows[0].row.Status != "input" || rows[0].entry.sum.ProjectCwd != "/owner" || rows[0].entry.sum.Modified != 42 {
		t.Fatal("lost durable live metadata", rows)
	}
}

func TestUnifiedSidebarWatchRestore(t *testing.T) {
	m, _ := wideFixture(t)
	x := m.addTab("/work")
	x.logicalID, x.activeHidden, x.snapshot.Meta.Hidden = "saved", true, true
	x.editor.SetValue("unsent")
	s := m.parkScope()
	m.freshScope(false, "ws://other:8765/ws")
	m.parked[s.key] = s
	m.updateParked(s, s.info, []proto.SessionInfo{{Session: "new", LogicalID: "saved", Status: proto.StatusWorking}})
	if rows := m.sidebarSessions(); len(rows) != 1 || rows[0].tab != x || rows[0].row.Status != "working" {
		t.Fatal("restored working card missing", rows)
	}
	s.hidden = map[string]bool{"saved": true}
	if len(m.sidebarSessions()) != 0 {
		t.Fatal("pending hide ignored")
	}
}

func TestUnifiedSidebarWatchError(t *testing.T) {
	m, _ := wideFixture(t)
	s := &daemonScope{key: "remote", cards: map[*tab]parkedCard{}}
	m.parked[s.key], m.watches[s.key] = s, &daemonWatch{retry: time.Second}
	m.updateParked(s, s.info, []proto.SessionInfo{
		{Session: "a", LogicalID: "a", Status: proto.StatusWorking},
		{Session: "b", LogicalID: "b", Status: proto.StatusWaiting},
	})
	m.side.folded = map[string]bool{"idle": true}
	if rows := sessionLines(m); len(rows) != 2 || rows[0].Status != "error" || rows[1].Status != "error" {
		t.Fatal("watch errors must stay in progress", rows)
	}
}

func TestUnifiedSidebarProjectPrefix(t *testing.T) {
	m, _ := wideFixture(t)
	m.opts.Cwd = "/a"
	m.projects = []proto.Project{{Name: "Current", Cwd: "/a"}, {Name: "Other", Cwd: "/b"}}
	m.recent = []proto.SessionSummary{
		{LogicalID: "a", Title: "Here", Cwd: "/a/", Modified: 2},
		{LogicalID: "b", Title: "There", Cwd: "/b", Modified: 1},
	}
	rows := sessionLines(m)
	if len(rows) != 2 || rows[0].Project != "Current" || rows[1].Project != "Other" {
		t.Fatalf("status rows should name both projects: %+v", rows)
	}
}

func TestSidebarChildActivity(t *testing.T) {
	m, _ := wideFixture(t)
	m.recent = []proto.SessionSummary{{LogicalID: "parent", Title: "Owner"}}
	m.acceptLive([]proto.SessionInfo{{LogicalID: "child", DelegatedBy: "parent", Session: "worker", Title: "Worker", Status: proto.StatusWorking}})
	if m.byHandle("worker") != nil {
		t.Error("startup subscribed to a child")
	}
	if rows := sessionLines(m); len(rows) != 1 || rows[0].Name != "Owner" || rows[0].Status != "working" {
		t.Fatalf("wanted activity on the parent only: %+v", rows)
	}
}

func TestSidebarChildInput(t *testing.T) {
	for _, mouse := range []bool{false, true} {
		m, d := wideFixture(t)
		parent := focusLive(t, m, d, "owner")
		parent.snapshot.Meta.Status, parent.snapshot.Meta.Busy = proto.StatusIdle, false
		parent.snapshot.Meta.Working.Active = false
		parent.editor.SetValue("unsent")
		m.recent = []proto.SessionSummary{{LogicalID: "owner", Title: "Owner"}}
		q := proto.Dialog{ID: "ask", Method: "confirm", Title: "Approve change?"}
		if mouse {
			q = proto.Dialog{ID: "ask", Method: "select", Questionnaire: &view.Questionnaire{Questions: []view.Question{{Question: "Which one?", Options: []string{"a", "b"}}}}}
		}
		child := proto.SessionInfo{Session: "worker", LogicalID: "child", Title: "Child", DelegatedBy: "owner", Status: proto.StatusWaiting, Hidden: mouse}
		d.on(proto.MethodSessionOpen, fixedReply(proto.SessionOpened{Session: child}, nil))
		d.on(proto.MethodSessionSubscribe, fixedReply(proto.Snapshot{Meta: proto.SessionMeta{SessionInfo: child, Dialogs: []proto.Dialog{q}}}, nil))
		work := proto.SessionInfo{Session: "work", LogicalID: "other", DelegatedBy: "owner", Status: proto.StatusWorking}
		drain(t, m, m.acceptLive([]proto.SessionInfo{child, work}))
		noQueuedRequest(t, d)
		rows := m.sidebarSessions()
		if len(rows) != 1 || rows[0].tab != parent || rows[0].entry.session != "owner" || rows[0].row.Status != "input" || parent.cardStatus() != "idle" {
			t.Fatalf("parent target or state changed: %+v", rows)
		}
		y := historyY(m, "owner")
		if line := rowsOf(m)[y]; !strings.Contains(line, "→ ●") {
			t.Fatal("missing waiting shortcut", line)
		}
		if mouse {
			start, width := m.sideContent()
			clickAt(t, m, start+width-2, y)
		} else {
			m.sideFocus, m.choice = true, sessionChoice(m, 0)
			press(t, m, key(tea.KeyRight))
		}
		opened := nextParams[proto.SessionOpenParams](t, d, proto.MethodSessionOpen)
		sub := nextParams[proto.SessionRef](t, d, proto.MethodSessionSubscribe)
		if opened.LogicalID != "child" || sub.Session != "worker" || m.cur.ask == nil || m.cur.logicalID != "child" {
			t.Fatalf("mouse=%t: did not open the waiting child: %+v %+v", mouse, opened, sub)
		}
		worker := m.cur
		clickAt(t, m, 3, historyY(m, "owner"))
		if m.cur != parent || parent.editor.Value() != "unsent" {
			t.Fatal("parent row did not restore the owner")
		}
		event(m, proto.EventSessionNotify, proto.Notify{Session: "worker", Level: levelInfo, Message: "child finished"})
		if strings.Contains(m.toast.text, "child finished") {
			t.Fatal("background child notification", m.toast.text)
		}
		event(m, proto.EventSessionNotify, proto.Notify{Session: "worker", Level: levelWarning, Message: "needs attention"})
		if !strings.Contains(m.toast.text, "needs attention") {
			t.Fatal("lost warning", m.toast.text)
		}
		worker.wasWorking = true
		worker.snapshot.Meta.Status, worker.snapshot.Meta.Dialogs = proto.StatusIdle, nil
		m.snapshotChanged(worker, true)
		m.acceptLive(nil)
		if got := m.sidebarSessions(); worker.unread || parent.unread || len(got) != 1 || got[0].tab != parent || got[0].row.Status != "idle" {
			t.Fatalf("completion leaked: %+v", got)
		}
	}
}

func TestSidebarArchivedChildInput(t *testing.T) {
	m, d := wideFixture(t)
	child := proto.SessionInfo{Session: "worker", LogicalID: "child", Title: "Private", DelegatedBy: "owner", Status: proto.StatusWaiting, Hidden: true}
	parent := proto.SessionInfo{Session: "main", LogicalID: "owner", Title: "Archived", Status: proto.StatusWorking, Hidden: true}
	d.on(proto.MethodSessionsList, fixedReply(proto.SessionsListResult{Sessions: []proto.SessionSummary{}}, nil))
	drain(t, m, m.acceptLive([]proto.SessionInfo{parent, child}))
	rows := m.sidebarSessions()
	if len(rows) != 1 || rows[0].activity.WaitingChild != "child" || rows[0].row.Status != "input" || !strings.Contains(m.daemonActivity(m.running), "? 1") {
		t.Fatalf("lost archived request: %+v", rows)
	}
	mustNotContain(t, m, "Private", "Archived")
	move(m, 3, historyY(m, "owner"))
	if box, ok := m.sidebarTooltipBox(); ok {
		archive, remove := box.actions()
		t.Fatalf("archived request offered management actions: %+v %+v", archive, remove)
	}
	nextParams[proto.SessionsListParams](t, d, proto.MethodSessionsList)
	noQueuedRequest(t, d)
	d.on(proto.MethodSessionOpen, fixedReply(proto.SessionOpened{Session: child}, nil))
	d.on(proto.MethodSessionSubscribe, fixedReply(proto.Snapshot{Meta: proto.SessionMeta{SessionInfo: child}}, nil))
	m.sideFocus, m.choice = true, sessionChoice(m, 0)
	press(t, m, key(tea.KeyEnter))
	if opened := nextParams[proto.SessionOpenParams](t, d, proto.MethodSessionOpen); opened.LogicalID != child.LogicalID {
		t.Fatal(opened)
	}
	nextParams[proto.SessionRef](t, d, proto.MethodSessionSubscribe)
	noQueuedRequest(t, d)
	child.Status = proto.StatusWorking
	m.acceptLive([]proto.SessionInfo{parent, child})
	if rows := m.sidebarSessions(); len(rows) != 0 {
		t.Fatal("archived work remained visible", rows)
	}
}

func TestSidebarArchivedParentLeavesLive(t *testing.T) {
	m, d := wideFixture(t)
	m.setLanguage("en")
	owner := proto.SessionSummary{LogicalID: "owner", Title: "Private", File: "/owner"}
	m.recent = []proto.SessionSummary{owner}
	child := proto.SessionInfo{Session: "worker", LogicalID: "child", DelegatedBy: "owner", Status: proto.StatusWaiting, Hidden: true}
	parent := proto.SessionInfo{Session: "main", LogicalID: "owner", Hidden: true}
	drain(t, m, m.acceptLive([]proto.SessionInfo{parent, child}))
	// Losing the parent's writer is not a restore. Both its cached summary
	// and the previous page can still contain its name and actions.
	drain(t, m, m.acceptLive([]proto.SessionInfo{child}))
	rows := m.sidebarSessions()
	if len(rows) != 1 || !rows[0].hidden || rows[0].activity.WaitingChild != "child" || rows[0].entry.sum.File != "" {
		t.Fatalf("old page revived an archived parent: %+v", rows)
	}
	mustContain(t, m, "Subtask waiting")
	mustNotContain(t, m, "Private")
	d.on(proto.MethodSessionOpen, fixedReply(proto.SessionOpened{Session: child}, nil))
	d.on(proto.MethodSessionSubscribe, fixedReply(proto.Snapshot{Meta: proto.SessionMeta{SessionInfo: child}}, nil))
	clickAt(t, m, 3, historyY(m, "owner"))
	if opened := nextParams[proto.SessionOpenParams](t, d, proto.MethodSessionOpen); opened.LogicalID != "child" {
		t.Fatal(opened)
	}
	nextParams[proto.SessionRef](t, d, proto.MethodSessionSubscribe)
	drain(t, m, m.acceptLive(nil))
	if got := sessionNames(m); len(got) != 0 {
		t.Fatal("old page survived task completion", got)
	}
	// An ordinary fresh page can confirm a peer restore without a writer.
	m.mergeRecent(nil, request{}, proto.SessionsListResult{Sessions: []proto.SessionSummary{owner}})
	if got := sessionNames(m); !slices.Equal(got, []string{"Private"}) {
		t.Fatal("restore lost", got)
	}
	noQueuedRequest(t, d)
}

func TestSidebarRestoreParentKeepsFocus(t *testing.T) {
	m, d := wideFixture(t)
	m.setLanguage("en")
	owner := proto.SessionSummary{LogicalID: "owner", Title: "Parent", LastUserAt: 20}
	m.recent = []proto.SessionSummary{owner}
	child := proto.SessionInfo{Session: "worker", LogicalID: "child", DelegatedBy: "owner", Status: proto.StatusWaiting}
	parent := proto.SessionInfo{Session: "main", LogicalID: "owner", Hidden: true}
	other := proto.SessionInfo{Session: "b", LogicalID: "b", Title: "Beta", Status: proto.StatusWorking, LastUserAt: 10}
	drain(t, m, m.acceptLive([]proto.SessionInfo{parent, child}))
	drain(t, m, m.acceptLive([]proto.SessionInfo{other, child}))
	if got := sessionNames(m); !slices.Equal(got, []string{"Beta", "Subtask waiting"}) {
		t.Fatal(got)
	}
	m.sideFocus, m.choice = true, sessionChoice(m, 0)
	// Revealing the parent's cached send time moves it above Beta.
	m.mergeRecent(nil, request{}, proto.SessionsListResult{Sessions: []proto.SessionSummary{owner}, Total: 1})
	if got := sessionNames(m); !slices.Equal(got, []string{"Parent", "Beta"}) || m.choice != sessionChoice(m, 1) {
		t.Errorf("restoring parent displaced focus: rows=%v choice=%d", got, m.choice)
	}
	press(t, m, key(tea.KeyEnter))
	if opened := nextParams[proto.SessionOpenParams](t, d, proto.MethodSessionOpen); opened.LogicalID != "b" {
		t.Fatalf("Enter opened %q instead of Beta", opened.LogicalID)
	}
	wantSubscription(t, d, "b")
}

func TestSidebarArchivedParentReconnect(t *testing.T) {
	for _, retired := range []bool{false, true} {
		m, d := wideFixture(t)
		m.setLanguage("en")
		child := proto.SessionInfo{Session: "worker", LogicalID: "child", DelegatedBy: "owner", Status: proto.StatusWaiting}
		parent := proto.SessionInfo{Session: "main", LogicalID: "owner", Hidden: true}
		m.recent = []proto.SessionSummary{{LogicalID: "owner", Title: "Private"}}
		drain(t, m, m.acceptLive([]proto.SessionInfo{parent, child}))
		if retired {
			drain(t, m, m.acceptLive([]proto.SessionInfo{child}))
		}
		m.dropConnection()
		d.on(proto.MethodSessionsLive, fixedReply(proto.SessionsLive{Sessions: []proto.SessionInfo{child}}, nil))
		c, info, err := m.dial(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(c.Close)
		drain(t, m, m.retried(retryMsg{gen: m.generation, c: c, info: info}))
		if got := sessionNames(m); !slices.Equal(got, []string{"Subtask waiting"}) {
			t.Errorf("retired before reconnect=%t: stale parent after reconnect: %v", retired, got)
		}
	}
}

func TestSidebarArchivedTooltipRefresh(t *testing.T) {
	m, d := wideFixture(t)
	m.setLanguage("en")
	m.recent = []proto.SessionSummary{{LogicalID: "owner", Title: "Private"}}
	move(m, 3, historyY(m, "owner"))
	box, ok := m.sidebarTooltipBox()
	archive, remove := box.actions()
	if !ok || archive.w == 0 || remove.w == 0 {
		t.Fatal("expected a visible parent's tooltip with both actions")
	}
	m.Update(tea.MouseMotionMsg{X: remove.x, Y: remove.y})
	if m.pointerShape != pointerHand {
		t.Fatal("visible Delete button did not have a hand pointer")
	}
	mustContain(t, m, "Private", "Archive", "Delete")

	// The live update precedes the next history refresh. The pointer hasn't
	// moved, but the old tooltip is no longer entitled to show the parent.
	live := proto.SessionsLive{Sessions: []proto.SessionInfo{
		{Session: "main", LogicalID: "owner", Title: "Private", Hidden: true},
		{Session: "worker", LogicalID: "child", DelegatedBy: "owner", Status: proto.StatusWaiting, Hidden: true},
	}}
	m.Update(wireMsg{gen: m.generation, Message: client.Message{Frame: proto.Frame{Event: proto.EventSessionsLive, Data: raw(live)}}})
	// Update computes the OSC pointer before the next View.
	if m.pointerShape != pointerText {
		t.Errorf("stale Delete pointer before View: %q", m.pointerShape)
	}
	if cmd, handled := m.tooltipClick(remove.x, remove.y+1); cmd != nil || handled {
		t.Error("stale tooltip intercepted a click before View")
	}
	if cmd, _ := m.tooltipClick(remove.x, remove.y); cmd != nil || m.top() != nil {
		t.Fatal("stale tooltip can edit the parent before View")
	}
	mustContain(t, m, "Subtask waiting")
	mustNotContain(t, m, "Private", "Archive", "Delete")
	if cmd, _ := m.tooltipClick(remove.x, remove.y); cmd != nil || m.top() != nil {
		t.Fatal("stale tooltip can still edit the parent")
	}
	noQueuedRequest(t, d)
}

func TestSidebarChildOffPage(t *testing.T) {
	m, d := wideFixture(t)
	m.projects = []proto.Project{{Name: "Owner", Cwd: "/a"}, {Name: "Checkout", Cwd: "/b"}}
	m.recent = []proto.SessionSummary{{LogicalID: "other", Title: "Other", Cwd: "/a"}}
	m.recentPages.next = "more"
	owner := proto.SessionSummary{LogicalID: "parent", Title: "Parent", ProjectCwd: "/a", Cwd: "/b"}
	d.on(proto.MethodSessionsList, fixedReply(proto.SessionsListResult{Sessions: []proto.SessionSummary{owner}, Total: 1}, nil))
	live := []proto.SessionInfo{
		{LogicalID: "child", Session: "live", DelegatedBy: "parent", Cwd: "/b", Status: proto.StatusWorking},
		{LogicalID: "second", Session: "worker", DelegatedBy: "parent", Cwd: "/b", Status: proto.StatusWaiting},
	}
	drain(t, m, m.acceptLive(live))
	p := nextParams[proto.SessionsListParams](t, d, proto.MethodSessionsList)
	if !p.Indexed || !slices.Equal(p.LogicalIDs, []string{"parent"}) {
		t.Fatal(p)
	}
	if rows := m.sidebarSessions(); len(rows) != 2 || rows[0].row.Name != "Parent" || rows[0].row.Status != "input" || rows[0].entry.session != "" {
		t.Fatal("missing off-page owner", rows)
	}
	m.opts.SidebarByProject = true
	m.opts.ExpandedProjects = []string{m.sidebarGroups()[0].Key}
	drain(t, m, m.acceptLive(live[:1]))
	if rows := m.sidebarSessions(); len(rows) != 2 || rows[1].row.Name != "Parent" || rows[1].row.Status != "working" || rows[1].group.Root != "/a" {
		t.Fatal("wrong project after waiting cleared", rows)
	}
	m.recent = append(m.recent, owner)
	if rows := m.sidebarSessions(); len(rows) != 2 {
		t.Fatal("duplicated owner on page", rows)
	}
	m.recent = m.recent[:1]
	m.acceptLive(nil)
	if rows := m.sidebarSessions(); len(rows) != 1 || rows[0].row.Name != "Other" || m.recentPages.next != "more" {
		t.Fatal("synthetic row or pager changed after completion", rows)
	}
	noQueuedRequest(t, d)
}

func TestSidebarParentLookupKeepsSendOrder(t *testing.T) {
	m, d := wideFixture(t)
	owner := proto.SessionSummary{LogicalID: "owner", Title: "Owner", LastUserAt: 30}
	other := proto.SessionSummary{LogicalID: "other", Title: "Other", LastUserAt: 20}
	m.recent = []proto.SessionSummary{owner, other}
	drain(t, m, m.acceptLive([]proto.SessionInfo{
		{LogicalID: "a", DelegatedBy: "other", Status: proto.StatusWorking},
		{LogicalID: "b", DelegatedBy: "owner", Status: proto.StatusWaiting},
	}))
	if got := sessionNames(m); !slices.Equal(got, []string{"Owner", "Other"}) {
		t.Fatal("initial send order", got)
	}

	// The parent falls off the page. Its ID lookup can rename it, but
	// unlike a byLastUser page it need not contain the send timestamp.
	last := owner.LastUserAt
	for _, stamp := range []int64{0, 10, 40, 0} {
		d.on(proto.MethodSessionsList, func(f proto.Frame) (any, *proto.Error) {
			q, _ := decode[proto.SessionsListParams](f.Params)
			if len(q.LogicalIDs) != 0 {
				renamed := proto.SessionSummary{LogicalID: "owner", Title: "Renamed", LastUserAt: stamp}
				return proto.SessionsListResult{Sessions: []proto.SessionSummary{renamed}, Total: 1}, nil
			}
			return proto.SessionsListResult{Sessions: []proto.SessionSummary{other}, Next: "more", Total: 2}, nil
		})
		drain(t, m, m.history())
		wantPages(t, d, proto.SessionsListParams{ByLastUser: true}, proto.SessionsListParams{LogicalIDs: []string{"owner"}})
		last = max(last, stamp)
		if got := sessionNames(m); !slices.Equal(got, []string{"Renamed", "Other"}) {
			t.Fatalf("lookup with LastUserAt=%d changed confirmed order: %v", stamp, got)
		}
		if got := m.sidebarSessions()[0].entry.sum.LastUserAt; got != last {
			t.Fatalf("after lookup with LastUserAt=%d: got %d, want %d", stamp, got, last)
		}
	}
	m.sideFocus, m.choice = true, sessionChoice(m, 0)
	press(t, m, key(tea.KeyEnter))
	if opened := nextParams[proto.SessionOpenParams](t, d, proto.MethodSessionOpen); opened.LogicalID != "owner" {
		t.Fatalf("Enter opened %q instead of the renamed parent", opened.LogicalID)
	}
	wantSubscription(t, d, "owner")
}

func TestSidebarChildParentVisibilityRefresh(t *testing.T) {
	m, d := wideFixture(t)
	m.setLanguage("en")
	child := proto.SessionInfo{LogicalID: "child", Session: "worker", DelegatedBy: "owner", Status: proto.StatusWaiting}
	owner := proto.SessionSummary{LogicalID: "owner", Title: "Private", File: "/private"}
	lookup := proto.SessionsListParams{LogicalIDs: []string{"owner"}}
	answerActive(d, owner)
	drain(t, m, m.acceptLive([]proto.SessionInfo{child}))
	wantPages(t, d, lookup)

	// An ordinary page missing the parent says nothing about its visibility.
	page := proto.SessionsListResult{Sessions: []proto.SessionSummary{{LogicalID: "other", Title: "Other"}}, Next: "more", Total: 3}
	m.mergeRecent(nil, request{}, page)
	move(m, 3, historyY(m, "owner"))
	box, ok := m.sidebarTooltipBox()
	_, remove := box.actions()
	if !ok || remove.w == 0 {
		t.Fatal("off-page parent lost its tooltip")
	}
	move(m, remove.x, remove.y)
	mustContain(t, m, "Private", "Archive", "Delete")

	// A peer archives the writerless parent. Only sessions.changed arrives;
	// the same first page is returned, but the full ID lookup is now empty.
	d.on(proto.MethodSessionsList, func(f proto.Frame) (any, *proto.Error) {
		p, _ := decode[proto.SessionsListParams](f.Params)
		if len(p.LogicalIDs) > 0 {
			return proto.SessionsListResult{Sessions: []proto.SessionSummary{}}, nil
		}
		return page, nil
	})
	early := request{version: m.historyVersion, titleTabs: map[string]int{"owner": 0}}
	drain(t, m, m.update(historyTick(t, m)))
	m.acceptTabTitles(early, proto.SessionsListResult{Sessions: []proto.SessionSummary{owner}, Total: 1})
	if got := sessionNames(m); !slices.Equal(got, []string{"Subtask waiting", "Other"}) {
		t.Errorf("stale parent after archive: %v", got)
	}
	if _, ok := m.sidebarTooltipBox(); ok {
		t.Error("cached parent still offers management actions")
	}
	mustNotContain(t, m, "Private", "Archive", "Delete")
	wantRefresh(t, d, lookup)
	d.on(proto.MethodSessionOpen, fixedReply(proto.SessionOpened{Session: child}, nil))
	d.on(proto.MethodSessionSubscribe, fixedReply(proto.Snapshot{Meta: proto.SessionMeta{SessionInfo: child}}, nil))
	clickAt(t, m, 3, historyY(m, "owner"))
	if opened := nextParams[proto.SessionOpenParams](t, d, proto.MethodSessionOpen); opened.LogicalID != "child" {
		t.Fatal(opened)
	}
	nextParams[proto.SessionRef](t, d, proto.MethodSessionSubscribe)
	noQueuedRequest(t, d)
}

func TestSidebarStaleResumeDoesNotReviveArchivedParent(t *testing.T) {
	m, d := wideFixture(t)
	m.setLanguage("en")
	owner := proto.SessionSummary{LogicalID: "owner", Title: "Private"}
	m.recent = []proto.SessionSummary{owner}
	child := proto.SessionInfo{LogicalID: "child", Session: "worker", DelegatedBy: "owner", Status: proto.StatusWaiting}
	drain(t, m, m.acceptLive([]proto.SessionInfo{child}))
	// Hold the requested page across a peer archive. The busy picker
	// must recheck its own cursor, not discard earlier pages.
	d.on(proto.MethodSessionsList, fixedReply(recentPage(0, "more"), nil))
	p := openProjectResume(t, m, d)
	p.moveTo(m, 19)
	m.resumeScrolled(p, 1)
	early := request{action: actResume, version: p.version, cursor: "more"}
	d.on(proto.MethodSessionsList, fixedReply(proto.SessionsListResult{Sessions: []proto.SessionSummary{}}, nil))
	drain(t, m, m.update(historyTick(t, m)))
	wantRefresh(t, d, proto.SessionsListParams{LogicalIDs: []string{"owner"}})
	if !p.resumeDirty || !p.resumeBusy || !slices.Equal(sessionNames(m), []string{"Subtask waiting"}) {
		t.Fatal("archive did not mask the parent before the picker reply", sessionNames(m))
	}
	refresh := m.resumeReady(early, proto.SessionsListResult{Sessions: []proto.SessionSummary{owner}, Total: 21})
	if len(p.options) != 20 || !m.sidebarSessions()[0].hidden {
		t.Error("superseded picker reply exposed the parent")
	}
	mustNotContain(t, m, "Private")
	d.on(proto.MethodSessionsList, fixedReply(proto.SessionsListResult{Sessions: []proto.SessionSummary{}, Total: 20}, nil))
	drain(t, m, refresh)
	wantPages(t, d, proto.SessionsListParams{ProjectCwd: m.opts.Cwd, Cursor: "more"})
	if len(p.options) != 20 || p.selected != 19 || p.resumeBusy {
		t.Fatal("refresh lost the previous page or its selection", len(p.options), p.selected)
	}
	press(t, m, key(tea.KeyEscape))
	if got := sessionNames(m); !slices.Equal(got, []string{"Subtask waiting"}) {
		t.Fatal("stale picker result revived the parent", got)
	}
	move(m, 3, historyY(m, "owner"))
	mustNotContain(t, m, "Private", "Archive", "Delete")
	if _, ok := m.sidebarTooltipBox(); ok {
		t.Fatal("archived parent retained a tooltip")
	}
	clickAt(t, m, 3, historyY(m, "owner"))
	if opened := nextParams[proto.SessionOpenParams](t, d, proto.MethodSessionOpen); opened.LogicalID != "child" {
		t.Fatal(opened)
	}
	wantSubscription(t, d, "child")
}

func TestSidebarChildWatch(t *testing.T) {
	m, _ := wideFixture(t)
	m.recent = []proto.SessionSummary{{LogicalID: "owner", Title: "Local"}}
	s := &daemonScope{key: "other", cards: map[*tab]parkedCard{}, watchOnly: true}
	m.parked[s.key] = s
	child := proto.SessionInfo{Session: "worker", LogicalID: "child", DelegatedBy: "owner", Status: proto.StatusWaiting}
	if !m.updateParked(s, proto.DaemonInfo{StartedAt: 1}, []proto.SessionInfo{child}) {
		t.Fatal("missing remote lookup")
	}
	s.updateTitles(nil, s.parentLookups(false), proto.SessionsListResult{Sessions: []proto.SessionSummary{{LogicalID: "owner", Title: "Remote"}}, Total: 1})
	rows := m.sidebarSessions()
	if len(rows) != 2 || rows[0].scope != s || rows[0].row.Name != "Remote" || rows[0].activity.WaitingChild != "child" || rows[1].row.Name != "Local" || rows[1].activity.Active() {
		t.Fatalf("mixed daemons: %+v", rows)
	}
	child.Hidden = true
	parent := proto.SessionInfo{Session: "main", LogicalID: "owner", Status: proto.StatusWorking, Hidden: true}
	m.updateParked(s, s.info, []proto.SessionInfo{parent, child})
	rows = m.sidebarSessions()
	if len(rows) != 2 || rows[0].scope != s || !rows[0].hidden || rows[0].activity.WaitingChild != "child" || rows[1].activity.Active() {
		t.Fatalf("archived request lost or wrong owner: %+v", rows)
	}
	m.updateParked(s, s.info, []proto.SessionInfo{child})
	rows = m.sidebarSessions()
	if len(rows) != 2 || rows[0].scope != s || !rows[0].hidden || rows[0].activity.WaitingChild != "child" ||
		rows[0].row.Name == "Remote" || rows[1].row.Name != "Local" {
		t.Fatalf("stale watch title or cross-host hide: %+v", rows)
	}
	m.updateParked(s, s.info, nil)
	if got := sessionNames(m); !slices.Equal(got, []string{"Local"}) || len(s.tabs) != 0 {
		t.Fatal(got)
	}
	parent.Hidden, parent.Title = false, "Restored"
	m.updateParked(s, s.info, []proto.SessionInfo{parent, child})
	if got := sessionNames(m); !slices.Equal(got, []string{"Restored", "Local"}) {
		t.Fatal("visible watch update did not restore the parent", got)
	}
}

func TestSidebarChildPreviewAndFork(t *testing.T) {
	m, _ := wideFixture(t)
	m.info.Backends = map[string]view.BackendIdentity{"pi": {Short: "π"}}
	m.recent = []proto.SessionSummary{
		{LogicalID: "owner", Source: "pi", Title: "Owner"},
		{LogicalID: "a", Source: "pi", Title: "First", DelegatedBy: "owner", Modified: 3},
		{LogicalID: "fork", Source: "pi", Title: "Fork", ParentLogicalID: "a", Modified: 2},
		{LogicalID: "b", Source: "pi", Title: "Last", DelegatedBy: "missing", Modified: 1},
		{LogicalID: "nested", Source: "pi", Title: "Nested", ParentLogicalID: "fork"},
	}
	for _, expanded := range []bool{false, true} {
		m.recentPages.expanded = expanded
		if got := sessionNames(m); !slices.Equal(got, []string{"Fork", "Nested", "Owner"}) {
			t.Fatal(got)
		}
		lines := rowsOf(m)
		owner := lines[historyY(m, "owner")]
		fork := lines[historyY(m, "fork")]
		if !strings.Contains(owner, "π Owner") || strings.Index(fork, "π Fork") != strings.Index(owner, "π Owner") {
			t.Fatalf("misaligned fork: %q / %q", owner, fork)
		}
	}
	m.sidebarClick(3, historyY(m, "fork"))
	if !m.cur.opening || m.cur.logicalID != "fork" {
		t.Fatalf("fork click opened %q", m.cur.logicalID)
	}
}

func TestUnifiedSidebarProjectAlignment(t *testing.T) {
	m, _ := wideFixture(t)
	m.projects = []proto.Project{{Name: "Owner", Cwd: "/a"}}
	m.opts.SidebarByProject = true
	m.opts.ExpandedProjects = []string{m.sidebarGroups()[0].Key}
	m.recent = []proto.SessionSummary{{LogicalID: "a", Title: "Saved", Cwd: "/a"}}
	m.sideFocus, m.choice = true, sideList+1
	screen(m)
	_, _, l := m.sidebarLayout(m.height)
	start, _ := m.sideContent()
	rows := strings.Split(screen(m), "\n")
	project, session := rows[l.HistoryStart+1], rows[l.HistoryStart+2]
	if !strings.HasPrefix(project[start:], " Owner") || !strings.HasPrefix(session[start:], "    Saved") || strings.Contains(project, "⋯") {
		t.Fatalf("project and session alignment with keyboard focus: %q / %q", project, session)
	}
}

func TestSidebarFocusedProjectHover(t *testing.T) {
	for _, width := range []int{72, 120} {
		m, d := wideFixture(t)
		m.update(tea.WindowSizeMsg{Width: width, Height: 25})
		m.opts.SidebarByProject = true
		m.projectsKnown = true
		m.projects = []proto.Project{{Name: "Owner", Cwd: "/a"}}
		projectDaemon(d, m.projects)
		m.sideFocus, m.choice = true, sideList+1
		_, layout := sideLayout(m)
		start, inner := m.sideContent()
		y := layout.HistoryStart + 1
		mustNotContain(t, m, "⋯")
		m.update(tea.MouseMotionMsg{X: start + 2, Y: y})
		mustContain(t, m, "⋯  +")
		m.update(tea.MouseMotionMsg{X: start + 2, Y: y - 1})
		mustNotContain(t, m, "⋯")
		mustContain(t, m, "+  ")
		m.update(tea.MouseMotionMsg{X: start + inner - 5, Y: y})
		drain(t, m, m.sidebarClick(start+inner-5, y))
		if m.picker == nil || m.picker.more < 0 {
			t.Fatalf("project menu did not open at width %d", width)
		}
		mustContain(t, m, " Owner", "置顶", "重命名", "删除")
		mustNotContain(t, m, "+ 添加项目")
		press(t, m, key(tea.KeyEsc))
		if m.hasOverlay() || !m.sideFocus {
			t.Fatalf("Esc should return directly to the sidebar at width %d", width)
		}
	}
}

func TestUnifiedSidebarGroupOwnerAndActions(t *testing.T) {
	for _, mouse := range []bool{false, true} {
		m, d := wideFixture(t)
		m.projects = []proto.Project{{Name: "Owner", Cwd: "/a"}, {Name: "Checkout", Cwd: "/b"}}
		projectDaemon(d, m.projects)
		m.opts.SidebarByProject = true
		m.recent = []proto.SessionSummary{{LogicalID: "id", Title: "Saved", ProjectCwd: "/a", Cwd: "/b"}}
		m.running = []proto.SessionInfo{{LogicalID: "id", Session: "live", ProjectCwd: "/b", Cwd: "/b", Status: proto.StatusWorking}}
		groups := m.sidebarGroups()
		m.opts.ExpandedProjects = []string{groups[0].Key, groups[1].Key}
		screen(m)
		_, choices, l := m.sidebarLayout(m.height)
		if items := m.sidebarSessions(); len(items) != 1 || items[0].row.Status != "working" || choices.items[2].entry.sum.LogicalID != "id" {
			t.Fatalf("recorded owner lost: %v", sessionNames(m))
		}
		if item := choices.items[2]; item.row.Project != "" || item.row.Name != "Saved" || item.entry.sum.Cwd != "/b" {
			t.Fatalf("keep the checkout as metadata, not a label: %+v", item)
		}
		draft := m.cur
		draft.editor.SetValue("keep this")
		if mouse {
			start, width := m.sideContent()
			m.update(tea.MouseMotionMsg{X: start + 2, Y: l.HistoryStart + 1})
			_, choices, l = m.sidebarLayout(m.height)
			for x := range width {
				if render.SidebarRowActionAt(choices.items[1].row, width, x) == "add" {
					drain(t, m, m.sidebarClick(start+x, l.HistoryStart+1))
					break
				}
			}
		} else {
			m.sideFocus, m.choice = true, sideList+1
			press(t, m, key('n'))
		}
		if m.cur != draft || draft.cwd != "/a" || draft.editor.Value() != "keep this" || slices.Contains(methods(d), proto.MethodSessionNew) {
			t.Fatalf("mouse=%v: project draft not restored", mouse)
		}
	}
}

func TestUnifiedSidebarFocusAndShortcuts(t *testing.T) {
	m, d := wideFixture(t)
	x := focusLive(t, m, d, "a")
	m.recent = []proto.SessionSummary{{LogicalID: "b", Title: "Second", Modified: 2}, {LogicalID: "a", Title: "First", Modified: 1}}
	m.sideFocus, m.choice = true, sessionChoice(m, 1)
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) { meta.Status, meta.Busy = proto.StatusIdle, false })
	if m.choice != sessionChoice(m, 0) || m.sideChoices().items[m.choice-sideList].entry.sum.LogicalID != "b" {
		t.Fatal("regrouping changed the keyboard target")
	}
	press(t, m, key('1', tea.ModCtrl))
	var opened proto.SessionOpenParams
	expect(t, d, proto.MethodSessionOpen, &opened)
	if opened.LogicalID != "b" {
		t.Fatal(opened)
	}
	expect(t, d, proto.MethodSessionSubscribe, nil)
	drain(t, m, m.cycle(1))
	if m.cur != x {
		t.Fatal("cycle ignored visible session order")
	}
}

func TestSidebarRefreshTargets(t *testing.T) {
	for _, mouse := range []bool{false, true} {
		m, d := wideFixture(t)
		m.projects = []proto.Project{{Cwd: "/closed"}, {Cwd: "/project"}}
		m.opts.SidebarByProject = true
		m.opts.ExpandedProjects = []string{m.sidebarGroups()[1].Key}
		m.recent = []proto.SessionSummary{
			{LogicalID: "hidden", Title: "Collapsed", Cwd: "/closed", LastUserAt: 50},
			{LogicalID: "a", Title: "Alpha", Cwd: "/project", LastUserAt: 20},
			{LogicalID: "b", Title: "Beta", Cwd: "/project", LastUserAt: 10},
		}
		y := historyY(m, "a")
		m.sideFocus, m.choice = true, sessionChoice(m, 1)
		refreshed := slices.Clone(m.recent)
		refreshed[2].LastUserAt = 30
		m.mergeRecent(nil, request{}, proto.SessionsListResult{Sessions: refreshed})
		if m.choice != sessionChoice(m, 0) || !strings.Contains(rowsOf(m)[y], "Beta") {
			t.Fatal("the refreshed first row and focus should both follow Beta")
		}
		if mouse {
			clickAt(t, m, 3, y)
		} else {
			press(t, m, key('1', tea.ModCtrl))
		}
		if opened := nextParams[proto.SessionOpenParams](t, d, proto.MethodSessionOpen); opened.LogicalID != "b" {
			t.Fatalf("mouse=%t: opened %+v instead of displayed Beta", mouse, opened)
		}
		wantSubscription(t, d, "b")
	}
}

func TestUnifiedSidebarPreviewExceptions(t *testing.T) {
	m, _ := wideFixture(t)
	for i := range 8 {
		m.recent = append(m.recent, proto.SessionSummary{LogicalID: itoa(i), Title: "Topic " + itoa(i), Modified: int64(10 - i)})
	}
	x := m.addTab("/project")
	x.logicalID = "7"
	m.activate(x)
	for _, id := range []string{"5", "6", "viewed"} {
		other := m.addTab("/project")
		other.logicalID = id
		other.unread = id == "6"
	}
	m.running = []proto.SessionInfo{{LogicalID: "working", Status: proto.StatusWorking, Title: "Live task"}}
	if got := activeIDs(m); !slices.Equal(got, []string{"working", "0", "1", "2", "3", "4", "6", "7"}) {
		t.Fatal(got)
	}
}

func TestUnifiedSidebarScopedIdentity(t *testing.T) {
	m, _ := wideFixture(t)
	m.recent = []proto.SessionSummary{{LogicalID: "same", File: "/shared"}, {LogicalID: "secret"}}
	m.hidden = map[string]bool{"secret": true}
	m.running = []proto.SessionInfo{{LogicalID: "secret", Status: proto.StatusWorking}, {LogicalID: "other", File: "/shared", Status: proto.StatusWaiting}}
	remote := &daemonScope{key: "other-host", cards: map[*tab]parkedCard{}}
	x := newTab()
	x.logicalID, x.file = "same", "/shared"
	remote.cards[x] = parkedCard{status: "working"}
	m.parked[remote.key] = remote
	s := m.sidebarSessions()
	if len(s) != 3 || s[2].entry.sum.LogicalID != "same" || s[2].tab != nil || s[2].scope != &m.daemonScope {
		t.Fatalf("hidden session or cross-host/file attachment: %+v", s)
	}
	for _, item := range s[:2] {
		if item.scope == remote && item.tab != x || item.scope != remote && item.row.Status != "input" {
			t.Fatalf("wrong live target: %+v", item)
		}
	}
}

func TestUnifiedSidebarGroupPagingAndControls(t *testing.T) {
	m, d := wideFixture(t)
	m.projectsKnown = true
	m.projects = []proto.Project{{Cwd: "/one", Name: "One"}, {Cwd: "/two", Name: "Two"}}
	projectDaemon(d, m.projects)
	m.opts.SidebarByProject = true
	for _, g := range m.sidebarGroups()[:2] {
		m.opts.ExpandedProjects = append(m.opts.ExpandedProjects, g.Key)
		for n := range 7 {
			id := g.Name + itoa(n)
			m.recent = append(m.recent, proto.SessionSummary{LogicalID: id, Title: "Topic " + id, Cwd: g.Root})
		}
	}
	screen(m)
	_, s, l := m.sidebarLayout(m.height)
	start, inner := m.sideContent()
	if len(m.sidebarSessions()) != 10 {
		t.Fatal(sessionNames(m))
	}
	firstPager := slices.IndexFunc(s.items, func(i sideItem) bool { return i.row.Kind == "pager" })
	for x := range inner {
		if render.SidebarRowActionAt(s.items[firstPager].row, inner, x) == "more" {
			drain(t, m, m.sidebarClick(start+x, l.HistoryStart+firstPager))
			break
		}
	}
	if got := activeIDs(m); len(got) != 12 || got[6] != "One6" || got[11] != "Two4" {
		t.Fatal(got)
	}
	m.sideFocus, m.choice = true, sideList+firstPager+2
	press(t, m, key(tea.KeyEnter))
	if len(m.sidebarSessions()) != 10 || m.choice != sideList+1 {
		t.Fatal("Show less escaped its project")
	}
	press(t, m, key(tea.KeyEnter))
	if got := activeIDs(m); len(got) != 5 || got[0] != "Two0" {
		t.Fatal(got)
	}
	noQueuedRequest(t, d)
	press(t, m, key(tea.KeyRight))
	if m.picker == nil || m.picker.more != 0 {
		t.Fatal("keyboard did not open project management")
	}
}

func TestUnifiedSidebarSearchScope(t *testing.T) {
	for _, mouse := range []bool{false, true} {
		m, d := wideFixture(t)
		_, l := sideLayout(m)
		if mouse {
			start, inner := m.sideContent()
			clickAt(t, m, start+render.SidebarSearchStart(inner), l.DaemonRow)
		} else {
			m.sideFocus, m.choice = true, sideDaemon
			press(t, m, key(tea.KeyDown), key(tea.KeyEnter))
		}
		wantPages(t, d, proto.SessionsListParams{})
		if p := m.findPopup("resume"); p == nil || !p.scopeAll {
			t.Fatalf("mouse=%t: search was project-scoped", mouse)
		}
	}
}

func TestUnifiedSidebarLastUserOrder(t *testing.T) {
	for _, project := range []bool{false, true} {
		m, _ := wideFixture(t)
		m.projects = []proto.Project{{Cwd: "/a"}}
		m.opts.SidebarByProject = project
		m.opts.ExpandedProjects = []string{m.sidebarGroups()[0].Key}
		m.recent = []proto.SessionSummary{
			{LogicalID: "b", Cwd: "/a", LastUserAt: 20, Modified: 90},
			{LogicalID: "a", Cwd: "/a", LastUserAt: 20, Modified: 1, ParentLogicalID: "b"},
			{LogicalID: "old", Cwd: "/a", LastUserAt: 10, Modified: 100},
			{LogicalID: "import", Cwd: "/a", Modified: 200},
		}
		check := func(want ...string) {
			t.Helper()
			if got := activeIDs(m); !slices.Equal(got, want) {
				t.Fatalf("project=%t: got %v, want %v", project, got, want)
			}
		}
		check("a", "b", "old", "import")
		m.running = []proto.SessionInfo{
			{LogicalID: "old", Cwd: "/a", Session: "h1", Status: proto.StatusWorking, LastUserAt: 10},
			{LogicalID: "new", Cwd: "/a", Session: "h2", Status: proto.StatusWaiting, LastUserAt: 30},
			{LogicalID: "a", Cwd: "/a", Session: "h3", Status: proto.StatusWorking, LastUserAt: 5},
		}
		if project {
			check("new", "a", "b", "old", "import")
		} else {
			check("new", "a", "old", "b", "import")
		}
		m.running[0].LastUserAt = 40
		check("old", "new", "a", "b", "import")
		// A later assistant reply changes age, not position, even on completion.
		m.recent[0].Modified = 900
		m.running[2].Modified = 1000
		m.running[2].Status = proto.StatusIdle
		check("old", "new", "a", "b", "import")
	}
}

func TestUnifiedSidebarLiveOrderSurvivesHistory(t *testing.T) {
	m, _ := wideFixture(t)
	m.acceptLive(nil)
	now := time.Now()
	live := []proto.SessionInfo{
		{Session: "h1", LogicalID: "one", Status: proto.StatusWaiting, Modified: now.Add(-time.Minute).UnixMilli()},
		{Session: "h2", LogicalID: "two", Status: proto.StatusWorking, Modified: now.Add(-2 * time.Minute).UnixMilli()},
	}
	m.acceptLive(live)
	ids := activeIDs(m)
	m.recent = []proto.SessionSummary{{LogicalID: "two", Title: "Second", Modified: now.Add(-4 * time.Hour).UnixMilli()}}
	if got := activeIDs(m); !slices.Equal(got, ids) {
		t.Fatalf("publication reordered active rows: %v -> %v", ids, got)
	}
	// Without any confirmed sends, later timer data must not reshuffle live work.
	live[0].WorkingStartedAt = now.Add(-2 * time.Minute).UnixMilli()
	live[1].WorkingStartedAt = now.Add(-time.Minute).UnixMilli()
	m.acceptLive(live)
	if got := activeIDs(m); !slices.Equal(got, ids) {
		t.Fatalf("working timers reordered active rows: %v -> %v", ids, got)
	}
	live[1].Status = proto.StatusIdle
	m.acceptLive(live)
	rows := m.sidebarSessions()
	if len(rows) != 2 || rows[1].entry.sum.LogicalID != "two" || rows[1].row.Status != "done" || rows[1].row.Age != "2m" {
		t.Fatal(sessionLines(m))
	}
}

func TestUnifiedSidebarMixedWorkingOrder(t *testing.T) {
	m, _ := wideFixture(t)
	m.acceptLive(nil)
	// Timer order disagrees with the order in which live work was discovered.
	a := proto.SessionInfo{Session: "a", LogicalID: "a", Status: proto.StatusWorking, Modified: 40, WorkingStartedAt: 10}
	b := proto.SessionInfo{Session: "b", LogicalID: "b", Status: proto.StatusWaiting, Modified: 30, WorkingStartedAt: 20}
	m.acceptLive([]proto.SessionInfo{a, b})
	if got := activeIDs(m); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("initial live order: %v", got)
	}
	c := proto.SessionInfo{Session: "c", LogicalID: "c", Status: proto.StatusWorking, LastUserAt: 50}
	m.acceptLive([]proto.SessionInfo{a, b, c})
	if got := activeIDs(m); !slices.Equal(got, []string{"c", "a", "b"}) {
		t.Fatalf("unrelated confirmed send reordered live work: %v", got)
	}

	// Publication order can differ from discovery order. The send between
	// the two timers precedes a, without using b's timer to leapfrog a.
	m.recent = []proto.SessionSummary{{LogicalID: "b"}, {LogicalID: "a"}, {LogicalID: "c"}}
	c.LastUserAt = 15
	m.acceptLive([]proto.SessionInfo{a, b, c})
	if got := activeIDs(m); !slices.Equal(got, []string{"c", "a", "b"}) {
		t.Fatalf("send between live timers: %v", got)
	}
}

func TestUnifiedSidebarGroupingButton(t *testing.T) {
	for _, width := range []int{120, 72} {
		m, _ := wideFixture(t)
		m.update(tea.WindowSizeMsg{Width: width, Height: 25})
		m.sideFocus, m.choice = width == 72, sideList
		_, l := sideLayout(m)
		start, inner := m.sideContent()
		open := func(mouse bool, current string) popupGeom {
			t.Helper()
			if mouse {
				clickAt(t, m, start+inner-1, l.HistoryStart)
			} else {
				m.sideFocus, m.choice = true, sideList
				press(t, m, key('g'))
			}
			rows := strings.Split(screen(m), "\n")
			p, g := m.top(), m.lay.popup
			if p == nil || len(p.options) != 2 || p.options[1].value != "project" {
				t.Fatalf("width=%d mouse=%v: grouping menu not reached", width, mouse)
			}
			wantX := start + inner - 1 // keyboard uses the center of the slider
			if mouse {
				wantX++ // click on the rightmost cell of the button
			}
			if !g.screen || g.x != min(wantX, width-g.w) || g.y != l.HistoryStart+1 || g.h != 4 || g.optionY != 1 || g.rows != 2 {
				t.Fatalf("width=%d mouse=%v: grouping menu not right and below trigger: %+v", width, mouse, g)
			}
			if !strings.Contains(rows[g.y], "╭"+strings.Repeat("─", g.w-2)+"╮") ||
				!strings.Contains(rows[g.y+1], "│ "+p.options[0].label) || !strings.Contains(rows[g.y+2], "│ "+p.options[1].label) ||
				!strings.Contains(rows[g.y+1+p.selected], "│ "+fit(current, g.w-5)+"✓ │") || strings.Contains(strings.Join(rows, "\n"), p.title) {
				t.Fatal(rows)
			}
			return g
		}
		g := open(true, "按状态")
		press(t, m, key(tea.KeyDown))
		if !strings.Contains(rowsOf(m)[g.y+1], "│ 按状态   ✓ │") || m.top().selected != 1 {
			t.Fatal("checkmark followed focus")
		}
		if m.pointerShapeAt(g.x, g.y+2) == pointerHand || m.pointerShapeAt(g.x+1, g.y) == pointerHand || m.pointerShapeAt(g.x+1, g.y+2) != pointerHand {
			t.Fatal("grouping pointer disagrees with option bounds")
		}
		clickAt(t, m, g.x, g.y+2)
		if m.top() == nil || m.opts.SidebarByProject {
			t.Fatal("frame click chose an option")
		}
		clickAt(t, m, g.x+g.w-2, g.y+2)
		if m.hasOverlay() || !m.opts.SidebarByProject {
			t.Fatal("click did not switch to projects")
		}
		m.setLanguage("en")
		open(false, "By project")
		press(t, m, key(tea.KeyEscape))
		if m.hasOverlay() || !m.sideFocus || !m.opts.SidebarByProject {
			t.Fatal("cancel did not return to the sidebar")
		}
		open(true, "By project")
		clickAt(t, m, 0, 0)
		if m.hasOverlay() || !m.opts.SidebarByProject {
			t.Fatal("outside click leaked through the menu")
		}
		open(false, "By project")
		press(t, m, key(tea.KeyUp), key(tea.KeyEnter))
		if m.hasOverlay() || m.opts.SidebarByProject {
			t.Fatal("keyboard did not switch back to status")
		}
	}
}

func TestUnifiedSidebarFirstSendAndWorkingRefreshOrder(t *testing.T) {
	t.Run("first send before the daemon reports a timestamp", func(t *testing.T) {
		for _, project := range []bool{false, true} {
			m, _ := wideFixture(t)
			m.projects = []proto.Project{{Cwd: "/a"}}
			m.opts.SidebarByProject = project
			m.opts.ExpandedProjects = []string{m.sidebarGroups()[0].Key}
			past := time.Now().Add(-time.Minute).UnixMilli()
			m.recent = []proto.SessionSummary{
				{LogicalID: "sent", Cwd: "/a", LastUserAt: past, Modified: past},
				{LogicalID: "import", Cwd: "/a", Modified: past - 1000},
			}
			if !project {
				m.running = []proto.SessionInfo{
					{LogicalID: "old-work", Cwd: "/a", Session: "h1", Status: proto.StatusWorking, LastUserAt: past},
				}
			}
			draft := m.cur
			draft.cwd, draft.sending = "/a", true
			input := &echo{text: "hello", draft: "hello"}
			draft.echoes = []*echo{input}
			checkFirst := func(stage string) {
				t.Helper()
				if rows := m.sidebarSessions(); len(rows) < 2 || rows[0].tab != draft {
					t.Fatalf("project=%t (%s): first send dropped behind: %v", project, stage, activeIDs(m))
				}
			}
			m.create(draft, input)
			checkFirst("creating")
			draft.creating = false
			m.created(request{}, draft, proto.SessionInfo{LogicalID: "new", Session: "h2", Cwd: "/a"})
			checkFirst("subscribing")
			submit := m.submitStep(draft, input)
			checkFirst("submitting")
			draft.clearRequestFlags(submit.r, false)
			op := proto.OperationStatus{OperationID: input.op, LogicalID: "new", State: "send_attempting"}
			m.operationUpdate(draft, op)
			checkFirst("submit reply before working patch")

			// A refused first input leaves a draft, not a recent user send.
			op.State, op.NotDelivered = "failed", true
			m.operationUpdate(draft, op)
			if rows := m.sidebarSessions(); len(rows) < 2 || rows[0].tab == draft {
				t.Fatalf("project=%t: rejected input still promoted: %v", project, activeIDs(m))
			}
		}
	})

	t.Run("a retained echo does not keep an ended turn working", func(t *testing.T) {
		m, _ := wideFixture(t)
		m.recent = []proto.SessionSummary{{LogicalID: "prior", LastUserAt: 10}}
		draft := m.cur
		input := &echo{text: "hello", draft: "hello"}
		draft.sending, draft.echoes = true, []*echo{input}
		m.create(draft, input)
		draft.creating = false
		m.created(request{}, draft, proto.SessionInfo{LogicalID: "new", Session: "h2", Cwd: "/a"})
		draft.subscribing, draft.ready = false, true
		submit := m.submitStep(draft, input)
		draft.clearRequestFlags(submit.r, false)
		op := proto.OperationStatus{OperationID: input.op, LogicalID: "new", State: "accepted", Seq: 1}
		m.operationUpdate(draft, op)
		if got := draft.cardStatus(); got != "working" {
			t.Fatalf("accepted before working patch: %s", got)
		}
		if got := activeIDs(m); !slices.Equal(got, []string{"new", "prior"}) {
			t.Fatal("missing first send", got)
		}
		late := op
		op.Reason, op.Seq = "terminal_unknown", 2
		m.operationUpdate(draft, op)
		if got := draft.cardStatus(); got != "idle" {
			t.Fatalf("ended turn: %s", got)
		}
		m.operationUpdate(draft, late)
		if got := activeIDs(m); !slices.Equal(got, []string{"prior", "new"}) || draft.cardStatus() != "idle" {
			t.Fatal("a late acceptance promoted an ended turn", got)
		}
		m.recent = append(m.recent, proto.SessionSummary{LogicalID: "new", LastUserAt: 20})
		if got := activeIDs(m); !slices.Equal(got, []string{"new", "prior"}) {
			t.Fatal("confirmed send did not replace the fallback", got)
		}
	})

	t.Run("deleting another session during first working keeps new session ahead", func(t *testing.T) {
		for _, project := range []bool{false, true} {
			m, _ := wideFixture(t)
			m.projects = []proto.Project{{Cwd: "/a"}}
			m.opts.SidebarByProject = project
			m.opts.ExpandedProjects = []string{m.sidebarGroups()[0].Key}
			m.mergeRecent(nil, request{}, proto.SessionsListResult{
				Sessions: []proto.SessionSummary{
					{LogicalID: "del", Cwd: "/a", Title: "Delete me", LastUserAt: 30, Modified: 30},
					{LogicalID: "old", Cwd: "/a", Title: "Old", LastUserAt: 20, Modified: 20},
					{LogicalID: "import", Cwd: "/a", Title: "Import", Modified: 10},
				},
			})
			if !project {
				m.running = []proto.SessionInfo{
					{LogicalID: "old", Cwd: "/a", Session: "h-old", Status: proto.StatusWorking, LastUserAt: 20, WorkingStartedAt: 25},
				}
			}
			first := m.addTab("/a")
			first.logicalID, first.session, first.explicit, first.ready = "new", "h-new", true, true
			first.order = m.newOrder()
			first.snapshot.Meta = proto.SessionMeta{
				SessionInfo: proto.SessionInfo{
					LogicalID: "new", Session: "h-new", Cwd: "/a", Title: "New",
					Status: proto.StatusWorking, WorkingStartedAt: 40,
				},
				Working: view.Working{Active: true, Started: time.UnixMilli(40)},
			}
			m.activate(first)

			// Deleting "del" refreshes the page while "new" is still in its first unconfirmed working turn.
			m.mergeRecent(nil, request{}, proto.SessionsListResult{
				TitlesPending: true,
				Sessions: []proto.SessionSummary{
					{LogicalID: "old", Cwd: "/a", LastUserAt: 20, Modified: 20},
					{LogicalID: "new", Cwd: "/a", Modified: 40},
					{LogicalID: "import", Cwd: "/a", Modified: 10},
				},
			})
			want := []string{"new", "old", "import"}
			if got := activeIDs(m); !slices.Equal(got, want) {
				t.Fatalf("project=%t (pending titles): got %v, want %v", project, got, want)
			}

			m.mergeRecent(nil, request{}, proto.SessionsListResult{
				Sessions: []proto.SessionSummary{
					{LogicalID: "old", Cwd: "/a", Title: "Old", LastUserAt: 20, Modified: 20},
					{LogicalID: "new", Cwd: "/a", Title: "New", Modified: 40},
					{LogicalID: "import", Cwd: "/a", Title: "Import", Modified: 10},
				},
			})
			if got := activeIDs(m); !slices.Equal(got, want) {
				t.Fatalf("project=%t (settled refresh): got %v, want %v", project, got, want)
			}
		}
	})

	t.Run("older running sessions are not forced above newer confirmed sends", func(t *testing.T) {
		m, _ := wideFixture(t)
		m.projects = []proto.Project{{Cwd: "/a"}}
		m.opts.SidebarByProject = true
		m.opts.ExpandedProjects = []string{m.sidebarGroups()[0].Key}
		m.recent = []proto.SessionSummary{
			{LogicalID: "newer", Cwd: "/a", LastUserAt: 30, Modified: 30},
			{LogicalID: "old-confirmed", Cwd: "/a", LastUserAt: 10, Modified: 10},
			{LogicalID: "old-import-run", Cwd: "/a", Modified: 15},
			{LogicalID: "idle-import", Cwd: "/a", Modified: 50},
		}
		m.running = []proto.SessionInfo{
			{LogicalID: "old-confirmed", Cwd: "/a", Session: "h1", Status: proto.StatusWorking, LastUserAt: 10, WorkingStartedAt: 100},
			{LogicalID: "old-import-run", Cwd: "/a", Session: "h2", Status: proto.StatusWorking, WorkingStartedAt: 20},
		}
		want := []string{"newer", "old-import-run", "old-confirmed", "idle-import"}
		if got := activeIDs(m); !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})
}
