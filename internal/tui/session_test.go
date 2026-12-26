package tui

import (
	"encoding/json"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

func TestSnapshotsAndStreamAreSessionBound(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	drain(t, m, event(m, proto.EventSessionsLive, proto.SessionsLive{Sessions: []proto.SessionInfo{{Session: "a", Title: "Alpha"}, {Session: "b", Title: "Beta"}}}))
	t1 := focusLive(t, m, d, "a")
	t1.editor.SetValue("draft alpha")
	drain(t, m, event(m, proto.EventSessionPatch, proto.Patch{Session: "a", Revision: 4, Deltas: []proto.ItemDelta{{Index: 0, ID: "block", Text: " continued"}}}))
	mustContain(t, m, "Title a", "stream continued", "draft alpha", "fixture medium")
	focusLive(t, m, d, "b")
	mustContain(t, m, "Title a", "Title b")
	mustNotContain(t, m, "draft alpha")
	m.cur.editor.SetValue("beta")
	focusTab(m, "a")
	require.That(t, m.cur.editor.Value() == "draft alpha", "lost draft")
	resync := event(m, proto.EventSessionPatch, proto.Patch{Session: "a", Revision: 6, Deltas: []proto.ItemDelta{{Index: 0, ID: "block", Text: "INVALID"}}})
	require.That(t, !t1.ready && !strings.Contains(screen(m), "INVALID"), "applied corrupt patch")
	drain(t, m, resync)
	if expect(t, d, proto.MethodSessionSubscribe, nil); !t1.ready {
		t.Fatal("not resubscribed")
	}
	// A session closed by the daemon closes its tab; unsent typing would
	// have been kept as a draft.
	t1.editor.SetValue("")
	drain(t, m, event(m, proto.EventSessionClosed, proto.SessionClosed{Session: "a", Reason: "deleted"}))
	require.That(t, m.sid() == "b" && m.cur.editor.Value() == "beta" && m.byHandle("a") == nil, "close broke other tab")
}

func TestTranscriptCoalescedPatches(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	tab := focusLive(t, m, d, "a")
	tab.snapshot.ItemBase = 10
	tab.snapshot.Items = []view.Item{
		{ID: "q", Role: "user", Text: "question"},
		{ID: "a", Role: "assistant", Text: "first"},
		{ID: "u", Role: "user", Text: "next"},
		{ID: "b", Role: "assistant", Text: "reply"},
	}
	tab.dirty = true
	mustContain(t, m, "question", "reply")
	patch := func(p proto.Patch) {
		p.Session, p.Revision = tab.session, tab.snapshot.Revision+1
		event(m, proto.EventSessionPatch, p)
	}
	patch(proto.Patch{Deltas: []proto.ItemDelta{{Index: 13, ID: "b", Text: "-one"}}})
	mustContain(t, m, "reply-one")
	patch(proto.Patch{Deltas: []proto.ItemDelta{{Index: 11, ID: "a", Text: "-updated"}}})
	patch(proto.Patch{Items: &proto.ItemsPatch{Start: 13, Items: []view.Item{{ID: "b", Role: "assistant", Text: "replacement"}}}})
	mustContain(t, m, "first-updated", "replacement")
	patch(proto.Patch{Items: &proto.ItemsPatch{Start: 13, Items: []view.Item{{ID: "b", Role: "assistant", Source: "source-label", Text: "new"}}}})
	mustContain(t, m, "new")
	mustNotContain(t, m, "source-label")
	patch(proto.Patch{Deltas: []proto.ItemDelta{{Index: 13, ID: "b", Text: "-delta"}}})
	mustContain(t, m, "new-delta")
	mustNotContain(t, m, "source-label")
	require.That(t, tab.snapshot.Items[3].Source == "source-label")
}

func TestSendClearsAtOnceEchoesAndSteers(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	tb.snapshot.Meta.Intents = []string{"next", "steer"}
	tb.editor.SetValue("urgent")
	cmd := m.update(key(tea.KeyEnter))
	require.That(t, tb.editor.Value() == "" && tb.echo != nil, "editor not cleared or no echo")
	mustContain(t, m, "urgent")
	require.That(t, tb.sending, "not marked as sending")
	tb.editor.SetValue("edited while sending")
	drain(t, m, cmd)
	var p proto.SubmitParams
	expect(t, d, proto.MethodSessionSubmit, &p)
	require.Thatf(t, p.Intent == "next" && p.OperationID != "" && p.Text == "urgent" && tb.editor.Value() == "edited while sending" && tb.echo == nil, "%+v %q", p, tb.editor.Value())
	first := p.OperationID
	tb.snapshot.Meta.Intents = []string{"steer"}
	press(t, m, key(tea.KeyEnter, tea.ModAlt))
	expect(t, d, proto.MethodSessionSubmit, &p)
	require.That(t, p.Intent == "steer" && p.OperationID != "" && p.OperationID != first && p.RouteID == tb.snapshot.Meta.ActiveRoute && p.Thinking == tb.snapshot.Meta.ActiveThinking && p.Speed == "" && tb.editor.Value() == "", p)
	press(t, m, key(tea.KeyEscape))
	expect(t, d, proto.MethodSessionAbort, nil)
}

func TestEchoSettlesWhenTranscriptShowsMessage(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	tb.sending = true
	tb.echo = &echo{text: "hi", draft: "hi"}
	drain(t, m, event(m, proto.EventSessionPatch, proto.Patch{Session: "a", Revision: 4, Items: &proto.ItemsPatch{Start: 1, Items: []view.Item{{ID: "u", Role: "user", Text: "hi"}}}}))
	require.That(t, tb.echo == nil, "echo not settled by transcript")
}

func TestPromptUncertainDraftSeparateWithoutRetry(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	d.on(proto.MethodSessionSubmit, func(proto.Frame) (any, *proto.Error) {
		return nil, &proto.Error{Code: proto.CodeUnknown, Message: "outcome unknown"}
	})
	tb.editor.SetValue("draft")
	cmd := m.update(key(tea.KeyEnter))
	tb.editor.SetValue("newer")
	drain(t, m, cmd)
	expect(t, d, proto.MethodSessionSubmit, nil)
	noQueuedRequest(t, d)
	require.Thatf(t, !tb.sending && tb.echo == nil && tb.editor.Value() == "newer" && len(tb.uncertain) == 1, "%q", tb.editor.Value())
	mustContain(t, m, "结果未知", "未自动重发")
	d.on(proto.MethodSessionSubmit, func(proto.Frame) (any, *proto.Error) {
		return nil, &proto.Error{Code: proto.CodeBackend, Message: "nope"}
	})
	tb.editor.SetValue("again")
	press(t, m, key(tea.KeyEnter))
	require.That(t, tb.editor.Value() == "" && len(tb.uncertain) == 2, "ambiguous backend error must not insert or overwrite uncertain input")
}

func TestReadOnlyAndFailedSessions(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) { meta.ReadOnly = true })
	tb.editor.SetValue("x")
	press(t, m, key(tea.KeyEnter))
	noQueuedRequest(t, d)
	require.That(t, tb.editor.Value() == "x", "read-only send cleared draft")
	mustContain(t, m, "只读", "草稿已保留")
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) {
		meta.ReadOnly, meta.Phase, meta.Error, meta.Busy = false, proto.PhaseFailed, "pi exited 7", false
	})
	mustContain(t, m, "pi exited 7", "stream")
	// With no transcript the backend error includes the delivery warning.
	drain(t, m, event(m, proto.EventSessionPatch, proto.Patch{Session: "a", Revision: tb.snapshot.Revision + 1, Items: &proto.ItemsPatch{Start: 0}}))
	mustContain(t, m, "pi exited 7", "发送前请核对送达状态和所选路由")
}

