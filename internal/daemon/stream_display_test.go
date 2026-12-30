package daemon

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

type streamBenchDriver struct {
	*drivertest.Fake
	binding driver.Binding
}

func (d *streamBenchDriver) Open(ctx context.Context, req driver.OpenRequest) (driver.Binding, error) {
	w, err := d.Fake.Open(ctx, req)
	d.binding = w
	return w, err
}

func codexDisplayHandle(t *testing.T) *handle {
	t.Helper()
	return workingDisplayHandle(t, "codex")
}

func workingDisplayHandle(t *testing.T, kind string) *handle {
	t.Helper()
	d := drivertest.New(drivertest.Config{Kind: kind, Namespace: "test"})
	reg, err := driver.NewRegistry(driver.Instance{ID: "cx", Kind: kind, Driver: d, Health: driver.Ready})
	require.NoError(t, err)
	h := &handle{s: &Server{backends: reg}}
	w, err := h.routes.controller.Open(t.Context(), reg, "cx", driver.OpenRequest{Epoch: 1, CWD: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = w.Close() })
	h.routes.writer, h.routes.epoch, h.routes.sending = w, 1, &routeInput{}
	return h
}

func TestStreamDisplayTurnOwnership(t *testing.T) {
	for _, tc := range []struct {
		kind    string
		unkeyed bool
	}{
		{"fake", true},
		{"pi", false}, // A recording format grants no unkeyed lifecycle.
	} {
		t.Run(tc.kind, func(t *testing.T) {
			d := &executionFake{
				Fake:   drivertest.New(drivertest.Config{Kind: tc.kind}),
				policy: driver.ExecutionPolicy{UnkeyedTurns: tc.unkeyed},
			}
			reg, err := driver.NewRegistry(driver.Instance{ID: "worker", Kind: tc.kind, Driver: d, Health: driver.Ready})
			require.NoError(t, err)
			h := &handle{s: &Server{backends: reg}}
			r := &h.routes
			w, err := r.controller.Open(t.Context(), reg, "worker", driver.OpenRequest{Epoch: 1, CWD: t.TempDir()})
			require.NoError(t, err)
			t.Cleanup(func() { _ = w.Close() })
			src := w.Source()
			r.writer, r.epoch = w, src.Epoch
			d.policy.UnkeyedTurns = !tc.unkeyed // Only the captured declaration matters.
			r.turns = map[string][]catalog.Operation{"": {{ID: "accepted"}}}
			require.That(t, !h.hasDisplayTurn(src, ""), "ACK without admitted start")
			r.unkeyedStarted = true
			require.That(t, h.hasDisplayTurn(src, "") == tc.unkeyed, "wrong unkeyed policy")
			require.That(t, !h.hasDisplayTurn(src, "other"), "uncorrelated turn")
			stale := src
			stale.Key.Namespace += "-other"
			require.That(t, !h.hasDisplayTurn(stale, ""), "different owner")
			r.epoch++
			require.That(t, !h.hasDisplayTurn(src, ""), "stale generation")
			r.epoch--
			r.unkeyedStarted = false
			r.turns = map[string][]catalog.Operation{"keyed": {{ID: "op"}}}
			require.That(t, h.hasDisplayTurn(src, "keyed"), "matching keyed acceptance")
			r.writer = nil
			require.That(t, !h.hasDisplayTurn(src, "keyed"), "no active writer")
		})
	}
}

