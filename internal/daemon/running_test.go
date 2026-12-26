//go:build linux

package daemon_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

type runningFakeDriver struct {
	*captureRouteFake
}

type runningFakeBinding struct {
	driver.Binding
}

func (runningFakeBinding) Commands(context.Context) ([]driver.Command, error) {
	return []driver.Command{{Name: "ping", Source: "fake"}}, nil
}

func (b runningFakeBinding) ConfirmIdle(ctx context.Context) (bool, error) {
	return b.Binding.(driver.IdleChecker).ConfirmIdle(ctx)
}

func (b runningFakeBinding) SendWritten(ctx context.Context, in driver.Input, written chan<- struct{}) (driver.Receipt, error) {
	return b.Binding.(driver.WriteBarrier).SendWritten(ctx, in, written)
}

func (b runningFakeBinding) ReadLiveHistory(ctx context.Context, after string) (driver.History, error) {
	return b.Binding.(driver.LiveHistoryReader).ReadLiveHistory(ctx, after)
}

func (b runningFakeBinding) LiveModels(ctx context.Context, list *driver.ModelList) ([]driver.RouteModel, error) {
	return b.Binding.(driver.LiveCatalog).LiveModels(ctx, list)
}

func (*runningFakeDriver) ExecutionPolicy() driver.ExecutionPolicy {
	return driver.ExecutionPolicy{RetireUnwatched: true}
}

func (d *runningFakeDriver) Open(ctx context.Context, req driver.OpenRequest) (driver.Binding, error) {
	b, err := d.captureRouteFake.Open(ctx, req)
	if err != nil {
		return nil, err
	}
	return runningFakeBinding{b}, nil
}

func newRunningFakeDaemonKind(t *testing.T, kind string, edit ...func(*daemon.Config)) (fixture, *runningFakeDriver, string) {
	t.Helper()
	fk := drivertest.New(drivertest.Config{
		Kind:      kind,
		Namespace: "running",
		Models:    []driver.Model{{Provider: "p", ID: "m"}},
	})
	drv := &runningFakeDriver{&captureRouteFake{Fake: fk, opened: make(chan driver.Binding, 8)}}
	reg, err := driver.NewRegistry(driver.Instance{
		ID:           kind,
		Kind:         kind,
		Driver:       drv,
		Health:       driver.Ready,
		Capabilities: driver.Capabilities{Commands: true},
	})
	require.NoError(t, err)
	opts := append([]func(*daemon.Config){func(c *daemon.Config) { c.Backends = reg }}, edit...)
	f := newWireDaemon(t, opts...)
	w := f.connect(t)
	pv := callResult[proto.ModelsPreviewResult](w, proto.MethodModelsPreview, nil)
	require.That(t, len(pv.Routes) == 1, pv)
	return f, drv, pv.Routes[0].RouteID
}

func newRunningFakeDaemon(t *testing.T, edit ...func(*daemon.Config)) (fixture, *runningFakeDriver, string) {
	t.Helper()
	return newRunningFakeDaemonKind(t, "fake", edit...)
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
	draft := blankDraft(t, w, "blank-model")
	w.piRoute = draft.RouteID
	i := callResult[proto.SessionOpened](w, proto.MethodSessionNew, draft).Session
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
	delay := time.Millisecond
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("timed out: " + what)
		}
		time.Sleep(delay)
		delay = min(delay*2, 10*time.Millisecond)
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
	t.Parallel()
	f, drv, route := newRunningFakeDaemon(t)
	a, b := f.connect(t), f.connect(t)
	i := callResult[proto.SessionOpened](a, proto.MethodSessionNew, proto.SessionNewParams{CreationID: "c1", RouteID: route, Cwd: f.root}).Session
	op := callResult[proto.OperationStatus](a, proto.MethodSessionSubmit, proto.SubmitParams{Session: i.Session, RouteID: route, OperationID: "t1", Intent: "next", Text: "first turn"})
	bind := <-drv.opened
	require.NoError(t, drv.Emit(bind, driver.Event{Kind: driver.TurnEnded, TurnID: op.NativeReceipt, Outcome: driver.TurnCompleted}))
	a.waitCompleted(t, &op, op.OperationID, 3*time.Second, "turn settled")
	a.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session, Force: true}, nil)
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

