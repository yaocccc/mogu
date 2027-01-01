package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

func summarySpecs() []proto.PluginSummary {
	return []proto.PluginSummary{{ID: "example.notes", Title: "Session notes"}}
}

func summaryResult(rev uint64, body string) proto.SessionSummaryResult {
	return proto.SessionSummaryResult{Revision: rev, Cards: []view.PluginCard{{
		ID: "example.notes", Title: "Notes", Blocks: []view.DisplayBlock{
			{Kind: "field", Label: "Status", Text: "active"}, {Kind: "text", Text: body},
		},
	}}}
}

func summaryPluginRequest(t *testing.T, d *fakeDaemon, session string, epoch uint64) {
	t.Helper()
	q := nextParams[proto.SessionSummaryParams](t, d, proto.MethodSessionSummary)
	require.That(t, q.Session == session && q.BindingEpoch != nil && *q.BindingEpoch == epoch, q)
}

func taskRequest(t *testing.T, d *fakeDaemon, parent string) {
	t.Helper()
	q := nextParams[proto.SessionsListParams](t, d, proto.MethodSessionsList)
	require.That(t, q.DelegatedBy == parent && q.OmitArchived && q.Indexed && q.Limit == 200 && q.Cursor == "", q)
	noQueuedRequest(t, d)
}

func summaryRequest(t *testing.T, d *fakeDaemon, session string, epoch uint64) {
	t.Helper()
	summaryPluginRequest(t, d, session, epoch)
	taskRequest(t, d, session)
}

func toggleSummary(t *testing.T, m *Model) {
	t.Helper()
	x, y := cellOf(t, m, "")
	clickAt(t, m, x, y)
}

func TestSessionSummaryStaysOpen(t *testing.T) {
	m, d := modelFixture(t)
	m.info.PluginSummaries = summarySpecs()
	focusLive(t, m, d, "a")
	focusLive(t, m, d, "b")
	m.update(tea.WindowSizeMsg{Width: 300, Height: 36})
	d.on(proto.MethodSessionSummary, fixedReply(summaryResult(3, "second notes"), nil))
	noQueuedRequest(t, d)
	toggleSummary(t, m)
	summaryRequest(t, d, "b", 0)
	mustContain(t, m, "second notes")
	mustNotContain(t, m, " pin ", " unpin ")
	x, y := cellOf(t, m, "Notes")
	hover(m, x, y)
	mustNotContain(t, m, " pin ", " unpin ")
	clickAt(t, m, m.lay.mainX+2, m.lay.editorTop+1)
	mustContain(t, m, "second notes")
	press(t, m, key(tea.KeyEsc))
	viewRequest(t, d, proto.MethodSessionAbort, nil) // Esc still interrupts a busy session.
	mustContain(t, m, "second notes")
	noQueuedRequest(t, d)
	x, y = cellOf(t, m, "Notes")
	clickAt(t, m, x, y)
	mustNotContain(t, m, "second notes")
	press(t, m, key(tea.KeyUp, tea.ModCtrl))
	mustContain(t, m, "Title a")
	mustNotContain(t, m, "Notes")
	noQueuedRequest(t, d)
	d.on(proto.MethodSessionSummary, fixedReply(summaryResult(3, "first notes"), nil))
	toggleSummary(t, m)
	summaryRequest(t, d, "a", 0)
	mustContain(t, m, "first notes")
	clickAt(t, m, m.lay.mainX+2, m.lay.editorTop+1)
	mustContain(t, m, "first notes")
	toggleSummary(t, m)
	mustNotContain(t, m, "first notes")

	d.on(proto.MethodSessionSummary, fixedReply(summaryResult(3, "updated notes"), nil))
	press(t, m, key(tea.KeyDown, tea.ModCtrl))
	summaryRequest(t, d, "b", 0)
	mustContain(t, m, "Title b", "Notes")
	mustNotContain(t, m, "updated notes", "second notes")
	clickAt(t, m, m.lay.mainX+2, m.lay.editorTop+1)
	mustContain(t, m, "Notes")
	toggleSummary(t, m)
	mustNotContain(t, m, "Notes")
	toggleSummary(t, m)
	summaryRequest(t, d, "b", 0)
	mustContain(t, m, "Notes")
	mustNotContain(t, m, "updated notes")
	x, y = cellOf(t, m, "Notes")
	clickAt(t, m, x, y)
	mustContain(t, m, "updated notes")
	toggleSummary(t, m)
	press(t, m, key(tea.KeyUp, tea.ModCtrl), key(tea.KeyDown, tea.ModCtrl))
	mustContain(t, m, "Title b")
	mustNotContain(t, m, "Notes")
	noQueuedRequest(t, d)
	_, err := os.Stat(filepath.Join(os.Getenv(proto.EnvStateDir), "tui.json"))
	require.That(t, os.IsNotExist(err), "summary visibility and folds must not write preferences", err)
}

func TestSessionSummaryTrigger(t *testing.T) {
	m, d := modelFixture(t)
	m.info.PluginSummaries = append(summarySpecs(), proto.PluginSummary{ID: "example.more", Title: "More", EmptyText: "Extra detail"})
	focusLive(t, m, d, "live")
	d.on(proto.MethodSessionSummary, fixedReply(summaryResult(3, "old content"), nil))
	toggleSummary(t, m)
	summaryRequest(t, d, "live", 0)
	x, y := cellOf(t, m, "More")
	clickAt(t, m, x, y)
	mustContain(t, m, "old content", "More")
	mustNotContain(t, m, "Extra detail")

	toggleSummary(t, m)
	mustNotContain(t, m, "Notes", "More", "old content")
	press(t, m, key(tea.KeyHome))
	drain(t, m, event(m, proto.EventPluginsSummaryChanged, struct{}{}))
	drain(t, m, event(m, proto.EventSessionPatch, proto.Patch{Session: "live", Revision: 4}))
	mustNotContain(t, m, "Notes", "More", "old content")
	noQueuedRequest(t, d)
	d.on(proto.MethodSessionSummary, fixedReply(summaryResult(4, "new content"), nil))
	toggleSummary(t, m)
	summaryRequest(t, d, "live", 0)
	clickAt(t, m, m.lay.mainX+2, m.lay.editorTop+1)
	mustContain(t, m, "new content", "More")
	mustNotContain(t, m, "old content", "Extra detail")
	x, y = cellOf(t, m, "Notes")
	hover(m, x, y)
	mustNotContain(t, m, " pin ", " unpin ")

	patchMeta(t, m, "live", func(meta *proto.SessionMeta) { meta.LogicalID = "other" })
	mustNotContain(t, m, "Notes", "More", "new content")
	noQueuedRequest(t, d)
	d.on(proto.MethodSessionSummary, fixedReply(summaryResult(5, "other content"), nil))
	toggleSummary(t, m)
	summaryPluginRequest(t, d, "live", 0)
	taskRequest(t, d, "other")
	mustContain(t, m, "other content", "Extra detail")
	noQueuedRequest(t, d)
}

func TestSessionSummaryResubscribe(t *testing.T) {
	m, d := modelFixture(t)
	m.info.PluginSummaries = summarySpecs()
	m.info.PluginSummaries[0].EmptyText = "No records"
	focusLive(t, m, d, "live")
	d.on(proto.MethodSessionSummary, fixedReply(summaryResult(3, "original"), nil))
	toggleSummary(t, m)
	summaryRequest(t, d, "live", 0)

	// A revision gap invalidates the subscription before the next snapshot.
	resync := event(m, proto.EventSessionPatch, proto.Patch{Session: "live", Revision: 7})
	mustNotContain(t, m, "No records", "Session notes", "original")
	noQueuedRequest(t, d)
	d.on(proto.MethodSessionSummary, fixedReply(proto.SessionSummaryResult{Revision: 3}, nil))
	drain(t, m, resync)
	require.That(t, req(t, d).Method == proto.MethodSessionSubscribe)
	summaryRequest(t, d, "live", 0)
	mustContain(t, m, "Session notes", "No records")
	noQueuedRequest(t, d)
}

