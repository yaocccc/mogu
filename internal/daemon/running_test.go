//go:build linux

package daemon_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// setupWith replaces the fixture's server with one built from cfg.
func setupWith(t *testing.T, pi string, edit func(*daemon.Config)) fixture {
	t.Helper()
	f := setup(t, 0)
	f.s.Close()
	if pi == "" {
		pi = fakeRPCScript
	}
	bin := fixtureScript(t, pi)
	cfg := daemon.Config{Token: "secret", Cwd: f.root, BackendConfigs: daemon.FixturePiBackend(f.agent, bin)}
	edit(&cfg)
	return f.serve(t, cfg)
}

const blankPi = "../../tests/fake_daemon_blank.py"

// The cold catalog also advertises a model the live Pi fixture rejects.
func blankDraft(t *testing.T, w *wire, model string) proto.SessionNewParams {
	t.Helper()
	writeJSON(t, filepath.Join(w.agent, "models.json"), map[string]any{"providers": map[string]any{"test": map[string]any{"models": []any{
		map[string]any{"id": "blank-model"}, map[string]any{"id": "blank-second", "reasoning": true}, map[string]any{"id": "missing"},
	}}}})
	preview := callResult[proto.ModelsPreviewResult](w, proto.MethodModelsPreview, nil)
	for _, r := range preview.Routes {
		if r.Model == model && r.Available {
			return proto.SessionNewParams{RouteID: r.RouteID, CreationID: "create-" + model}
		}
	}
	t.Fatalf("missing draft model %q: %+v", model, preview)
	return proto.SessionNewParams{}
}

func blankSession(t *testing.T, w *wire) proto.SessionInfo {
	t.Helper()
	i := callResult[proto.SessionOpened](w, proto.MethodSessionNew, blankDraft(t, w, "blank-model")).Session
	require.That(t, i.Phase == proto.PhaseLive, i)
	return i
}

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

func liveList(w *wire) []proto.SessionInfo {
	w.t.Helper()
	l := callResult[proto.SessionsLive](w, proto.MethodSessionsLive, nil)
	return l.Sessions
}

// saved creates a session, stops its Pi and returns its file.
func saved(t *testing.T, w *wire) proto.SessionInfo {
	t.Helper()
	i := w.create()
	w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session, Force: true}, nil)
	gone(t, pidOf(t, i))
	return i
}

func waitFor(t *testing.T, d time.Duration, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("timed out: " + what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Direct commands and compact require evidence that the selected route
// was applied, and no outstanding turn receipt.
func appliedPiSession(t *testing.T, w *wire) proto.SessionInfo {
	t.Helper()
	i := w.create()
	op := w.turn(i, "first turn")
	w.waitCompleted(t, &op, op.OperationID, 5*time.Second, "Pi route applied and settled")
	return i
}

// Running sessions are daemon state; a history view is private to its client.
func TestOnlyRunningSessionsAreListed(t *testing.T) {
	f := setup(t, 0)
	a, b := f.connect(t), f.connect(t)
	i := appliedPiSession(t, a)
	a.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session, Force: true}, nil)
	gone(t, pidOf(t, i))
	b.call(proto.MethodDaemonInfo, nil, nil)
	b.events = nil
	opened := callResult[proto.SessionOpened](a, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: i.LogicalID})
	a.snapshot(opened.Session.Session)
	l := liveList(b)
	require.Thatf(t, len(l) == 0 && !hasEvent(b.events, proto.EventSessionsLive), "history view published as running: %+v", l)
	list := callResult[proto.SessionsListResult](a, proto.MethodSessionsList, proto.SessionsListParams{})
	require.Thatf(t, len(list.Sessions) == 1 && list.Sessions[0].Session == "" && list.Sessions[0].Status == "", "cold view reported as running: %+v", list)
	// Starting it makes it shared: every connection is told, and the list
	// names the running handle.
	a.call(proto.MethodSessionCommands, proto.SessionRef{Session: opened.Session.Session}, nil)
	for !hasEvent(b.events, proto.EventSessionsLive) {
		b.read()
	}
	l = liveList(b)
	require.Thatf(t, len(l) == 1 && l[0].Session == opened.Session.Session && l[0].Phase == proto.PhaseLive, "%+v", l)
	a.call(proto.MethodSessionsList, proto.SessionsListParams{}, &list)
	require.Thatf(t, list.Sessions[0].Session == opened.Session.Session && list.Sessions[0].Status == proto.StatusIdle, "%+v", list)
	// Another client opening the same logical session joins the same handle.
	joined := callResult[proto.SessionOpened](b, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: i.LogicalID})
	require.That(t, joined.Session.Session == opened.Session.Session, "second client got a separate handle")
}

