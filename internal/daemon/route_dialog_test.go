package daemon

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

type answeringDriver struct {
	driver.Driver
	answerErr error
}
type answeringBinding struct {
	driver.Binding
	answerErr error
}

func (d answeringDriver) Open(ctx context.Context, req driver.OpenRequest) (driver.Binding, error) {
	b, err := d.Driver.Open(ctx, req)
	if err != nil {
		return nil, err
	}
	return answeringBinding{b, d.answerErr}, nil
}
func (b answeringBinding) Answer(context.Context, driver.Answer) error { return b.answerErr }

func TestSubmitRouteAnswerCleansUpWhileReleasing(t *testing.T) {
	for _, tc := range []struct {
		name       string
		answerErr  error
		wantActive bool
	}{
		{"accepted", nil, false},
		{"not_written", driver.ErrAnswerNotWritten, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg, err := driver.NewRegistry(driver.Instance{
				ID: "worker", Kind: "test", Driver: answeringDriver{drivertest.New(drivertest.Config{Kind: "test", Namespace: "ns"}), tc.answerErr}, Health: driver.Ready,
			})
			require.NoError(t, err)
			h := newHandle(&Server{ctx: t.Context()}, "", "/work")
			w, err := h.routes.controller.Open(t.Context(), reg, "worker", driver.OpenRequest{CWD: "/work", Epoch: 1})
			require.NoError(t, err)
			defer w.Close()

			h.routes.writer, h.routes.writerInstance, h.routes.epoch = w, "worker", 1
			h.routes.trustDir = trustDirectory{path: "/work"}
			dlg := &routeDialog{
				writer: w,
				key:    driver.Answer{ID: "dlg-1", Source: w.Source(), TurnID: "t1"},
				view:   proto.Dialog{ID: "pub-1", BindingEpoch: 1, Method: "confirm", TrustDirectory: "/work"},
				phase:  dialogClaimed,
			}
			h.interaction.dialogs = map[string]*routeDialog{"pub-1": dlg}
			_, ok := h.routes.beginRelease()
			require.That(t, ok)

			var replyErr error
			h.submitRouteAnswer(dlg, driver.Answer{ID: "dlg-1", Source: w.Source(), TurnID: "t1", ApproveOnce: true}, func(err error) { replyErr = err })
			reviewGuardPost(t, h)
			h.ops.Wait()
			require.That(t, replyErr != nil, "expected stale_binding reply")
			require.Thatf(t, h.routes.trustPending == 0, "trustPending leaked: %d", h.routes.trustPending)
			require.Thatf(t, h.interaction.active() == tc.wantActive, "interaction active=%v want %v", h.interaction.active(), tc.wantActive)
			if tc.wantActive {
				require.That(t, len(h.interaction.visible) == 1 && dlg.phase == dialogManualRetry, dlg.phase, h.interaction.visible)
			}
		})
	}
}