func TestSessionSummaryReopen(t *testing.T) {
	m, d := modelFixture(t)
	m.info.PluginSummaries = summarySpecs()
	live := focusLive(t, m, d, "a")
	d.on(proto.MethodSessionSummary, fixedReply(summaryResult(3, "original"), nil))
	toggleSummary(t, m)
	summaryRequest(t, d, "a", 0)
	x, y := cellOf(t, m, "Notes")
	clickAt(t, m, x, y)
	drain(t, m, m.closeTab(live))
	viewRequest(t, d, proto.MethodSessionUnsubscribe, nil)

	// The same logical ID on a second daemon has independent choices.
	key := m.daemonKey()
	other, url := newFakeDaemon(t)
	d.on(proto.MethodSessionsLive, liveRows())
	other.on(proto.MethodSessionsLive, liveRows())
	var targets []DaemonTarget
	switchConnect(m, map[string]proto.DaemonInfo{url: {PID: 9, DefaultCwd: "/project", PluginSummaries: summarySpecs()}}, nil, &targets)
	require.NoError(t, config.AddVerifiedDaemon(url, "Other", switchCredential, true))
	switchTo := func(key string, daemon *fakeDaemon) {
		t.Helper()
		drain(t, m, chooseKey(t, m, key))
		require.That(t, m.daemonKey() == key)
		dismissToast(t, m)
		for _, f := range queued(daemon) {
			require.That(t, f.Method != proto.MethodSessionSummary, f.Method)
		}
	}
	switchTo(config.DaemonAliasKey(url, false), other)
	focusLive(t, m, other, "a")
	mustNotContain(t, m, "Notes")
	other.on(proto.MethodSessionSummary, fixedReply(summaryResult(3, "other daemon"), nil))
	toggleSummary(t, m)
	summaryRequest(t, other, "a", 0)
	mustContain(t, m, "other daemon")

	switchTo(key, d)
	drain(t, m, event(m, proto.EventPluginsChanged, proto.PluginsChanged{Summaries: summarySpecs()}))
	noQueuedRequest(t, d)
	d.on(proto.MethodSessionOpen, fixedReply(proto.SessionOpened{Session: proto.SessionInfo{Session: "new", LogicalID: "a", Cwd: "/project", Phase: proto.PhaseLive}}, nil))
	d.on(proto.MethodSessionSummary, fixedReply(summaryResult(3, "replacement"), nil))
	drain(t, m, m.openRecent(recentTarget{logicalID: "a", cwd: "/project"}))
	require.That(t, req(t, d).Method == proto.MethodSessionOpen)
	require.That(t, req(t, d).Method == proto.MethodSessionSubscribe)
	require.That(t, req(t, d).Method == proto.MethodSessionModels)
	summaryPluginRequest(t, d, "new", 0)
	taskRequest(t, d, "a")
	mustContain(t, m, "Title new", "Notes")
	mustNotContain(t, m, "replacement", "original")
	noQueuedRequest(t, d)
}

func TestSessionSummaryDraft(t *testing.T) {
	m, d := modelFixture(t)
	summaries := []proto.PluginSummary{
		{ID: "example.red", Title: "Red", EmptyText: "**nothing**"},
		{ID: "example.blue", Title: "Blue", EmptyText: "No entries", CountRows: true},
		{ID: "example.hidden", Title: "Hidden"},
	}
	m.info.PluginSummaries = summaries
	toggleSummary(t, m)
	mustContain(t, m, "Red", "**nothing**", "Blue 0", "No entries")
	mustNotContain(t, m, "Hidden", "当前会话暂无摘要")
	require.That(t, m.lay.summary.active && m.top() == nil && m.toast.text == "")
	x, y := cellOf(t, m, "Red")
	clickAt(t, m, x, y)
	mustNotContain(t, m, "**nothing**")
	summaries[1].EmptyText = "Still empty"
	drain(t, m, event(m, proto.EventPluginsChanged, proto.PluginsChanged{Summaries: summaries}))
	drain(t, m, event(m, proto.EventPluginsSummaryChanged, struct{}{}))
	mustContain(t, m, "Still empty", "Red", "›")
	mustNotContain(t, m, "**nothing**")
	clickAt(t, m, m.lay.mainX+2, m.lay.editorTop+1)
	mustContain(t, m, "Blue 0")
	toggleSummary(t, m)
	mustNotContain(t, m, "Blue 0")
	typeText(t, m, "/summary")
	press(t, m, key(tea.KeyEnter))
	mustContain(t, m, "Blue 0", "Still empty", "Red")
	mustNotContain(t, m, "**nothing**")
	require.That(t, m.sid() == "" && m.toast.text == "" && m.top() == nil)
	noQueuedRequest(t, d)
}

func TestSessionSummaryFirstSend(t *testing.T) {
	m, d := modelFixture(t)
	seedDraft(m)
	m.cur.draftThinking = "medium"
	m.info.PluginSummaries = summarySpecs()
	m.info.PluginSummaries[0].EmptyText = "No records"
	typeText(t, m, "/summary")
	press(t, m, key(tea.KeyEnter))
	mustContain(t, m, "No records")
	x, y := cellOf(t, m, "Session notes")
	clickAt(t, m, x, y)
	mustNotContain(t, m, "No records")
	noQueuedRequest(t, d)

	snap := snapshot("n")
	snap.Meta.LogicalID, snap.Meta.BindingEpoch = "n", 7
	d.on(proto.MethodSessionSubscribe, fixedReply(snap, nil))
	d.on(proto.MethodSessionSummary, fixedReply(summaryResult(3, "first record"), nil))
	typeText(t, m, "hello")
	create := m.update(key(tea.KeyEnter))
	require.That(t, create != nil && create() == nil)
	viewRequest(t, d, proto.MethodSessionNew, nil)
	subscribe := nextToolReply(t, m)
	drain(t, m, event(m, proto.EventPluginsSummaryChanged, struct{}{}))
	mustContain(t, m, "Session notes")
	mustNotContain(t, m, "No records")
	noQueuedRequest(t, d)
	drain(t, m, subscribe)
	nextOf(t, d, proto.MethodSessionSubscribe)
	first := nextOf(t, d, proto.MethodSessionSubmit, proto.MethodSessionSummary)
	second := nextOf(t, d, proto.MethodSessionSubmit, proto.MethodSessionSummary)
	require.That(t, first.Method != second.Method)
	if second.Method == proto.MethodSessionSummary {
		first = second
	}
	q, err := decode[proto.SessionSummaryParams](first.Params)
	require.NoError(t, err)
	require.That(t, q.Session == "n" && q.BindingEpoch != nil && *q.BindingEpoch == 7, q)
	taskRequest(t, d, "n")
	mustContain(t, m, "Notes")
	mustNotContain(t, m, "first record")
	x, y = cellOf(t, m, "Notes")
	clickAt(t, m, x, y)
	mustContain(t, m, "first record")
	mustNotContain(t, m, "No records")
	noQueuedRequest(t, d)
}

func TestSessionSummaryDraftSwitch(t *testing.T) {
	m, d := modelFixture(t)
	m.info.PluginSummaries = summarySpecs()
	m.info.PluginSummaries[0].EmptyText = "No records"
	focusLive(t, m, d, "live")
	d.on(proto.MethodSessionSummary, fixedReply(summaryResult(3, "previous record"), nil))
	toggleSummary(t, m)
	summaryRequest(t, d, "live", 0)
	mustContain(t, m, "previous record")
	press(t, m, key('n', tea.ModCtrl))
	mustNotContain(t, m, "previous record", "No records")
	toggleSummary(t, m)
	mustContain(t, m, "No records")
	mustNotContain(t, m, "previous record")
	// A reconnect can replace the registry without a plugins.changed event.
	info := m.info
	info.PluginSummaries = summarySpecs()
	info.PluginSummaries[0].EmptyText = "New placeholder"
	m.setInfo(info)
	press(t, m, key(tea.KeyHome))
	mustContain(t, m, "New placeholder")
	mustNotContain(t, m, "No records")
	noQueuedRequest(t, d)
	d.on(proto.MethodSessionSummary, fixedReply(summaryResult(3, "next record"), nil))
	press(t, m, key(tea.KeyUp, tea.ModCtrl))
	summaryRequest(t, d, "live", 0)
	mustContain(t, m, "next record")
	mustNotContain(t, m, "New placeholder", "previous record")
	noQueuedRequest(t, d)
}