func TestCodexContextBeforeReply(t *testing.T) {
	h := codexDisplayHandle(t)
	w := h.routes.writer
	used, window := 90, 100
	ev := driver.Event{Source: w.Source(), TurnID: "fast", Kind: driver.StatsUpdated, Display: &driver.DisplayUpdate{ContextTokens: &used, ContextWindow: &window}}
	h.displayUpdate(w, ev)
	h.finishDisplay(driver.Event{Source: w.Source(), TurnID: "fast", Kind: driver.HistoryStable, ItemID: "answer", HistoryFingerprint: "verified"})
	h.finishDisplay(driver.Event{Source: w.Source(), TurnID: "fast", Kind: driver.TurnEnded})
	h.applyRouteHistory(session.ProjectedSpan{History: driver.History{Through: "answer"}, Items: []session.Item{{ID: "answer", MessageIndex: 1}}}, true)
	h.routes.turns = map[string][]catalog.Operation{"other": {{ID: "other"}}}
	h.replayDisplay()
	require.That(t, h.routes.stream.turn == "fast" && h.state.Stats.ContextTokens == nil && len(h.s.contexts.rows) == 0, "display before matching acceptance")
	h.routes.sending = nil
	h.routes.turns = map[string][]catalog.Operation{"fast": {{ID: "op"}}}
	h.replayDisplay()
	require.That(t, h.routes.stream.turn == "", "verified history still marked partial after ACK")
	pct := h.state.Stats.ContextPercent
	require.That(t, pct != nil && *pct == 90, "lost context on early completion")
	var cold session.Stats
	h.s.contexts.restore(&cold, w.Source().Key, "verified")
	require.That(t, cold.ContextTokens != nil && *cold.ContextTokens == used, "missing verified reading")
}

func codexDisplayAttempt(t *testing.T, id string) (*handle, catalog.Operation) {
	t.Helper()
	h := codexDisplayHandle(t)
	return h, displayAttempt(t, h, id)
}

func displayAttempt(t *testing.T, h *handle, id string) catalog.Operation {
	t.Helper()
	w := h.routes.writer
	ctx := t.Context()
	index, err := catalog.Open("", backend.IndexFormat())
	require.NoError(t, err)
	t.Cleanup(func() { _ = index.Close() })
	h.s.index, h.s.ledger, h.s.ctx = index, index, ctx

	h.routes.presentation.read = evidenceLoading // keep unrelated presentation reads off the mailbox
	key := w.Source().Key
	logical, _, err := index.Observe(ctx, "cx", driver.Metadata{Key: key, CWD: "/fixture"})
	require.NoError(t, err)
	op, _, err := index.RegisterOperation(ctx, catalog.Operation{ID: id, LogicalID: logical.ID, Route: "route", Intent: "next"}, []byte("once"))
	require.NoError(t, err)
	op, err = index.AdvanceOperation(ctx, op.ID, "registered", "send_attempting", "", "")
	require.NoError(t, err)
	h.id, h.logicalID, h.phase = "session", logical.ID, proto.PhaseLive
	h.state.ID, h.source, h.availability = key.ID, "cx", "available"
	h.nativeRef = catalog.NativeRef{Key: key, Instance: h.source, Availability: h.availability}
	return op
}

func TestReceiptRetryPreservesStableHistory(t *testing.T) {
	h, op := codexDisplayAttempt(t, "retry-stable")
	InstallReviewFault(h.s, op.ID, "accepted")
	h.routes.history.reading = true
	h.routes.sending = &routeInput{op: op, member: h.nativeRef}
	h.finishRoute(h.routes.sending, driver.Receipt{State: driver.Accepted, Disposition: driver.Started, TurnID: "fast", MessageID: "user"}, "")
	require.That(t, h.routes.acceptedDebt != nil && h.routes.history.next == "")
	h.readRouteThrough("assistant") // HistoryStable overtakes receipt persistence.
	h.retryAccepted()
	require.That(t, h.routes.acceptedDebt == nil && h.routes.history.next == "assistant", h.routes.history.next)
}

