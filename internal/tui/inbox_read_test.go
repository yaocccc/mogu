package tui

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// Identical logical IDs are common across independent daemons.
func inboxPair(t *testing.T) (*Model, *fakeDaemon, *fakeDaemon) {
	t.Helper()
	m, a := wideFixture(t)
	peer, b := modelFixture(t)
	m.setLanguage("en")
	// Exercise list read/undo without a failed preview owning r.
	m.update(tea.WindowSizeMsg{Width: 75, Height: 36})
	m.dial = nil
	m.parked["remote"] = &daemonScope{key: "remote", url: "remote"}
	m.watches["remote"] = &daemonWatch{online: true, conn: peer.conn}
	m.foregroundInbox(&proto.InboxSnapshot{Items: []proto.InboxItem{
		{LogicalID: "same", Kind: "unread", Title: "Local", Version: "a", At: 20},
	}})
	m.parked["remote"].acceptInbox(&proto.InboxSnapshot{Items: []proto.InboxItem{
		{LogicalID: "same", Kind: "unread", Title: "Remote", Version: "b", At: 10},
	}})
	drain(t, m, m.openInbox())
	require.That(t, m.board.current().Title == "Local")
	return m, a, b
}

func TestInboxReadAnchorFocus(t *testing.T) {
	m, a, _ := inboxPair(t)
	a.on(proto.MethodInboxMark, func(proto.Frame) (any, *proto.Error) {
		return proto.InboxItem{LogicalID: "same", Version: "ack", Read: true}, nil
	})
	press(t, m, key('r'))
	m.foregroundInbox(&proto.InboxSnapshot{})
	drain(t, m, m.syncInbox())
	require.That(t, m.board.current().Title == "Local" && m.board.list.Current().Title == "Remote")
	press(t, m, key(tea.KeyTab))
	// A refresh must neither steal focus from the anchor nor move it with
	// the fallback cursor when a new turn invalidates the anchor.
	m.foregroundInbox(&proto.InboxSnapshot{Items: []proto.InboxItem{
		{LogicalID: "other", Kind: "working", Title: "Unrelated task"},
	}})
	drain(t, m, m.syncInbox())
	require.That(t, m.board.focus, "unrelated refresh blurred the active editor")
	m.foregroundInbox(&proto.InboxSnapshot{Items: []proto.InboxItem{
		{LogicalID: "same", Kind: "working", Title: "New local turn"},
	}})
	drain(t, m, m.syncInbox())
	require.That(t, !m.board.focus && m.board.current().Title == "Remote", "input focus crossed hosts")
}

func TestInboxReadAnchorGroupChange(t *testing.T) {
	m, a, _ := inboxPair(t)
	a.on(proto.MethodInboxMark, func(proto.Frame) (any, *proto.Error) {
		return proto.InboxItem{LogicalID: "same", Version: "ack", Read: true}, nil
	})
	press(t, m, key('r'))
	m.foregroundInbox(&proto.InboxSnapshot{})
	drain(t, m, m.syncInbox())
	press(t, m, key(tea.KeyTab))
	require.That(t, m.board.focus && m.board.current().Title == "Local")
	m.inboxFilter(true)
	press(t, m, key(tea.KeyDown), key(tea.KeyEnter))
	require.That(t, !m.board.focus && m.board.current().Title == "Remote", "grouping redirected the active editor")
}

func TestInboxReadIndependentMarks(t *testing.T) {
	m, a, b := inboxPair(t)
	a.on(proto.MethodInboxMark, func(proto.Frame) (any, *proto.Error) {
		return nil, &proto.Error{Code: proto.CodeConflict, Message: "changed"}
	})
	b.on(proto.MethodInboxMark, func(proto.Frame) (any, *proto.Error) {
		return proto.InboxItem{LogicalID: "same", Version: "ack", Read: true}, nil
	})
	first := m.markInbox(m.board.current(), false)
	require.That(t, first != nil && m.markInbox(m.board.current(), false) == nil)
	mustContain(t, m, "Updating read status")
	press(t, m, key('j'))
	require.That(t, m.board.current().Title == "Remote")
	press(t, m, key('r'))
	drain(t, m, first)
	require.That(t, m.board.current().Title == "Remote" && m.board.current().Read, "remote mark lost")
	mustContain(t, m, "Could not update read status", "Local")
	for _, d := range []*fakeDaemon{a, b} {
		require.That(t, req(t, d).Method == proto.MethodInboxMark)
		noQueuedRequest(t, d)
	}
}