func TestFailedNewSessionShowsError(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	seedDraft(m)
	d.on(proto.MethodSessionNew, func(proto.Frame) (any, *proto.Error) {
		return nil, &proto.Error{Code: proto.CodeBackend, Message: "pi missing"}
	})
	drain(t, m, m.newDraft())
	noQueuedRequest(t, d) // a draft is local
	typeText(t, m, "hello")
	press(t, m, key(tea.KeyEnter))
	expect(t, d, proto.MethodSessionNew, nil)
	require.Thatf(t, m.sid() == "" && m.toast.level == levelError && strings.Contains(m.toast.text, "pi missing"), "no error toast or bound something: %q %+v", m.sid(), m.toast)
	require.Thatf(t, m.cur.editor.Value() == "hello" && !m.cur.sending && !m.cur.creating && m.cur.echo == nil, "draft not restored: %q", m.cur.editor.Value())
	m.acceptLive(nil) // The initial list was empty.
	// A failed handle broadcast later (another client's) never becomes a tab.
	drain(t, m, event(m, proto.EventSessionsLive, proto.SessionsLive{Sessions: []proto.SessionInfo{{Session: "x", Cwd: "/project", Phase: proto.PhaseFailed, Status: proto.StatusError}}}))
	require.That(t, m.sid() == "" && m.byHandle("x") == nil, "adopted a handle from the broadcast")
}

