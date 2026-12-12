package daemon

import (
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func codexDisplayHandle(t *testing.T) *handle {
	t.Helper()
	d := drivertest.New(drivertest.Config{Kind: "codex", Namespace: "test"})
	reg, err := driver.NewRegistry(driver.Instance{ID: "cx", Kind: "codex", Driver: d, Health: driver.Ready})
	require.NoError(t, err)
	h := &handle{s: &Server{backends: reg}}
	w, err := h.routes.controller.Open(t.Context(), reg, "cx", driver.OpenRequest{Epoch: 1, CWD: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = w.Close() })
	h.routes.writer, h.routes.epoch, h.routes.sending = w, 1, &routeInput{}
	return h
}

func TestCodexContextBeforeReply(t *testing.T) {
	h := codexDisplayHandle(t)
	w := h.routes.writer
	used, window := 90, 100
	ev := driver.Event{Source: w.Source(), TurnID: "fast", Kind: driver.StatsUpdated, Display: &driver.DisplayUpdate{ContextTokens: &used, ContextWindow: &window}}
	h.displayUpdate(w, ev)
	h.finishDisplay(driver.Event{Source: w.Source(), TurnID: "fast", Kind: driver.HistoryStable, HistoryFingerprint: "verified"})
	h.finishDisplay(driver.Event{Source: w.Source(), TurnID: "fast", Kind: driver.TurnEnded})
	require.That(t, h.state.Stats.ContextTokens == nil && len(h.s.contexts.rows) <= 0, "display before acceptance")
	h.routes.sending = nil
	h.routes.turns = map[string][]catalog.Operation{"fast": {{ID: "op"}}}
	h.replayDisplay()
	if pct := h.state.Stats.ContextPercent; pct == nil || *pct != 90 {
		t.Fatal("lost context on early completion")
	}
	var cold session.Stats
	h.s.contexts.restore(&cold, w.Source().Key, "verified")
	require.That(t, cold.ContextTokens != nil && *cold.ContextTokens == used, "missing verified reading")
}

func TestCodexWorkerStream(t *testing.T) {
	h := codexDisplayHandle(t)
	w := h.routes.writer
	h.routes.sending = nil
	h.routes.turns = map[string][]catalog.Operation{"t": {{ID: "op"}}}
	for _, status := range []string{"running", "completed"} {
		done := status == "completed"
		details := `{"kind":"worker-ui","tasks":[{"status":"` + status + `"}]}`
		d := &driver.DisplayUpdate{ToolName: "worker", Arguments: []byte(`{"title":"spawnAgent"}`), Details: []byte(details), Finished: done}
		h.displayUpdate(w, driver.Event{Source: w.Source(), TurnID: "t", ItemID: "call", Kind: driver.ToolUpdated, Display: d})
		require.That(t, len(h.snapshot.Items) == 1 && h.routes.stream.bytes == len(details)+len(d.Arguments), h.routes.stream)
		it := h.snapshot.Items[0]
		require.That(t, it.ID == "call" && it.Role == "tool" && it.ToolName == "worker" && it.ToolID == "" && it.Running != done && it.HasResult == done, it)
		require.That(t, string(it.Details) == details && string(it.Arguments) == string(d.Arguments), it)
		if done {
			summary, _ := h.windowItem(0, defaultHistoryBytes, true)
			require.That(t, summary.ToolSummary && summary.ToolHint == "spawnAgent", summary)
		}
	}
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
	if rows := h.snapshot.Items; len(rows) != 2 || rows[0].Role != "user" || rows[0].Text != "hello" || rows[1].Role != "assistant" {
		t.Fatal(rows)
	}
	if v := h.snapshot.Meta.Working; !v.Active || v.Started != started || v.Input != 31 || v.Output != 4 {
		t.Fatal(v)
	}
	h.applyRouteHistory(session.ProjectedSpan{Items: []session.Item{{ID: "u", Role: "user", Text: "hello"}, {ID: "a", Role: "assistant", Text: "final"}}}, true)
	if len(h.state.Items) != 2 || h.state.Items[1].Text != "final" {
		t.Fatal(h.state.Items)
	}
	if st := h.snapshot.Meta.Stats; st.ContextPercent == nil || *st.ContextPercent != 35 || st.ContextWindow != 100 {
		t.Fatal("lost usage after replay or history refresh", st)
	}
	zero := 0
	h.displayUpdate(w, driver.Event{Source: w.Source(), TurnID: "t", Kind: driver.StatsUpdated, Display: &driver.DisplayUpdate{ContextTokens: &zero}})
	if st := h.snapshot.Meta.Stats; st.ContextPercent != nil || st.ContextWindow != 0 || st.ContextTokens == nil || *st.ContextTokens != 0 {
		t.Fatal("used stale window or dropped explicit zero", st)
	}
	h.endRouteWork()
	if v := h.working.View(); v.Active || !v.Present || v.Ended.IsZero() || v.Output != 4 {
		t.Fatal(v)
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
	if v := h.working.View(); v.Turn != 2 || v.Input != 40 || v.Output != 14 || v.Started != start {
		t.Fatal("replay or steer changed usage", v)
	}
	for _, id := range []string{"tool1", "tool2"} {
		h.displayUpdate(w, driver.Event{Source: w.Source(), TurnID: "a", ItemID: id, Kind: driver.ToolUpdated, Display: &driver.DisplayUpdate{ToolName: "bash"}})
	}
	if v := h.snapshot.Meta.Working; v.Turn != 2 || v.Output != 14 {
		t.Fatal("parallel tools counted as calls", v)
	}
	stats("a", 3, 63, 35)
	h.endRouteWork()
	if v := h.working.View(); v.Active || v.Turn != 3 || v.Output != 35 || v.Input != 63 {
		t.Fatal("wrong settled usage", v)
	}
	h.routes.turns = map[string][]catalog.Operation{"b": {{ID: "next"}}}
	h.beginRouteWork("b")
	stats("b", 1, 71, 4)
	if v := h.snapshot.Meta.Working; !v.Active || v.Turn != 1 || v.Output != 4 || v.Input != 71 {
		t.Fatal("usage leaked from last run", v)
	}
}

func TestCodexWorkingThinkingTracksAcceptedTurn(t *testing.T) {
	h := codexDisplayHandle(t)
	h.routes.sending = nil
	h.routes.selected, h.routes.active = "r", "r"
	h.routes.thinking, h.routes.activeThinking = "high", "high"
	h.routes.turns = map[string][]catalog.Operation{"a": {{ID: "first"}}}
	h.beginRouteWork("a")
	if m := h.meta(); m.Thinking != "high" || m.SelectedThinking != "high" {
		t.Fatalf("missing accepted effort: %q / %q", m.Thinking, m.SelectedThinking)
	}
	h.routes.thinking = "low"
	if m := h.meta(); m.Thinking != "high" || m.SelectedThinking != "low" {
		t.Fatal("selection changed the running turn")
	}
	h.endRouteWork()
	h.routes.activeThinking = ""
	h.routes.turns = map[string][]catalog.Operation{"b": {{ID: "next"}}}
	h.beginRouteWork("b")
	if m := h.meta(); m.Thinking != "" {
		t.Fatalf("inherited unrelated effort %q", m.Thinking)
	}
}

func TestRouteAsyncQuestion(t *testing.T) {
	h := codexDisplayHandle(t)
	w := h.routes.writer
	questions := driver.Questions{{Text: "Which?", Options: []string{"A", "B"}}, {Text: "Why?"}}
	h.displayUpdate(w, driver.Event{Source: w.Source(), TurnID: "a", ItemID: "id", Kind: driver.MessageUpdated, Display: &driver.DisplayUpdate{Questions: questions}})
	require.That(t, len(h.meta().Dialogs) == 0, "question before ACK")
	h.routes.sending = nil
	h.routes.turns = map[string][]catalog.Operation{"a": {{ID: "op"}}}
	h.beginRouteWork("a")
	h.replayDisplay()
	h.replayDisplay()
	m := h.meta()
	if len(m.Dialogs) != 1 || len(h.withoutRouteDialogs(m).Dialogs) != 0 || m.Dialogs[0].BindingEpoch != 1 || m.Dialogs[0].Placeholder != questions.Payload() {
		t.Fatal(m.Dialogs)
	}
	q := h.routes.questions[0]
	if v, ok := q.answer(`{"answers":[{"answers":["B"],"completed":true},{"answers":["custom"],"completed":true}]}`); !ok || v != "1. B\n2. custom" {
		t.Fatal(v)
	}
	p := &peer{ctx: t.Context(), out: make(chan outgoing, 8)}
	p.logical.Store(true)
	p.routes.Store(true)
	h.subs = map[*peer]*transcriptWindow{p: nil}
	v := proto.DialogResponse{Dialog: q.view.ID, Cancelled: true}
	h.answer(p, 1, v)
	require.That(t, len(h.meta().Dialogs) == 1, "stale peer cancelled question")
	v.BindingEpoch = &q.view.BindingEpoch
	h.answer(p, 2, v)
	h.replayDisplay()
	require.That(t, len(h.meta().Dialogs) == 0 && h.routes.sending == nil, "dismissed question reappeared or sent a message")
}
