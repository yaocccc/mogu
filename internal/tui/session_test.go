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
	m, d := modelFixture(t)
	drain(t, m, event(m, proto.EventSessionsLive, proto.SessionsLive{Sessions: []proto.SessionInfo{{Session: "a", Title: "Alpha"}, {Session: "b", Title: "Beta"}}}))
	t1 := focusLive(t, m, d, "a")
	t1.editor.SetValue("draft alpha")
	drain(t, m, event(m, proto.EventSessionPatch, proto.Patch{Session: "a", Revision: 4, Deltas: []proto.ItemDelta{{Index: 0, ID: "block", Text: " continued"}}}))
	mustContain(t, m, "Title a", "stream continued", "draft alpha", "fixture(medium)")
	focusLive(t, m, d, "b")
	mustContain(t, m, "Title a", "Title b")
	mustNotContain(t, m, "draft alpha")
	m.current().editor.SetValue("beta")
	focusTab(m, "a")
	require.That(t, m.current().editor.Value() == "draft alpha", "lost draft")
	resync := event(m, proto.EventSessionPatch, proto.Patch{Session: "a", Revision: 6, Deltas: []proto.ItemDelta{{Index: 0, ID: "block", Text: "INVALID"}}})
	require.That(t, !t1.ready && !strings.Contains(screen(m), "INVALID"), "applied corrupt patch")
	drain(t, m, resync)
	if expect(t, d, proto.MethodSessionSubscribe, nil); !t1.ready {
		t.Fatal("not resubscribed")
	}
	// A session closed by the daemon closes its tab; unsent typing would
	// have been kept as a draft.
	t1.editor.SetValue("")
	drain(t, m, event(m, proto.EventSessionClosed, proto.SessionClosed{Session: "a"}))
	require.That(t, m.sid() == "b" && m.current().editor.Value() == "beta" && m.byHandle("a") == nil, "close broke other tab")
}

func TestTranscriptCoalescedPatchPrefix(t *testing.T) {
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
	require.That(t, tab.patchPrefix == 3)
	mustContain(t, m, "reply-one")
	patch(proto.Patch{Deltas: []proto.ItemDelta{{Index: 11, ID: "a", Text: "-updated"}}})
	patch(proto.Patch{Items: &proto.ItemsPatch{Start: 13, Items: []view.Item{{ID: "b", Role: "assistant", Text: "replacement"}}}})
	require.That(t, tab.patchPrefix == 1)
	mustContain(t, m, "first-updated", "replacement")
	patch(proto.Patch{Items: &proto.ItemsPatch{Start: 13, Items: []view.Item{{ID: "b", Role: "assistant", SegmentID: "seg", Source: "source-label", Text: "new"}}}})
	mustContain(t, m, "source-label")
	patch(proto.Patch{Deltas: []proto.ItemDelta{{Index: 13, ID: "b", Text: "-delta"}}})
	mustContain(t, m, "source-label", "new-delta")
}

func TestSendClearsAtOnceEchoesAndSteers(t *testing.T) {
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	tb.editor.SetValue("urgent")
	cmd := m.update(key(tea.KeyEnter))
	require.That(t, tb.editor.Value() == "" && tb.echo != nil, "editor not cleared or no echo")
	mustContain(t, m, "urgent")
	require.That(t, tb.sending, "not marked as sending")
	tb.editor.SetValue("edited while sending")
	drain(t, m, cmd)
	var p proto.PromptParams
	expect(t, d, proto.MethodSessionPrompt, &p)
	require.Thatf(t, p.Behavior == proto.BehaviorSteer && p.Text == "urgent" && tb.editor.Value() == "edited while sending" && tb.echo == nil, "%+v %q", p, tb.editor.Value())
	press(t, m, key(tea.KeyEnter, tea.ModAlt))
	expect(t, d, proto.MethodSessionPrompt, &p)
	require.That(t, p.Behavior == proto.BehaviorFollowUp && tb.editor.Value() == "", p)
	press(t, m, key(tea.KeyEscape))
	expect(t, d, proto.MethodSessionAbort, nil)
}

func TestEchoSettlesWhenTranscriptShowsMessage(t *testing.T) {
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	tb.sending = true
	tb.echo = &echo{text: "hi", draft: "hi"}
	drain(t, m, event(m, proto.EventSessionPatch, proto.Patch{Session: "a", Revision: 4, Items: &proto.ItemsPatch{Start: 1, Items: []view.Item{{ID: "u", Role: "user", Text: "hi"}}}}))
	require.That(t, tb.echo == nil, "echo not settled by transcript")
}

