package tui

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func recentPage(start int, next string) proto.SessionsListResult {
	list := proto.SessionsListResult{Total: 60, Next: next}
	for i := start; i < start+20; i++ {
		id := "listed-" + itoa(i)
		list.Sessions = append(list.Sessions, proto.SessionSummary{LogicalID: id, Name: id, Modified: int64(100 - i)})
	}
	return list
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
					l.Sessions[0].Name = "loaded title"
				}
				return l, nil
			case "third":
				return recentPage(40, ""), nil
			}
			return recentPage(0, "second"), nil
		})
	}
	first := proto.SessionsListParams{Cwd: m.opts.Cwd}
	second := proto.SessionsListParams{Cwd: m.opts.Cwd, Cursor: "second"}
	third := proto.SessionsListParams{Cwd: m.opts.Cwd, Cursor: "third"}
	serve(true)
	drain(t, m, m.history())
	wantPages(t, d, first)
	mustNotContain(t, m, "20/60", "^R 更多")
	_, layout := sideLayout(m)
	wheel := func() tea.Cmd {
		return m.update(tea.MouseWheelMsg{X: m.sideX() + 3, Y: layout.HistoryStart, Button: tea.MouseWheelDown})
	}
	drain(t, m, wheel())
	noQueuedRequest(t, d)
	m.side.historyOffset = 20 - layout.HistoryCount - 3
	cmd := wheel()
	require.That(t, cmd != nil && m.moreRecent() == nil, "wheel did not coalesce")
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
	load := m.sidebarKey("down")
	require.That(t, load != nil, "keyboard did not request another page")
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
	require.That(t, m.choice == m.sideChoices().recentStart()+59, "moved past final recent")
	noQueuedRequest(t, d)
}

func TestRecentShortRefresh(t *testing.T) {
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
	m, d := wideFixture(t)
	d.on(proto.MethodSessionsList, fixedReply(recentPage(0, "next"), nil))
	drain(t, m, m.history())
	wantPages(t, d, proto.SessionsListParams{Cwd: m.opts.Cwd})
	m.sideFocus, m.choice = true, m.sideChoices().recentStart()
	press(t, m, key('r', tea.ModCtrl))
	noQueuedRequest(t, d)
	require.That(t, m.top() == nil && m.sideFocus && m.choice == m.sideChoices().recentStart(), "sidebar ^R had an effect")
	press(t, m, key(tea.KeyF2))
	mustContain(t, m, "重命名会话")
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
	first := proto.SessionsListParams{Cwd: m.opts.Cwd}
	wantPages(t, d, first)
	m.sideFocus, m.choice = true, m.sideChoices().recentStart()+14
	drain(t, m, m.sidebarKey("pagedown"))
	require.That(t, m.choice == m.sideChoices().recentStart()+19, "page-down jumped past the list", m.choice)
	wantPages(t, d, proto.SessionsListParams{Cwd: m.opts.Cwd, Cursor: "next"}, first)
	require.That(t, len(m.recent) == 20, len(m.recent))

	old := request{method: proto.MethodSessionsList, version: m.historyVersion, cursor: "next", cwd: m.opts.Cwd}
	require.That(t, m.moreRecent() != nil, "could not retry after list_changed")
	m.setProject("/elsewhere")
	require.That(t, m.recentReady(old, recentPage(20, "third")) == nil && m.failed(old, nil, &proto.Error{Reason: "list_changed"}) == nil, "old page scheduled a new request")
	require.That(t, len(m.recent) == 0 && m.moreRecent() == nil, "old page escaped its project")
}