func TestCodexDisplayReceiptRetry(t *testing.T) {
	h, op := codexDisplayAttempt(t, "write-failure")
	w := h.routes.writer
	InstallAcceptedWriteFailure(h.s)
	h.state.Model.ID = "previous-reroute"
	h.routes.history.reading = true // observe the bounded read queued behind an older one
	h.routes.sending = &routeInput{op: op, member: h.nativeRef}
	h.finishRoute(h.routes.sending, driver.Receipt{State: driver.Accepted, Disposition: driver.Started, TurnID: "fast", MessageID: "user"}, "")
	require.That(t, h.routes.history.next == "", "read before receipt persisted")
	d := h.routes.acceptedDebt
	require.That(t, d != nil && h.routes.sending == nil && len(h.routes.turns) == 0, "expected receipt retry")

	used := 123
	stats := driver.Event{Source: w.Source(), TurnID: "fast", Kind: driver.StatsUpdated, Display: &driver.DisplayUpdate{ContextTokens: &used}}
	for name, change := range map[string]func(*acceptedDebt){
		"writer":  func(d *acceptedDebt) { d.writer = nil },
		"epoch":   func(d *acceptedDebt) { d.epoch++ },
		"key":     func(d *acceptedDebt) { d.key.ID += "-other" },
		"turn":    func(d *acceptedDebt) { d.receipt.TurnID = "other" },
		"unknown": func(d *acceptedDebt) { d.receipt.State = driver.Unknown },
		"waiting": func(d *acceptedDebt) { d.mode = awaitLateReceipt },
		"lost":    func(d *acceptedDebt) { d.mode = lostReceipt },
	} {
		bad := *d
		change(&bad)
		h.routes.acceptedDebt = &bad
		h.displayUpdate(w, stats)
		require.That(t, h.routes.stream.turn == "", "buffered invalid receipt", name)
	}
	h.routes.acceptedDebt = d
	h.displayUpdate(w, stats)
	h.finishDisplay(driver.Event{Source: w.Source(), TurnID: "fast", Kind: driver.TurnEnded})
	require.That(t, h.state.Stats.ContextTokens == nil, "display before receipt persisted")
	h.routes.earlyEnd = map[string]driver.TurnOutcome{"fast": driver.TurnCompleted}
	h.retryAccepted()
	row, err := h.s.index.Operation(t.Context(), op.ID)
	require.NoError(t, err)
	require.That(t, h.routes.acceptedDebt == nil && row.State == "completed" && row.Receipt == "fast", row)
	require.That(t, h.state.Stats.ContextTokens != nil && *h.state.Stats.ContextTokens == used, "lost usage during receipt retry")
	require.That(t, h.state.Model.ID == "" && h.routes.history.next == "user", "retry skipped live ACK projection", h.state.Model.ID, h.routes.history.next)
}

func TestCodexContextBeforeHistoryReadback(t *testing.T) {
	h, op := codexDisplayAttempt(t, "op")
	w, index, ctx := h.routes.writer, h.s.index, t.Context()
	p := &peer{ctx: t.Context(), out: make(chan outgoing, 8)}
	h.subscribeTestPeer(p, proto.SessionRef{})
	partial := func() bool {
		t.Helper()
		r := h.sessionRead(p, w.Source().Epoch)
		require.That(t, r.snap.Revision != 0 && !r.snap.Meta.Busy, "expected an idle, readable snapshot")
		return r.stamp.partial
	}
	used, in, out := 321, 298, 23
	h.displayUpdate(w, driver.Event{Source: w.Source(), TurnID: "fast", Kind: driver.StatsUpdated, Display: &driver.DisplayUpdate{ContextTokens: &used, InputTokens: &in, OutputTokens: &out}})
	h.finishDisplay(driver.Event{Source: w.Source(), TurnID: "fast", Kind: driver.HistoryStable, ItemID: "answer", HistoryFingerprint: "verified"})
	h.finishDisplay(driver.Event{Source: w.Source(), TurnID: "fast", Kind: driver.TurnEnded})
	h.routes.earlyEnd = map[string]driver.TurnOutcome{"fast": driver.TurnCompleted}
	op, err := index.AdvanceOperation(ctx, op.ID, "send_attempting", "accepted", "fast", "")
	require.NoError(t, err)
	h.routes.sending = nil
	require.That(t, h.trackAccepted(op, "fast"), "missing early settlement")
	op, err = index.Operation(ctx, op.ID)
	require.NoError(t, err)
	require.That(t, op.State == "completed" && partial(), "receipt is not history confirmation")
	require.That(t, h.state.Stats.ContextTokens != nil && *h.state.Stats.ContextTokens == used, "lost terminal usage")
	readback := func(id string) {
		h.applyRouteHistory(session.ProjectedSpan{History: driver.History{Through: id}, Items: []session.Item{{ID: id, MessageIndex: 1}}, MessageCount: 1}, true)
	}
	readback("previous")
	require.That(t, partial(), "unrelated readback cleared pending history")
	readback("answer")
	require.That(t, !partial(), "settled history still marked partial")
	v := h.working.View()
	require.That(t, !v.Active && v.Input == 298 && v.Output == 23, v)
}