func TestPromptUncertainDraftSeparateWithoutRetry(t *testing.T) {
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	d.on(proto.MethodSessionPrompt, func(proto.Frame) (any, *proto.Error) {
		return nil, &proto.Error{Code: proto.CodeUnknown, Message: "outcome unknown"}
	})
	tb.editor.SetValue("draft")
	cmd := m.update(key(tea.KeyEnter))
	tb.editor.SetValue("newer")
	drain(t, m, cmd)
	expect(t, d, proto.MethodSessionPrompt, nil)
	noRequest(t, d)
	require.Thatf(t, !tb.sending && tb.echo == nil && tb.editor.Value() == "newer" && len(tb.uncertain) == 1, "%q", tb.editor.Value())
	mustContain(t, m, "结果未知", "未自动重发")
	d.on(proto.MethodSessionPrompt, func(proto.Frame) (any, *proto.Error) {
		return nil, &proto.Error{Code: proto.CodeBackend, Message: "nope"}
	})
	tb.editor.SetValue("again")
	press(t, m, key(tea.KeyEnter))
	require.That(t, tb.editor.Value() == "" && len(tb.uncertain) == 2, "ambiguous backend error must not insert or overwrite uncertain input")
}

func TestReadOnlyAndFailedSessions(t *testing.T) {
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) { meta.ReadOnly, meta.Owner = true, "PID 42" })
	tb.editor.SetValue("x")
	press(t, m, key(tea.KeyEnter))
	noRequest(t, d)
	require.That(t, tb.editor.Value() == "x", "read-only send cleared draft")
	mustContain(t, m, "只读", "PID 42")
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) {
		meta.ReadOnly, meta.Phase, meta.Error, meta.Busy = false, proto.PhaseFailed, "pi exited 7", false
	})
	mustContain(t, m, "pi exited 7", "发送消息以重试")
}

func TestFailedNewSessionShowsError(t *testing.T) {
	m, d := modelFixture(t)
	d.on(proto.MethodSessionNew, func(proto.Frame) (any, *proto.Error) {
		return nil, &proto.Error{Code: proto.CodeBackend, Message: "pi missing"}
	})
	drain(t, m, m.newDraft())
	noRequest(t, d) // a draft is local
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

func TestReconnectReattachesTabsAndRestartReopensByFile(t *testing.T) {
	m, d := modelFixture(t)
	focusLive(t, m, d, "a")
	focusLive(t, m, d, "b")
	drain(t, m, m.newDraft())
	m.cur.editor.SetValue("draft text")
	drain(t, m, focusTab(m, "b"))
	m.current().editor.SetValue("keep")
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
		for {
			select {
			case f := <-d.requests:
				seen[f.Method]++
				continue
			case <-time.After(50 * time.Millisecond):
			}
			return seen
		}
	}
	// Same daemon: the handles are still valid; resubscribe both.
	seen := reconnect(proto.DaemonInfo{PID: 7, StartedAt: 1, Home: "/home/u"})
	require.That(t, seen[proto.MethodSessionSubscribe] == 2 && seen[proto.MethodSessionOpen] == 0, seen)
	require.That(t, m.sid() == "b" && m.current().ready && m.current().editor.Value() == "keep" && slices.Equal(order(), before), "focus, draft or order lost")
	// A restarted daemon: tabs with a file are reopened by it, in order,
	// keeping focus and typing; the draft stays a draft.
	retry = m.update(wireMsg{gen: m.generation, closed: true})
	seen = reconnect(proto.DaemonInfo{PID: 8, StartedAt: 2, Home: "/home/u"})
	require.That(t, seen[proto.MethodSessionOpen] == 2 && seen[proto.MethodSessionNew] == 0, seen)
	require.That(t, m.sid() == "b" && m.current().editor.Value() == "keep" && slices.Equal(order(), before) && m.tabs[2].editor.Value() == "draft text" && m.tabs[2].session == "", "restart lost tabs, focus or typing")
}

func TestReclaimedHandleIsReopenedByFile(t *testing.T) {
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
		return snapshot(ref.Session), nil
	})
	d.on(proto.MethodSessionOpen, func(proto.Frame) (any, *proto.Error) {
		return proto.SessionOpened{Session: proto.SessionInfo{Session: "a2", File: "/sessions/a.jsonl", Cwd: "/project"}}, nil
	})
	drain(t, m, m.subscribe(tb))
	var o proto.SessionOpenParams
	expect(t, d, proto.MethodSessionOpen, &o)
	expect(t, d, proto.MethodSessionSubscribe, nil)
	require.That(t, o.File == "/sessions/a.jsonl" && tb.session == "a2" && tb.ready && tb.editor.Value() == "typing" && m.cur == tb, o, tb.session)
}