func TestSessionSummaryDraftReuse(t *testing.T) {
	m, d := modelFixture(t)
	m.info.PluginSummaries = summarySpecs()
	m.info.PluginSummaries[0].EmptyText = "No records"
	toggleSummary(t, m)
	x, y := cellOf(t, m, "Session notes")
	clickAt(t, m, x, y)
	mustNotContain(t, m, "No records")
	noQueuedRequest(t, d)

	// Opening an existing session can reuse an empty draft tab. This isn't
	// the draft's first send and must not promote its choices.
	d.on(proto.MethodSessionSummary, fixedReply(summaryResult(3, "existing record"), nil))
	focusLive(t, m, d, "other")
	mustNotContain(t, m, "Notes", "existing record")
	toggleSummary(t, m)
	summaryRequest(t, d, "other", 0)
	mustContain(t, m, "existing record")
	clickAt(t, m, m.lay.mainX+2, m.lay.editorTop+1)
	mustContain(t, m, "existing record")
	toggleSummary(t, m)
	mustNotContain(t, m, "existing record")
	noQueuedRequest(t, d)
}

func TestSessionSummaryMixedCards(t *testing.T) {
	m, d := modelFixture(t)
	m.info.PluginSummaries = []proto.PluginSummary{
		{ID: "example.first", Title: "Default", EmptyText: "Missing", CountRows: true},
		{ID: "example.middle", Title: "Middle", EmptyText: "Quiet", CountRows: true},
		{ID: "example.last", Title: "Last", CountRows: true},
	}
	focusLive(t, m, d, "live")
	list := view.DisplayBlock{Kind: "list", Rows: []view.DisplayRow{{
		Marker: []view.PluginSpan{{Text: "✓"}}, Spans: []view.PluginSpan{{Text: "finished"}},
	}}}
	partial := list
	partial.Omitted = 5
	result := proto.SessionSummaryResult{Revision: 3, Cards: []view.PluginCard{
		{ID: "example.last", Title: "Tail", Blocks: []view.DisplayBlock{partial}},
		{ID: "example.retired", Title: "Retired", Text: "obsolete"},
		{ID: "example.first", Title: "Head", Blocks: []view.DisplayBlock{list}},
	}}
	d.on(proto.MethodSessionSummary, fixedReply(result, nil))
	toggleSummary(t, m)
	summaryRequest(t, d, "live", 0)
	mustContain(t, m, "Head 1", "finished", "Middle 0", "Quiet", "Tail 6")
	mustNotContain(t, m, "1/1", "Default", "Missing", "Retired", "obsolete")
	_, head := cellOf(t, m, "Head 1")
	x, middle := cellOf(t, m, "Middle 0")
	_, tail := cellOf(t, m, "Tail 6")
	require.That(t, head < middle && middle < tail)
	clickAt(t, m, x, middle)
	mustNotContain(t, m, "Quiet")
	refresh := func(cards []view.PluginCard) {
		d.on(proto.MethodSessionSummary, fixedReply(proto.SessionSummaryResult{Revision: 3, Cards: cards}, nil))
		drain(t, m, event(m, proto.EventPluginsSummaryChanged, struct{}{}))
		summaryPluginRequest(t, d, "live", 0)
		noQueuedRequest(t, d)
	}
	refresh([]view.PluginCard{{ID: "example.middle", Title: "Updated", Text: "now present"}})
	mustContain(t, m, "Default 0", "Missing", "Updated")
	mustNotContain(t, m, "now present", "Updated 0", "Tail")
	refresh(nil)
	mustContain(t, m, "Middle 0")
	mustNotContain(t, m, "Quiet")
	x, middle = cellOf(t, m, "Middle 0")
	clickAt(t, m, x, middle)
	mustContain(t, m, "Quiet")
	noQueuedRequest(t, d)
}

func TestSessionSummaryChildren(t *testing.T) {
	m, d := modelFixture(t)
	focusLive(t, m, d, "owner")
	child := proto.SessionSummary{LogicalID: "worker", DelegatedBy: "owner", Title: "Review", LastDispatch: "completed"}
	d.on(proto.MethodSessionsList, fixedReply(proto.SessionsListResult{Sessions: []proto.SessionSummary{child}, Total: 1}, nil))
	drain(t, m, m.openSummary())
	mustContain(t, m, "子任务 1", "Review", "已完成")
	taskRequest(t, d, "owner")
}

func TestSessionSummaryTaskNavigation(t *testing.T) {
	for _, mouse := range []bool{false, true} {
		m, d := modelFixture(t)
		m.update(tea.WindowSizeMsg{Width: 34, Height: 22})
		parent := focusLive(t, m, d, "parent")
		parent.snapshot.Items = []view.Item{{ID: "long", Role: "assistant", Text: strings.Repeat("paragraph\n\n", 50)}}
		parent.dirty = true
		parent.editor.SetValue("unsent")
		rowsFit(t, m)
		m.scroll(-10)
		before := parent.offset
		require.That(t, !parent.follow && before > 0)

		child := proto.SessionInfo{LogicalID: "c", Session: "worker", DelegatedBy: "parent", Title: "Review", Status: proto.StatusWaiting}
		m.running = []proto.SessionInfo{child}
		d.on(proto.MethodSessionOpen, fixedReply(proto.SessionOpened{Session: child}, nil))
		d.on(proto.MethodSessionSubscribe, fixedReply(proto.Snapshot{Meta: proto.SessionMeta{SessionInfo: child, Dialogs: []proto.Dialog{{ID: "q", Method: "confirm", Title: "Approve?"}}}}, nil))
		toggleSummary(t, m)
		taskRequest(t, d, "parent")
		mustContain(t, m, "子任务 1", "待处理", "Review")
		x, y := cellOf(t, m, "子任务")
		clickAt(t, m, x, y)
		mustNotContain(t, m, "Review")
		clickAt(t, m, x, y)
		x, y = cellOf(t, m, "Review")
		wantShape(t, m, x, y, pointerHand, "open child")
		if mouse {
			clickAt(t, m, x, y)
		} else {
			press(t, m, key(tea.KeyDown, tea.ModAlt))
			mustContain(t, m, "› 待处理")
			// A sibling can appear while the user is choosing which request to handle.
			other := proto.SessionInfo{LogicalID: "sibling", Session: "other", DelegatedBy: "parent", Title: "Build", Status: proto.StatusWorking}
			event(m, proto.EventSessionsLive, proto.SessionsLive{Sessions: []proto.SessionInfo{other, child}})
			mustContain(t, m, "进行中 Build", "› 待处理 Review")
			press(t, m, key(tea.KeyEnter, tea.ModAlt))
		}
		open := nextParams[proto.SessionOpenParams](t, d, proto.MethodSessionOpen)
		sub := nextParams[proto.SessionRef](t, d, proto.MethodSessionSubscribe)
		require.That(t, open.LogicalID == "c" && sub.Session == "worker" && m.cur.ask != nil)
		mustContain(t, m, "← 主会话", "Approve?")
		rowsFit(t, m)
		if mouse {
			x, y = cellOf(t, m, "← 主会话")
			clickAt(t, m, x, y)
		} else {
			press(t, m, key(tea.KeyUp, tea.ModAlt))
		}
		rowsFit(t, m)
		require.That(t, m.cur == parent && parent.editor.Value() == "unsent" && !parent.follow && parent.offset == before)
		mustContain(t, m, "待处理", "Review")
		reads := 0
		for _, f := range queued(d) {
			if f.Method == proto.MethodSessionsList {
				q, err := decode[proto.SessionsListParams](f.Params)
				require.That(t, err == nil && q.DelegatedBy == "parent" && q.OmitArchived, err, q)
				reads++
				continue
			}
			require.That(t, f.Method == proto.MethodSessionModels || f.Method == proto.MethodSessionCommands, f.Method)
		}
		require.That(t, reads == 1, reads)
	}
}

