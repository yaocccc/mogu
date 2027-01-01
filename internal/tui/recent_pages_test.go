package tui

import (
	"slices"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/render"
)

func recentPage(start int, next string) proto.SessionsListResult {
	list := proto.SessionsListResult{Total: 60, Next: next}
	for i := start; i < start+20; i++ {
		id := "listed-" + itoa(i)
		list.Sessions = append(list.Sessions, proto.SessionSummary{LogicalID: id, Title: id, Modified: int64(100 - i)})
	}
	return list
}

func pagerLine(m *Model) render.SessionRow {
	_, choices, _ := m.sidebarLayout(m.height)
	return choices.items[len(choices.items)-1].row
}
func pagerY(l render.SidebarLayout) int {
	if l.HistoryOffset+l.HistoryCount != l.HistoryTotal {
		return -1
	}
	return l.HistoryStart + l.HistoryCount - 1
}
func recentButton(t *testing.T, m *Model, action render.HistoryAction) tea.Cmd {
	t.Helper()
	_, l := sideLayout(m)
	start, width := m.sideContent()
	y := pagerY(l)
	require.That(t, y >= 0, l)
	row := pagerLine(m)
	for x := range width {
		if render.SidebarRowActionAt(row, width, x) == render.Variant(action == render.HistoryMore, "more", "less") {
			require.That(t, m.pointerShapeAt(start+x, y) == pointerHand, x)
			return m.sidebarClick(start+x, y)
		}
	}
	t.Fatalf("missing sidebar action %d: %s", action, screen(m))
	return nil
}

func scrollToRecentEnd(t *testing.T, m *Model) {
	t.Helper()
	_, l := sideLayout(m)
	drain(t, m, m.sidebarWheel(l.HistoryStart, 1000))
	_, end := sideLayout(m)
	require.That(t, pagerY(end) >= 0 && end.HistoryOffset == end.HistoryTotal-end.HistoryCount, end)
}

func TestRecentActionsKeepFullSidebar(t *testing.T) {
	m, d := wideFixture(t)
	m.update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.sideFocus, m.choice = true, sideNew
	m.mergeRecent(nil, request{}, recentPage(0, "second"))
	drain(t, m, recentButton(t, m, render.HistoryMore))
	_, l := sideLayout(m)
	require.That(t, m.lay.fullSide && m.sideFocus && pagerY(l) < 0, l)
	scrollToRecentEnd(t, m)
	drain(t, m, recentButton(t, m, render.HistoryLess))
	_, l = sideLayout(m)
	require.That(t, m.lay.fullSide && m.sideFocus && l.HistoryOffset == 0 && l.HistoryCount == 9, l)
	noQueuedRequest(t, d)
}

func TestRecentScrollToActions(t *testing.T) {
	m, d := wideFixture(t)
	m.setLanguage("en")
	m.update(tea.WindowSizeMsg{Width: 106, Height: 24})
	m.mergeRecent(nil, request{}, recentPage(0, "second"))
	drain(t, m, recentButton(t, m, render.HistoryMore))
	_, l := sideLayout(m)
	require.That(t, pagerY(l) < 0 && l.HistoryTotal > l.HistoryCount, l)
	mustContain(t, m, "┃")
	mustNotContain(t, m, "↓ Load more", "↑ Show less")
	scrollToRecentEnd(t, m)
	_, l = sideLayout(m)
	require.That(t, l.HistoryOffset > 0)
	mustContain(t, m, "↓ Load more", "↑ Show less", "┃")
	drain(t, m, m.sidebarWheel(pagerY(l), -1))
	_, gap := sideLayout(m)
	require.That(t, pagerY(gap) < 0 && gap.HistoryOffset == l.HistoryOffset-1, gap)
	drain(t, m, m.sidebarWheel(pagerY(l), 1))
	drain(t, m, recentButton(t, m, render.HistoryLess))
	_, l = sideLayout(m)
	require.That(t, len(sessionNames(m)) == 5 && l.HistoryOffset == 0)
	mustNotContain(t, m, "┃")

	m.recentPages.expanded = true
	m.sideFocus, m.choice = true, m.sideChoices().last()-1
	press(t, m, key(tea.KeyDown))
	ctx, l := sideLayout(m)
	require.That(t, pagerY(l) >= 0 && ctx.FocusRow == pagerY(l)+1 && !pagerLine(m).Hovered, l)
	drain(t, m, m.sidebarWheel(pagerY(l), -3))
	_, up := sideLayout(m)
	require.That(t, pagerY(up) < 0 && up.HistoryOffset == l.HistoryOffset-3, up)
	noQueuedRequest(t, d)
}

