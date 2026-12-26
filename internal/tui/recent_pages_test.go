package tui

import (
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
		list.Sessions = append(list.Sessions, proto.SessionSummary{LogicalID: id, Name: id, Modified: int64(100 - i)})
	}
	return list
}

func recentButton(t *testing.T, m *Model, action render.HistoryAction) tea.Cmd {
	t.Helper()
	ctx, l := sideLayout(m)
	start, width := m.sideContent()
	require.That(t, l.HistoryActionRow >= 0, l)
	for x := range width {
		if render.HistoryActionAt(ctx, width, x) == action {
			require.That(t, m.pointerShapeAt(start+x, l.HistoryActionRow) == pointerHand, x)
			return m.sidebarClick(start+x, l.HistoryActionRow)
		}
	}
	t.Fatalf("missing Recents action %d: %s", action, screen(m))
	return nil
}

func scrollToRecentEnd(t *testing.T, m *Model) {
	t.Helper()
	_, l := sideLayout(m)
	drain(t, m, m.sidebarWheel(l.HistoryStart, 1000))
	_, end := sideLayout(m)
	require.That(t, end.HistoryActionRow >= 0 && end.HistoryOffset == end.HistoryTotal-end.HistoryVisible, end)
}

func TestRecentActionsKeepFullSidebar(t *testing.T) {
	t.Parallel()
	m, d := wideFixture(t)
	m.update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.sideFocus, m.choice = true, sideHome
	m.mergeRecent(nil, "", recentPage(0, "second"))
	drain(t, m, recentButton(t, m, render.HistoryMore))
	_, l := sideLayout(m)
	require.That(t, m.lay.fullSide && m.sideFocus && l.HistoryActionRow < 0, l)
	scrollToRecentEnd(t, m)
	drain(t, m, recentButton(t, m, render.HistoryLess))
	_, l = sideLayout(m)
	require.That(t, m.lay.fullSide && m.sideFocus && l.HistoryOffset == 0 && l.HistoryCount == 5, l)
	noQueuedRequest(t, d)
}

func TestRecentScrollToActions(t *testing.T) {
	t.Parallel()
	m, d := wideFixture(t)
	m.setLanguage("en")
	m.update(tea.WindowSizeMsg{Width: 106, Height: 24})
	m.mergeRecent(nil, "", recentPage(0, "second"))
	drain(t, m, recentButton(t, m, render.HistoryMore))
	_, l := sideLayout(m)
	require.That(t, l.HistoryActionRow < 0 && l.HistoryTotal > l.HistoryVisible, l)
	mustContain(t, m, "┃")
	mustNotContain(t, m, "↓ Load more", "↑ Show less")
	scrollToRecentEnd(t, m)
	_, l = sideLayout(m)
	require.That(t, l.HistoryOffset > 0)
	mustContain(t, m, "↓ Load more", "↑ Show less", "┃")
	drain(t, m, m.sidebarWheel(l.HistoryActionRow, -1))
	_, gap := sideLayout(m)
	require.That(t, gap.HistoryActionRow < 0 && gap.HistoryOffset == l.HistoryOffset-1, gap)
	drain(t, m, m.sidebarWheel(l.HistoryActionRow, 1))
	drain(t, m, recentButton(t, m, render.HistoryLess))
	ctx, l := sideLayout(m)
	require.That(t, len(ctx.History) == 5 && l.HistoryOffset == 0)
	mustNotContain(t, m, "┃")

	m.recentPages.expanded = true
	m.sideFocus, m.choice = true, m.sideChoices().actionStart()-1
	press(t, m, key(tea.KeyDown))
	ctx, l = sideLayout(m)
	require.That(t, l.HistoryActionRow >= 0 && ctx.HistoryHover == render.HistoryMore, l)
	drain(t, m, m.sidebarWheel(l.HistoryActionRow, -3))
	_, up := sideLayout(m)
	require.That(t, up.HistoryActionRow < 0 && up.HistoryOffset == l.HistoryOffset-3, up)
	noQueuedRequest(t, d)
}