func TestSessionSummaryTaskFocusRemoved(t *testing.T) {
	m, d := modelFixture(t)
	m.update(tea.WindowSizeMsg{Width: 34, Height: 16})
	parent := focusLive(t, m, d, "parent")
	var tasks []proto.SessionInfo
	for _, id := range []string{"A", "B", "C", "D", "E", "F", "G", "H", "I"} {
		tasks = append(tasks, proto.SessionInfo{LogicalID: id, Session: id, DelegatedBy: "parent", Title: "Task " + id, Status: proto.StatusWorking})
	}
	m.running = tasks
	toggleSummary(t, m)
	taskRequest(t, d, "parent")
	mustContain(t, m, "子任务 9")
	for range 8 {
		press(t, m, key(tea.KeyDown, tea.ModAlt))
	}
	mustContain(t, m, "› 进行中 Task H")

	// With the header scrolled out of view, the first visible row is another task.
	event(m, proto.EventSessionsLive, proto.SessionsLive{Sessions: append(tasks[:7:7], tasks[8])})
	mustContain(t, m, "进行中 Task I")
	press(t, m, key(tea.KeyEnter, tea.ModAlt))
	require.Thatf(t, m.cur == parent, "opened %q after selected task disappeared", m.cur.logicalID)
	noQueuedRequest(t, d)

	// Another refresh must not reselect a task without user input.
	event(m, proto.EventSessionsLive, proto.SessionsLive{Sessions: tasks[:7]})
	mustNotContain(t, m, "› 进行中")
}

func TestSessionSummaryTasksReconnect(t *testing.T) {
	m, d := modelFixture(t)
	focusLive(t, m, d, "owner")
	d.on(proto.MethodSessionsLive, liveRows())
	dispatch := func(result string) {
		d.on(proto.MethodSessionsList, func(f proto.Frame) (any, *proto.Error) {
			q, _ := decode[proto.SessionsListParams](f.Params)
			if q.DelegatedBy != "owner" {
				return proto.SessionsListResult{}, nil
			}
			return proto.SessionsListResult{Sessions: []proto.SessionSummary{{LogicalID: "child", DelegatedBy: "owner", Title: "Task", LastDispatch: result}}}, nil
		})
	}
	dispatch("completed")
	toggleSummary(t, m)
	taskRequest(t, d, "owner")
	mustContain(t, m, "已完成 Task")
	event(m, proto.EventSessionsChanged, struct{}{})
	cmd := m.readSummaryTasks()
	require.That(t, cmd != nil && cmd() == nil)
	taskRequest(t, d, "owner")
	late := wireMsg{gen: m.generation}
	select {
	case late.Message = <-m.conn.Events():
	case <-time.After(2 * time.Second):
		t.Fatal("no task response")
	}
	m.retry = time.Millisecond
	retry := m.update(wireMsg{gen: m.generation, closed: true})
	dispatch("interrupted")
	msg := retry().(retryMsg)
	defer msg.c.Close()
	drain(t, m, m.update(msg))
	drain(t, m, m.update(late))
	dismissToast(t, m)
	mustContain(t, m, "已中断 Task")
	mustNotContain(t, m, "已完成 Task")
	reads := 0
	for _, f := range queued(d) {
		if f.Method == proto.MethodSessionsList {
			q, _ := decode[proto.SessionsListParams](f.Params)
			if q.DelegatedBy != "" {
				require.That(t, q.DelegatedBy == "owner" && q.OmitArchived, q)
				reads++
			}
		}
		if f.Method == proto.MethodSessionSubscribe {
			ref, _ := decode[proto.SessionRef](f.Params)
			require.That(t, ref.Session == "owner", ref)
		}
	}
	require.That(t, reads == 1, reads)
}

func TestSessionSummaryTaskOrder(t *testing.T) {
	m, d := wideFixture(t)
	focusLive(t, m, d, "p")
	first := proto.SessionSummary{LogicalID: "z", DelegatedBy: "p", DelegatedAt: 10, Title: "First"}
	last := proto.SessionSummary{LogicalID: "b", DelegatedBy: "p", DelegatedAt: 20, Title: "Last"}
	middle := proto.SessionInfo{LogicalID: "a", DelegatedBy: "p", DelegatedAt: 20, Title: "Middle", Session: "ha", Status: proto.StatusWorking}
	d.on(proto.MethodSessionsList, fixedReply(proto.SessionsListResult{Sessions: []proto.SessionSummary{last, first}}, nil))
	toggleSummary(t, m)
	taskRequest(t, d, "p")
	event(m, proto.EventSessionsLive, proto.SessionsLive{Sessions: []proto.SessionInfo{middle}})
	check := func() {
		t.Helper()
		_, a := cellOf(t, m, "First")
		_, b := cellOf(t, m, "Middle")
		_, c := cellOf(t, m, "Last")
		require.That(t, a < b && b < c, a, b, c)
	}
	mustContain(t, m, "进行中 Middle")
	check()

	first.LastUserAt = 30
	d.on(proto.MethodSessionsList, fixedReply(proto.SessionsListResult{Sessions: []proto.SessionSummary{
		first, last, {LogicalID: "a", DelegatedBy: "p", DelegatedAt: 20, Title: "Middle", LastDispatch: "completed"},
	}}, nil))
	event(m, proto.EventSessionsChanged, struct{}{})
	drain(t, m, m.readSummaryTasks())
	taskRequest(t, d, "p")
	event(m, proto.EventSessionsLive, proto.SessionsLive{})
	mustContain(t, m, "已完成 Middle")
	check()
}

func TestSessionSummaryTaskPages(t *testing.T) {
	m, d := wideFixture(t)
	focusLive(t, m, d, "p")
	m.recent = []proto.SessionSummary{{LogicalID: "p"}}
	rows := []proto.SessionSummary{
		{LogicalID: "private-id", DelegatedBy: "p", Title: "Inspect", Cwd: "/private/project", Source: "private-source", Status: proto.StatusIdle},
		{LogicalID: "b", DelegatedBy: "p", Title: "Test", LastDispatch: "failed"},
		{LogicalID: "c", DelegatedBy: "p", Title: "Report", LastDispatch: "interrupted"},
		{LogicalID: "d", DelegatedBy: "other", Title: "Unrelated"},
	}
	d.on(proto.MethodSessionsList, func(f proto.Frame) (any, *proto.Error) {
		p, _ := decode[proto.SessionsListParams](f.Params)
		if p.Cursor == "" {
			return proto.SessionsListResult{Sessions: rows[:1], Next: "next"}, nil
		}
		return proto.SessionsListResult{Sessions: rows[1:]}, nil
	})
	toggleSummary(t, m)
	for _, cursor := range []string{"", "next"} {
		p := nextParams[proto.SessionsListParams](t, d, proto.MethodSessionsList)
		require.That(t, p.DelegatedBy == "p" && p.OmitArchived && p.Indexed && p.Limit == 200 && p.Cursor == cursor, p)
	}
	mustContain(t, m, "子任务 3", "待定 Inspect", "失败 Test", "已中断 Report")
	mustNotContain(t, m, "private-id", "private-source", "/private/project", "Unrelated", "已完成")
	work := proto.SessionInfo{LogicalID: "b", Session: "run", DelegatedBy: "p", Status: proto.StatusWorking}
	event(m, proto.EventSessionsLive, proto.SessionsLive{Sessions: []proto.SessionInfo{work}})
	mustContain(t, m, "进行中 Test")
	mustNotContain(t, m, "失败 Test")
	work.Status = proto.StatusWaiting
	event(m, proto.EventSessionsLive, proto.SessionsLive{Sessions: []proto.SessionInfo{work}})
	mustContain(t, m, "待处理 Test")
	noQueuedRequest(t, d)
	d.on(proto.MethodSessionsList, fixedReply(proto.SessionsListResult{Sessions: []proto.SessionSummary{{LogicalID: "b", DelegatedBy: "p", Title: "Test", LastDispatch: "completed"}}}, nil))
	work.Status = proto.StatusIdle
	event(m, proto.EventSessionsLive, proto.SessionsLive{Sessions: []proto.SessionInfo{work}})
	for range 5 {
		event(m, proto.EventSessionsChanged, struct{}{})
	}
	drain(t, m, m.readSummaryTasks())
	taskRequest(t, d, "p")
	mustContain(t, m, "子任务 1", "已完成 Test")
	for _, failed := range []proto.SessionInfo{
		{LogicalID: "b", DelegatedBy: "p", Status: proto.StatusError},
		{LogicalID: "b", DelegatedBy: "p", Phase: proto.PhaseFailed},
	} {
		event(m, proto.EventSessionsLive, proto.SessionsLive{Sessions: []proto.SessionInfo{failed}})
		mustContain(t, m, "失败 Test")
		mustNotContain(t, m, "已完成 Test")
	}
	toggleSummary(t, m)
	event(m, proto.EventSessionsChanged, struct{}{})
	require.That(t, m.readSummaryTasks() == nil)
	noQueuedRequest(t, d)
}

