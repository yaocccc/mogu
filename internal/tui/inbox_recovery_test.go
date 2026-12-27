package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func checkInboxPreviewRequests(t *testing.T, d *fakeDaemon) {
	t.Helper()
	for _, method := range []string{proto.MethodSessionOpen, proto.MethodSessionSubscribe, proto.MethodSessionModels} {
		require.That(t, req(t, d).Method == method)
	}
	noQueuedRequest(t, d)
}

func TestInboxFailedPreviewRetry(t *testing.T) {
	for _, focused := range []bool{false, true} {
		m, d := wideFixture(t)
		m.setLanguage("en")
		m.update(tea.WindowSizeMsg{Width: 160, Height: 36})
		dial := m.dial
		m.dial = nil
		m.foregroundInbox(&proto.InboxSnapshot{Items: []proto.InboxItem{{Kind: "unread", LogicalID: "one", Version: "v"}}})
		drain(t, m, m.openInbox())
		b := &m.board
		mustContain(t, m, "r retry")
		mustNotContain(t, m, "r Read")
		press(t, m, key('/'), key('r'))
		require.That(t, b.list.Query == "r")
		press(t, m, key(tea.KeyEscape))
		b.focus = focused
		m.dial = dial
		cmd := m.update(key('r'))
		require.That(t, b.preview.child != nil && len(b.pending) == 0 && b.undo == nil, "retry must not mark read", focused)
		require.That(t, m.inboxKey(key('r'), "r") == nil && b.undo == nil, "repeated retry marked read")
		previewDrain(t, m, &b.preview, cmd)
		checkInboxPreviewRequests(t, d)
		b.focus = true
		m.View()
		press(t, m, key('r'))
		require.That(t, b.preview.child.cur.editor.Value() == "r")
		d.on(proto.MethodInboxMark, func(proto.Frame) (any, *proto.Error) {
			return proto.InboxItem{LogicalID: "one", Version: "ack", Read: true}, nil
		})
		press(t, m, key(tea.KeyEscape))
		mustContain(t, m, "r Read")
		press(t, m, key('r'))
		require.That(t, req(t, d).Method == proto.MethodInboxMark && b.current().Read)
		mustContain(t, m, "r Unread")
		m.leaveInbox()
		noQueuedRequest(t, d)
	}
}

func TestInboxRemoteReadDraft(t *testing.T) {
	m, d, v := deliveryPreview(t, nil)
	m.setLanguage("en")
	item := proto.InboxItem{Kind: "unread", LogicalID: "one", Version: "v", Title: "Local", Summary: "old result"}
	m.foregroundInbox(&proto.InboxSnapshot{Items: []proto.InboxItem{item}})
	drain(t, m, m.openInbox())
	b := &m.board
	b.focus = true
	const draft = "  keep\n原文  "
	drain(t, m, m.update(tea.PasteMsg{Content: draft}))
	owner := v.child
	require.That(t, owner.cur.editor.Value() == draft)
	m.foregroundInbox(&proto.InboxSnapshot{})
	drain(t, m, m.syncInbox())
	require.That(t, b.focus && v.child == owner && b.current() != nil, "remote read orphaned the active draft")
	require.That(t, m.inboxCount() == 0 && b.current().Version == "" && b.current().Summary == "" && b.undo == nil)
	m.parked["remote"] = &daemonScope{key: "remote"}
	item.Title = "Other host"
	m.parked["remote"].acceptInbox(&proto.InboxSnapshot{Items: []proto.InboxItem{item}})
	drain(t, m, m.syncInbox())
	press(t, m, key(tea.KeyEscape), key('r'), key('n'))
	require.That(t, b.current().Title == "Other host" && v.child == nil && m.inboxCount() == 1)
	m.leaveInbox()
	drain(t, m, m.openInbox())
	previewDrain(t, m, v, m.update(key('j')))
	require.That(t, v.child != nil && v.child.cur.editor.Value() == draft && b.current().Title == "Local")
	checkInboxPreviewRequests(t, d)
	v.child.cur.setDraft("")
	drain(t, m, m.syncInbox())
	require.That(t, len(b.list.Tasks) == 1 && b.current().Title == "Other host" && !v.hasLocalInput())
	noQueuedRequest(t, d)
}