func TestRecentButtons(t *testing.T) {
	m, d := wideFixture(t)
	m.setLanguage("en")
	d.on(proto.MethodSessionsList, fixedReply(recentPage(20, ""), nil))
	first := recentPage(0, "second")
	first.Sessions[5].Title = "Sixth title"
	m.update(tea.WindowSizeMsg{Width: 120, Height: 24})
	m.mergeRecent(nil, request{}, first)
	_, l := sideLayout(m)
	require.That(t, len(sessionNames(m)) == 5 && l.HistoryCount == 9 && pagerLine(m).Pager == render.HistoryMore, sessionNames(m))
	mustContain(t, m, "↓ Load more")
	mustNotContain(t, m, "Sixth title", "Show less")
	drain(t, m, recentButton(t, m, render.HistoryMore))
	noQueuedRequest(t, d)
	_, l = sideLayout(m)
	require.That(t, len(sessionNames(m)) == 20 && pagerLine(m).Pager == render.HistoryMore|render.HistoryLess)
	mustContain(t, m, "Sixth title")
	require.That(t, pagerY(l) < 0)
	scrollToRecentEnd(t, m)
	mustContain(t, m, "↓ Load more", "↑ Show less")
	load := recentButton(t, m, render.HistoryMore)
	_, l = sideLayout(m)
	require.That(t, load != nil && pagerLine(m).Busy)
	start, width := m.sideContent()
	require.That(t, m.sidebarClick(start+width/4, pagerY(l)) == nil)
	drain(t, m, load)
	wantPages(t, d, proto.SessionsListParams{ByLastUser: true, Cursor: "second"})
	_, l = sideLayout(m)
	require.That(t, len(sessionNames(m)) == 40 && pagerLine(m).Pager == render.HistoryLess)
	require.That(t, pagerY(l) < 0 && l.HistoryOffset > 0, l)
	drain(t, m, m.sidebarWheel(l.HistoryStart, 4))
	require.That(t, m.side.historyOffset == l.HistoryOffset+4)
	scrollToRecentEnd(t, m)
	drain(t, m, recentButton(t, m, render.HistoryLess))
	_, l = sideLayout(m)
	require.That(t, len(sessionNames(m)) == 5 && l.HistoryOffset == 0 && len(m.recent) == 20 && m.recentPages.next == "second")
	noQueuedRequest(t, d)
	m.sideFocus, m.choice = true, sessionChoice(m, 0)+4
	press(t, m, key(tea.KeyDown), key(tea.KeyEnter))

	require.That(t, len(sessionNames(m)) == 20 && m.sideFocus && m.choice == sessionChoice(m, 0)+5)
	noQueuedRequest(t, d)
	m.choice = m.sideChoices().last()
	load = m.sidebarKey("enter")
	require.That(t, load != nil && m.choice == m.sideChoices().last() && pagerLine(m).Pager&render.HistoryMore != 0)
	require.That(t, m.sidebarKey("enter") == nil && m.sideFocus, "repeat Enter activated a session")
	drain(t, m, load)
	wantPages(t, d, proto.SessionsListParams{ByLastUser: true, Cursor: "second"})
	_, l = sideLayout(m)
	require.That(t, m.choice == sessionChoice(m, 0)+20 && pagerY(l) < 0, "focus skipped the appended page", l)
	noQueuedRequest(t, d)
}

