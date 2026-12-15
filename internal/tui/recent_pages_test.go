package tui

import (
	"encoding/json"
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
	m.logical = true
	serve := func(pending bool) {
		d.on(proto.MethodSessionsList, func(f proto.Frame) (any, *proto.Error) {
			var q proto.SessionsListParams
			_ = json.Unmarshal(f.Params, &q)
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
	check := func(cursor string) {
		t.Helper()
		var q proto.SessionsListParams
		expect(t, d, proto.MethodSessionsList, &q)
		require.That(t, q.Cursor == cursor && q.Cwd == m.opts.Cwd && q.Limit == 20 && q.Indexed, q)
	}
	serve(true)
	drain(t, m, m.history())
	check("")
	noQueuedRequest(t, d)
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
	check("second")
	noQueuedRequest(t, d)
	require.That(t, len(m.recent) == 40 && m.side.historyOffset == offset, m.side.historyOffset)

	// Title notifications refresh existing pages, without loading the next one.
	serve(false)
	m.side.historyOffset = 19
	refresh, err := m.event(proto.Frame{Event: proto.EventSessionsChanged})
	require.NoError(t, err)
	drain(t, m, refresh)
	check("")
	check("second")
	noQueuedRequest(t, d)
	require.That(t, len(m.recent) == 40 && m.recent[20].Name == "loaded title" && m.side.historyOffset == 19, m.side.historyOffset)

	m.sideFocus, m.choice = true, 38
	load := m.sidebarKey("down")
	require.That(t, load != nil, "keyboard did not request another page")
	// A change arrives before that page's reply. The obsolete reply is
	// ignored, then the requested continuation runs against the new list.
	refresh, err = m.event(proto.Frame{Event: proto.EventSessionsChanged})
	require.NoError(t, err)
	drain(t, m, load)
	check("third")
	require.That(t, len(m.recent) == 40 && m.choice == 39, len(m.recent), m.choice)
	drain(t, m, refresh)
	check("")
	check("third")
	require.That(t, m.choice == 39 && len(m.recent) == 60 && m.moreRecent() == nil, m.choice, len(m.recent))
	m.choice = 60
	drain(t, m, m.sidebarKey("down"))
	require.That(t, m.choice == m.sideChoices().newRow(), "new session no longer reachable")
	noQueuedRequest(t, d)
}

func TestSidebarCtrlRInert(t *testing.T) {
	m, d := wideFixture(t)
	m.logical = true
	d.on(proto.MethodSessionsList, func(proto.Frame) (any, *proto.Error) { return recentPage(0, "next"), nil })
	drain(t, m, m.history())
	expect(t, d, proto.MethodSessionsList, nil)
	m.sideFocus, m.choice = true, 1
	press(t, m, key('r', tea.ModCtrl))
	noRequest(t, d)
	require.That(t, m.top() == nil && m.sideFocus && m.choice == 1, "sidebar ^R had an effect")
	press(t, m, key(tea.KeyF2))
	mustContain(t, m, "重命名会话")
}

func TestSidebarRecentStale(t *testing.T) {
	m, d := wideFixture(t)
	m.logical = true
	d.on(proto.MethodSessionsList, func(f proto.Frame) (any, *proto.Error) {
		var q proto.SessionsListParams
		_ = json.Unmarshal(f.Params, &q)
		if q.Cursor != "" {
			return nil, &proto.Error{Code: proto.CodeUnavailable, Reason: "list_changed"}
		}
		return recentPage(0, "next"), nil
	})
	drain(t, m, m.history())
	expect(t, d, proto.MethodSessionsList, nil)
	m.sideFocus, m.choice = true, 15
	drain(t, m, m.sidebarKey("pagedown"))
	require.That(t, m.choice == 20, "page-down jumped past the list", m.choice)
	var page, restart proto.SessionsListParams
	expect(t, d, proto.MethodSessionsList, &page)
	expect(t, d, proto.MethodSessionsList, &restart)
	require.That(t, page.Cursor == "next" && restart.Cursor == "" && len(m.recent) == 20, page, restart)
	noQueuedRequest(t, d)

	old := request{method: proto.MethodSessionsList, version: m.historyVersion, cursor: "next", cwd: m.opts.Cwd}
	require.That(t, m.moreRecent() != nil, "could not retry after list_changed")
	m.setProject("/elsewhere")
	require.That(t, m.recentReady(old, recentPage(20, "third")) == nil && m.failed(old, nil, &proto.Error{Reason: "list_changed"}) == nil, "old page scheduled a new request")
	require.That(t, len(m.recent) == 0 && m.moreRecent() == nil, "old page escaped its project")
}