// An unwatched view lives only for the grace period, then is gone; opening
// by logical ID works again. An explicit unsubscribe drops it at once.
func TestColdViewGraceAndReopen(t *testing.T) {
	f := setupWith(t, "", func(c *daemon.Config) { c.ColdGrace = 150 * time.Millisecond })
	a := f.connect(t)
	i := saved(t, a)
	opened := callResult[proto.SessionOpened](a, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: i.LogicalID})
	ref := proto.SessionRef{Session: opened.Session.Session}
	waitFor(t, 3*time.Second, "unwatched view expired", func() bool {
		_, present := f.s.SubscriberCount(ref.Session)
		return !present
	})
	a.fails(proto.CodeNotFound, proto.MethodSessionSubscribe, ref)
	a.call(proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: i.LogicalID}, &opened)
	ref = proto.SessionRef{Session: opened.Session.Session}
	s := a.snapshot(ref.Session)
	require.Thatf(t, s.Meta.Phase == proto.PhaseCold && len(s.Items) != 0, "%+v", s.Meta)
	// Watched: survives the grace period.
	time.Sleep(400 * time.Millisecond)
	a.snapshot(ref.Session)
	// A dropped connection is not an unsubscribe: the view waits for a reconnect...
	b := f.connect(t)
	again := callResult[proto.SessionOpened](b, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: i.LogicalID})
	require.That(t, again.Session.Session == ref.Session, "re-open while watched created a second view")
	a.c.CloseNow()
	waitFor(t, 3*time.Second, "connection detached during reconnect grace", func() bool {
		n, present := f.s.SubscriberCount(ref.Session)
		return present && n == 0
	})
	b.snapshot(ref.Session)
	// ...and goes at once when its last subscriber explicitly leaves.
	b.call(proto.MethodSessionUnsubscribe, ref, nil)
	b.fails(proto.CodeNotFound, proto.MethodSessionSubscribe, ref)
	require.That(t, starts(t, f.root) == 1, "history views started Pi")
}

// Leaving a session neither bypasses nor starts the writer's idle timeout.
func TestUnsubscribeRespectsIdleTimeout(t *testing.T) {
	t.Run("disabled", func(t *testing.T) {
		f := setup(t, 0)
		a := f.connect(t)
		i := a.create()
		ref := proto.SessionRef{Session: i.Session}
		a.snapshot(i.Session)
		a.call(proto.MethodSessionUnsubscribe, ref, nil)
		require.That(t, f.s.UnwatchedWriterRetained(i.Session), "unsubscribe bypassed disabled idle timeout")
		a.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session}, nil)
		gone(t, pidOf(t, i))
		a.fails(proto.CodeNotFound, proto.MethodSessionSubscribe, ref)
		_, err := os.Stat(i.File)
		require.That(t, err == nil, "saved history removed: ", err)
	})
	t.Run("busy", func(t *testing.T) {
		const idle = 200 * time.Millisecond
		f := setup(t, idle)
		a := f.connect(t)
		i := a.create()
		ref := proto.SessionRef{Session: i.Session}
		a.snapshot(i.Session)
		f.control(t, i, `{"type":"agent_start"}`)
		a.until(i.Session, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Busy })
		a.call(proto.MethodSessionUnsubscribe, ref, nil)
		start := time.Now()
		waitFor(t, 3*time.Second, "busy past one idle interval", func() bool {
			return time.Since(start) >= idle && len(liveList(a)) == 1
		})
		l := liveList(a)
		require.Thatf(t, len(l) == 1 && l[0].Phase == proto.PhaseLive && l[0].Status == proto.StatusWorking && alive(pidOf(t, i)), "busy session stopped when its last tab closed: %+v", l)
		settling := time.Now()
		f.control(t, i, `{"type":"agent_settled"}`)
		waitFor(t, 3*time.Second, "settled session reclaimed", func() bool { return !alive(pidOf(t, i)) && len(liveList(a)) == 0 })
		require.That(t, time.Since(settling) >= idle, "busy time counted towards idle timeout")
	})
	t.Run("disconnect", func(t *testing.T) {
		f := setup(t, 0)
		a, b := f.connect(t), f.connect(t)
		i := a.create()
		a.snapshot(i.Session)
		a.c.CloseNow()
		time.Sleep(400 * time.Millisecond)
		l := liveList(b)
		require.Thatf(t, len(l) == 1 && alive(pidOf(t, i)), "dropped connection stopped the session: %+v", l)
		b.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session}, nil)
	})
}