func TestCloseTabUnsubscribesAndKeepsBusyTaskRunning(t *testing.T) {
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a") // the fixture snapshot is busy
	tb.editor.SetValue("unsent")
	press(t, m, key('d', tea.ModCtrl))
	noRequest(t, d)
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
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	tb.editor.SetValue("/close")
	drain(t, m, m.send(false))
	var ref proto.SessionRef
	expect(t, d, proto.MethodSessionUnsubscribe, &ref)
	require.That(t, ref.Session == "a" && m.byHandle("a") == nil, ref, len(m.tabs))
}

func TestSessionClosedEventClosesTab(t *testing.T) {
	m, d := modelFixture(t)
	focusLive(t, m, d, "a")
	focusLive(t, m, d, "b")
	drain(t, m, event(m, proto.EventSessionClosed, proto.SessionClosed{Session: "b"}))
	require.Thatf(t, m.byHandle("b") == nil && m.sid() == "a", "closed tab kept or focus lost: %q", m.sid())
	for {
		select {
		case f := <-d.requests:
			require.That(t, f.Method != proto.MethodSessionUnsubscribe, "unsubscribed a handle the daemon closed")
			continue
		case <-time.After(30 * time.Millisecond):
		}
		break
	}
}

func TestExtensionEditorTextIsSessionBound(t *testing.T) {
	m, d := modelFixture(t)
	focusLive(t, m, d, "a")
	focusLive(t, m, d, "b")
	m.current().editor.SetValue("draft")
	drain(t, m, event(m, proto.EventSessionEditor, proto.EditorText{Session: "a", Text: "remote text"}))
	require.That(t, m.current().editor.Value() == "draft", "wrong session editor")
	focusTab(m, "a")
	require.That(t, m.current().editor.Value() == "remote text", "missing extension text")
}

func TestInputHistoryRecall(t *testing.T) {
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
	m, d := modelFixture(t)
	// The assertions below use the English sidebar copy.
	m.setLanguage(i18n.English)
	m.update(tea.WindowSizeMsg{Width: 120, Height: 36})
	focusLive(t, m, d, "a")
	focusLive(t, m, d, "b")
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) { meta.Status, meta.Busy, meta.Title = proto.StatusIdle, false, "Alpha" })
	patchMeta(t, m, "b", func(meta *proto.SessionMeta) { meta.Status, meta.Title = proto.StatusWaiting, "Beta" })
	m.recent = []proto.SessionSummary{{File: "/sessions/old.jsonl", Name: "Old talk", Modified: time.Now().Add(-3 * time.Hour).UnixMilli()}}
	// pi-goui's sidebar: project header, RECENTS, + New session, cards.
	mustProjectHeading(t, m, "project")
	mustContain(t, m, "Old talk", "+ New session", "  Alpha", "? Beta")
	press(t, m, key(tea.KeyTab))
	require.That(t, m.sideFocus, "tab did not focus sidebar")
	// Focus starts on the current card; walk up past New session to RECENTS.
	press(t, m, key(tea.KeyUp), key(tea.KeyUp), key(tea.KeyUp))
	press(t, m, key(tea.KeyEnter))
	var p proto.SessionOpenParams
	expect(t, d, proto.MethodSessionOpen, &p)
	require.That(t, p.File == "/sessions/old.jsonl", p)
}

func TestUnconfirmedInputSurvivesUnrelatedHistory(t *testing.T) {
	for _, scenario := range []string{"window", "staged", "images"} {
		t.Run(scenario, func(t *testing.T) {
			m, d := modelFixture(t)
			tb := focusLive(t, m, d, "a")
			draft := "hello [image1]"
			tb.editor.SetValue(draft)
			tb.images = []view.Image{imgA}
			if scenario == "staged" {
				tb.staged.thinking = "low"
			}
			_ = m.send(false) // no prompt can have reached the daemon yet
			other := view.Item{ID: "other", Role: "user", Text: draft, Images: []view.Image{imgA}}
			switch scenario {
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

func TestEchoStartsAfterStagedReplies(t *testing.T) {
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	tb.staged = staged{model: view.ModelInfo{ID: "m"}, thinking: "low"}
	tb.setDraft("hello")
	_ = m.send(false)
	for _, method := range []string{proto.MethodSessionSetModel, proto.MethodSessionSetThinking} {
		tb.snapshot.Items = append(tb.snapshot.Items, view.Item{Role: "user", Text: "hello"})
		_, err := m.succeeded(request{method: method, action: actApplyStaged}, tb, nil, false)
		require.NoError(t, err)
		tb.settleEcho()
		require.That(t, tb.echo != nil, "a setup-time message retired the prompt")
	}
	tb.snapshot.Items = append(tb.snapshot.Items, view.Item{Role: "user", Text: "hello"})
	tb.settleEcho()
	require.That(t, tb.echo == nil, "the prompt did not settle after setup")
}