func TestRecentButtons(t *testing.T) {
	t.Parallel()
	m, d := wideFixture(t)
	m.setLanguage("en")
	d.on(proto.MethodSessionsList, fixedReply(recentPage(20, ""), nil))
	first := recentPage(0, "second")
	first.Sessions[5].Name = "Sixth title"
	m.mergeRecent(nil, "", first)
	ctx, l := sideLayout(m)
	require.That(t, len(ctx.History) == 5 && l.HistoryCount == 5 && ctx.HistoryActions == render.HistoryMore, ctx.History)
	mustContain(t, m, "↓ Load more")
	mustNotContain(t, m, "Sixth title", "Show less")
	drain(t, m, recentButton(t, m, render.HistoryMore))
	noQueuedRequest(t, d)
	ctx, l = sideLayout(m)
	require.That(t, len(ctx.History) == 20 && ctx.HistoryActions == render.HistoryMore|render.HistoryLess)
	mustContain(t, m, "Sixth title")
	require.That(t, l.HistoryActionRow < 0)
	scrollToRecentEnd(t, m)
	mustContain(t, m, "↓ Load more", "↑ Show less")
	load := recentButton(t, m, render.HistoryMore)
	ctx, l = sideLayout(m)
	require.That(t, load != nil && ctx.HistoryBusy)
	start, width := m.sideContent()
	require.That(t, m.sidebarClick(start+width/4, l.HistoryActionRow) == nil)
	drain(t, m, load)
	wantPages(t, d, proto.SessionsListParams{ProjectCwd: m.opts.Cwd, Cursor: "second"})
	ctx, l = sideLayout(m)
	require.That(t, len(ctx.History) == 40 && ctx.HistoryActions == render.HistoryLess)
	require.That(t, l.HistoryActionRow < 0 && l.HistoryOffset > 0, l)
	drain(t, m, m.sidebarWheel(l.HistoryStart, 4))
	require.That(t, m.side.historyOffset == l.HistoryOffset+4)
	scrollToRecentEnd(t, m)
	drain(t, m, recentButton(t, m, render.HistoryLess))
	ctx, l = sideLayout(m)
	require.That(t, len(ctx.History) == 5 && l.HistoryOffset == 0 && len(m.recent) == 20 && m.recentPages.next == "second")
	noQueuedRequest(t, d)
	m.sideFocus, m.choice = true, m.sideChoices().recentStart()+4
	press(t, m, key(tea.KeyDown), key(tea.KeyEnter))
	ctx, _ = sideLayout(m)
	require.That(t, len(ctx.History) == 20 && m.sideFocus && m.choice == m.sideChoices().recentStart()+5)
	noQueuedRequest(t, d)
	m.choice = m.sideChoices().actionStart()
	load = m.sidebarKey("enter")
	require.That(t, load != nil && m.sideChoices().actionAt(m.choice) == render.HistoryMore)
	require.That(t, m.sidebarKey("enter") == nil && m.sideFocus, "repeat Enter activated a session")
	drain(t, m, load)
	wantPages(t, d, proto.SessionsListParams{ProjectCwd: m.opts.Cwd, Cursor: "second"})
	_, l = sideLayout(m)
	require.That(t, m.choice == m.sideChoices().recentStart()+20 && l.HistoryActionRow < 0, "focus skipped the appended page", l)
	noQueuedRequest(t, d)
}

func TestRecentFinalPageWaitingForTitles(t *testing.T) {
	t.Parallel()
	m, _ := wideFixture(t)
	m.setLanguage("zh")
	m.mergeRecent(nil, "", recentPage(0, "last"))
	drain(t, m, recentButton(t, m, render.HistoryMore))
	scrollToRecentEnd(t, m)
	m.mergeRecent(nil, "last", titlePage("", true))
	ctx, _ := sideLayout(m)
	require.That(t, ctx.HistoryBusy && ctx.HistoryActions == render.HistoryMore|render.HistoryLess, ctx.HistoryActions)
	mustContain(t, m, "加载中…", "↑ 收起")
	m.mergeRecent(nil, "last", titlePage("Ready", false))
	ctx, _ = sideLayout(m)
	require.That(t, !ctx.HistoryBusy && ctx.HistoryActions == render.HistoryLess)
	scrollToRecentEnd(t, m)
	drain(t, m, recentButton(t, m, render.HistoryLess))
	require.That(t, len(m.sideChoices().recent) == 5)
}

func TestSidebarRecentScroll(t *testing.T) {
	t.Parallel()
	m, d := wideFixture(t)
	serve := func(pending bool) {
		d.on(proto.MethodSessionsList, func(f proto.Frame) (any, *proto.Error) {
			q, _ := decode[proto.SessionsListParams](f.Params)
			switch q.Cursor {
			case "second":
				l := recentPage(20, "third")
				l.TitlesPending = pending
				if !pending {
					l.Sessions[0].Name = "loaded title"
				}
				return l, nil
			case "third":
				return recentPage(40, ""), nil
			}
			return recentPage(0, "second"), nil
		})
	}
	first := proto.SessionsListParams{ProjectCwd: m.opts.Cwd}
	second := proto.SessionsListParams{ProjectCwd: m.opts.Cwd, Cursor: "second"}
	third := proto.SessionsListParams{ProjectCwd: m.opts.Cwd, Cursor: "third"}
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
	m.side.historyOffset = 20 - layout.HistoryCount - 3
	drain(t, m, wheel())
	drain(t, m, wheel())
	noQueuedRequest(t, d)
	require.That(t, m.side.historyOffset == layout.HistoryTotal-layout.HistoryVisible && !m.recentPages.busy, "wheel should only scroll the loaded page")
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
	cursors := wantRefresh(t, m, d, second)
	require.That(t, cursors[0] == "", "continuation before first page", cursors)
	require.That(t, len(m.recent) == 40 && m.recent[20].Name == "loaded title" && m.side.historyOffset == 19, m.side.historyOffset)

	m.sideFocus, m.choice = true, m.sideChoices().recentStart()+37
	drain(t, m, m.sidebarKey("down"))
	noQueuedRequest(t, d)
	require.That(t, m.choice == m.sideChoices().recentStart()+38 && !m.recentPages.busy)
	scrollToRecentEnd(t, m)
	load := recentButton(t, m, render.HistoryMore)
	require.That(t, load != nil, "Load more did not request another page")
	m.sideFocus = true
	// A change arrives before that page's reply. The obsolete reply is
	// ignored, then the requested continuation runs against the new list.
	refresh := historyTick(t, m)
	drain(t, m, load)
	wantPages(t, d, third)
	require.That(t, len(m.recent) == 40 && m.choice == m.sideChoices().recentStart()+38, len(m.recent), m.choice)
	drain(t, m, m.update(refresh))
	cursors = wantRefresh(t, m, d, third)
	require.That(t, cursors[0] == "", "continuation before first page", cursors)
	require.That(t, m.choice == m.sideChoices().recentStart()+38 && len(m.recent) == 60 && m.moreRecent() == nil, m.choice, len(m.recent))
	m.choice = m.sideChoices().recentStart() + 59
	drain(t, m, m.sidebarKey("down"))
	require.That(t, m.sideChoices().actionAt(m.choice) == render.HistoryLess, "missing Show less after final recent")
	drain(t, m, m.sidebarKey("enter"))
	require.That(t, m.choice == m.sideChoices().recentStart() && len(m.sideChoices().recent) == 5 && m.side.historyOffset == 0)
	noQueuedRequest(t, d)
}