func TestSidebarPagerFocusDuringLiveInsert(t *testing.T) {
	m, d := wideFixture(t)
	m.openedLive = true
	m.mergeRecent(nil, request{}, recentPage(0, "second"))
	m.recentPages.expanded = true
	m.sideFocus, m.choice = true, m.sideChoices().last()
	d.on(proto.MethodSessionsList, fixedReply(recentPage(20, ""), nil))

	working := []proto.SessionInfo{{LogicalID: "a", Session: "one", Status: proto.StatusWorking}}
	drain(t, m, m.acceptLive(working))
	require.That(t, m.choice == m.sideChoices().last(), "live insert moved focus from Load more", m.choice)
	load := m.sidebarKey("enter")
	require.That(t, load != nil && m.recentPages.busy, "Enter did not start paging")
	working = append(working, proto.SessionInfo{LogicalID: "b", Session: "two", Status: proto.StatusWorking})
	drain(t, m, m.acceptLive(working))
	require.That(t, m.choice == m.sideChoices().last(), "busy pager lost focus", m.choice)
	drain(t, m, load)
	wantPages(t, d, proto.SessionsListParams{ByLastUser: true, Cursor: "second"})
	require.That(t, m.sideFocus && m.choice == sessionChoice(m, len(working)+20), "focus skipped the new page")
	press(t, m, key(tea.KeyEnter))
	opened := nextParams[proto.SessionOpenParams](t, d, proto.MethodSessionOpen)
	require.That(t, opened.LogicalID == "listed-20", opened)
	wantSubscription(t, d, opened.LogicalID)
}

func TestSidebarPagerFocusWaitsForItsGroupTitles(t *testing.T) {
	m, d := wideFixture(t)
	m.opts.SidebarByProject = true
	m.projects = []proto.Project{{Cwd: "/a"}, {Cwd: "/b"}}
	groups := m.sidebarGroups()[:2]
	for _, g := range groups {
		m.opts.ExpandedProjects = append(m.opts.ExpandedProjects, g.Key)
		m.groupPager(g).expanded = true
		m.mergeRecent(nil, request{group: g.Key}, proto.SessionsListResult{Next: "more", Sessions: []proto.SessionSummary{
			{LogicalID: g.Root, Cwd: g.Root, Title: g.Root, LastUserAt: 10},
		}})
	}
	m.sideFocus, m.choice = true, m.sideChoices().last()
	page := func(n int, title string) {
		g := groups[n]
		m.mergeRecent(nil, request{group: g.Key, cursor: "more"}, proto.SessionsListResult{
			TitlesPending: title == "",
			Sessions:      []proto.SessionSummary{{LogicalID: g.Root + "-new", Cwd: g.Root, Title: title, LastUserAt: 1}},
		})
	}
	page(0, "A")
	require.That(t, m.choice == m.sideChoices().last(), "another group's result took focus")
	page(1, "")
	require.That(t, m.choice == m.sideChoices().last(), "pending titles took focus")
	page(1, "B")
	got := m.sideChoices().items[m.choice-sideList]
	require.That(t, got.row.Name == "B" && got.entry.sum.LogicalID == "/b-new", "missed newly titled target", got)
	noQueuedRequest(t, d)
}

