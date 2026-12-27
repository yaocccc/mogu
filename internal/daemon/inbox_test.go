package daemon

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestInboxLiveOverflow(t *testing.T) {
	s := &Server{handles: map[string]*handle{}, inbox: map[string]proto.InboxItem{}}
	for i := range 100 {
		id := fmt.Sprint(i)
		row := proto.SessionInfo{Session: "s" + id, LogicalID: id, Phase: proto.PhaseLive, Status: proto.StatusWorking, Hidden: i == 30}
		s.handles[row.Session] = &handle{listedTask: liveInbox(row, &sessionInteraction{}, inboxActivity{})}
		s.live = append(s.live, row)
		s.inbox[id] = proto.InboxItem{LogicalID: id, Kind: "unread"}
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

func TestInboxLiveMask(t *testing.T) {
	p := &peer{ctx: t.Context(), out: make(chan outgoing, 4)}
	i := proto.SessionInfo{Session: "s", LogicalID: "l", Phase: proto.PhaseLive, Status: proto.StatusWorking}
	h := &handle{id: i.Session}
	s := &Server{handles: map[string]*handle{"s": h}, byLogical: map[string]*handle{"l": h}, peers: map[*peer]bool{p: true}}
	s.update(h, i)
	s.setInbox("l", proto.InboxItem{LogicalID: "l", Kind: "unread", Version: "v"})
	require.That(t, len(p.out) == 1, "masked result was announced")
	i.Status = proto.StatusIdle
	s.update(h, i)
	rows := s.liveForLocked(p).Inbox.Items
	require.That(t, len(p.out) == 2 && len(rows) == 1 && rows[0].Version == "v", rows)
}

func TestInboxTitles(t *testing.T) {
	name := "\x1b[31mBuild\x1b[0m\n\u202e" + strings.Repeat("中", 200)
	i := proto.SessionInfo{Session: "s", LogicalID: "L", Phase: proto.PhaseLive, Status: proto.StatusWorking, Name: name}
	want := "Build " + strings.Repeat("中", 154)
	require.That(t, liveInbox(i, &sessionInteraction{}, inboxActivity{}).Title == want)
	require.That(t, projectedResult(catalog.InboxResult{ID: "L", Title: name}).Title == want)
}

func TestInboxProjection(t *testing.T) {
	i := proto.SessionInfo{Phase: proto.PhaseLive, Status: proto.StatusWorking, Session: "s", LogicalID: "L",
		Name: "check", Source: "owner", Cwd: "/tree", ProjectCwd: "/app", WorkingStartedAt: 10}
	work := liveInbox(i, &sessionInteraction{}, inboxActivity{})
	i.WorkingStartedAt = 55
	if work.Kind != "working" || work.Summary != "" || work.At != 10 || work != liveInbox(i, &sessionInteraction{}, work) {
		t.Fatal(work)
	}
	ds := []proto.Dialog{{Created: 30, Title: "second"}, {Created: 20, Title: "Choose", Prefill: "private", Questionnaire: &view.Questionnaire{
		Active: 1, Questions: []view.Question{{Question: "previous?"}, {Question: "  **Current**\n\x1b[31m question?\x1b[0m"}},
	}}}
	dialogs := &sessionInteraction{visible: ds}
	got := liveInbox(i, dialogs, work)
	if got.Kind != "waiting" || got.At != 20 || got.Summary != "Current question?" || got.Cwd != "/tree" || got.ProjectCwd != "/app" {
		t.Fatal(got)
	}
	if resumed := liveInbox(i, &sessionInteraction{}, got); resumed.At != work.At {
		t.Fatalf("working start moved across question: %d -> %d", work.At, resumed.At)
	}
	i.Hidden = true
	if liveInbox(i, dialogs, work).Kind != "" {
		t.Fatal("hidden")
	}
	if text := inboxQuestion(proto.Dialog{Title: "Approval", Message: "private action"}); text != "Approval" {
		t.Fatal("approval body must remain subscription-only")
	}
	if strings.Contains(inboxQuestion(proto.Dialog{Title: "**password**: fixture-value"}), "fixture-value") {
		t.Fatal("sensitive question")
	}
	if chars := []rune(inboxText(strings.Repeat("中", 500))); len(chars) != 160 || chars[159] != '…' {
		t.Fatalf("invalid truncation: %d", len(chars))
	}
}

func TestInboxQuestions(t *testing.T) {
	var h handle
	d := &h.interaction
	a := &routeDialog{view: proto.Dialog{ID: "z", Title: "First?", Created: 10}}
	b := &routeDialog{view: proto.Dialog{ID: "a", Title: "Second?", Created: 10}}
	auto := &routeDialog{phase: dialogClaimed, view: proto.Dialog{ID: "auto", Title: "Hidden?", Created: 1}}
	d.dialogs = map[string]*routeDialog{"z": a, "a": b, "auto": auto}
	d.show(a, dialogPromptable)
	d.show(b, dialogPromptable)
	task := func() inboxActivity {
		return liveInbox(proto.SessionInfo{Phase: proto.PhaseLive}, d, inboxActivity{})
	}
	// Equal timestamps preserve presentation order, not random dialog IDs.
	require.That(t, task().Summary == "First?", task())
	_, err := d.claimReply(a, proto.DialogResponse{Dialog: "z", Cancelled: true})
	require.NoError(t, err)
	require.That(t, task().Summary == "Second?", task())
	_, err = d.claimReply(b, proto.DialogResponse{Dialog: "a", Cancelled: true})
	require.NoError(t, err)
	d.resolve(b, "a", true, driver.ErrDeliveryUnknown, time.Now())
	require.That(t, task().Kind == "waiting" && task().At == 10 && task().Summary == "", task())
	d.remove("a")
	d.resolve(a, "z", true, nil, time.Now())
	require.That(t, task().Kind == "", task())
}

func TestInboxExitDuringAcceptanceDebt(t *testing.T) {
	for _, ended := range []bool{false, true} {
		h, op := codexDisplayAttempt(t, "write-failure")
		InstallAcceptedWriteFailure(h.s)
		h.routes.sending = &routeInput{op: op, member: h.nativeRef}
		h.finishRoute(h.routes.sending, driver.Receipt{State: driver.Accepted, Disposition: driver.Started, TurnID: "fast"}, "")
		require.That(t, h.routes.acceptedDebt != nil && len(h.routes.turns) == 0)
		if ended {
			h.routes.earlyEnd = map[string]driver.TurnOutcome{"fast": driver.TurnCompleted}
		}
		h.writerLost()
		require.NoError(t, h.interruptRouteOperations())
		row, err := h.s.index.Operation(t.Context(), op.ID)
		require.NoError(t, err)
		require.That(t, row.State == "accepted" && row.Reason == "terminal_unknown", row)
		task := h.s.inbox[op.LogicalID]
		if ended {
			require.That(t, task.Kind == "", task)
		} else {
			require.That(t, task.Kind == "error" && task.Summary == "Agent exited during the turn", task)
		}
	}
}

func TestInboxBindingErrorBeforeExitDuringAcceptanceDebt(t *testing.T) {
	for _, mode := range []string{"persisted", "pending", "ended", "stopping"} {
		t.Run(mode, func(t *testing.T) {
			d := &streamBenchDriver{Fake: drivertest.New(drivertest.Config{Kind: "codex", Namespace: "test"})}
			reg, err := driver.NewRegistry(driver.Instance{ID: "cx", Kind: "codex", Driver: d, Health: driver.Ready})
			require.NoError(t, err)
			h := newHandle(&Server{ctx: t.Context(), backends: reg}, "", t.TempDir())
			w, err := h.routes.controller.Open(t.Context(), reg, "cx", driver.OpenRequest{Epoch: 1, CWD: h.state.Cwd})
			require.NoError(t, err)
			h.routes.writer, h.routes.epoch = w, 1
			op := displayAttempt(t, h, "write-failure")
			t.Cleanup(func() {
				close(h.done)
				_ = w.Close()
				h.ops.Wait()
			})
			h.watchRoute(w)
			nextCodexPost(t, h)() // IdentityReady
			InstallAcceptedWriteFailure(h.s)
			h.routes.sending = &routeInput{op: op, member: h.nativeRef, dispatch: dispatchAwaitReceipt}
			h.finishRoute(h.routes.sending, driver.Receipt{State: driver.Accepted, Disposition: driver.Started, TurnID: "fast"}, "")
			require.That(t, h.routes.acceptedDebt != nil && h.routes.runningInput() == "")
			switch mode {
			case "pending":
				InstallAcceptedWriteFailure(h.s) // also fail the retry on BindingError
			case "ended":
				h.routes.earlyEnd = map[string]driver.TurnOutcome{"fast": driver.TurnCompleted}
			case "stopping":
				h.routes.stopping = true
			}
			require.NoError(t, d.Emit(d.binding, driver.Event{Kind: driver.BindingError}))
			nextCodexPost(t, h)()
			require.That(t, len(h.s.inbox) == 0 && (h.routes.acceptedDebt != nil) == (mode == "pending"))
			require.NoError(t, d.binding.Close())
			nextCodexPost(t, h)() // EOF
			row, err := h.s.index.Operation(t.Context(), op.ID)
			require.NoError(t, err)
			require.That(t, !h.routes.hasDebt() && row.State == "accepted" && row.Receipt == "fast" && row.Reason == "terminal_unknown", row)
			task := h.s.inbox[op.LogicalID]
			if mode == "ended" || mode == "stopping" {
				require.That(t, task.Kind == "", task)
			} else {
				require.That(t, task.Kind == "error" && task.Summary == "Agent exited during the turn", task)
			}
		})
	}
}

func TestInboxExitUnknownWrite(t *testing.T) {
	for _, mode := range []string{"readback", "retry", "pending"} {
		t.Run(mode, func(t *testing.T) {
			h, op := codexDisplayAttempt(t, "interrupted")
			fault := &admissionFault{routeLedger: h.s.ledger, to: "unknown", commitLost: mode == "readback"}
			h.s.ledger = fault
			h.routes.sending = &routeInput{op: op, dispatch: dispatchAwaitReceipt}
			h.routes.earlyEnd = map[string]driver.TurnOutcome{"unrelated": driver.TurnCompleted}
			h.finishRoute(h.routes.sending, driver.Receipt{State: driver.Unknown}, "delivery_unknown")
			if mode == "retry" {
				h.retryTerminal()
			}
			require.That(t, len(h.s.inbox) == 0 && fault.attempts != 0)
			h.writerLost()
			if mode == "pending" {
				h.retryTerminal()
			}
			row, err := h.s.index.Operation(t.Context(), op.ID)
			require.NoError(t, err)
			require.That(t, row.State == "unknown" && row.Reason == "delivery_unknown" && !h.routes.hasDebt(), row)
			task := h.s.inbox[op.LogicalID]
			require.That(t, task.Kind == "error" && task.Summary == "Agent exited during the turn", task)
		})
	}
}

func TestInboxExitAfterInterruption(t *testing.T) {
	h, op := codexDisplayAttempt(t, "interrupted")
	h.routes.sending = &routeInput{op: op, member: h.nativeRef, dispatch: dispatchAwaitReceipt}
	h.finishRoute(h.routes.sending, driver.Receipt{State: driver.Accepted, TurnID: "fast"}, "")
	h.routes.interrupted = h.routes.runningInput()
	require.NoError(t, h.interruptRouteOperations())
	require.That(t, len(h.s.inbox) == 0)
	restore := interruptReceiptRead(t, h)
	h.writerLost()
	restore()
	h.retryTerminal()
	task := h.s.inbox[op.LogicalID]
	require.That(t, !h.routes.hasDebt() && task.Kind == "error" && task.Summary == "Agent exited during the turn", task)
}

func TestInboxExitAcceptedWrite(t *testing.T) {
	for _, mode := range []string{"owner", "ack-readback"} {
		t.Run(mode, func(t *testing.T) {
			h, op := codexDisplayAttempt(t, "interrupted")
			if mode == "ack-readback" {
				h.s.ledger = &admissionFault{routeLedger: h.s.ledger, to: "accepted", commitLost: true}
			}
			h.routes.sending = &routeInput{op: op, member: h.nativeRef, dispatch: dispatchAwaitReceipt}
			h.finishRoute(h.routes.sending, driver.Receipt{State: driver.Accepted, TurnID: "fast"}, "")
			require.That(t, (h.routes.acceptedDebt != nil) == (mode == "ack-readback"))
			// Hold back the terminal write. Neither the verdict nor its exit
			// marker should be published until the transaction succeeds.
			InstallReviewFault(h.s, op.ID, "accepted")
			if mode == "ack-readback" {
				InstallReviewFault(h.s, op.ID, "accepted")
			}
			restore := interruptReceiptRead(t, h)
			h.writerLost()
			restore()
			require.That(t, h.interruptRouteOperations() != nil && h.routes.terminalDebt != nil)
			require.That(t, len(h.s.inbox) == 0, h.s.inbox)
			h.retryTerminal()
			row, err := h.s.index.Operation(t.Context(), op.ID)
			require.NoError(t, err)
			require.That(t, !h.routes.hasDebt() && row.State == "accepted" && row.Receipt == "fast" && row.Reason == "terminal_unknown", row)
			task := h.s.inbox[op.LogicalID]
			require.That(t, task.Kind == "error" && task.Summary == "Agent exited during the turn", task)
		})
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
	exit := s.inbox[op.LogicalID]
	require.That(t, exit.Kind == "error" && exit.Summary == "Agent exited during the turn", exit)

	// Reading the exit must not suppress later failure proof for this operation.
	require.NoError(t, s.markInbox(ctx, proto.InboxMarkParams{LogicalID: op.LogicalID, Version: exit.Version}))
	require.That(t, len(s.inbox) == 0)
	_, err = s.index.ResolveTurn(ctx, h.nativeRef.Key, op, driver.TurnFailed)
	require.NoError(t, err)
	s.refreshInbox(op.LogicalID)
	failed := s.inbox[op.LogicalID]
	require.That(t, failed.Kind == "error" && failed.Summary == "Turn failed" && failed.Version != exit.Version, failed)
	h.recordWriterExit(op.ID) // a delayed exit must not replace proven failure
	require.That(t, s.inbox[op.LogicalID] == failed)
	require.NoError(t, s.loadInbox())
	require.That(t, s.inbox[op.LogicalID] == failed)
}

func TestInboxDeletedBeforeCleanupFails(t *testing.T) {
	h, op := codexDisplayAttempt(t, "deleted")
	s, ctx := h.s, t.Context()
	_, err := s.index.AdvanceOperation(ctx, op.ID, "send_attempting", "accepted", "turn", "")
	require.NoError(t, err)
	_, err = s.index.AdvanceOperation(ctx, op.ID, "accepted", "completed", "", "")
	require.NoError(t, err)
	s.refreshInbox(op.LogicalID)
	require.That(t, len(s.inbox) == 1)
	row, err := s.index.Get(ctx, op.LogicalID)
	require.NoError(t, err)
	partial := logicalUnavailable("delete_partial")
	err = s.withLogicalMutation(ctx, row, false, nil, func(commit nativeCommit) error {
		if err := commit.record(func() error { return s.index.RecordDeletion(ctx, row.ID, h.nativeRef.Key) }); err != nil {
			return err
		}
		return partial
	})
	require.That(t, err == partial && len(s.inbox) == 0, err, s.inbox)
}

func TestInboxUnqualifiedError(t *testing.T) {
	r := projectedResult(catalog.InboxResult{InboxMarker: catalog.InboxMarker{Kind: "error"}})
	require.That(t, r.Summary == "Turn outcome unknown", r)
}