func TestRecentShortRefresh(t *testing.T) {
	t.Parallel()
	m, _ := wideFixture(t)
	m.mergeRecent(nil, "", recentPage(0, "second"))
	m.mergeRecent(nil, "second", recentPage(20, ""))
	pages, rows := m.recentPages.pages, m.recent
	short := recentPage(0, "")
	short.Sessions = short.Sessions[:1]
	m.mergeRecent(nil, "", short)
	require.That(t, len(m.recentPages.pages) == 1 && len(m.recent) == 1 && m.recent[0].Name == "listed-0", "short refresh")
	if pages[1].cursor != "" || rows[1].Name != "" || rows[20].LogicalID != "" {
		t.Fatalf("discarded cursor %q, row name %q, later ID %q", pages[1].cursor, rows[1].Name, rows[20].LogicalID)
	}
}

func TestSidebarCtrlRInert(t *testing.T) {
	t.Parallel()
	m, d := wideFixture(t)
	d.on(proto.MethodSessionsList, fixedReply(recentPage(0, "next"), nil))
	drain(t, m, m.history())
	wantPages(t, d, proto.SessionsListParams{ProjectCwd: m.opts.Cwd})
	m.sideFocus, m.choice = true, m.sideChoices().recentStart()
	press(t, m, key('r', tea.ModCtrl))
	noQueuedRequest(t, d)
	require.That(t, m.top() == nil && m.sideFocus && m.choice == m.sideChoices().recentStart(), "sidebar ^R had an effect")
	press(t, m, key(tea.KeyF2))
	mustContain(t, m, "重命名会话")
}

func TestSidebarRecentStale(t *testing.T) {
	t.Parallel()
	m, d := wideFixture(t)
	d.on(proto.MethodSessionsList, func(f proto.Frame) (any, *proto.Error) {
		q, _ := decode[proto.SessionsListParams](f.Params)
		if q.Cursor != "" {
			return nil, &proto.Error{Code: proto.CodeUnavailable, Reason: "list_changed"}
		}
		return recentPage(0, "next"), nil
	})
	drain(t, m, m.history())
	first := proto.SessionsListParams{ProjectCwd: m.opts.Cwd}
	wantPages(t, d, first)
	drain(t, m, recentButton(t, m, render.HistoryMore))
	m.sideFocus, m.choice = true, m.sideChoices().recentStart()+14
	drain(t, m, m.sidebarKey("pagedown"))
	require.That(t, m.choice == m.sideChoices().recentStart()+19, "page-down jumped past the list", m.choice)
	noQueuedRequest(t, d)
	drain(t, m, m.sidebarKey("down"))
	require.That(t, m.sideChoices().actionAt(m.choice) == render.HistoryMore)
	noQueuedRequest(t, d)
	drain(t, m, m.sidebarKey("enter"))
	wantPages(t, d, proto.SessionsListParams{ProjectCwd: m.opts.Cwd, Cursor: "next"}, first)
	require.That(t, len(m.recent) == 20, len(m.recent))

	old := request{method: proto.MethodSessionsList, version: m.historyVersion, cursor: "next", cwd: m.opts.Cwd}
	require.That(t, m.moreRecent() != nil, "could not retry after list_changed")
	m.setProject("/elsewhere")
	require.That(t, m.recentReady(old, recentPage(20, "third")) == nil && m.failed(old, nil, &proto.Error{Reason: "list_changed"}) == nil, "old page scheduled a new request")
	require.That(t, len(m.recent) == 0 && m.moreRecent() == nil, "old page escaped its project")
}