func TestSessionSummaryTaskCursorChanged(t *testing.T) {
	for _, mode := range []string{"recovered", "changed twice"} {
		t.Run(mode, func(t *testing.T) {
			m, d := wideFixture(t)
			focusLive(t, m, d, "p")
			first := true
			d.on(proto.MethodSessionsList, func(f proto.Frame) (any, *proto.Error) {
				q, _ := decode[proto.SessionsListParams](f.Params)
				if q.Cursor != "" {
					return nil, &proto.Error{Code: proto.CodeUnavailable, Reason: "list_changed"}
				}
				if first || mode == "changed twice" {
					first = false
					return proto.SessionsListResult{Next: "more", Sessions: []proto.SessionSummary{{LogicalID: "old", DelegatedBy: "p", Title: "Stale"}}}, nil
				}
				return proto.SessionsListResult{Sessions: []proto.SessionSummary{{LogicalID: "new", DelegatedBy: "p", Title: "Fresh"}}}, nil
			})
			toggleSummary(t, m)
			want := []string{"", "more", ""}
			if mode == "changed twice" {
				want = append(want, "more")
				mustContain(t, m, "加载失败")
			} else {
				mustContain(t, m, "待定 Fresh")
				mustNotContain(t, m, "加载失败")
			}
			mustNotContain(t, m, "Stale")
			for _, cursor := range want {
				q := nextParams[proto.SessionsListParams](t, d, proto.MethodSessionsList)
				require.That(t, q.DelegatedBy == "p" && q.OmitArchived && q.Cursor == cursor, q)
			}
			noQueuedRequest(t, d)
		})
	}
}

func TestSessionSummaryArchivedLiveChildren(t *testing.T) {
	m, d := wideFixture(t)
	focusLive(t, m, d, "p")
	m.recent = []proto.SessionSummary{{LogicalID: "p"}}
	d.on(proto.MethodSessionsList, fixedReply(proto.SessionsListResult{Sessions: []proto.SessionSummary{
		{LogicalID: "done", DelegatedBy: "p", Title: "Visible done", LastDispatch: "completed"},
		{LogicalID: "pending", DelegatedBy: "p", Title: "Pending archived"},
	}}, nil))
	toggleSummary(t, m)
	taskRequest(t, d, "p")
	event(m, proto.EventSessionsLive, proto.SessionsLive{Sessions: []proto.SessionInfo{
		{LogicalID: "pending", Session: "hp", DelegatedBy: "p", Title: "Pending archived", Hidden: true, Phase: proto.PhaseLive, Status: proto.StatusIdle},
		{LogicalID: "arch-idle", Session: "hi", DelegatedBy: "p", Title: "Idle archived", Hidden: true, Phase: proto.PhaseLive, Status: proto.StatusIdle},
		{LogicalID: "arch-err", Session: "he", DelegatedBy: "p", Title: "Failed archived", Hidden: true, Phase: proto.PhaseFailed, Status: proto.StatusError},
		{LogicalID: "arch-start", Session: "hs", DelegatedBy: "p", Title: "Starting archived", Hidden: true, Phase: proto.PhaseStarting, Status: proto.StatusIdle},
		{LogicalID: "arch-work", Session: "hw", DelegatedBy: "p", Title: "Working archived", Hidden: true, Phase: proto.PhaseLive, Status: proto.StatusWorking},
		{LogicalID: "arch-wait", Session: "hq", DelegatedBy: "p", Title: "Waiting archived", Hidden: true, Phase: proto.PhaseLive, Status: proto.StatusWaiting},
		{LogicalID: "live-idle", Session: "hu", DelegatedBy: "p", Title: "Unarchived idle", Hidden: false, Phase: proto.PhaseLive, Status: proto.StatusIdle},
	}})
	mustContain(t, m, "子任务 6", "已完成 Visible done", "待定 Pending archived", "进行中 Starting archived", "进行中 Working archived", "待处理 Waiting archived", "待定 Unarchived idle")
	mustNotContain(t, m, "Idle archived", "Failed archived")
	var parentRow *sideItem
	for i := range m.sideChoices().items {
		item := m.sideChoices().items[i]
		if item.entry.sum.LogicalID == "p" {
			parentRow = &item
			break
		}
	}
	require.That(t, parentRow != nil && parentRow.activity.WaitingChild == "arch-wait" && parentRow.activity.Status == "input", parentRow)

	d.on(proto.MethodSessionsList, fixedReply(proto.SessionsListResult{}, nil))
	event(m, proto.EventSessionsLive, proto.SessionsLive{Sessions: []proto.SessionInfo{
		{LogicalID: "arch-idle", Session: "hi", DelegatedBy: "p", Title: "Idle archived", Hidden: true, Phase: proto.PhaseLive, Status: proto.StatusIdle},
		{LogicalID: "arch-start", Session: "hs", DelegatedBy: "p", Title: "Starting archived", Hidden: true, Phase: proto.PhaseLive, Status: proto.StatusIdle},
		{LogicalID: "arch-work", Session: "hw", DelegatedBy: "p", Title: "Working archived", Hidden: true, Phase: proto.PhaseLive, Status: proto.StatusIdle},
		{LogicalID: "arch-wait", Session: "hq", DelegatedBy: "p", Title: "Waiting archived", Hidden: true, Phase: proto.PhaseLive, Status: proto.StatusIdle},
	}})
	event(m, proto.EventSessionsChanged, struct{}{})
	drain(t, m, m.readSummaryTasks())
	taskRequest(t, d, "p")
	mustContain(t, m, "当前会话暂无摘要")
	mustNotContain(t, m, "子任务", "Idle archived", "Starting archived", "Working archived", "Waiting archived")
	noQueuedRequest(t, d)
}

func TestSessionSummaryAvailability(t *testing.T) {
	m, d := modelFixture(t)
	open := func() {
		typeText(t, m, "/summary")
		press(t, m, key(tea.KeyEnter))
	}
	open()
	mustContain(t, m, "当前会话暂无摘要")
	toggleSummary(t, m)
	noQueuedRequest(t, d)
	drain(t, m, event(m, proto.EventPluginsChanged, proto.PluginsChanged{Summaries: summarySpecs()}))
	open()
	mustContain(t, m, "当前会话暂无摘要")
	mustNotContain(t, m, "请先发送一条消息")
	noQueuedRequest(t, d)
	focusLive(t, m, d, "live")
	drain(t, m, event(m, proto.EventPluginsSummaryChanged, struct{}{}))
	noQueuedRequest(t, d)
	d.on(proto.MethodSessionSummary, fixedReply(proto.SessionSummaryResult{Revision: 3}, nil))
	open()
	summaryRequest(t, d, "live", 0)
	mustContain(t, m, "当前会话暂无摘要")
	mustNotContain(t, m, "会话摘要")
	toggleSummary(t, m)
	mustNotContain(t, m, "当前会话暂无摘要")
	drain(t, m, event(m, proto.EventPluginsChanged, proto.PluginsChanged{Summaries: []proto.PluginSummary{}}))
	open()
	mustContain(t, m, "当前会话暂无摘要")
	mustNotContain(t, m, "子任务")
	taskRequest(t, d, "live")
}