func TestReconnectAndRestartReopenByLogicalID(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	focusLive(t, m, d, "a")
	focusLive(t, m, d, "b")
	drain(t, m, m.newDraft())
	m.cur.editor.SetValue("draft text")
	// A display path does not make this handle durable across restarts.
	drain(t, m, m.openRecent(recentTarget{session: "temp", file: "/sessions/temp.jsonl"}))
	volatile := m.cur
	volatile.editor.SetValue("volatile draft")
	require.That(t, volatile.ready && volatile.logicalID == "" && volatile.file != "")
	expect(t, d, proto.MethodSessionSubscribe, nil)
	drain(t, m, focusTab(m, "b"))
	m.cur.editor.SetValue("keep")
	order := func() []int {
		var ids []int
		for _, tb := range m.tabs {
			ids = append(ids, tb.id)
		}
		return ids
	}
	before := order()
	m.retry = time.Millisecond
	retry := m.update(wireMsg{gen: m.generation, closed: true})
	mustContain(t, m, "与 daemon 断开")
	reconnect := func(info proto.DaemonInfo) map[string]int {
		msg := retry().(retryMsg)
		msg.info = info
		drain(t, m, m.update(msg))
		require.That(t, m.conn != nil, "did not reconnect")
		seen := map[string]int{}
		for _, f := range queued(d) {
			if f.Method == proto.MethodSessionOpen {
				var p proto.SessionOpenParams
				require.NoError(t, json.Unmarshal(f.Params, &p))
				require.That(t, p.File == "" && (p.LogicalID == "a" || p.LogicalID == "b"), p)
			}
			seen[f.Method]++
		}
		return seen
	}
	// Resolve both logical bindings even if the daemon stayed up.
	seen := reconnect(proto.DaemonInfo{PID: 7, StartedAt: 1, Home: "/home/u"})
	require.That(t, seen[proto.MethodSessionSubscribe] == 3 && seen[proto.MethodSessionOpen] == 2 && seen[proto.MethodSessionNew] == 0, seen)
	require.That(t, volatile.session == "temp" && volatile.ready && volatile.editor.Value() == "volatile draft")
	require.That(t, m.sid() == "b" && m.cur.ready && m.cur.editor.Value() == "keep" && slices.Equal(order(), before), "focus, draft or order lost")
	// A restarted daemon: tabs are reopened by logical ID, in order,
	// keeping focus and typing; the draft stays a draft.
	m.retry = time.Millisecond
	retry = m.update(wireMsg{gen: m.generation, closed: true})
	seen = reconnect(proto.DaemonInfo{PID: 8, StartedAt: 2, Home: "/home/u"})
	require.That(t, seen[proto.MethodSessionOpen] == 2 && seen[proto.MethodSessionSubscribe] == 2 && seen[proto.MethodSessionNew] == 0, seen)
	require.That(t, volatile.draftOnly() && volatile.editor.Value() == "volatile draft" && !volatile.ready)
	require.That(t, m.sid() == "b" && m.cur.editor.Value() == "keep" && slices.Equal(order(), before) && m.tabs[2].editor.Value() == "draft text" && m.tabs[2].session == "", "restart lost tabs, focus or typing")
}