func TestCodexContextBeforeReadback(t *testing.T) {
	h := codexDisplayHandle(t)
	w := h.routes.writer
	used := 321
	h.displayUpdate(w, driver.Event{Source: w.Source(), TurnID: "fast", Kind: driver.StatsUpdated, Display: &driver.DisplayUpdate{ContextTokens: &used}})
	h.finishDisplay(driver.Event{Source: w.Source(), TurnID: "fast", Kind: driver.HistoryStable, ItemID: "answer"})
	h.finishDisplay(driver.Event{Source: w.Source(), TurnID: "other", Kind: driver.TurnEnded})
	h.routes.sending = nil
	h.routes.turns = map[string][]catalog.Operation{"fast": {{ID: "op"}}}
	item := session.Item{ID: "answer"}
	h.state.Items = []session.Item{item}
	h.replayDisplay()
	require.That(t, h.state.Stats.ContextTokens != nil && *h.state.Stats.ContextTokens == used, "missing replay")
	require.That(t, !h.routes.stream.ended(), "unrelated terminal ended the stream")
	h.finishDisplay(driver.Event{Source: w.Source(), TurnID: "fast", Kind: driver.TurnEnded})
	require.That(t, h.routes.stream.turn == "fast", "provisional item confirmed history")
	h.applyRouteHistory(session.ProjectedSpan{}, true)
	require.That(t, h.routes.stream.turn == "fast", "empty readback confirmed history")
	item.MessageIndex = 1
	h.applyRouteHistory(session.ProjectedSpan{History: driver.History{Through: item.ID}, Items: []session.Item{item}}, true)
	require.That(t, h.routes.stream.turn == "", "verified history still marked partial")
}

func acceptedCodexDisplay(t *testing.T) *handle {
	t.Helper()
	h := codexDisplayHandle(t)
	h.routes.sending = nil
	h.routes.turns = map[string][]catalog.Operation{"t": {{ID: "op"}}}
	return h
}

func TestStreamScopedItemBoundaries(t *testing.T) {
	h := acceptedCodexDisplay(t)
	src := h.routes.writer.Source()
	e := driver.Event{Source: src, TurnID: "t", Kind: driver.ToolUpdated, ItemID: "call", Display: &driver.DisplayUpdate{ToolName: "bash", Command: "ls"}}
	h.routes.nativeMutation.Store(true)
	h.displayUpdate(h.routes.writer, e)
	require.That(t, len(h.state.Items) == 0, "stream published during mutation")
	h.routes.nativeMutation.Store(false)
	h.replayDisplay()
	require.That(t, len(h.state.Items) == 1, h.state.Items)
	v := h.state.Items[0]
	require.That(t, v.ID == "call" && v.ToolID == "call" &&
		string(v.Arguments) == `{"command":"ls"}`, v)
	e.Kind, e.Display = driver.UserUpdated, &driver.DisplayUpdate{Images: []driver.Image{{MIMEType: "image/png", Data: "data"}}}
	i, _ := h.streamItem(e)
	require.That(t, i < 0, "user update overwrote a tool with the same native ID")
	e.ItemID = "user"
	h.displayUpdate(h.routes.writer, e)
	require.That(t, len(h.state.Items) == 2 && h.state.Items[1].Role == "user", h.state.Items)
	images := h.state.Items[1].Images
	require.That(t, len(images) == 1 && images[0].MimeType == "image/png" && images[0].Data == "data", images)
}