func TestRecentSilentRefreshAfterDeletion(t *testing.T) {
	m, _ := wideFixture(t)
	first := recentPage(0, "next")
	for i := range first.Sessions {
		first.Sessions[i].Title = "Row " + itoa(i)
	}
	m.mergeRecent(nil, request{}, first)
	m.recentPages.busy = true
	if !pagerLine(m).Busy {
		t.Fatal("a background refresh must still guard the cursor")
	}
	mustNotContain(t, m, "加载中", "Loading…")

	// Deletion shifts every row left and pulls an unresolved title onto the page.
	page := recentPage(1, "changed")
	page.TitlesPending = true
	for i := range page.Sessions {
		page.Sessions[i].Title = ""
	}
	page.Sessions[0].Session = "fresh"
	m.mergeRecent(nil, request{}, page)
	mustContain(t, m, "Row 1", "Row 5")
	mustNotContain(t, m, "Row 0", "加载标题中", "加载中", "未命名会话")
	require.That(t, m.recent[0].Session == "fresh" && m.moreRecent() == nil, m.recent[0])
	m.mergeRecent(nil, request{}, recentPage(1, "changed"))
	require.That(t, m.recentPages.waitingStart() == -1 && m.recent[19].Title == "listed-20")
}

func TestRecentFinalPageWaitingForTitles(t *testing.T) {
	m, _ := wideFixture(t)
	m.setLanguage("zh")
	m.mergeRecent(nil, request{}, recentPage(0, "last"))
	drain(t, m, recentButton(t, m, render.HistoryMore))
	scrollToRecentEnd(t, m)
	m.mergeRecent(nil, request{cursor: "last"}, titlePage("", true))

	require.That(t, pagerLine(m).Busy && pagerLine(m).Pager == render.HistoryMore|render.HistoryLess, pagerLine(m).Pager)
	mustContain(t, m, "加载中…", "↑ 收起")
	m.mergeRecent(nil, request{cursor: "last"}, titlePage("Ready", false))

	require.That(t, !pagerLine(m).Busy && pagerLine(m).Pager == render.HistoryLess)
	scrollToRecentEnd(t, m)
	drain(t, m, recentButton(t, m, render.HistoryLess))
	require.That(t, len(m.sidebarSessions()) == 5)
}