func TestReclaimedHandleIsReopenedByLogicalID(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	tb.editor.SetValue("typing")
	// The daemon reclaimed the cold handle meanwhile: a resubscribe fails.
	d.on(proto.MethodSessionSubscribe, func(f proto.Frame) (any, *proto.Error) {
		var ref proto.SessionRef
		_ = json.Unmarshal(f.Params, &ref)
		if ref.Session == "a" {
			return nil, &proto.Error{Code: proto.CodeNotFound, Message: "unknown session"}
		}
		s := snapshot(ref.Session)
		s.Meta.LogicalID, s.Meta.File = "a", "/sessions/moved.jsonl"
		return s, nil
	})
	d.on(proto.MethodSessionOpen, func(proto.Frame) (any, *proto.Error) {
		return proto.SessionOpened{Session: proto.SessionInfo{Session: "a2", LogicalID: "a", File: "/sessions/moved.jsonl", Cwd: "/project"}}, nil
	})
	drain(t, m, m.subscribe(tb))
	var o proto.SessionOpenParams
	expect(t, d, proto.MethodSessionOpen, &o)
	expect(t, d, proto.MethodSessionSubscribe, nil)
	require.That(t, o.LogicalID == "a" && o.File == "" && tb.session == "a2" && tb.logicalID == "a" && tb.file == "/sessions/moved.jsonl" && tb.ready && tb.editor.Value() == "typing" && m.cur == tb, o, tb.session)
}

func TestLogicalRecentIgnoresStaleHandle(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	other := focusLive(t, m, d, "stale")
	drain(t, m, m.openRecent(recentTarget{logicalID: "stable", session: "stale"}))
	f := req(t, d)
	p, err := decode[proto.SessionOpenParams](f.Params)
	require.NoError(t, err)
	require.That(t, f.Method == proto.MethodSessionOpen && p.LogicalID == "stable" && p.File == "", f.Method, p)
	require.That(t, m.cur != other && m.cur.ready && m.cur.session == "stable" && m.cur.logicalID == "stable")
}

func TestStartupSessionImportsFileOnce(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	const path = "/sessions/selected.jsonl"
	m.opts.File = path
	draft := m.cur
	draft.editor.SetValue("keep my draft")
	info := proto.SessionInfo{Session: "handle", LogicalID: "stable", File: path, Cwd: "/project", Phase: proto.PhaseCold}
	d.on(proto.MethodSessionOpen, fixedReply(proto.SessionOpened{Session: info}, nil))
	drain(t, m, m.bootstrap())
	var first proto.SessionOpenParams
	expect(t, d, proto.MethodSessionOpen, &first)
	require.That(t, first.File == path && first.LogicalID == "", first)
	require.That(t, !m.startup && m.cur != draft && m.cur.ready && m.cur.session == info.Session && m.cur.logicalID == info.LogicalID && m.cur.file == path)
	require.That(t, draft.draftOnly() && draft.editor.Value() == "keep my draft")
	drain(t, m, m.lost(m.cur))
	var reopened proto.SessionOpenParams
	expect(t, d, proto.MethodSessionOpen, &reopened)
	require.That(t, reopened.LogicalID == info.LogicalID && reopened.File == "" && m.cur.ready, reopened)
	// Failure to reopen the logical session must not retry the original path.
	d.on(proto.MethodSessionOpen, fixedReply(nil, &proto.Error{Code: proto.CodeNotFound}))
	drain(t, m, m.lost(m.cur))
	var unavailable proto.SessionOpenParams
	expect(t, d, proto.MethodSessionOpen, &unavailable)
	require.That(t, unavailable.LogicalID == info.LogicalID && unavailable.File == "" && !m.cur.ready && !m.cur.draftOnly(), unavailable)
	noQueuedRequest(t, d)
}