func TestCodexWorkerStream(t *testing.T) {
	h := acceptedCodexDisplay(t)
	w := h.routes.writer
	for _, status := range []string{"running", "completed"} {
		done := status == "completed"
		details := `{"kind":"worker-ui","tasks":[{"status":"` + status + `"}]}`
		d := &driver.DisplayUpdate{ToolName: "worker", DisplayOnly: true, Arguments: []byte(`{"title":"spawnAgent"}`), Details: []byte(details), Finished: done}
		h.displayUpdate(w, driver.Event{Source: w.Source(), TurnID: "t", ItemID: "call", Kind: driver.ToolUpdated, Display: d})
		require.That(t, len(h.snapshot.Items) == 1 && h.routes.stream.bytes == len(details)+len(d.Arguments), h.routes.stream)
		it := h.snapshot.Items[0]
		require.That(t, it.ID == "call" && it.Role == "tool" && it.ToolName == "worker" && it.ToolID == "" && it.Running != done && it.HasResult == done, it)
		require.That(t, string(it.Details) == details && string(it.Arguments) == string(d.Arguments), it)
		if done {
			window := &transcriptWindow{budget: defaultHistoryBytes, lazyToolDetails: true}
			summary, _ := h.windowItem(0, window.budget, window)
			require.That(t, summary.ToolSummary && summary.ToolHint == "spawnAgent", summary)
		}
	}
}

func TestCodexWorkerClippedCompletion(t *testing.T) {
	h := acceptedCodexDisplay(t)
	w := h.routes.writer
	e := driver.Event{Source: w.Source(), TurnID: "t", ItemID: "call", Kind: driver.ToolUpdated, Display: &driver.DisplayUpdate{ToolName: "worker", DisplayOnly: true, Details: []byte(`{"kind":"worker-ui"}`)}}
	h.displayUpdate(w, e)
	e.Text = "\n[output truncated]"
	e.Display = &driver.DisplayUpdate{ToolName: "worker", DisplayOnly: true, Finished: true}
	h.displayUpdate(w, e)
	require.That(t, len(h.snapshot.Items) == 1 && h.routes.stream.bytes == len(e.Text), "unexpected rows or budget")
	it := h.snapshot.Items[0]
	require.That(t, it.ToolID == "" && !it.Running && it.HasResult && it.Text == e.Text && len(it.Details) == 0, it)
}

func TestCodexLiveProjection(t *testing.T) {
	h := codexDisplayHandle(t)
	w := h.routes.writer
	user := driver.Event{Source: w.Source(), TurnID: "t", ItemID: "u", Kind: driver.UserUpdated, Text: "hello", Display: &driver.DisplayUpdate{}}
	h.displayUpdate(w, user)
	in, out, used, limit := 31, 4, 35, 100
	h.displayUpdate(w, driver.Event{Source: w.Source(), TurnID: "t", Kind: driver.StatsUpdated, Display: &driver.DisplayUpdate{InputTokens: &in, ContextTokens: &used, ContextWindow: &limit}})
	require.That(t, len(h.state.Items) == 0 && !h.working.Active && h.state.Stats.ContextTokens == nil, "displayed before acceptance")
	h.routes.sending = nil
	h.routes.turns = map[string][]catalog.Operation{"t": {{ID: "op"}}}
	h.beginRouteWork("t")
	h.replayDisplay()
	started := h.working.Started
	h.routes.turns["t"] = append(h.routes.turns["t"], catalog.Operation{ID: "steer"})
	h.beginRouteWork("t")
	h.displayUpdate(w, user)
	h.displayUpdate(w, driver.Event{Source: w.Source(), TurnID: "t", ItemID: "a", Kind: driver.MessageUpdated, Text: "answer", Display: &driver.DisplayUpdate{}})
	require.That(t, h.snapshot.Meta.Working.Output == 2, "missing live estimate")
	h.displayUpdate(w, driver.Event{Source: w.Source(), TurnID: "t", Kind: driver.StatsUpdated, Display: &driver.DisplayUpdate{OutputTokens: &out}})
	h.replayDisplay()
	rows := h.snapshot.Items
	require.That(t, len(rows) == 2 && rows[0].Role == "user" && rows[0].Text == "hello" && rows[1].Role == "assistant", rows)
	v := h.snapshot.Meta.Working
	require.That(t, v.Active && v.Started == started && v.Input == 31 && v.Output == 4, v)
	h.applyRouteHistory(session.ProjectedSpan{Items: []session.Item{{ID: "u", Role: "user", Text: "hello"}, {ID: "a", Role: "assistant", Text: "final"}}}, true)
	require.That(t, len(h.state.Items) == 2 && h.state.Items[1].Text == "final", h.state.Items)
	st := h.snapshot.Meta.Stats
	require.That(t, st.ContextPercent != nil && *st.ContextPercent == 35 && st.ContextWindow == 100,
		"lost usage after replay or history refresh", st)
	zero := 0
	h.displayUpdate(w, driver.Event{Source: w.Source(), TurnID: "t", Kind: driver.StatsUpdated, Display: &driver.DisplayUpdate{ContextTokens: &zero}})
	st = h.snapshot.Meta.Stats
	require.That(t, st.ContextPercent == nil && st.ContextWindow == 0 && st.ContextTokens != nil && *st.ContextTokens == 0,
		"used stale window or dropped explicit zero", st)
	h.endRouteWork()
	ended := h.working.View()
	require.That(t, !ended.Active && ended.Present && !ended.Ended.IsZero() && ended.Output == 4, ended)
}