func TestSidebarRecentScroll(t *testing.T) {
	m, d := wideFixture(t)
	serve := func(pending bool) {
		d.on(proto.MethodSessionsList, func(f proto.Frame) (any, *proto.Error) {
			q, _ := decode[proto.SessionsListParams](f.Params)
			switch q.Cursor {
			case "second":
				l := recentPage(20, "third")
				l.TitlesPending = pending
				if !pending {
					l.Sessions[0].Title = "loaded title"
				}
				return l, nil
			case "third":
				return recentPage(40, ""), nil
			}
			return recentPage(0, "second"), nil
		})
	}
	first := proto.SessionsListParams{ByLastUser: true}
	second := proto.SessionsListParams{ByLastUser: true, Cursor: "second"}
	third := proto.SessionsListParams{ByLastUser: true, Cursor: "third"}
	serve(true)
	drain(t, m, m.history())
	wantPages(t, d, first)
	mustNotContain(t, m, "20/60", "^R 更多")
	_, layout := sideLayout(m)
	wheel := func() tea.Cmd {
		return m.update(tea.MouseWheelMsg{X: 3, Y: layout.HistoryStart, Button: tea.MouseWheelDown})
	}
	drain(t, m, wheel())
	noQueuedRequest(t, d)
	drain(t, m, recentButton(t, m, render.HistoryMore))
	noQueuedRequest(t, d)
	_, layout = sideLayout(m)
	m.side.historyOffset = layout.HistoryTotal - layout.HistoryCount - 3
	drain(t, m, wheel())
	drain(t, m, wheel())
	noQueuedRequest(t, d)
	require.That(t, m.side.historyOffset == layout.HistoryTotal-layout.HistoryCount && !m.recentPages.busy, "wheel should only scroll the loaded page")
	scrollToRecentEnd(t, m)
	cmd := recentButton(t, m, render.HistoryMore)
	require.That(t, cmd != nil && m.moreRecent() == nil, "duplicate page request")
	offset := m.side.historyOffset
	drain(t, m, cmd)
	wantPages(t, d, second)
	require.That(t, len(m.recent) == 40 && m.side.historyOffset == offset, m.side.historyOffset)

	// Title notifications refresh existing pages, without loading the next one.
	serve(false)
	m.side.historyOffset = 19
	drain(t, m, m.update(historyTick(t, m)))
	cursors := wantRefresh(t, d, second)
	require.That(t, cursors[0] == "", "continuation before first page", cursors)
	require.That(t, len(m.recent) == 40 && m.recent[20].Title == "loaded title" && m.side.historyOffset == 19, m.side.historyOffset)

	m.sideFocus, m.choice = true, sessionChoice(m, 0)+37
	drain(t, m, m.sidebarKey("down"))
	noQueuedRequest(t, d)
	require.That(t, m.choice == sessionChoice(m, 0)+38 && !m.recentPages.busy)
	scrollToRecentEnd(t, m)
	load := recentButton(t, m, render.HistoryMore)
	require.That(t, load != nil, "Load more did not request another page")
	m.sideFocus = true
	// A change arrives before that page's reply. The obsolete reply is
	// ignored, then the requested continuation runs against the new list.
	refresh := historyTick(t, m)
	drain(t, m, load)
	wantPages(t, d, third)
	require.That(t, len(m.recent) == 40 && m.choice == sessionChoice(m, 0)+38, len(m.recent), m.choice)
	drain(t, m, m.update(refresh))
	cursors = wantRefresh(t, d, third)
	require.That(t, cursors[0] == "", "continuation before first page", cursors)
	require.That(t, m.choice == sessionChoice(m, 0)+38 && len(m.recent) == 60 && m.moreRecent() == nil, m.choice, len(m.recent))
	m.choice = sessionChoice(m, 0) + 59
	drain(t, m, m.sidebarKey("down"))
	require.That(t, m.choice == m.sideChoices().last() && pagerLine(m).Pager == render.HistoryLess, "missing Show less after final recent")
	drain(t, m, m.sidebarKey("enter"))
	require.That(t, m.choice == sessionChoice(m, 0) && len(m.sidebarSessions()) == 5 && m.side.historyOffset == 0)
	noQueuedRequest(t, d)
}

func TestRecentShortRefresh(t *testing.T) {
	m, _ := wideFixture(t)
	m.mergeRecent(nil, request{}, recentPage(0, "second"))
	m.mergeRecent(nil, request{cursor: "second"}, recentPage(20, ""))
	pages, rows := m.recentPages.pages, m.recent
	short := recentPage(0, "")
	short.Sessions = short.Sessions[:1]
	m.mergeRecent(nil, request{}, short)
	require.That(t, len(m.recentPages.pages) == 1 && len(m.recent) == 1 && m.recent[0].Title == "listed-0", "short refresh")
	if pages[1].cursor != "" || rows[1].Title != "" || rows[20].LogicalID != "" {
		t.Fatalf("discarded cursor %q, row title %q, later ID %q", pages[1].cursor, rows[1].Title, rows[20].LogicalID)
	}
}

func TestSidebarCtrlRSearch(t *testing.T) {
	m, d := wideFixture(t)
	d.on(proto.MethodSessionsList, fixedReply(recentPage(0, "next"), nil))
	drain(t, m, m.history())
	wantPages(t, d, proto.SessionsListParams{ByLastUser: true})
	m.sideFocus, m.choice = true, sessionChoice(m, 0)
	press(t, m, key('r', tea.ModCtrl))
	expect(t, d, proto.MethodSessionsList, nil)
	require.That(t, m.findPopup("resume") != nil, "sidebar ^R did not open search")
	press(t, m, key(tea.KeyEsc))
	m.sideFocus, m.choice = true, sessionChoice(m, 0)
	press(t, m, key(tea.KeyF2))
	mustContain(t, m, "重命名会话")
}