func TestInboxReadHiddenChat(t *testing.T) {
	for _, hidden := range []string{"sidebar", "inspector", "short"} {
		t.Run(hidden, func(t *testing.T) {
			m, d := wideFixture(t)
			tb := focusLive(t, m, d, "full")
			m.update(tea.WindowSizeMsg{Width: 50, Height: 24})
			switch hidden {
			case "sidebar":
				m.sideFocus = true
			case "inspector":
				tb.snapshot.Items = append(tb.snapshot.Items, writeTool())
				tb.expanded, tb.dirty = true, true
				clickInspectTarget(t, m, false)
				require.That(t, m.inspectorFullscreen())
			case "short":
				m.update(tea.WindowSizeMsg{Width: 50, Height: 6})
			}
			m.foregroundInbox(&proto.InboxSnapshot{Items: []proto.InboxItem{
				{LogicalID: "full", Kind: "unread", Version: "new", At: 10},
			}})
			require.That(t, m.inboxViewed() == nil, "acknowledged invisible transcript")
			m.sideFocus = false
			m.closeInspector()
			m.height = 24
			require.That(t, m.inboxViewed() != nil, "visible conversation was not acknowledged")
		})
	}
}

func TestInboxReadManualUnread(t *testing.T) {
	m, d := wideFixture(t)
	focusLive(t, m, d, "full")
	m.foregroundInbox(&proto.InboxSnapshot{})
	require.That(t, m.inboxViewed() == nil)
	row := proto.InboxItem{LogicalID: "full", Kind: "unread", Version: "manual", At: 15}
	m.foregroundInbox(&proto.InboxSnapshot{Items: []proto.InboxItem{row}})
	require.That(t, m.inboxViewed() == nil, "an empty baseline is not evidence of a new result")
	m.foregroundInbox(&proto.InboxSnapshot{Items: []proto.InboxItem{
		{LogicalID: "full", Kind: "working", At: 20},
	}})
	require.That(t, m.inboxViewed() == nil)
	row.Version, row.At = "fresh", 25
	m.foregroundInbox(&proto.InboxSnapshot{Items: []proto.InboxItem{row}})
	d.on(proto.MethodInboxMark, func(proto.Frame) (any, *proto.Error) {
		return proto.InboxItem{LogicalID: "full", Version: "ack", Read: true}, nil
	})
	drain(t, m, m.inboxViewed())
	require.That(t, req(t, d).Method == proto.MethodInboxMark)
	row.Version = "manual-again"
	m.foregroundInbox(&proto.InboxSnapshot{Items: []proto.InboxItem{row}})
	require.That(t, m.inboxViewed() == nil, "manual unread with the same settlement time was acknowledged")
	noQueuedRequest(t, d)
}

func TestInboxReadNewResultDuringMark(t *testing.T) {
	m, d := wideFixture(t)
	focusLive(t, m, d, "full")
	d.on(proto.MethodInboxMark, func(f proto.Frame) (any, *proto.Error) {
		p, _ := decode[proto.InboxMarkParams](f.Params)
		return proto.InboxItem{LogicalID: p.LogicalID, Version: p.Version + "!", Read: true}, nil
	})
	row := proto.InboxItem{LogicalID: "full", Kind: "unread", Version: "first", At: 10}
	m.foregroundInbox(&proto.InboxSnapshot{Items: []proto.InboxItem{row}})
	first := m.inboxViewed()
	row.Version, row.At = "next", 20
	m.foregroundInbox(&proto.InboxSnapshot{Items: []proto.InboxItem{row}})
	require.That(t, m.inboxViewed() == nil, "concurrent marks on the same session")
	drain(t, m, first)
	got := queued(d)
	require.That(t, len(got) == 2, "new settlement lost behind an older pending mark")
	for i, want := range []string{"first", "next"} {
		p, err := decode[proto.InboxMarkParams](got[i].Params)
		require.That(t, err == nil && got[i].Method == proto.MethodInboxMark && p.Version == want && p.Read)
	}
}

func TestInboxListOnlyNoPreview(t *testing.T) {
	m, d := wideFixture(t)
	m.update(tea.WindowSizeMsg{Width: 100, Height: 24}) // 70 columns beside the sidebar
	m.foregroundInbox(&proto.InboxSnapshot{Items: []proto.InboxItem{
		{LogicalID: "a", Kind: "working", Title: "One"},
		{LogicalID: "b", Kind: "working", Title: "Two"},
	}})
	require.That(t, m.openInbox() == nil && m.board.preview.child == nil, "list opened a peer")
	press(t, m, key('j'))
	require.That(t, m.board.preview.child == nil)
	noQueuedRequest(t, d)
	previewDrain(t, m, &m.board.preview, m.update(key(tea.KeyTab)))
	require.That(t, m.board.preview.child.cur.ready && m.board.current().Title == "Two")
	// The live fixture also requests models on a successful subscription.
	for _, method := range []string{proto.MethodSessionOpen, proto.MethodSessionSubscribe, proto.MethodSessionModels} {
		require.That(t, req(t, d).Method == method)
	}
	noQueuedRequest(t, d)
	press(t, m, key(tea.KeyTab))
	require.That(t, m.board.preview.child == nil, "hidden preview retained a peer")
	noQueuedRequest(t, d)
}
