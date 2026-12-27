package daemon

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestInboxLiveOverflow(t *testing.T) {
	s := &Server{handles: map[string]*handle{}, inbox: map[string]inboxResult{}}
	for i := range 100 {
		id := fmt.Sprint(i)
		row := proto.SessionInfo{Session: "s" + id, LogicalID: id, Phase: proto.PhaseLive, Status: proto.StatusWorking, Hidden: i == 30}
		s.handles[row.Session] = &handle{listedTask: liveInbox(row, nil, inboxActivity{})}
		s.live = append(s.live, row)
		s.inbox[id] = inboxResult{item: proto.InboxItem{LogicalID: id, Kind: "unread"}}
	}
	l := s.liveForLocked(nil)
	if len(l.Sessions) != 100 || len(l.Inbox.Items) != 99 {
		t.Fatal("duplicate, missing or hidden rows")
	}
	for _, r := range l.Inbox.Items {
		if r.Kind != "working" || r.LogicalID == "30" {
			t.Fatal(r)
		}
	}
}

func TestInboxProjection(t *testing.T) {
	i := proto.SessionInfo{Phase: proto.PhaseLive, Status: proto.StatusWorking, Session: "s", LogicalID: "L",
		Name: "check", Source: "owner", Cwd: "/tree", ProjectCwd: "/app", WorkingStartedAt: 10}
	work := liveInbox(i, nil, inboxActivity{})
	i.WorkingStartedAt = 55
	if work.Kind != "working" || work.Summary != "" || work.At != 10 || work != liveInbox(i, nil, work) {
		t.Fatal(work)
	}
	ds := []proto.Dialog{{Created: 30, Title: "second"}, {Created: 20, Title: "Choose", Prefill: "private", Questionnaire: &view.Questionnaire{
		Active: 1, Questions: []view.Question{{Question: "previous?"}, {Question: "  **Current**\n\x1b[31m question?\x1b[0m"}},
	}}}
	got := liveInbox(i, ds, work)
	if got.Kind != "waiting" || got.At != 20 || got.Summary != "Current question?" || got.Cwd != "/tree" || got.ProjectCwd != "/app" {
		t.Fatal(got)
	}
	if resumed := liveInbox(i, nil, got); resumed.At != work.At {
		t.Fatalf("working start moved across question: %d -> %d", work.At, resumed.At)
	}
	i.Hidden = true
	if liveInbox(i, ds, work).Kind != "" {
		t.Fatal("hidden")
	}
	if text := inboxQuestion(proto.Dialog{Title: "Approval", Message: "private action"}); text != "Approval" {
		t.Fatal("approval body must remain subscription-only")
	}
	if chars := []rune(inboxText(strings.Repeat("中", 500))); len(chars) != 160 || chars[159] != '…' {
		t.Fatalf("invalid truncation: %d", len(chars))
	}
}

func TestInboxDisclosure(t *testing.T) {
	for _, input := range []string{
		"```log\n" + strings.Repeat("fixture-value\n", 800) + "```",
		"**password**: fixture-value",
	} {
		turn := inboxTurn{op: "op"}
		turn.observe(driver.Event{OperationID: "op", Live: &driver.LiveFrame{
			Items: []view.Item{{Role: "assistant", Text: input}},
		}}, true)
		for source, text := range map[string]string{
			"dialog":  inboxQuestion(proto.Dialog{Title: input}),
			"request": turn.summary(catalog.Operation{ID: "op", State: "completed"}),
		} {
			if strings.Contains(text, "fixture-value") {
				t.Errorf("%s: excluded text reached the preview", source)
			}
		}
	}
}

func TestInboxClaimedReview(t *testing.T) {
	var h handle
	r := &routeDialog{internal: true, view: proto.Dialog{ID: "review", Title: "Submit?", Method: "select", Options: []string{"submit"}}}
	h.interaction.dialogs = map[string]*routeDialog{"review": r}
	h.interaction.show(r, dialogPromptable)
	v := "submit"
	if _, err := h.interaction.claimReply(r, proto.DialogResponse{Dialog: "review", Value: &v}); err != nil {
		t.Fatal(err)
	}
	h.interaction.resolve(r, "review", true, driver.ErrDeliveryUnknown, time.Now())
	if len(h.interaction.visible) != 0 || len(h.inboxDialogs()) != 1 {
		t.Fatal("uncertain manual review must remain waiting but not answerable twice")
	}
	h.interaction.remove("review")
	if len(h.inboxDialogs()) != 0 {
		t.Fatal("withdrawn review")
	}
}

func TestInboxClaimedQuestion(t *testing.T) {
	var h handle
	pending := &routeDialog{notified: true, view: proto.Dialog{ID: "q", Title: "Approve?", Created: 10}}
	h.interaction.dialogs = map[string]*routeDialog{"q": pending}
	h.interaction.show(pending, dialogPromptable)
	h.interaction.claim(pending)
	if ask := h.inboxDialogs(); len(ask) != 1 || ask[0].ID != "q" {
		t.Fatal("a claim is not proof of delivery")
	}
	h.interaction.remove("q")
	if len(h.inboxDialogs()) != 0 {
		t.Fatal("resolved question retained")
	}
}