func TestSessionSummaryRoutes(t *testing.T) {
	m, d := modelFixture(t)
	m.setInfo(proto.DaemonInfo{PluginCommands: []string{"code.summary"}})
	check := func(active bool) {
		t.Helper()
		items := m.cur.comp.items
		require.That(t, strings.Contains(m.helpText(), "/summary") == active)
		require.That(t, len(items) > 0 && items[0].label == "/summary" && strings.Contains(items[0].detail, "查看当前会话摘要") == active, items)
		if active {
			require.That(t, len(items) == 2 && items[1].label == "/code.summary", items)
		}
	}
	change := func(w []proto.PluginSummary) {
		drain(t, m, event(m, proto.EventPluginsChanged, proto.PluginsChanged{Summaries: w}))
	}
	runPlugin := func() {
		t.Helper()
		press(t, m, key(tea.KeyEnter))
		var p proto.PluginRunParams
		viewRequest(t, d, proto.MethodPluginsRun, &p)
		require.That(t, p.Name == "code.summary", p)
	}
	typeText(t, m, "/summary")
	check(false)
	runPlugin()
	typeText(t, m, "/summary")
	change(summarySpecs())
	check(true)
	press(t, m, key(tea.KeyEnter))
	mustContain(t, m, "当前会话暂无摘要")
	noQueuedRequest(t, d)
	typeText(t, m, "/code.summary")
	runPlugin()
	typeText(t, m, "/summary")
	change([]proto.PluginSummary{})
	check(false)
	runPlugin()
	typeText(t, m, "/summary")
	drain(t, m, event(m, proto.EventPluginCommandsChanged, proto.PluginCommands{}))
	press(t, m, key(tea.KeyEnter))
	mustContain(t, m, "当前会话暂无摘要")
	noQueuedRequest(t, d)
}

func TestSessionSummaryNative(t *testing.T) {
	m, d := modelFixture(t)
	d.on(proto.MethodSessionCommands, fixedReply(proto.CommandsResult{Commands: []proto.Command{{Name: "summary", Description: "native"}}}, nil))
	focusCommands(t, m, d, "live")
	typeText(t, m, "/summary")
	drain(t, m, event(m, proto.EventPluginsChanged, proto.PluginsChanged{Summaries: summarySpecs()}))
	d.on(proto.MethodSessionSummary, fixedReply(summaryResult(3, "registered"), nil))
	press(t, m, key(tea.KeyEnter))
	summaryRequest(t, d, "live", 0)
	mustContain(t, m, "registered")
	toggleSummary(t, m)
	typeText(t, m, "/summary")
	drain(t, m, event(m, proto.EventPluginsChanged, proto.PluginsChanged{Summaries: []proto.PluginSummary{}}))
	items := m.cur.comp.items
	require.That(t, len(items) == 1 && items[0].detail == "native", items)
	press(t, m, key(tea.KeyEnter))
	var p proto.SubmitParams
	viewRequest(t, d, proto.MethodSessionSubmit, &p)
	require.That(t, p.Text == "/summary" && p.Session == "live", p)
}

func TestSessionSummaryUnregistered(t *testing.T) {
	m, d := modelFixture(t)
	m.setInfo(proto.DaemonInfo{PluginSummaries: []proto.PluginSummary{{ID: "bad", Title: "Invalid"}}, PluginCommands: []string{"code.summaryExtra"}})
	focusLive(t, m, d, "live")
	typeText(t, m, "/summary")
	require.That(t, strings.Contains(m.helpText(), "/summary"))
	require.That(t, len(m.cur.comp.items) > 0 && m.cur.comp.items[0].label == "/summary")
	press(t, m, key(tea.KeyEnter))
	mustContain(t, m, "当前会话暂无摘要")
	taskRequest(t, d, "live")
}

func TestSessionSummaryLifecycle(t *testing.T) {
	for _, reason := range []string{"switch", "epoch", "logical", "disconnect", "resubscribe", "unload", "reopen"} {
		t.Run(reason, func(t *testing.T) {
			m, d := modelFixture(t)
			m.info.PluginSummaries = summarySpecs()
			tb := focusLive(t, m, d, "live")
			d.on(proto.MethodSessionSummary, fixedReply(summaryResult(3, "obsolete"), nil))
			typeText(t, m, "/summary")
			cmd := m.update(key(tea.KeyEnter))
			require.That(t, cmd != nil && cmd() == nil)
			summaryPluginRequest(t, d, "live", 0)
			noQueuedRequest(t, d)
			late := wireMsg{gen: m.generation}
			select {
			case late.Message = <-m.conn.Events():
			case <-time.After(2 * time.Second):
				t.Fatal("missing summary reply")
			}
			switch reason {
			case "switch":
				press(t, m, key('n', tea.ModCtrl))
				mustNotContain(t, m, "obsolete", "加载中")
				d.on(proto.MethodSessionSummary, fixedReply(summaryResult(3, "fresh"), nil))
				press(t, m, key(tea.KeyUp, tea.ModCtrl))
				require.That(t, m.cur == tb)
				summaryRequest(t, d, "live", 0)
			case "epoch":
				d.on(proto.MethodSessionSummary, fixedReply(summaryResult(4, "fresh"), nil))
				patchMeta(t, m, "live", func(meta *proto.SessionMeta) { meta.BindingEpoch = 9 })
				require.That(t, nextParams[proto.SessionRef](t, d, proto.MethodSessionModels).Session == "live")
				summaryRequest(t, d, "live", 9)
			case "logical":
				patchMeta(t, m, "live", func(meta *proto.SessionMeta) { meta.LogicalID = "other" })
				require.That(t, m.summary == nil)
			case "disconnect":
				m.dropConnection()
			case "resubscribe":
				resync := event(m, proto.EventSessionPatch, proto.Patch{Session: "live", Revision: 7})
				typeText(t, m, "/summary")
				press(t, m, key(tea.KeyEnter))
				mustContain(t, m, "当前会话暂无摘要")
				noQueuedRequest(t, d)
				d.on(proto.MethodSessionSummary, fixedReply(summaryResult(3, "fresh"), nil))
				drain(t, m, resync)
				require.That(t, req(t, d).Method == proto.MethodSessionSubscribe)
				summaryRequest(t, d, "live", 0)
			case "unload":
				drain(t, m, event(m, proto.EventPluginsChanged, proto.PluginsChanged{Summaries: []proto.PluginSummary{}}))
				taskRequest(t, d, "live")
			case "reopen":
				toggleSummary(t, m)
				d.on(proto.MethodSessionSummary, fixedReply(summaryResult(3, "fresh"), nil))
				typeText(t, m, "/summary")
				press(t, m, key(tea.KeyEnter))
				summaryRequest(t, d, "live", 0)
			}
			drain(t, m, m.update(late))
			mustNotContain(t, m, "obsolete", "加载中")
			if reason == "reopen" || reason == "resubscribe" || reason == "switch" || reason == "epoch" {
				mustContain(t, m, "fresh")
			} else if reason == "unload" {
				mustContain(t, m, "当前会话暂无摘要")
			} else {
				require.That(t, m.summary == nil)
			}
			noQueuedRequest(t, d)
		})
	}
}