func TestSidebarRecentSurvivesComposerChange(t *testing.T) {
	m, d := wideFixture(t)
	d.on(proto.MethodSessionsList, fixedReply(recentPage(0, "next"), nil))
	drain(t, m, m.history())
	wantPages(t, d, proto.SessionsListParams{ByLastUser: true})
	m.recentPages.expanded = true
	d.on(proto.MethodSessionsList, fixedReply(recentPage(20, "third"), nil))
	load := m.moreRecent()
	drain(t, m, m.setProject("/elsewhere"))
	require.That(t, !slices.Contains(methods(d), proto.MethodSessionsList))
	drain(t, m, load)
	wantPages(t, d, proto.SessionsListParams{ByLastUser: true, Cursor: "next"})
	require.That(t, m.recentPages.expanded && m.recentPages.next == "third" && len(m.recent) == 40)
}

func TestSidebarSendRefreshesHistory(t *testing.T) {
	m, d := wideFixture(t)
	live := proto.SessionInfo{LogicalID: "outside", Session: "h", LastUserAt: 1, Status: proto.StatusIdle}
	m.acceptLive([]proto.SessionInfo{live})
	m.recent = []proto.SessionSummary{{LogicalID: "first", Title: "First", LastUserAt: 2}}
	live.Modified = 100
	require.That(t, event(m, proto.EventSessionsLive, proto.SessionsLive{Sessions: []proto.SessionInfo{live}}) == nil, "reply requested new history")
	// A peer sent a message to an existing writer outside the preview.
	live.LastUserAt = 3
	tick := debounced[delayedHistory](t, func() tea.Cmd {
		return event(m, proto.EventSessionsLive, proto.SessionsLive{Sessions: []proto.SessionInfo{live}})
	})
	answerActive(d, proto.SessionSummary{LogicalID: "outside", Title: "Outside", LastUserAt: 3}, m.recent[0])
	drain(t, m, m.update(tick))
	wantRefresh(t, d)
	require.That(t, slices.Equal(activeIDs(m), []string{"outside", "first"}), activeIDs(m))
}

func TestSidebarRecentStale(t *testing.T) {
	m, d := wideFixture(t)
	d.on(proto.MethodSessionsList, func(f proto.Frame) (any, *proto.Error) {
		q, _ := decode[proto.SessionsListParams](f.Params)
		if q.Cursor != "" {
			return nil, &proto.Error{Code: proto.CodeUnavailable, Reason: "list_changed"}
		}
		return recentPage(0, "next"), nil
	})
	drain(t, m, m.history())
	first := proto.SessionsListParams{ByLastUser: true}
	wantPages(t, d, first)
	drain(t, m, recentButton(t, m, render.HistoryMore))
	m.sideFocus, m.choice = true, sessionChoice(m, 0)+14
	drain(t, m, m.sidebarKey("pagedown"))
	require.That(t, m.choice == sessionChoice(m, 0)+19, "page-down jumped past the list", m.choice)
	noQueuedRequest(t, d)
	drain(t, m, m.sidebarKey("down"))
	require.That(t, m.choice == m.sideChoices().last() && pagerLine(m).Pager&render.HistoryMore != 0)
	noQueuedRequest(t, d)
	drain(t, m, m.sidebarKey("enter"))
	wantPages(t, d, proto.SessionsListParams{ByLastUser: true, Cursor: "next"}, first)
	require.That(t, len(m.recent) == 20, len(m.recent))

	load := m.moreRecent()
	require.That(t, load != nil, "could not retry after list_changed")
	old := request{method: proto.MethodSessionsList, version: m.recentPages.id, cursor: "next"}
	m.refreshLater()
	m.setProject("/elsewhere")
	require.That(t, m.recentReady(old, recentPage(20, "third")) == nil && m.failed(old, nil, &proto.Error{Reason: "list_changed"}) == nil, "old page scheduled a new request")
	require.That(t, len(m.recent) == 20 && m.recentPages.next == "next", "composer change reset workspace history")
}