func TestFileAloneDoesNotReopenSession(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	const file = "/sessions/handle.jsonl"
	drain(t, m, m.openRecent(recentTarget{file: file}))
	noQueuedRequest(t, d)
	drain(t, m, m.openRecent(recentTarget{file: file, session: "handle"}))
	require.That(t, m.cur.ready && m.cur.logicalID == "" && m.cur.meta().LogicalID == "" && m.cur.file == file)
	for _, f := range queued(d) {
		require.That(t, f.Method == proto.MethodSessionSubscribe || f.Method == proto.MethodSessionCommands || f.Method == proto.MethodSessionModels, f.Method)
	}
	m.cur.editor.SetValue("keep")
	d.on(proto.MethodSessionSubscribe, fixedReply(nil, &proto.Error{Code: proto.CodeNotFound}))
	drain(t, m, m.subscribe(m.cur))
	require.That(t, req(t, d).Method == proto.MethodSessionSubscribe)
	noQueuedRequest(t, d)
	require.That(t, m.cur.draftOnly() && m.cur.editor.Value() == "keep")
}

func TestCloseTabUnsubscribesAndKeepsBusyTaskRunning(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a") // the fixture snapshot is busy
	tb.editor.SetValue("unsent")
	press(t, m, key('d', tea.ModCtrl))
	noQueuedRequest(t, d)
	mustContain(t, m, "未发送的草稿")
	press(t, m, key('y'))
	var ref proto.SessionRef
	f := expect(t, d, proto.MethodSessionUnsubscribe, &ref)
	require.That(t, ref.Session == "a" && f.Method != proto.MethodSessionClose, ref)
	require.Thatf(t, m.byHandle("a") == nil && strings.Contains(m.toast.text, "后台继续"), "tab kept or no background notice: %+v", m.toast)
	// The last tab closing leaves an empty draft; Ctrl+D there quits.
	require.That(t, len(m.tabs) == 1 && m.cur.unlisted(), "no fresh draft")
	cmd := m.update(key('d', tea.ModCtrl))
	require.That(t, cmd != nil, "ctrl+d on the empty draft did not quit")
}

// The typed command is not a draft, so /close must not ask about one.
func TestSlashCloseDoesNotTreatItselfAsDraft(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	tb.editor.SetValue("/close")
	drain(t, m, m.send(false))
	var ref proto.SessionRef
	expect(t, d, proto.MethodSessionUnsubscribe, &ref)
	require.That(t, ref.Session == "a" && m.byHandle("a") == nil, ref, len(m.tabs))
}

func TestSessionClosedEventClosesTab(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	focusLive(t, m, d, "a")
	focusLive(t, m, d, "b")
	drain(t, m, event(m, proto.EventSessionClosed, proto.SessionClosed{Session: "b", Reason: "deleted"}))
	require.Thatf(t, m.byHandle("b") == nil && m.sid() == "a", "closed tab kept or focus lost: %q", m.sid())
	for _, f := range queued(d) {
		require.That(t, f.Method != proto.MethodSessionUnsubscribe, "unsubscribed a handle the daemon closed")
	}
}

func TestExtensionEditorTextIsSessionBound(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	focusLive(t, m, d, "a")
	focusLive(t, m, d, "b")
	m.cur.editor.SetValue("draft")
	drain(t, m, event(m, proto.EventSessionEditor, proto.EditorText{Session: "a", Text: "remote text"}))
	require.That(t, m.cur.editor.Value() == "draft", "wrong session editor")
	focusTab(m, "a")
	require.That(t, m.cur.editor.Value() == "remote text", "missing extension text")
}

func TestInputHistoryRecall(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	drain(t, m, event(m, proto.EventSessionPatch, proto.Patch{Session: "a", Revision: 4, Items: &proto.ItemsPatch{Start: 1, Items: []view.Item{{ID: "u1", Role: "user", Text: "first"}, {ID: "u2", Role: "user", Text: "second"}}}}))
	press(t, m, key(tea.KeyUp))
	require.That(t, tb.editor.Value() == "second", tb.editor.Value())
	press(t, m, key(tea.KeyUp))
	require.That(t, tb.editor.Value() == "first", tb.editor.Value())
	press(t, m, key(tea.KeyDown), key(tea.KeyDown))
	require.That(t, tb.editor.Value() == "", tb.editor.Value())
}