func TestSessionSummaryReload(t *testing.T) {
	m, d := modelFixture(t)
	m.info.PluginSummaries = summarySpecs()
	m.info.PluginSummaries[0].EmptyText = "No records"
	focusCommands(t, m, d, "live")
	m.setLanguage("en")
	patchMeta(t, m, "live", func(meta *proto.SessionMeta) { meta.BindingEpoch = 9 })
	expectPanelModels(t, d, "live")
	d.on(proto.MethodSessionSummary, fixedReply(summaryResult(4, "original"), nil))
	typeText(t, m, "/summary")
	viewRequest(t, d, proto.MethodSessionCommands, nil)
	press(t, m, key(tea.KeyEnter))
	summaryRequest(t, d, "live", 9)
	mustContain(t, m, "Notes", "original")
	mustNotContain(t, m, "Session summary")

	// Reload may publish {} when the renderer changed but its ID didn't.
	reload := event(m, proto.EventPluginsChanged, proto.PluginsChanged{})
	mustNotContain(t, m, "original", "No records")
	mustContain(t, m, "Loading")
	d.on(proto.MethodSessionSummary, fixedReply(nil, &proto.Error{Code: proto.CodeUnavailable, Message: "failure"}))
	drain(t, m, reload)
	summaryPluginRequest(t, d, "live", 9)
	noQueuedRequest(t, d)
	mustContain(t, m, "Summary unavailable", "/summary")
	mustNotContain(t, m, "No records")
	d.on(proto.MethodSessionSummary, fixedReply(summaryResult(4, "recovered"), nil))
	drain(t, m, event(m, proto.EventPluginsSummaryChanged, struct{}{}))
	summaryPluginRequest(t, d, "live", 9)
	noQueuedRequest(t, d)
	mustContain(t, m, "recovered")
	toggleSummary(t, m)

	d.on(proto.MethodSessionSummary, fixedReply(summaryResult(4, "retired"), nil))
	typeText(t, m, "/summary")
	cmd := m.update(key(tea.KeyEnter))
	require.That(t, cmd != nil && cmd() == nil)
	summaryPluginRequest(t, d, "live", 9)
	noQueuedRequest(t, d)
	registered := append(summarySpecs(), proto.PluginSummary{ID: "example.more", Title: "More"})
	for _, summaries := range [][]proto.PluginSummary{nil, registered} {
		require.That(t, event(m, proto.EventPluginsChanged, proto.PluginsChanged{Summaries: summaries}) == nil)
	}
	refresh := nextToolReply(t, m)
	mustNotContain(t, m, "retired")
	mustContain(t, m, "Loading")
	result := summaryResult(4, "replacement\x1b]52;c;ZXZpbA==\a")
	result.Cards = append(result.Cards, view.PluginCard{ID: "example.more", Title: "More", Blocks: []view.DisplayBlock{
		{Kind: "table", Table: [][]string{{"Key", "Value"}, {"Units", "23"}}},
	}})
	result.Cards = append(result.Cards, view.PluginCard{ID: "example.unknown", Title: "Unregistered", Text: "hidden"})
	d.on(proto.MethodSessionSummary, fixedReply(result, nil))
	drain(t, m, refresh)
	summaryRequest(t, d, "live", 9)
	mustContain(t, m, "replacement", "More", "Units", "23")
	mustNotContain(t, m, "Unregistered", "hidden")
	require.That(t, !strings.Contains(m.View().Content, "ZXZpbA=="))
}

func TestSessionSummaryInput(t *testing.T) {
	m, d := wideFixture(t)
	m.info.PluginSummaries = summarySpecs()
	tb := focusAstra(t, m, d)
	d.on(proto.MethodSessionSummary, fixedReply(summaryResult(10, "正文"), nil))
	typeText(t, m, "draft")
	x, y := cellOf(t, m, "")
	clickAt(t, m, x, y)
	summaryRequest(t, d, "a", 0)
	mustContain(t, m, "正文")
	c := m.View().Cursor
	require.That(t, c != nil && c.Y > m.lay.editorTop)
	press(t, m, key(tea.KeyHome))
	typeText(t, m, "my ")
	drain(t, m, event(m, proto.EventPluginsSummaryChanged, struct{}{}))
	summaryPluginRequest(t, d, "a", 0)
	noQueuedRequest(t, d)
	press(t, m, key(tea.KeyEnd), key('!'))
	require.That(t, tb.editor.Value() == "my draft!" && m.View().Cursor != nil, tb.editor.Value())

	x, y = cellOf(t, m, "Title a")
	clickAt(t, m, x, y)
	mustContain(t, m, "重命名")
	press(t, m, key(tea.KeyEsc))
	mustContain(t, m, "正文")
	noQueuedRequest(t, d)
	d.on(proto.MethodSessionSubmit, replyToSubmit("accepted", "", false))
	press(t, m, key(tea.KeyEnter))
	var p proto.SubmitParams
	expect(t, d, proto.MethodSessionSubmit, &p)
	require.That(t, p.Text == "my draft!" && p.Session == "a", p)
	require.That(t, tb.editor.Value() == "" && m.toast.text == "", tb.editor.Value(), m.toast.text)
	mustContain(t, m, "正文")
	typeText(t, m, "/sum")
	require.That(t, tb.comp.visible())
	press(t, m, key(tea.KeyEsc))
	require.That(t, !tb.comp.visible())
	mustContain(t, m, "正文")
	withDialogs(t, m, "a", proto.Dialog{ID: "q", Method: "confirm", Title: "Proceed?"})
	mustContain(t, m, "Proceed?")
	// A nonempty draft keeps focus until the user switches to the question.
	press(t, m, key(tea.KeyF6), key(tea.KeyEsc))
	var r proto.DialogResponse
	expect(t, d, proto.MethodSessionDialog, &r)
	require.That(t, r.Cancelled)
	mustContain(t, m, "正文")
	press(t, m, key(tea.KeyEsc))
	viewRequest(t, d, proto.MethodSessionAbort, nil)
	mustContain(t, m, "正文")
	require.That(t, tb.editor.Value() == "/sum", tb.editor.Value())
}

func TestSessionSummaryPaging(t *testing.T) {
	m, d := modelFixture(t)
	m.info.PluginSummaries = summarySpecs()
	tb := focusLive(t, m, d, "live")
	tb.snapshot.Items = []view.Item{{ID: "a", Role: "assistant", Text: strings.Repeat("line\n\n", 50) + "last"}}
	tb.dirty, tb.follow = true, true
	body := strings.Repeat("first\n", 15) + "middle step\n" + strings.Repeat("later\n", 15) + "tail"
	d.on(proto.MethodSessionSummary, fixedReply(summaryResult(3, body), nil))
	typeText(t, m, "/summary")
	press(t, m, key(tea.KeyEnter))
	summaryRequest(t, d, "live", 0)
	typeText(t, m, "draft")
	mustContain(t, m, "Notes", "first", "last")
	mustNotContain(t, m, "middle step", "tail")
	before := tb.offset
	up, down := key(tea.KeyPgUp, tea.ModAlt), key(tea.KeyPgDown, tea.ModAlt)
	press(t, m, down)
	mustContain(t, m, "middle step")
	mustNotContain(t, m, "Notes", "tail")
	press(t, m, down)
	mustContain(t, m, "tail")
	press(t, m, up)
	mustContain(t, m, "middle step")
	require.That(t, tb.offset == before && tb.follow && tb.editor.Value() == "draft")
	press(t, m, key(tea.KeyPgUp))
	mustContain(t, m, "middle step")
	require.That(t, tb.offset < before && !tb.follow)
	press(t, m, key(tea.KeyPgDown), key('!'))
	mustContain(t, m, "middle step", "last")
	require.That(t, tb.offset == before && tb.editor.Value() == "draft!")
}

func TestSessionSummaryChecklist(t *testing.T) {
	m, d := modelFixture(t)
	m.info.PluginSummaries = append(summarySpecs(), proto.PluginSummary{ID: "example.more", Title: "More"})
	tb := focusLive(t, m, d, "live")
	tb.snapshot.Meta.Busy = true
	m.opts.Theme.Dim = "#667788"
	list := view.DisplayBlock{Kind: "list"}
	for i, marker := range []string{"✓", "✓", "[loading]", "☐", "☐"} {
		list.Rows = append(list.Rows, view.DisplayRow{
			Marker: []view.PluginSpan{{Text: marker}},
			Spans:  []view.PluginSpan{{Text: "STEP" + itoa(i+1)}},
		})
	}
	result := proto.SessionSummaryResult{Revision: 3, Cards: []view.PluginCard{
		{ID: "example.notes", Title: "PLAN", Blocks: []view.DisplayBlock{list}},
		{ID: "example.more", Title: "Other", Blocks: []view.DisplayBlock{{Kind: "text", Text: "detail"}}},
	}}
	d.on(proto.MethodSessionSummary, fixedReply(result, nil))
	drain(t, m, m.openSummary())
	summaryRequest(t, d, "live", 0)
	m.frame = 1
	rows := rowsOf(m)
	for i, want := range []string{
		"╭" + strings.Repeat("─", 34) + "╮",
		"│ PLAN 2/5" + strings.Repeat(" ", 23) + "⌄ │",
		"│ ✓ STEP1", "│ ✓ STEP2", "│  STEP3", "│ ☐ STEP4", "│ ☐ STEP5",
		"│ " + strings.Repeat("─", 32) + " │",
		"│ Other" + strings.Repeat(" ", 26) + "⌄ │", "│ detail",
		"╰" + strings.Repeat("─", 34) + "╯",
	} {
		require.That(t, strings.Contains(rows[i+1], want), rows[i+1], want)
	}
	raw := m.View().Content
	for _, edge := range []string{"╭" + strings.Repeat("─", 34) + "╮", "│", "╰" + strings.Repeat("─", 34) + "╯"} {
		require.That(t, strings.Contains(raw, paint(edge, "#667788")), edge)
	}
	cache := &m.summary.popup.panel.blocks[0]
	m.frame++
	mustContain(t, m, " STEP3")
	tb.snapshot.Meta.Busy = false
	mustContain(t, m, " STEP3")
	require.That(t, &m.summary.popup.panel.blocks[0] == cache)
	x, y := cellOf(t, m, "STEP1")
	wantShape(t, m, x, y, pointerText, "read-only task")
	clickAt(t, m, x, y)
	noQueuedRequest(t, d)
	x, y = cellOf(t, m, "Other")
	clickAt(t, m, x+31, y)
	mustNotContain(t, m, "detail")
	x, y = cellOf(t, m, "PLAN")
	clickAt(t, m, x+6, y)
	mustNotContain(t, m, "STEP")
	result.Cards[0].Title = "进度"
	list.Rows[2].Marker = []view.PluginSpan{{Text: "✓"}}
	d.on(proto.MethodSessionSummary, fixedReply(result, nil))
	drain(t, m, event(m, proto.EventPluginsSummaryChanged, struct{}{}))
	summaryPluginRequest(t, d, "live", 0)
	noQueuedRequest(t, d)
	mustContain(t, m, "进度 3/5", "Other")
	mustNotContain(t, m, "detail", "STEP")
	x, y = cellOf(t, m, "进度")
	clickAt(t, m, x+31, y)
	mustContain(t, m, "STEP1", "✓ STEP3")
	mustNotContain(t, m, "detail")
	noQueuedRequest(t, d)
}