func TestInboxRemoteReadWhileAway(t *testing.T) {
	m, d, v := deliveryPreview(t, nil)
	row := proto.InboxItem{Kind: "error", LogicalID: "one", Version: "old", Session: "one", Title: "Earlier"}
	m.foregroundInbox(&proto.InboxSnapshot{Items: []proto.InboxItem{row}})
	drain(t, m, m.openInbox())
	v.input(m, key('x'))
	m.openInboxChat() // leave before the full chat has subscribed or marked anything
	m.foregroundInbox(&proto.InboxSnapshot{})
	previewDrain(t, m, v, m.openInbox())
	require.That(t, m.board.undo == nil && m.board.current() != nil && v.item.Session == "" && v.item.Version == "")
	require.That(t, v.child.cur.editor.Value() == "x" && m.inboxCount() == 0)
	checkInboxPreviewRequests(t, d)
	row.Title, row.Version = "New result", "new"
	m.foregroundInbox(&proto.InboxSnapshot{Items: []proto.InboxItem{row}})
	drain(t, m, m.syncInbox())
	require.That(t, len(m.board.list.Tasks) == 1 && m.board.current().Title == row.Title && v.child.cur.editor.Value() == "x")
	noQueuedRequest(t, d)
}

func TestInboxDraftReceiptAfterRemoval(t *testing.T) {
	for _, refused := range []bool{false, true} {
		m, d, v := deliveryPreview(t, func(d *fakeDaemon) {
			d.on(proto.MethodSessionSubmit, func(proto.Frame) (any, *proto.Error) {
				return nil, &proto.Error{Code: proto.CodeUnavailable, NotDelivered: refused}
			})
		})
		m.foregroundInbox(&proto.InboxSnapshot{Items: []proto.InboxItem{v.item}})
		drain(t, m, m.openInbox())
		v.input(m, key('x'))
		m.foregroundInbox(&proto.InboxSnapshot{})
		drain(t, m, m.syncInbox())
		owner := v.child
		_, submit := v.input(m, key(tea.KeyEnter))
		drain(t, m, m.syncInbox())
		require.That(t, m.board.current() == nil && v.child == nil, "pending delivery is not a draft")
		require.That(t, submit != nil && submit() == nil && req(t, d).Method == proto.MethodSessionSubmit)
		v.update(m, previewMsg{owner, wireMsg{Message: <-owner.conn.Events()}})
		previewDrain(t, m, v, m.syncInbox())
		if refused {
			require.That(t, v.child != nil && v.child.cur.editor.Value() == "x")
			checkInboxPreviewRequests(t, d)
		} else {
			require.That(t, m.board.current() == nil && v.hasLocalInput(), "unknown body must stay held and private")
		}
		require.That(t, m.inboxCount() == 0)
		noQueuedRequest(t, d)
	}
}

func TestInboxSingleLineHeader(t *testing.T) {
	m, _ := wideFixture(t)
	m.setLanguage("en")
	m.dial = nil
	m.foregroundInbox(&proto.InboxSnapshot{Items: []proto.InboxItem{{Kind: "unread", LogicalID: "one", Title: "标题", Cwd: "/repo", Version: "v"}}})
	drain(t, m, m.openInbox())
	b := &m.board
	b.focus = true
	for _, w := range []int{140, 82, 40, 16, 7, 1} {
		rows := m.inboxView(w, 20)
		g := b.geo
		header := ansi.Strip(rows[0])
		require.That(t, ansi.StringWidth(header) == w && b.hit(g.previewX, 1) == "preview", w, header)
		if w == 16 {
			require.That(t, b.hit(0, 0) == "back" && strings.Contains(header, "Read → ↗") && !strings.Contains(header, "repo"), header)
		}
		if w >= 40 {
			require.That(t, strings.Contains(header, "标题") && strings.Contains(ansi.Strip(rows[1]), "Cannot connect"), header)
			for label, hit := range map[string]string{"Open ↗": "open", "Next": "next", "Mark read": "mark"} {
				left, _, ok := strings.Cut(header, label)
				x := ansi.StringWidth(left)
				require.That(t, ok && b.hit(x, 0) == hit && b.hit(x+ansi.StringWidth(label)-1, 0) == hit, label, header)
			}
		}
	}
}