func TestInboxExitEvidence(t *testing.T) {
	ctx := t.Context()
	h, op := codexDisplayAttempt(t, "lost")
	s := h.s
	op, err := s.index.AdvanceOperation(ctx, op.ID, op.State, "accepted", "turn", "")
	require.NoError(t, err)
	h.recordWriterExit(op.ID)
	require.NoError(t, s.index.RecoverOperations(ctx))
	require.NoError(t, s.loadInbox())
	exit := s.inbox[op.LogicalID].item
	require.That(t, exit.Kind == "error" && exit.Summary == "Agent exited during the turn", exit)

	// An interrupted stream may have supplied a diagnostic, not a verdict.
	s.refreshInbox(op.LogicalID, op.ID, "provisional diagnostic")
	require.That(t, s.inbox[op.LogicalID].item == exit)

	// Proof for the same operation changes the result, not just its label.
	_, err = s.index.ResolveTurn(ctx, h.nativeRef.Key, op, driver.TurnFailed)
	require.NoError(t, err)
	s.refreshInbox(op.LogicalID, op.ID, "")
	failed := s.inbox[op.LogicalID].item
	require.That(t, failed.Kind == "error" && failed.Summary == "Turn failed" && failed.Version != exit.Version, failed)
	h.recordWriterExit(op.ID) // a delayed exit must not replace proven failure
	require.That(t, s.inbox[op.LogicalID].item == failed)
	require.NoError(t, s.loadInbox())
	require.That(t, s.inbox[op.LogicalID].item == failed)
}

func TestInboxUnqualifiedError(t *testing.T) {
	r := projectedResult(catalog.InboxResult{InboxMarker: catalog.InboxMarker{Kind: "error"}})
	require.That(t, r.item.Summary == "Turn outcome unknown", r.item)
}

func TestInboxDelayedRequestCommit(t *testing.T) {
	for _, stage := range []string{"accepted", "completed"} {
		t.Run(stage, func(t *testing.T) {
			h, first := codexDisplayAttempt(t, "first")
			ctx := t.Context()
			second, _, err := h.s.index.RegisterOperation(ctx, catalog.Operation{
				ID: "second", LogicalID: first.LogicalID, Route: first.Route, Intent: "steer",
			}, []byte("second"))
			if err != nil {
				t.Fatal(err)
			}
			second, err = h.s.index.AdvanceOperation(ctx, second.ID, "registered", "send_attempting", "", "")
			if err != nil {
				t.Fatal(err)
			}
			InstallReviewFault(h.s, second.ID, stage)
			for _, op := range []catalog.Operation{second, first} {
				h.inboxTurn = inboxTurn{op: op.ID, ended: true, answer: op.ID}
				h.recordRequestOutcome(&routeInput{op: op}, driver.TurnCompleted)
			}
			if !h.routes.hasDebt() {
				t.Fatal("expected a delayed commit")
			}
			h.retryTerminal()
			if h.routes.hasDebt() || h.s.inbox[first.LogicalID].item.Summary != second.ID {
				t.Fatal("lost the second operation's answer on receipt retry")
			}
		})
	}
}

func TestInboxLateFrameAndEmptyFinal(t *testing.T) {
	v := inboxTurn{op: "current"}
	current := catalog.Operation{ID: "current", Receipt: "current-turn", State: "completed"}
	v.observe(driver.Event{Kind: driver.TurnStarted, TurnID: current.Receipt}, false)
	v.observe(driver.Event{Kind: driver.MessageUpdated, TurnID: current.Receipt, Display: &driver.DisplayUpdate{Finished: true}, Text: "last valid final"}, false)
	v.observe(driver.Event{Kind: driver.MessageUpdated, TurnID: current.Receipt, Display: &driver.DisplayUpdate{Finished: true}, Text: "  "}, false)
	v.observe(driver.Event{Kind: driver.TurnEnded, TurnID: current.Receipt}, false)
	v.observe(driver.Event{Kind: driver.MessageUpdated, TurnID: current.Receipt, Display: &driver.DisplayUpdate{Finished: true}, Text: "after completion"}, false)
	if v.summary(current) != "last valid final" {
		t.Fatal("empty or late update overwrote the result")
	}
}

func TestInboxTurnScope(t *testing.T) {
	v := inboxTurn{op: "a"}
	op := catalog.Operation{ID: "a", State: "completed", Receipt: "turn"}
	v.observe(driver.Event{Kind: driver.TurnStarted, TurnID: "turn"}, false)
	msg := driver.Event{Kind: driver.MessageUpdated, TurnID: "turn", Display: &driver.DisplayUpdate{Finished: true}, Text: "first"}
	v.observe(msg, false)
	v.observe(driver.Event{Kind: driver.ToolUpdated, TurnID: "turn", Text: "tool result"}, false)
	if v.answer != "" {
		t.Fatal("pre-tool commentary reused")
	}
	msg.Text = "**final**\nanswer"
	v.observe(msg, false)
	msg.TurnID, msg.Text = "other", "other"
	v.observe(msg, false)
	v.observe(driver.Event{Kind: driver.TurnEnded, TurnID: "turn"}, false)
	if v.summary(op) != "final answer" {
		t.Fatal(v)
	}
	op.ID = "later"
	if v.summary(op) != "" {
		t.Fatal("stale result")
	}
	op.Receipt = ""
	for _, row := range []view.Item{{Role: "tool", Text: "tool"}, {Role: "assistant", Thinking: "reasoning"}, {Role: "assistant", Text: "request result"}} {
		v = inboxTurn{op: op.ID}
		v.observe(driver.Event{Kind: driver.MessageUpdated, OperationID: op.ID, Live: &driver.LiveFrame{Items: []view.Item{row}}}, false)
		if s := v.summary(op); (row.Role == "tool" && s != "") || (row.Role == "assistant" && s != row.Text) {
			t.Fatal(s)
		}
	}
}