func TestSessionSummaryPointer(t *testing.T) {
	m, d := modelFixture(t)
	m.info.PluginSummaries = summarySpecs()
	tb := focusLive(t, m, d, "live")
	tb.snapshot.Items = []view.Item{{ID: "a", Role: "assistant", Text: strings.Repeat("line\n\n", 50) + "last"}}
	tb.dirty, tb.follow = true, true
	d.on(proto.MethodSessionSummary, fixedReply(summaryResult(3, strings.Repeat("进度\n", 50)+"tail"), nil))
	typeText(t, m, "/summary")
	mustContain(t, m, "last")
	press(t, m, key(tea.KeyEnter))
	summaryRequest(t, d, "live", 0)
	mustContain(t, m, "Notes", "进度", "last")
	rows := rowsOf(m)
	require.That(t, strings.HasSuffix(rows[m.height/2], "╯") && m.height/2 < m.lay.editorTop)
	x, y := cellOf(t, m, "Notes")
	before := tb.offset
	right := x + 31
	wantShape(t, m, right, y, pointerHand, "summary arrow")
	wantShape(t, m, x+4, y, pointerHand, "last title cell")
	wantShape(t, m, x+5, y, pointerHand, "title row")
	clickAt(t, m, right, y)
	mustNotContain(t, m, "进度")
	mustContain(t, m, "Notes"+strings.Repeat(" ", 26)+"›")
	clickAt(t, m, x+4, y)
	mustContain(t, m, "进度")
	for _, col := range []int{x - 2, x - 1, right + 1, right + 2} {
		wantShape(t, m, col, y, pointerText, "border or padding")
		clickAt(t, m, col, y)
		mustContain(t, m, "进度")
		require.That(t, !m.sel.active())
	}
	wantShape(t, m, x, y, pointerHand, "summary section")
	clickAt(t, m, x, y)
	mustNotContain(t, m, "进度")
	clickAt(t, m, x, y)
	mustContain(t, m, "进度")
	wheelAt(m, x, y, true)
	mustNotContain(t, m, "Notes")
	wheelAt(m, x, y, false)
	mustContain(t, m, "Notes")
	require.That(t, tb.offset == before && tb.follow)
	wheelAt(m, m.lay.mainX+1, y+1, false)
	mustContain(t, m, "Notes")
	require.That(t, tb.offset < before && !tb.follow)
	before = tb.offset
	x, y = cellOf(t, m, "进度")
	clickAt(t, m, x, y)
	require.That(t, !m.sel.active())
	wheelAt(m, x, y, true)
	mustNotContain(t, m, "Notes")
	require.That(t, tb.offset == before)
	checkGeometry(t, m, 12, 8)
	checkGeometry(t, m, 2, 5)
	checkGeometry(t, m, 100, 30)
	mustContain(t, m, "进度")
	clickAt(t, m, m.lay.mainX+2, m.lay.editorTop+1)
	mustContain(t, m, "进度")
	toggleSummary(t, m)
	mustNotContain(t, m, "会话摘要", "进度")
}

func TestSessionSummaryTimer(t *testing.T) {
	m, d := modelFixture(t)
	m.info.PluginSummaries = summarySpecs()
	focusLive(t, m, d, "live")
	card := timerCard(time.Date(2000, 1, 1, 0, 0, 25, 0, time.UTC))
	card.ID = "example.notes"
	d.on(proto.MethodSessionSummary, fixedReply(proto.SessionSummaryResult{Revision: 3, Cards: []view.PluginCard{card}}, nil))
	x, y := cellOf(t, m, "")
	clickAt(t, m, x, y)
	summaryRequest(t, d, "live", 0)
	synctest.Test(t, func(t *testing.T) {
		m.skew = 37 * time.Second
		// Update must arm the clock before the first View of a new reply.
		delay := m.pluginTimerDelay(time.Now())
		require.That(t, delay == time.Second, delay)
		mustContain(t, m, "plain  12s")
		time.Sleep(delay)
		mustContain(t, m, "plain  13s")
		toggleSummary(t, m)
		require.That(t, m.pluginTimerDelay(time.Now()) == 0)
	})
	noQueuedRequest(t, d)
}

func TestSessionSummaryStream(t *testing.T) {
	m, d := modelFixture(t)
	m.setInfo(proto.DaemonInfo{PluginSummaries: summarySpecs()})
	focusLive(t, m, d, "other")
	tb := focusLive(t, m, d, "live")
	patch := func() tea.Cmd {
		return event(m, proto.EventSessionPatch, proto.Patch{Session: "live", Revision: tb.snapshot.Revision + 1})
	}
	drain(t, m, patch()) // no background reads
	long := strings.Repeat("middle\n", 80)
	d.on(proto.MethodSessionSummary, fixedReply(summaryResult(4, long+"first tail"), nil))
	typeText(t, m, "/summary")
	started := time.Now()
	cmd := m.update(key(tea.KeyEnter))
	mustContain(t, m, "加载中")
	require.That(t, cmd != nil && cmd() == nil)
	summaryPluginRequest(t, d, "live", 0)
	noQueuedRequest(t, d)
	for range 10 {
		require.That(t, patch() == nil, "parallel read")
	}
	refresh := nextToolReply(t, m)
	mustContain(t, m, "Notes", "Status", "active", "middle")
	mustNotContain(t, m, "first tail")
	press(t, m, key(tea.KeyEnd))
	mustContain(t, m, "first tail")
	for range 10 {
		require.That(t, patch() == nil && event(m, proto.EventPluginsSummaryChanged, struct{}{}) == nil, "more than one trailing read")
	}
	d.on(proto.MethodSessionSummary, fixedReply(summaryResult(tb.snapshot.Revision, long+"second tail"), nil))
	drain(t, m, refresh)
	q := nextParams[proto.SessionsListParams](t, d, proto.MethodSessionsList)
	require.That(t, q.DelegatedBy == "live" && q.OmitArchived && q.Indexed && q.Limit == 200, q)
	summaryPluginRequest(t, d, "live", 0)
	noQueuedRequest(t, d)
	require.That(t, time.Since(started) >= 250*time.Millisecond, "trailing request was not throttled")
	mustContain(t, m, "second tail")
	mustNotContain(t, m, "first tail")
	drain(t, m, event(m, proto.EventSessionPatch, proto.Patch{Session: "other", Revision: 4}))
	noQueuedRequest(t, d)
	press(t, m, key(tea.KeyHome))
	mustContain(t, m, "Notes")
	refresh = patch()
	toggleSummary(t, m)
	drain(t, m, refresh)
	drain(t, m, patch())
	mustNotContain(t, m, "会话摘要", "Notes")
	noQueuedRequest(t, d)
}