// sessions.live carries the current run's daemon-clock start, so a client
// that does not subscribe to the session can still show elapsed time.
func TestLiveWorkingStartedAt(t *testing.T) {
	f := setup(t, 0)
	a, b := f.connect(t), f.connect(t)
	i := a.create()
	a.snapshot(i.Session)
	started := func() int64 {
		for _, s := range liveList(b) {
			if s.Session == i.Session {
				return s.WorkingStartedAt
			}
		}
		return -1
	}
	v := started()
	require.Thatf(t, v == 0, "idle session reports a run start: %d", v)
	f.control(t, i, `{"type":"agent_start"}`)
	s := a.until(i.Session, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Working.Active })
	want := s.Meta.Working.Started.UnixMilli()
	waitFor(t, 3*time.Second, "live start", func() bool { return started() == want })
	require.Thatf(t, want > 0 && s.Meta.WorkingStartedAt == want, "snapshot start %d, working %d", s.Meta.WorkingStartedAt, want)
	// Streaming within the same run keeps its start.
	f.control(t, i, `{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"x"}}`)
	time.Sleep(100 * time.Millisecond)
	v = started()
	require.Thatf(t, v == want, "start moved during the run: %d != %d", v, want)
	f.control(t, i, `{"type":"agent_settled"}`)
	waitFor(t, 3*time.Second, "start cleared after the run", func() bool { return started() == 0 })
}

// session.close stops Pi for everyone. A saved, watched session becomes a
// view (covered in TestStreamSharedSnapshotAndDialog); an unwatched one is
// dropped; an unsaved one is closed for its subscribers and leaves no file.
func TestCloseOutcomes(t *testing.T) {
	t.Run("saved-unwatched", func(t *testing.T) {
		f := setup(t, 0)
		a := f.connect(t)
		i := a.create()
		a.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session}, nil)
		a.fails(proto.CodeNotFound, proto.MethodSessionSubscribe, proto.SessionRef{Session: i.Session})
		_, err := os.Stat(i.File)
		require.NoError(t, err)
	})
	t.Run("unsaved", func(t *testing.T) {
		f := setupWith(t, blankPi, func(*daemon.Config) {})
		a, b := f.connect(t), f.connect(t)
		i := blankSession(t, a)
		a.snapshot(i.Session)
		b.snapshot(i.Session)
		_, err := os.Stat(i.File)
		require.That(t, err == nil, "Pi did not write the header of its explicit file: ", err)
		a.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session}, nil)
		gone(t, pidOf(t, i))
		for !hasEvent(b.events, proto.EventSessionClosed) {
			b.read()
		}
		require.That(t, hasEvent(a.events, proto.EventSessionClosed), "requester not told")
		_, err = os.Stat(i.File)
		require.That(t, os.IsNotExist(err), "empty session file left behind: ", err)
		a.fails(proto.CodeNotFound, proto.MethodSessionSubscribe, proto.SessionRef{Session: i.Session})
	})
	t.Run("malformed-message-kept", func(t *testing.T) {
		f := setupWith(t, blankPi, func(*daemon.Config) {})
		a := f.connect(t)
		i := blankSession(t, a)
		file, err := os.OpenFile(i.File, os.O_APPEND|os.O_WRONLY, 0)
		require.NoError(t, err)
		_, err = file.WriteString(`{"type":"message","id":"m","parentId":null,"message":{"content":"saved"}}` + "\n")
		require.NoError(t, file.Close())
		require.NoError(t, err)
		a.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session}, nil)
		raw, err := os.ReadFile(i.File)
		require.NoError(t, err)
		require.That(t, strings.Contains(string(raw), "saved"), "malformed message discarded")
	})
	t.Run("conversation-kept", func(t *testing.T) {
		f := setupWith(t, blankPi, func(*daemon.Config) {})
		a := f.connect(t)
		i := blankSession(t, a)
		a.snapshot(i.Session)
		op := a.turn(i, "hello")
		a.until(i.Session, 3*time.Second, func(s proto.Snapshot) bool { return strings.Contains(stringify(s.Items), "Blank reply") })
		a.waitCompleted(t, &op, op.OperationID, 3*time.Second, "blank reply settled")
		a.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session}, nil)
		s := a.snapshot(i.Session)
		require.Thatf(t, s.Meta.Phase == proto.PhaseCold && strings.Contains(stringify(s.Items), "Blank reply"), "%+v", s.Meta)
		raw, err := os.ReadFile(i.File)
		require.That(t, err == nil && strings.Contains(string(raw), "hello"), "conversation not kept: ", err)
	})
}