func TestWorkingCallEvidence(t *testing.T) {
	for _, tc := range []struct {
		kind  string
		floor int
	}{{"agy", 0}, {"codex", 1}} {
		t.Run(tc.kind, func(t *testing.T) {
			h := workingDisplayHandle(t, tc.kind)
			w := h.routes.writer
			h.routes.sending = nil
			for i, turn := range []string{"unknown", "one", "multiple"} {
				h.routes.turns = map[string][]catalog.Operation{turn: {{ID: turn}}}
				h.beginRouteWork(turn)
				require.That(t, h.working.Turn == tc.floor, "initial count", h.working.Turn)
				out := 12
				h.displayUpdate(w, driver.Event{Source: w.Source(), TurnID: turn, Kind: driver.StatsUpdated,
					Display: &driver.DisplayUpdate{ModelCalls: i, OutputTokens: &out}})
				v := h.snapshot.Meta.Working
				require.That(t, v.Active && v.Turn == max(tc.floor, i) && v.Output == 12, "active", v)
				h.endRouteWork()
				done := h.working.View()
				require.That(t, !done.Active && done.Present && done.Turn == v.Turn && done.Output == 12, "settled", done)
			}
		})
	}
}

func TestCodexWorkingCallProgress(t *testing.T) {
	h := codexDisplayHandle(t)
	w := h.routes.writer
	stats := func(turn string, calls, in, out int) {
		h.displayUpdate(w, driver.Event{Source: w.Source(), TurnID: turn, Kind: driver.StatsUpdated,
			Display: &driver.DisplayUpdate{ModelCalls: calls, InputTokens: &in, OutputTokens: &out}})
	}
	stats("a", 1, 30, 7)
	stats("a", 2, 40, 14)
	h.routes.sending = nil
	h.routes.turns = map[string][]catalog.Operation{"a": {{ID: "first"}}}
	h.beginRouteWork("a")
	h.replayDisplay()
	start := h.working.Started
	h.routes.turns["a"] = append(h.routes.turns["a"], catalog.Operation{ID: "steer"})
	h.beginRouteWork("a")
	h.replayDisplay()
	v := h.working.View()
	require.That(t, v.Turn == 2 && v.Input == 40 && v.Output == 14 && v.Started == start, "replay or steer changed usage", v)
	for _, id := range []string{"tool1", "tool2"} {
		h.displayUpdate(w, driver.Event{Source: w.Source(), TurnID: "a", ItemID: id, Kind: driver.ToolUpdated, Display: &driver.DisplayUpdate{ToolName: "bash"}})
	}
	v = h.snapshot.Meta.Working
	require.That(t, v.Turn == 2 && v.Output == 14, "parallel tools counted as calls", v)
	stats("a", 3, 63, 35)
	h.endRouteWork()
	v = h.working.View()
	require.That(t, !v.Active && v.Turn == 3 && v.Output == 35 && v.Input == 63, "wrong settled usage", v)
	h.routes.turns = map[string][]catalog.Operation{"b": {{ID: "next"}}}
	h.beginRouteWork("b")
	stats("b", 1, 71, 4)
	v = h.snapshot.Meta.Working
	require.That(t, v.Active && v.Turn == 1 && v.Output == 4 && v.Input == 71, "usage leaked from last run", v)
}