func TestHandleDialogSteerRetryAndStaleTurn(t *testing.T) {
	reg, err := driver.NewRegistry(driver.Instance{
		ID: "worker", Kind: "test", Driver: drivertest.New(drivertest.Config{Kind: "test", Namespace: "ns"}), Health: driver.Ready,
	})
	require.NoError(t, err)
	h := newHandle(&Server{ctx: t.Context()}, "", "/work")
	w, err := h.routes.controller.Open(t.Context(), reg, "worker", driver.OpenRequest{CWD: "/work", Epoch: 1})
	require.NoError(t, err)
	defer w.Close()

	h.routes.writer, h.routes.writerInstance, h.routes.epoch = w, "worker", 1
	h.routes.active = "route-1"
	p := &peer{ctx: t.Context()}

	// 1. Target turn active, but another send is in flight -> Finish(false) + manual retry.
	h.routes.turns = map[string][]catalog.Operation{"t1": {{ID: "op1"}}}
	h.routes.sending = &routeInput{}
	dlg := &routeDialog{
		writer: w,
		key:    driver.Answer{ID: "dlg-retry", Source: w.Source(), TurnID: "t1"},
		view:   proto.Dialog{ID: "pub-retry", BindingEpoch: 1, Method: "input"},
		phase:  dialogClaimed,
	}
	h.interaction.dialogs = map[string]*routeDialog{"pub-retry": dlg}
	var gotConsumed *bool
	var replyErr error
	h.handleDialogSteer(p, dlg, "pub-retry", &driver.SteerAction{
		TurnID: "t1",
		Text:   "> Q?\n\nA",
		Finish: func(consumed bool) { gotConsumed = &consumed },
	}, func(err error) { replyErr = err })
	require.That(t, gotConsumed != nil && !*gotConsumed, gotConsumed)
	require.That(t, replyErr != nil && h.interaction.active() && len(h.interaction.visible) == 1 && dlg.phase == dialogManualRetry, replyErr, dlg.phase)

	// 2. Target turn already ended -> Finish(true) + errDialogNotPending.
	h.routes.turns = nil
	h.routes.sending = nil
	dlg2 := &routeDialog{
		writer: w,
		key:    driver.Answer{ID: "dlg-stale", Source: w.Source(), TurnID: "t1"},
		view:   proto.Dialog{ID: "pub-stale", BindingEpoch: 1, Method: "input"},
		phase:  dialogClaimed,
	}
	h.interaction.dialogs = map[string]*routeDialog{"pub-stale": dlg2}
	h.interaction.visible = nil
	gotConsumed, replyErr = nil, nil
	h.handleDialogSteer(p, dlg2, "pub-stale", &driver.SteerAction{
		TurnID: "t1",
		Text:   "> Q?\n\nA",
		Finish: func(consumed bool) { gotConsumed = &consumed },
	}, func(err error) { replyErr = err })
	require.That(t, gotConsumed != nil && *gotConsumed, gotConsumed)
	require.That(t, replyErr == errDialogNotPending && !h.interaction.active(), replyErr)

	// 3. Target turn active, but stopping fence is raised (P2-1) -> Finish(false) + manual retry, NOT errDialogNotPending.
	h.routes.turns = map[string][]catalog.Operation{"t1": {{ID: "op1"}}}
	h.routes.stopping = true
	dlg3 := &routeDialog{
		writer: w,
		key:    driver.Answer{ID: "dlg-stopping", Source: w.Source(), TurnID: "t1"},
		view:   proto.Dialog{ID: "pub-stopping", BindingEpoch: 1, Method: "input"},
		phase:  dialogClaimed,
	}
	h.interaction.dialogs = map[string]*routeDialog{"pub-stopping": dlg3}
	h.interaction.visible = nil
	gotConsumed, replyErr = nil, nil
	h.handleDialogSteer(p, dlg3, "pub-stopping", &driver.SteerAction{
		TurnID: "t1",
		Text:   "> Q?\n\nA",
		Finish: func(consumed bool) { gotConsumed = &consumed },
	}, func(err error) { replyErr = err })
	require.That(t, gotConsumed != nil && !*gotConsumed, gotConsumed)
	require.That(t, replyErr != nil && replyErr != errDialogNotPending && h.interaction.active() && len(h.interaction.visible) == 1 && dlg3.phase == dialogManualRetry && dlg3.view.ID != "pub-stopping", replyErr, dlg3.phase, dlg3.view.ID)
	h.routes.stopping = false
}

type steerDialogTestFixture struct {
	s      *Server
	h      *handle
	fake   *drivertest.Fake
	ledger *syncQueueLedger
	p      *peer
	route  proto.ModelRoute
}