// Wire-level cold view reopen & explicit unsubscribe without starting a writer
// (ColdGrace timer expiry and reconnect grace are verified in synctest by TestColdViewGraceAndReopenTimers).
func TestColdViewGraceAndReopen(t *testing.T) {
	t.Parallel()
	f, drv, _ := newRunningFakeDaemon(t)
	drv.Seed("s1", f.root, "u1", []driver.Record{{ID: "u1", Role: "user", Text: "saved prompt"}})
	a, b := f.connect(t), f.connect(t)
	var logicalID string
	waitFor(t, 3*time.Second, "discovered seeded session", func() bool {
		list := callResult[proto.SessionsListResult](a, proto.MethodSessionsList, proto.SessionsListParams{Refresh: true})
		if len(list.Sessions) == 1 {
			logicalID = list.Sessions[0].LogicalID
			return true
		}
		return false
	})
	opened := callResult[proto.SessionOpened](a, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: logicalID})
	ref := proto.SessionRef{Session: opened.Session.Session}
	s := a.snapshot(ref.Session)
	require.Thatf(t, s.Meta.Phase == proto.PhaseCold && len(s.Items) != 0, "%+v", s.Meta)
	// A second client opening the same cold session joins the same view.
	again := callResult[proto.SessionOpened](b, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: logicalID})
	require.That(t, again.Session.Session == ref.Session, "re-open while watched created a second view")
	// Dropping one connection leaves the view present during reconnect grace.
	a.c.CloseNow()
	waitFor(t, 3*time.Second, "connection detached during reconnect grace", func() bool {
		n, present := f.s.SubscriberCount(ref.Session)
		return present && n == 0
	})
	b.snapshot(ref.Session)
	// Explicit unsubscribe drops it at once; reopening by logical ID works again.
	b.call(proto.MethodSessionUnsubscribe, ref, nil)
	b.fails(proto.CodeNotFound, proto.MethodSessionSubscribe, ref)
	reopened := callResult[proto.SessionOpened](b, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: logicalID})
	require.That(t, reopened.Session.Phase == proto.PhaseCold && drv.Counts().Opened == 0, "history views started a writer")
}

// Leaving a session neither bypasses nor starts the writer's idle timeout
// (IdleTimeout busy/settlement timers are verified in synctest by TestUnsubscribeRespectsIdleTimeoutTimers).
func TestUnsubscribeRespectsIdleTimeout(t *testing.T) {
	t.Parallel()
	t.Run("disabled", func(t *testing.T) {
		t.Parallel()
		f, drv, route := newRunningFakeDaemon(t)
		a := f.connect(t)
		i := callResult[proto.SessionOpened](a, proto.MethodSessionNew, proto.SessionNewParams{CreationID: "c1", RouteID: route, Cwd: f.root}).Session
		ref := proto.SessionRef{Session: i.Session}
		a.snapshot(i.Session)
		a.call(proto.MethodSessionUnsubscribe, ref, nil)
		require.That(t, f.s.UnwatchedWriterRetained(i.Session), "unsubscribe bypassed disabled idle timeout")
		a.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session}, nil)
		a.fails(proto.CodeNotFound, proto.MethodSessionSubscribe, ref)
		require.That(t, drv.Counts().Writers == 0, drv.Counts())
	})
	t.Run("disconnect", func(t *testing.T) {
		t.Parallel()
		f, drv, route := newRunningFakeDaemon(t)
		a, b := f.connect(t), f.connect(t)
		i := callResult[proto.SessionOpened](a, proto.MethodSessionNew, proto.SessionNewParams{CreationID: "c1", RouteID: route, Cwd: f.root}).Session
		a.snapshot(i.Session)
		a.c.CloseNow()
		waitFor(t, 3*time.Second, "subscriber detached", func() bool {
			n, present := f.s.SubscriberCount(i.Session)
			return present && n == 0
		})
		l := liveList(b)
		require.Thatf(t, len(l) == 1 && drv.Counts().Writers == 1, "dropped connection stopped the session: %+v", l)
		b.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session}, nil)
	})
}