func TestSidebarStatusesAndKeyboard(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	// The assertions below use the English sidebar copy.
	m.setLanguage(i18n.English)
	m.update(tea.WindowSizeMsg{Width: 120, Height: 36})
	focusLive(t, m, d, "a")
	focusLive(t, m, d, "b")
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) { meta.Status, meta.Busy, meta.Title = proto.StatusIdle, false, "Alpha" })
	patchMeta(t, m, "b", func(meta *proto.SessionMeta) { meta.Status, meta.Title = proto.StatusWaiting, "Beta" })
	m.recent = []proto.SessionSummary{{LogicalID: "saved", File: "/sessions/old.jsonl", Name: "Old talk", Modified: time.Now().Add(-3 * time.Hour).UnixMilli()}}
	// Sidebar order: project header, New session, Home, cards, RECENTS.
	mustProjectHeading(t, m, "project")
	mustContain(t, m, "Old talk", "+ New session", "Home", "  Alpha", "? Beta")
	bindSidebarTab(t, m)
	press(t, m, key(tea.KeyTab))
	require.That(t, m.sideFocus, "tab did not focus sidebar")
	// From the first card, traverse the second and enter RECENTS.
	press(t, m, key(tea.KeyDown), key(tea.KeyDown))
	press(t, m, key(tea.KeyEnter))
	var p proto.SessionOpenParams
	expect(t, d, proto.MethodSessionOpen, &p)
	require.That(t, p.LogicalID == "saved" && p.File == "", p)
}

func TestUnconfirmedInputSurvivesUnrelatedHistory(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"window", "staged", "images"} {
		t.Run(scenario, func(t *testing.T) {
			m, d := modelFixture(t)
			tb := focusLive(t, m, d, "a")
			draft := "hello [image1]"
			tb.editor.SetValue(draft)
			tb.images = []view.Image{imgA}
			if scenario == "staged" {
				m.routeLevel(tb, "low")
			}
			_ = m.send(false) // no prompt can have reached the daemon yet
			other := view.Item{ID: "other", Role: "user", Text: draft, Images: []view.Image{imgA}}
			switch scenario {
			case "staged":
				require.That(t, tb.nextThinking == "low")
				other.Text = "earlier"
			case "window":
				tb.snapshot.ItemBase = 9
				other.Text = "another client"
			case "images":
				other.Images = []view.Image{imgB}
			}
			tb.snapshot.Items = append(tb.snapshot.Items, other)
			tb.settleEcho()
			m.dropConnection()
			require.That(t, len(tb.uncertain) == 1, "lost the unconfirmed prompt")
			for id := range tb.uncertain {
				m.recoverInput(tb, id)
			}
			require.That(t, tb.editor.Value() == draft && slices.Equal(tb.images, []view.Image{imgA}))
		})
	}
}

func TestEchoStartsAfterCreationSnapshot(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	seedDraft(m)
	tb := m.cur
	tb.setDraft("hello")
	_ = m.send(false)
	require.That(t, tb.creating && tb.echo != nil && tb.echo.from < 0)
	tb.snapshot.Items = append(tb.snapshot.Items, view.Item{Role: "user", Text: "hello"})
	tb.settleEcho()
	require.That(t, tb.echo != nil, "a setup-time message retired the prompt")
	tb.session, tb.logicalID = "n", "n"
	m.submitStep(tb, turnSettings{route: "fixture"}, "next", "hello", "hello", nil)
	tb.settleEcho()
	require.That(t, tb.echo != nil, "a subscription-time message retired the prompt")
	noQueuedRequest(t, d)
	tb.snapshot.Items = append(tb.snapshot.Items, view.Item{Role: "user", Text: "hello"})
	tb.settleEcho()
	require.That(t, tb.echo == nil, "the prompt did not settle after setup")
}