func newSteerDialogTestFixture(t *testing.T) *steerDialogTestFixture {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	cwd := t.TempDir()
	dbPath := filepath.Join(t.TempDir(), "index.sqlite")
	models := []driver.RouteModel{
		{Model: driver.Model{Provider: "prov", ID: "model-a"}},
	}
	fake := drivertest.New(drivertest.Config{Kind: "fake", Namespace: "scope", RouteModels: models})
	key := fake.Seed("sess-1", cwd, "", nil)
	reg, err := driver.NewRegistry(driver.Instance{
		ID: "worker", Kind: "fake", Driver: fake, Health: driver.Ready, Capabilities: driver.Capabilities{Steer: true},
	})
	require.NoError(t, err)
	idx, err := catalog.Open(dbPath, backend.IndexFormat())
	require.NoError(t, err)
	ledger := &syncQueueLedger{base: idx, cur: idx}
	s := &Server{
		ctx: ctx, cancel: cancel, backends: reg, index: idx, ledger: ledger,
		scanner: catalog.NewScanner(reg, idx, nil),
		handles: map[string]*handle{}, files: map[string]*handle{}, byLogical: map[string]*handle{},
		opening: map[string]chan struct{}{}, peers: map[*peer]bool{},
		cfg: Config{ColdGrace: time.Hour},
	}
	t.Cleanup(func() {
		cancel()
		s.wg.Wait()
		_ = idx.Close()
	})
	row, _, err := idx.Observe(ctx, "worker", driver.Metadata{Key: key, CWD: cwd})
	require.NoError(t, err)
	member, err := idx.NativeRef(ctx, row.ID)
	require.NoError(t, err)
	dir, err := s.catalogFor(ctx, cwd, "", nil, "worker")
	require.NoError(t, err)
	require.That(t, len(dir.rows) == 1)
	h := newHandle(s, "", cwd)
	h.logicalID, h.source, h.availability = row.ID, "worker", "available"
	h.nativeRef = member
	h.state.ID = key.ID
	h.routes.catalog = dir.rows
	h.routes.presentation.key = presentationKey{id: row.ID, cwd: cwd, epoch: 1}
	h.routes.presentation.read = evidenceCurrent
	h.routes.presentation.verdict = evidenceAllowed
	w, err := h.routes.controller.Open(ctx, reg, "worker", driver.OpenRequest{Epoch: 1, CWD: cwd, Resume: &key})
	require.NoError(t, err)
	t.Cleanup(func() { _ = w.Close() })
	h.routes.writer, h.routes.writerInstance, h.routes.epoch = w, "worker", 1
	h.routes.active = dir.rows[0].RouteID
	h.routes.turns = map[string][]catalog.Operation{"t1": {{ID: "op-t1", LogicalID: row.ID, Route: dir.rows[0].RouteID, Intent: "next", State: "accepted", Receipt: "t1"}}}
	h.phase = proto.PhaseLive
	p := &peer{s: s, ctx: ctx, out: make(chan outgoing, 64)}
	h.subs[p] = &transcriptWindow{}
	return &steerDialogTestFixture{s: s, h: h, fake: fake, ledger: ledger, p: p, route: dir.rows[0]}
}

type hookRegLedger struct {
	routeLedger
	id   string
	hook func()
}

func (l *hookRegLedger) RegisterOperation(ctx context.Context, op catalog.Operation, body []byte) (catalog.Operation, bool, error) {
	saved, fresh, err := l.routeLedger.RegisterOperation(ctx, op, body)
	if fresh && op.ID == l.id && l.hook != nil {
		fn := l.hook
		l.hook = nil
		fn()
		return catalog.Operation{}, false, errors.New("fixture lost commit result")
	}
	return saved, fresh, err
}