// A client that created a session but vanished before sending anything
// leaves neither a process nor an empty file once the idle timeout passes.
func TestAbandonedNewSessionLeavesNoFile(t *testing.T) {
	f := setupWith(t, blankPi, func(c *daemon.Config) { c.IdleTimeout = 100 * time.Millisecond })
	a, b := f.connect(t), f.connect(t)
	i := blankSession(t, a)
	_, err := os.Stat(i.File)
	require.NoError(t, err)
	a.c.CloseNow()
	waitFor(t, 3*time.Second, "abandoned session reclaimed", func() bool {
		_, err := os.Stat(i.File)
		return os.IsNotExist(err) && len(liveList(b)) == 0 && !alive(pidOf(t, i))
	})
	list := callResult[proto.SessionsListResult](b, proto.MethodSessionsList, proto.SessionsListParams{})
	require.Thatf(t, len(list.Sessions) == 0, "%+v", list)
}

// Settings chosen on a draft are applied before session.new returns; a
// setting Pi rejects fails the creation without leaving anything behind.
func TestNewAppliesDraftSettings(t *testing.T) {
	f := setupWith(t, blankPi, func(*daemon.Config) {})
	a := f.connect(t)
	draft := blankDraft(t, a, "blank-second")
	draft.Thinking = "high"
	opened := callResult[proto.SessionOpened](a, proto.MethodSessionNew, draft)
	s := a.snapshot(opened.Session.Session)
	require.Thatf(t, s.Meta.Model.ID == "blank-second" && s.Meta.Thinking == "high" && opened.Session.Phase == proto.PhaseLive, "draft settings not in effect: %+v", s.Meta)
	a.fails(proto.CodeBadRequest, proto.MethodSessionNew, proto.SessionNewParams{CreationID: "no-route"})
	before := len(liveList(a))
	rejected := blankDraft(t, a, "missing")
	e := a.wait(a.send(proto.MethodSessionNew, rejected), nil)
	require.That(t, e != nil && e.Code == proto.CodeUnavailable && e.Reason == "creation_unconfirmed", e)
	l := liveList(a)
	require.Thatf(t, len(l) == before, "failed creation left a handle: %+v", l)
	// Every process the fixture started has exited except the first session.
	raw, err := os.ReadFile(filepath.Join(f.root, "blank.jsonl"))
	require.NoError(t, err)
	rejectedStarts := 0
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var r struct {
			Kind string
			PID  int
			File string
		}
		if json.Unmarshal([]byte(line), &r) == nil && r.Kind == "start" && strconv.Itoa(r.PID) != opened.Session.NativeID {
			rejectedStarts++
			gone(t, r.PID)
			_, err := os.Stat(r.File)
			require.That(t, os.IsNotExist(err), "failed creation left its file: ", r.File)
		}
	}
	require.That(t, rejectedStarts == 1, "expected exactly one rejected writer", rejectedStarts)
}