// sessions.live carries the current run's daemon-clock start, so a client
// that does not subscribe to the session can still show elapsed time.
func TestLiveWorkingStartedAt(t *testing.T) {
	t.Parallel()
	f, drv, route := newRunningFakeDaemonKind(t, "codex")
	a, b := f.connect(t), f.connect(t)
	i := callResult[proto.SessionOpened](a, proto.MethodSessionNew, proto.SessionNewParams{CreationID: "c1", RouteID: route, Cwd: f.root}).Session
	a.snapshot(i.Session)
	started := func() int64 {
		live := liveList(b)
		require.That(t, len(live) == 1 && live[0].Session == i.Session, live)
		return live[0].WorkingStartedAt
	}
	v := started()
	require.Thatf(t, v == 0, "idle session reports a run start: %d", v)
	op := callResult[proto.OperationStatus](a, proto.MethodSessionSubmit, proto.SubmitParams{Session: i.Session, RouteID: route, OperationID: "work-1", Intent: "next", Text: "go"})
	bind := <-drv.opened
	require.NoError(t, drv.Emit(bind, driver.Event{Kind: driver.TurnStarted, TurnID: op.NativeReceipt, Display: &driver.DisplayUpdate{}}))
	s := a.until(i.Session, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Working.Active })
	want := s.Meta.Working.Started.UnixMilli()
	waitFor(t, 3*time.Second, "live start", func() bool { return started() == want })
	require.Thatf(t, want > 0 && s.Meta.WorkingStartedAt == want, "snapshot start %d, working %d", s.Meta.WorkingStartedAt, want)
	// Observe a new streamed reply, not just the unchanged clock.
	require.NoError(t, drv.Emit(bind, driver.Event{Kind: driver.MessageUpdated, TurnID: op.NativeReceipt, ItemID: "msg-1", Text: "x"}))
	s = a.until(i.Session, 3*time.Second, func(s proto.Snapshot) bool {
		return len(s.Items) > 0 && s.Items[len(s.Items)-1].Role == "assistant" && s.Items[len(s.Items)-1].Text == "x"
	})
	v = started()
	require.Thatf(t, s.Meta.Working.Active && s.Meta.WorkingStartedAt == want && v == want, "snapshot/live start %d/%d, want %d", s.Meta.WorkingStartedAt, v, want)
	require.NoError(t, drv.Emit(bind, driver.Event{Kind: driver.TurnEnded, TurnID: op.NativeReceipt, Outcome: driver.TurnCompleted}))
	waitFor(t, 3*time.Second, "start cleared after the run", func() bool { return started() == 0 })
}

// session.close stops Pi for everyone. A saved, watched session becomes a
// view (covered in TestStreamSharedSnapshotAndDialog); an unwatched one is
// dropped; an unsaved one is closed for its subscribers and leaves no file.
func TestCloseOutcomes(t *testing.T) {
	t.Parallel()
	t.Run("saved-unwatched", func(t *testing.T) {
		f, drv, route := newRunningFakeDaemon(t)
		a := f.connect(t)
		i := callResult[proto.SessionOpened](a, proto.MethodSessionNew, proto.SessionNewParams{CreationID: "c1", RouteID: route, Cwd: f.root}).Session
		a.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session}, nil)
		a.fails(proto.CodeNotFound, proto.MethodSessionSubscribe, proto.SessionRef{Session: i.Session})
		require.That(t, drv.Counts().Writers == 0, drv.Counts())
	})
	t.Run("unsaved", func(t *testing.T) {
		f := setupPi(t, 0, blankPi)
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
		f := setupPi(t, 0, blankPi)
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
		f := setupPi(t, 0, blankPi)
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
	t.Parallel()
	f := setupPi(t, 30*time.Millisecond, blankPi)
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
	t.Parallel()
	f := setupPi(t, 0, blankPi)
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
	f := setupRPCOverrides(t, 0)
	f.overrideRPC(t, map[string]any{"stats_step": true})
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
	// for both the next stats step and the native user cursor that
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
		if r.s.Revision != want.Revision || stringify(*r.s) != stringify(want) {
			t.Fatalf("rebuilt state differs: revision %d want %d\n%s\n%s", r.s.Revision, want.Revision, stringify(r.s.Meta), stringify(want.Meta))
		}
	}
}