// TestHandleDialogSteerLedgerFaults verifies P1-2:
//   - Commit-lost RegisterOperation + failing LookupSubmission must NOT become a
//     normal manual retry and must NEVER falsely report success on replay.
//   - Pre-existing non-terminal ledger rows (registered / send_attempting) hit via
//     idempotent replay (fresh=false) must NEVER report success or trigger a resend.
//   - Proven rollback (sql.ErrNoRows) safely allows manual retry without rotating
//     past an uncertain commit.
func TestHandleDialogSteerLedgerFaults(t *testing.T) {
	t.Run("commit lost with lookup failure never reports false success", func(t *testing.T) {
		f := newSteerDialogTestFixture(t)
		dlg := &routeDialog{
			writer: f.h.routes.writer,
			key:    driver.Answer{ID: "dlg-lost", Source: f.h.routes.writer.Source(), TurnID: "t1"},
			view:   proto.Dialog{ID: "pub-lost", BindingEpoch: 1, Method: "input"},
			phase:  dialogClaimed,
		}
		f.h.interaction.dialogs = map[string]*routeDialog{"pub-lost": dlg}

		// Commit actually succeeds in SQLite, RegisterOperation returns error,
		// AND LookupSubmission fails (index becomes unavailable right after commit).
		opID := "dialog:dlg-lost"
		var restore func()
		f.ledger.set(&hookRegLedger{
			routeLedger: f.ledger.base,
			id:          opID,
			hook:        func() { restore = interruptReceiptRead(t, f.h) },
		})
		var finishCalls int
		var lastConsumed bool
		var replyErr error
		f.h.handleDialogSteer(f.p, dlg, "pub-lost", &driver.SteerAction{
			TurnID: "t1",
			Text:   "> Q?\n\nA",
			Finish: func(consumed bool) { finishCalls++; lastConsumed = consumed },
		}, func(err error) { replyErr = err })
		if restore != nil {
			restore()
		}
		f.ledger.reset()

		var rpcErr *proto.Error
		require.That(t, errors.As(replyErr, &rpcErr) && rpcErr.Code == proto.CodeUnknown, "expected CodeUnknown for uncertain registration, got", replyErr)
		require.That(t, finishCalls == 1 && lastConsumed, "uncertain registration must consume dialog rather than reopen blind retry", finishCalls, lastConsumed)
		require.That(t, !f.h.interaction.active() && len(f.h.interaction.visible) == 0, "dialog must not reopen as manual retry")
		require.That(t, f.fake.Counts().NativeSends == 0, "must not write native steer")

		row, err := f.s.index.Operation(t.Context(), opID)
		require.NoError(t, err)
		require.That(t, row.State == "registered" && row.Receipt == "", row)
	})

	for _, stage := range []string{"registered", "queued", "send_attempting"} {
		t.Run("idempotent replay of "+stage+" never reports success", func(t *testing.T) {
			f := newSteerDialogTestFixture(t)
			dlg := &routeDialog{
				writer: f.h.routes.writer,
				key:    driver.Answer{ID: "dlg-dup-" + stage, Source: f.h.routes.writer.Source(), TurnID: "t1"},
				view:   proto.Dialog{ID: "pub-dup", BindingEpoch: 1, Method: "input"},
				phase:  dialogClaimed,
			}
			f.h.interaction.dialogs = map[string]*routeDialog{"pub-dup": dlg}
			v := proto.SubmitParams{
				OperationID: "dialog:" + dlg.key.ID,
				Text:        "> Q?\n\nA",
				RouteID:     f.route.RouteID,
				Intent:      "steer",
			}
			op := catalog.Operation{
				ID: v.OperationID, LogicalID: f.h.logicalID,
				Route: v.RouteID, Intent: "steer", Kind: "submit", State: "registered",
			}
			if stage == "queued" {
				// Simulate a pre-existing queued row returned by idempotent lookup.
				f.ledger.set(&replayStatusLedger{
					routeLedger: f.ledger.base,
					id:          v.OperationID,
					op: catalog.Operation{
						ID: v.OperationID, LogicalID: f.h.logicalID,
						Route: v.RouteID, Intent: "steer", Kind: "submit", State: "queued",
					},
				})
			} else {
				_, fresh, err := f.s.index.RegisterOperation(t.Context(), op, marshal(v))
				require.NoError(t, err)
				require.That(t, fresh)
				if stage == "send_attempting" {
					_, err = f.s.index.AdvanceOperation(t.Context(), v.OperationID, "registered", "send_attempting", "", "")
					require.NoError(t, err)
				}
			}

			var finishCalls int
			var lastConsumed bool
			var replyErr error
			f.h.handleDialogSteer(f.p, dlg, "pub-dup", &driver.SteerAction{
				TurnID: "t1",
				Text:   "> Q?\n\nA",
				Finish: func(consumed bool) { finishCalls++; lastConsumed = consumed },
			}, func(err error) { replyErr = err })

			var rpcErr *proto.Error
			require.That(t, errors.As(replyErr, &rpcErr) && rpcErr.Code == proto.CodeUnknown, "non-terminal replay must fail with CodeUnknown, got", replyErr)
			require.That(t, finishCalls == 1 && lastConsumed, finishCalls, lastConsumed)
			require.That(t, !f.h.interaction.active(), "dialog must be retired")
			require.That(t, f.fake.Counts().NativeSends == 0, "idempotent replay must not resend")
		})
	}

	t.Run("proven rollback allows manual retry without rotating op", func(t *testing.T) {
		f := newSteerDialogTestFixture(t)
		dlg := &routeDialog{
			writer: f.h.routes.writer,
			key:    driver.Answer{ID: "dlg-rb", Source: f.h.routes.writer.Source(), TurnID: "t1"},
			view:   proto.Dialog{ID: "pub-rb", BindingEpoch: 1, Method: "input"},
			phase:  dialogClaimed,
		}
		f.h.interaction.dialogs = map[string]*routeDialog{"pub-rb": dlg}
		f.ledger.set(failingRegLedger{routeLedger: f.ledger.base, failID: "dialog:dlg-rb", err: errors.New("sqlite busy")})

		var finishCalls int
		var lastConsumed bool
		var replyErr error
		f.h.handleDialogSteer(f.p, dlg, "pub-rb", &driver.SteerAction{
			TurnID: "t1",
			Text:   "> Q?\n\nA",
			Finish: func(consumed bool) { finishCalls++; lastConsumed = consumed },
		}, func(err error) { replyErr = err })
		f.ledger.reset()

		require.That(t, replyErr != nil && replyErr != errDialogNotPending, replyErr)
		require.That(t, finishCalls == 1 && !lastConsumed, finishCalls, lastConsumed)
		require.That(t, f.h.interaction.active() && dlg.phase == dialogManualRetry && dlg.view.ID != "pub-rb", dlg.phase, dlg.view.ID)
		require.That(t, f.fake.Counts().NativeSends == 0)
		require.That(t, f.h.routes.steerOp[dlg.key.ID] == "dialog:dlg-rb", f.h.routes.steerOp)
	})

	t.Run("commit lost with readable dispatch_fenced terminates old op and rotates opID", func(t *testing.T) {
		f := newSteerDialogTestFixture(t)
		dlg := &routeDialog{
			writer: f.h.routes.writer,
			key:    driver.Answer{ID: "dlg-fenced", Source: f.h.routes.writer.Source(), TurnID: "t1"},
			view:   proto.Dialog{ID: "pub-fenced", BindingEpoch: 1, Method: "input"},
			phase:  dialogClaimed,
		}
		f.h.interaction.dialogs = map[string]*routeDialog{"pub-fenced": dlg}
		opID := "dialog:dlg-fenced"
		f.ledger.set(&reviewFaultLedger{routeLedger: f.ledger.base, id: opID, state: "registration_commit"})

		var finishCalls int
		var lastConsumed bool
		var replyErr error
		f.h.handleDialogSteer(f.p, dlg, "pub-fenced", &driver.SteerAction{
			TurnID: "t1",
			Text:   "> Q?\n\nA",
			Finish: func(consumed bool) { finishCalls++; lastConsumed = consumed },
		}, func(err error) { replyErr = err })
		f.ledger.reset()

		var rpcErr *proto.Error
		require.That(t, errors.As(replyErr, &rpcErr) && rpcErr.Reason == "dispatch_fenced", replyErr)
		require.That(t, finishCalls == 1 && !lastConsumed, finishCalls, lastConsumed)
		require.That(t, f.h.interaction.active() && dlg.phase == dialogManualRetry && dlg.view.ID != "pub-fenced", dlg.phase, dlg.view.ID)
		require.That(t, f.fake.Counts().NativeSends == 0)
		row, err := f.s.index.Operation(t.Context(), opID)
		require.NoError(t, err)
		require.That(t, row.State == "failed" && row.Reason == "dispatch_fenced" && row.Receipt == "", row)
		nextOp := f.h.routes.steerOp[dlg.key.ID]
		require.That(t, nextOp != "" && nextOp != opID, nextOp)
	})
}

type replayStatusLedger struct {
	routeLedger
	id string
	op catalog.Operation
}

func (l *replayStatusLedger) RegisterOperation(ctx context.Context, op catalog.Operation, body []byte) (catalog.Operation, bool, error) {
	if op.ID == l.id {
		return l.op, false, nil
	}
	return l.routeLedger.RegisterOperation(ctx, op, body)
}