// follow applies the patches a wire has read since its snapshot.
func follow(t *testing.T, w *wire, s *proto.Snapshot) {
	t.Helper()
	for _, ev := range w.events {
		if ev.Event != proto.EventSessionPatch {
			continue
		}
		var p proto.Patch
		require.NoError(t, json.Unmarshal(ev.Data, &p))
		if p.Revision <= s.Revision {
			continue
		}
		require.NoError(t, s.Apply(p))
	}
	w.events = nil
}

// Two clients on one running session, one joining mid-run, rebuild the same
// state from snapshot plus patches, equal to a fresh subscription.
func TestMidRunJoinerSeesSameState(t *testing.T) {
	f := setupProxy(t, 0)
	f.proxy(t, map[string]any{"stats_step": true})
	a, b, c := f.connect(t), f.connect(t), f.connect(t)
	i := a.create()
	sa := a.snapshot(i.Session)
	a.events = nil
	delta := func(text string) string {
		return `{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"` + text + `"}}`
	}
	f.control(t, i, `{"type":"agent_start"}`,
		`{"type":"message_end","message":{"role":"user","content":[{"type":"text","text":"JOIN_PROMPT"}],"timestamp":90}}`,
		delta("first "), delta("half "))
	for !strings.Contains(stringify(a.events), "half ") {
		a.read()
	}
	sb := b.snapshot(i.Session) // joins while the reply streams
	b.events = nil
	require.Thatf(t, sb.Meta.Busy && strings.Contains(stringify(sb.Items), "first half"), "joiner missed the run so far: %+v", sb.Meta)
	user := len(sa.Items)
	require.That(t, len(sb.Items) == user+2 && sb.Items[user].Role == "user" && sb.Items[user].Text == "JOIN_PROMPT", sb.Items)
	f.control(t, i, delta("second "), delta("half"),
		`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"first half second half"}],"stopReason":"stop","timestamp":91}}`,
		`{"type":"agent_settled"}`)
	// Stats and stable history arrive independently after busy clears. Wait
	// for both the proxy's next stats step and the native user cursor that
	// replaces the preview, not just whichever revision carries the stats.
	require.That(t, sa.Meta.Stats.ContextTokens != nil)
	settled := *sa.Meta.Stats.ContextTokens + 10000
	want := c.until(i.Session, 3*time.Second, func(s proto.Snapshot) bool {
		tokens := s.Meta.Stats.ContextTokens
		return !s.Meta.Busy && tokens != nil && *tokens == settled &&
			len(s.Items) == user+2 && s.Items[user].ID != sb.Items[user].ID
	})
	require.That(t, want.Items[user].Role == "user" && want.Items[user].Text == "JOIN_PROMPT" &&
		want.Items[user+1].Role == "assistant" && want.Items[user+1].ID == sb.Items[user+1].ID &&
		want.Items[user+1].Text == "first half second half", want.Items[user:])
	for _, r := range []struct {
		w *wire
		s *proto.Snapshot
	}{{a, &sa}, {b, &sb}} {
		r.w.call(proto.MethodDaemonInfo, nil, nil) // everything published before now has been read
		for _, p := range decodedWireEvents[proto.Patch](t, r.w.events, proto.EventSessionPatch) {
			require.NoError(t, r.s.Apply(p))
		}
		if r.s.Revision != want.Revision || !reflect.DeepEqual(stringify(*r.s), stringify(want)) {
			t.Fatalf("rebuilt state differs: revision %d want %d\n%s\n%s", r.s.Revision, want.Revision, stringify(r.s.Meta), stringify(want.Meta))
		}
	}
	if !strings.Contains(stringify(want.Items), "first half second half") {
		t.Fatal(stringify(want.Items))
	}
}