func TestCodexWorkingThinkingTracksAcceptedTurn(t *testing.T) {
	h := codexDisplayHandle(t)
	h.routes.sending = nil
	h.routes.active = "r"
	h.routes.activeThinking = "high"
	h.routes.turns = map[string][]catalog.Operation{"a": {{ID: "first"}}}
	h.beginRouteWork("a")
	m := h.meta()
	require.That(t, m.Thinking == "high" && m.ActiveThinking == "high", m.Thinking, m.ActiveThinking)
	h.endRouteWork()
	h.routes.activeThinking = ""
	h.routes.turns = map[string][]catalog.Operation{"b": {{ID: "next"}}}
	h.beginRouteWork("b")
	require.That(t, h.meta().Thinking == "", "inherited unrelated effort")
}

func TestStreamWindowCapturedSnapshotsAndPatches(t *testing.T) {
	h := acceptedCodexDisplay(t)
	w := h.routes.writer
	h.state.Items = []session.Item{{ID: "stable", Role: "assistant", Text: "history", MessageIndex: 1}}
	h.routes.stableN = 1
	p := &peer{ctx: t.Context(), out: make(chan outgoing, 2)}
	client := h.subscribeTestPeer(p, proto.SessionRef{})
	check := func() proto.Patch {
		t.Helper()
		require.That(t, len(p.out) == 1, "expected one patch")
		patch := receiveWindowPatch(t, p)
		require.NoError(t, client.Apply(patch))
		require.That(t, string(marshal(client.Items)) == string(marshal(h.snapshot.Items)), "patch lost a stream edit")
		return patch
	}
	send := func(id, text string) {
		h.displayUpdate(w, driver.Event{Source: w.Source(), TurnID: "t", Kind: driver.MessageUpdated, ItemID: id, Text: text, Display: &driver.DisplayUpdate{}})
	}
	send("a", "first")
	check()
	send("b", "second")
	check()
	held := h.snapshot
	send("stable", "conflict")
	require.That(t, len(p.out) == 0 && h.snapshot.Items[0].Text == "history")
	send("a", "first!")
	check()
	send("a", "first!!")
	patch := check()
	require.That(t, len(patch.Deltas) == 1 && patch.Deltas[0].Index == 1 && patch.Deltas[0].Text == "!")
	send("a", "corrected")
	patch = check()
	require.That(t, patch.Items != nil && patch.Items.Start == 1)
	beforeReplay := h.snapshot
	h.routes.stream.rows[0].Text = "corrected!"
	h.routes.stream.rows[1].Text = "new"
	h.replayDisplay()
	h.publish()
	patch = check()
	require.That(t, len(patch.Deltas) == 1 && patch.Items != nil && patch.Items.Start == 2)
	require.That(t, held.Items[1].Text == "first" && held.Items[2].Text == "second", "live update mutated captured rows")
	require.That(t, beforeReplay.Items[1].Text == "corrected" && beforeReplay.Items[2].Text == "second", "replay mutated captured rows")
}

func TestStreamWindowRetainsActiveAndVerifiedItems(t *testing.T) {
	for _, delayed := range []bool{false, true} {
		h := codexDisplayHandle(t)
		w := h.routes.writer
		h.routes.stableN = 1
		h.state.Items = []session.Item{{Role: "assistant", ID: "verified", Text: "immutable", MessageIndex: 1}}
		accept := func() {
			h.routes.sending = nil
			h.routes.turns = map[string][]catalog.Operation{"t": {{ID: "op"}}}
			h.replayDisplay()
		}
		if !delayed {
			accept()
		}
		send := func(id string, kind driver.EventKind, text string) {
			h.displayUpdate(w, driver.Event{Source: w.Source(), TurnID: "t", Kind: kind, ItemID: id, Text: text, Display: &driver.DisplayUpdate{ToolName: "bash"}})
		}
		send("active", driver.ToolUpdated, "running")
		for i := range 255 {
			send(strconv.Itoa(i), driver.MessageUpdated, "progress")
		}
		old := h.snapshot
		send("steer", driver.UserUpdated, "latest")
		send("response", driver.MessageUpdated, "reply")
		if delayed {
			require.That(t, len(h.state.Items) == 1, "premature output")
			accept()
		} else {
			require.That(t, len(old.Items) == 257 && old.Items[2].ID == "0" && old.Items[256].ID == "254", "modified prior snapshot")
		}
		for range 2 {
			items := h.state.Items
			n := len(items)
			require.That(t, n >= 4 && n <= 257 && len(h.routes.stream.rows) <= 256)
			require.That(t, items[0].Text == "immutable" && items[1].ID == "active" && items[1].Running && items[n-2].Text == "latest" && items[n-1].Text == "reply", "stale stream", delayed, n, items[n-1].ID)
			h.replayDisplay()
		}
	}
}

func TestStreamWindowPreservesMessagesAcrossLargeTools(t *testing.T) {
	h := acceptedCodexDisplay(t)
	w := h.routes.writer
	send := func(id string, kind driver.EventKind, text string) {
		d := &driver.DisplayUpdate{Finished: true}
		if kind == driver.ToolUpdated {
			d.ToolName, d.Command = "bash", "build"
		}
		h.displayUpdate(w, driver.Event{Source: w.Source(), TurnID: "t", Kind: kind, ItemID: id, Text: text, Display: d})
	}
	send("u", driver.UserUpdated, "prompt")
	send("a", driver.MessageUpdated, "checking")
	output := strings.Repeat("界", (1<<20)/3)
	for i := range 4 {
		send(strconv.Itoa(i), driver.ToolUpdated, output)
	}
	send("z", driver.MessageUpdated, "reply")
	for range 2 {
		items := h.state.Items
		require.That(t, len(items) == 7 && items[0].Text == "prompt" && items[1].Text == "checking" && items[6].Text == "reply", "lost conversation around large tools", len(items))
		for i, tool := range items[2:6] {
			require.That(t, tool.ID == strconv.Itoa(i) && tool.HasResult && !tool.Running && string(tool.Arguments) == `{"command":"build"}`, "lost tool", i)
		}
		require.That(t, strings.HasPrefix(items[2].Text, "界") && strings.HasSuffix(items[2].Text, "[output truncated]") && items[5].Text == output, "wrong preview reclaimed")
		total := 0
		for _, row := range h.routes.stream.rows {
			total += displayBytes(row)
		}
		require.That(t, total == h.routes.stream.bytes && total <= streamBytes, total)
		h.replayDisplay()
	}
}

func TestStreamWindowReplacesGrowingRowAtByteLimit(t *testing.T) {
	h := acceptedCodexDisplay(t)
	w := h.routes.writer
	send := func(id, text string) {
		h.displayUpdate(w, driver.Event{Source: w.Source(), TurnID: "t", Kind: driver.MessageUpdated, ItemID: id, Text: text, Display: &driver.DisplayUpdate{}})
	}
	payload := strings.Repeat("x", 1<<20)
	for _, id := range []string{"a", "b", "c", "d"} {
		send(id, payload)
	}
	send("d", payload+"!")
	send("e", "latest")
	for range 2 {
		items := h.state.Items
		require.That(t, len(items) == 4 && items[0].ID == "b" && items[2].Text == payload+"!" && items[3].Text == "latest")
		require.That(t, h.routes.stream.bytes == 3*len(payload)+1+len("latest"))
		h.replayDisplay()
	}
}
