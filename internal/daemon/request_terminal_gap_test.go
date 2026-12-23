package daemon_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// requestTerminalStore accumulates creation, resume, and per-operation send
// counts across all bindings and daemon restarts so tests observe every native
// invocation rather than only an outdated binding instance.
type requestTerminalStore struct {
	mu        sync.Mutex
	creates   int
	resumes   int
	totalSend int
	sendsByOp map[string]int
}

func newRequestTerminalStore() *requestTerminalStore {
	return &requestTerminalStore{sendsByOp: make(map[string]int)}
}

func (s *requestTerminalStore) nextCreateID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.creates++
	return fmt.Sprintf("sess-%d", s.creates)
}

func (s *requestTerminalStore) recordResume() {
	s.mu.Lock()
	s.resumes++
	s.mu.Unlock()
}

func (s *requestTerminalStore) recordSend(opID string) {
	s.mu.Lock()
	s.totalSend++
	s.sendsByOp[opID]++
	s.mu.Unlock()
}

func (s *requestTerminalStore) counts() (creates, resumes, totalSends int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.creates, s.resumes, s.totalSend
}

func (s *requestTerminalStore) opSends(opID string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sendsByOp[opID]
}

// requestTerminalDriver models an ACP-like writer whose prompt RPC has no early
// acceptance reply or native turn ID: SendWritten stays in flight until the
// entire turn terminates, while mid-turn reverse approval requests arrive on
// the event stream before SendWritten can return a Receipt.
type requestTerminalDriver struct {
	store  *requestTerminalStore
	opened chan *requestTerminalBinding
}

func (d *requestTerminalDriver) DiscoveryNamespace() string { return "ns" }

func (d *requestTerminalDriver) ReadHistory(context.Context, driver.NativeKey, driver.Span) (driver.History, error) {
	return driver.History{}, nil
}

func (d *requestTerminalDriver) Models(context.Context, string) ([]driver.Model, error) {
	return []driver.Model{{Provider: "test", ID: "req-terminal-model", Name: "Request Terminal Model"}}, nil
}

func (d *requestTerminalDriver) Discover(context.Context, string) (driver.Page, error) {
	return driver.Page{}, nil
}

func (d *requestTerminalDriver) Open(_ context.Context, req driver.OpenRequest) (driver.Binding, error) {
	var key driver.NativeKey
	if req.Resume != nil {
		d.store.recordResume()
		key = *req.Resume
	} else {
		key = driver.NativeKey{Kind: "reqterm", Namespace: "ns", ID: d.store.nextCreateID()}
	}
	b := &requestTerminalBinding{
		store:    d.store,
		src:      driver.Source{Key: key, Epoch: req.Epoch},
		events:   make(chan driver.Event, 16),
		done:     make(chan struct{}),
		inSend:   make(chan struct{}, 1),
		finish:   make(chan driver.Receipt, 1),
		answered: make(chan driver.Answer, 4),
	}
	b.emit(driver.Event{Kind: driver.IdentityReady})
	if d.opened != nil {
		d.opened <- b
	}
	return b, nil
}

type requestTerminalBinding struct {
	store    *requestTerminalStore
	src      driver.Source
	events   chan driver.Event
	done     chan struct{}
	once     sync.Once
	seq      atomic.Uint64
	inSend   chan struct{}
	finish   chan driver.Receipt
	answered chan driver.Answer
}

func (b *requestTerminalBinding) Source() driver.Source       { return b.src }
func (b *requestTerminalBinding) Events() <-chan driver.Event { return b.events }

func (b *requestTerminalBinding) LiveModels(context.Context, *driver.ModelList) ([]driver.RouteModel, error) {
	return []driver.RouteModel{{Model: driver.Model{Provider: "test", ID: "req-terminal-model", Name: "Request Terminal Model"}}}, nil
}

func (b *requestTerminalBinding) emit(ev driver.Event) {
	ev.Source = b.src
	ev.Seq = b.seq.Add(1)
	b.events <- ev
}

func (b *requestTerminalBinding) Send(ctx context.Context, in driver.Input) (driver.Receipt, error) {
	return b.SendWritten(ctx, in, nil)
}

func (b *requestTerminalBinding) SendWritten(ctx context.Context, in driver.Input, written chan<- struct{}) (driver.Receipt, error) {
	if in.ConfirmSettings != nil {
		if err := in.ConfirmSettings(ctx, in.Thinking); err != nil {
			if written != nil {
				close(written)
			}
			return driver.Receipt{State: driver.NotWritten}, err
		}
	}
	b.store.recordSend(in.OperationID)
	if written != nil {
		close(written)
	}
	select {
	case b.inSend <- struct{}{}:
	default:
	}
	select {
	case r := <-b.finish:
		return r, nil
	case <-ctx.Done():
		return driver.Receipt{State: driver.Unknown}, errors.Join(driver.ErrDeliveryUnknown, ctx.Err())
	case <-b.done:
		return driver.Receipt{State: driver.Unknown}, errors.Join(driver.ErrDeliveryUnknown, driver.ErrClosed)
	}
}

func (b *requestTerminalBinding) Answer(_ context.Context, a driver.Answer) error {
	b.answered <- a
	return nil
}

func (b *requestTerminalBinding) Stop(context.Context) error { return nil }

func (b *requestTerminalBinding) Close() error {
	b.once.Do(func() {
		close(b.done)
		close(b.events)
	})
	return nil
}

// TestRequestLevelTerminalPromptContractGap characterizes Mogu's current shared
// contracts (Gate C gap characterization, NOT proof that Gate C is resolved)
// for protocols like `agy acp` whose prompt RPC returns only one turn-long
// request-level result without an early native turn ID:
//  1. Unkeyed mid-turn ApprovalRequested events during send_attempting are
//     declined safely (Cancelled: true) by interaction.go; writer loss before
//     terminal reply records `unknown` with zero automatic resend across
//     duplicate submissions and daemon restarts (verified on shared driver
//     counters across all bindings).
//  2. Dispatch context timeout without writer closure yields `Unknown` +
//     `ErrDeliveryUnknown` with at most one native send.
//  3. A request-level terminal success returning `TurnID == ""` (`Started`)
//     cannot settle to `completed` without `UnkeyedTurns` + `ConfirmIdle`,
//     confirming why Gate C requires shared-contract review before P2 enablement.
func TestRequestLevelTerminalPromptContractGap(t *testing.T) {
	t.Run("unkeyed_approval_writer_eof_and_cross_restart_ledger", func(t *testing.T) {
		root := t.TempDir()
		cwd := filepath.Join(root, "proj")
		stateDir := filepath.Join(root, "state")
		require.NoError(t, os.MkdirAll(cwd, 0700))
		require.NoError(t, os.MkdirAll(stateDir, 0700))

		peerA := drivertest.New(drivertest.Config{Kind: "fakeA", Namespace: "nsA", Models: []driver.Model{{Provider: "provA", ID: "model-a", Name: "Model A"}}})
		peerB := drivertest.New(drivertest.Config{Kind: "fakeB", Namespace: "nsB", Models: []driver.Model{{Provider: "provB", ID: "model-b", Name: "Model B"}}})
		store := newRequestTerminalStore()
		drv := &requestTerminalDriver{store: store, opened: make(chan *requestTerminalBinding, 4)}

		makeRegistry := func() *driver.Registry {
			reg, err := driver.NewRegistry(
				driver.Instance{ID: "inst-a", Kind: "fakeA", Driver: peerA, Health: driver.Ready},
				driver.Instance{ID: "inst-b", Kind: "fakeB", Driver: peerB, Health: driver.Ready},
				driver.Instance{ID: "inst-req", Kind: "reqterm", Driver: drv, Health: driver.Ready},
			)
			require.NoError(t, err)
			return reg
		}

		f, stopDaemon := recoveryDaemon(t, daemon.Config{
			Token:       "secret",
			Cwd:         cwd,
			StateDir:    stateDir,
			Backends:    makeRegistry(),
			NoPlanUsage: true,
		})
		c1, c2 := recoveryPeer(t, f), recoveryPeer(t, f)
		pv := callResult[proto.ModelsPreviewResult](c1, proto.MethodModelsPreview, nil)
		require.That(t, len(pv.Routes) == 3, pv.Routes)

		var reqRoute, routeA string
		for _, r := range pv.Routes {
			switch r.BackendID {
			case "inst-req":
				reqRoute = r.RouteID
			case "inst-a":
				routeA = r.RouteID
			}
		}
		require.That(t, reqRoute != "" && routeA != "", pv.Routes)

		// Concurrent session.new with identical creationId invokes driver Open(create) at most once.
		newParams := proto.SessionNewParams{Cwd: cwd, RouteID: reqRoute, CreationID: "create-idempotent"}
		req1 := c1.send(proto.MethodSessionNew, newParams)
		req2 := c2.send(proto.MethodSessionNew, newParams)
		var open1, open2 proto.SessionOpened
		c1.mustWait(req1, &open1)
		c2.mustWait(req2, &open2)
		creates, resumes, totalSends := store.counts()
		require.That(t, creates == 1 && resumes == 0 && totalSends == 0, creates, resumes, totalSends)
		require.That(t, open1.Session.LogicalID == open2.Session.LogicalID && open1.Session.NativeID == "sess-1" && open2.Session.NativeID == "sess-1", open1, open2)

		createOp := callResult[proto.OperationStatus](c1, proto.MethodOperationsGet, proto.OperationRef{OperationID: "create-idempotent"})
		require.That(t, createOp.State == "bound" && createOp.LogicalID == open1.Session.LogicalID, createOp)

		b := <-drv.opened
		meta := c1.snapshot(open1.Session.Session).Meta
		c2.snapshot(meta.Session)

		submitReq := c1.send(proto.MethodSessionSubmit, proto.SubmitParams{
			Session:                  meta.Session,
			RouteID:                  reqRoute,
			OperationID:              "op-reqterm-1",
			ExpectedSelectionVersion: &meta.SelectionVersion,
			Intent:                   "next",
			Text:                     "run task needing permission",
		})
		select {
		case <-b.inSend:
		case <-time.After(3 * time.Second):
			t.Fatal("SendWritten not entered")
		}

		// Unkeyed mid-turn permission request during send_attempting is declined safely.
		b.emit(driver.Event{
			Kind:   driver.ApprovalRequested,
			TurnID: "",
			ItemID: "call_1",
			Dialog: &driver.Dialog{
				ID:      "dlg-unkeyed",
				Method:  "select",
				Title:   "Run command",
				Message: "echo test",
				Options: []string{"Allow once", "Reject"},
			},
		})
		select {
		case ans := <-b.answered:
			require.That(t, ans.ID == "dlg-unkeyed" && ans.Cancelled && !ans.ApproveOnce && ans.Value == nil, "unkeyed dialog was not safely declined", ans)
		case <-time.After(3 * time.Second):
			t.Fatal("expected unkeyed mid-turn approval to be declined by current interaction.go contract")
		}
		require.That(t, len(c1.snapshot(meta.Session).Meta.Dialogs) == 0, "unkeyed dialog unexpectedly exposed without turn correlation")

		// Writer EOF before request-level terminal reply records `unknown` with sends == 1.
		_ = b.Close()
		var submitStatus proto.OperationStatus
		c1.mustWait(submitReq, &submitStatus)
		require.That(t, submitStatus.State == "unknown" && submitStatus.OperationID == "op-reqterm-1" && submitStatus.LogicalID == open1.Session.LogicalID, submitStatus)

		gotOp := callResult[proto.OperationStatus](c2, proto.MethodOperationsGet, proto.OperationRef{OperationID: "op-reqterm-1"})
		creates, resumes, totalSends = store.counts()
		require.That(t, gotOp.State == "unknown" && gotOp.OperationID == "op-reqterm-1" && gotOp.LogicalID == open1.Session.LogicalID && creates == 1 && resumes == 0 && totalSends == 1 && store.opSends("op-reqterm-1") == 1, gotOp, creates, resumes, totalSends)

		dupOp := callResult[proto.OperationStatus](c1, proto.MethodSessionSubmit, proto.SubmitParams{
			Session:                  meta.Session,
			RouteID:                  reqRoute,
			OperationID:              "op-reqterm-1",
			ExpectedSelectionVersion: &meta.SelectionVersion,
			Intent:                   "next",
			Text:                     "run task needing permission",
		})
		_, resumes, totalSends = store.counts()
		require.That(t, dupOp.State == "unknown" && dupOp.OperationID == "op-reqterm-1" && dupOp.LogicalID == open1.Session.LogicalID && resumes == 0 && totalSends == 1, "duplicate operationId opened new binding or resent prompt", dupOp, resumes, totalSends)

		// Peer backend A operates independently, handles competing dialog answers, and tests restart recovery.
		captureA := &dialogBackend{
			Fake:    peerA,
			opened:  make(chan *dialogWriter, 1),
			answers: make(chan driver.Answer, 4),
			results: make(chan error, 4),
		}
		captureA.results <- nil
		regWithCapture := func() *driver.Registry {
			reg, err := driver.NewRegistry(
				driver.Instance{ID: "inst-a", Kind: "fakeA", Driver: captureA, Health: driver.Ready},
				driver.Instance{ID: "inst-b", Kind: "fakeB", Driver: peerB, Health: driver.Ready},
				driver.Instance{ID: "inst-req", Kind: "reqterm", Driver: drv, Health: driver.Ready},
			)
			require.NoError(t, err)
			return reg
		}
		stopDaemon()
		fMid, stopMid := recoveryDaemon(t, daemon.Config{
			Token:       "secret",
			Cwd:         cwd,
			StateDir:    stateDir,
			Backends:    regWithCapture(),
			NoPlanUsage: true,
		})
		m1, m2 := recoveryPeer(t, fMid), recoveryPeer(t, fMid)

		openA := callResult[proto.SessionOpened](m1, proto.MethodSessionNew, proto.SessionNewParams{
			Cwd:        cwd,
			RouteID:    routeA,
			CreationID: "create-peer-a",
		})
		metaA := m1.snapshot(openA.Session.Session).Meta
		m2.snapshot(metaA.Session)

		subA := callResult[proto.OperationStatus](m1, proto.MethodSessionSubmit, proto.SubmitParams{
			Session:                  metaA.Session,
			RouteID:                  routeA,
			OperationID:              "op-peer-accepted",
			ExpectedSelectionVersion: &metaA.SelectionVersion,
			Intent:                   "next",
			Text:                     "active turn on peer A",
		})
		require.That(t, subA.State == "accepted", subA)
		writerA := <-captureA.opened

		queuedA := callResult[proto.OperationStatus](m1, proto.MethodSessionSubmit, proto.SubmitParams{
			Session:                  metaA.Session,
			RouteID:                  routeA,
			OperationID:              "op-peer-queued",
			ExpectedSelectionVersion: &metaA.SelectionVersion,
			Intent:                   "next",
			Text:                     "queued behind active turn",
		})
		require.That(t, queuedA.State == "queued", queuedA)

		require.NoError(t, peerA.Emit(writerA.Binding, driver.Event{
			Kind:   driver.ApprovalRequested,
			TurnID: subA.NativeReceipt,
			ItemID: "item-dlg-1",
			Dialog: &driver.Dialog{
				ID:      "native-dlg-1",
				Method:  "select",
				Title:   "Approve action",
				Message: "Select an option",
				Options: []string{"Allow once", "Reject"},
			},
		}))
		var pubDlg proto.Dialog
		m1.until(metaA.Session, 3*time.Second, func(s proto.Snapshot) bool {
			if len(s.Meta.Dialogs) == 1 {
				pubDlg = s.Meta.Dialogs[0]
				return true
			}
			return false
		})
		m2.until(metaA.Session, 3*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 1 })

		pick := "Allow once"
		epoch := pubDlg.BindingEpoch
		dlgParams := proto.DialogResponse{
			Session:      metaA.Session,
			Dialog:       pubDlg.ID,
			BindingEpoch: &epoch,
			Value:        &pick,
		}
		r1 := m1.send(proto.MethodSessionDialog, dlgParams)
		r2 := m2.send(proto.MethodSessionDialog, dlgParams)
		var empty1, empty2 struct{}
		e1 := m1.wait(r1, &empty1)
		e2 := m2.wait(r2, &empty2)
		require.That(t, (e1 == nil) != (e2 == nil) && len(captureA.answers) == 1, "two competing clients must produce exactly one winner", e1, e2, len(captureA.answers))
		m1.until(metaA.Session, 3*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 0 })

		sendsBeforeRestart := peerA.Counts().NativeSends
		require.That(t, sendsBeforeRestart == 1, sendsBeforeRestart)

		// Restart daemon and verify shared store counters across all bindings, plus idempotent lookup & resubmit.
		stopMid()
		f2, _ := recoveryDaemon(t, daemon.Config{
			Token:       "secret",
			Cwd:         cwd,
			StateDir:    stateDir,
			Backends:    makeRegistry(),
			NoPlanUsage: true,
		})
		c3 := recoveryPeer(t, f2)

		afterCreate := callResult[proto.OperationStatus](c3, proto.MethodOperationsGet, proto.OperationRef{OperationID: "create-idempotent"})
		replayCreate := callResult[proto.SessionOpened](c3, proto.MethodSessionNew, newParams)
		require.That(t, afterCreate.State == "bound" && replayCreate.Session.LogicalID == open1.Session.LogicalID && replayCreate.Session.NativeID == "sess-1", afterCreate, replayCreate)

		afterUnknown := callResult[proto.OperationStatus](c3, proto.MethodOperationsGet, proto.OperationRef{OperationID: "op-reqterm-1"})
		replaySubmit := callResult[proto.OperationStatus](c3, proto.MethodSessionSubmit, proto.SubmitParams{
			Session:                  replayCreate.Session.Session,
			RouteID:                  reqRoute,
			OperationID:              "op-reqterm-1",
			ExpectedSelectionVersion: &meta.SelectionVersion,
			Intent:                   "next",
			Text:                     "run task needing permission",
		})
		creates, resumes, totalSends = store.counts()
		require.That(t, afterUnknown.State == "unknown" && afterUnknown.OperationID == "op-reqterm-1" && afterUnknown.LogicalID == open1.Session.LogicalID, afterUnknown)
		require.That(t, replaySubmit.State == "unknown" && replaySubmit.OperationID == "op-reqterm-1" && replaySubmit.LogicalID == open1.Session.LogicalID, replaySubmit)
		require.That(t, creates == 1 && resumes == 0 && totalSends == 1 && store.opSends("op-reqterm-1") == 1, "restart opened new binding or resent operation", creates, resumes, totalSends)

		afterAccepted := callResult[proto.OperationStatus](c3, proto.MethodOperationsGet, proto.OperationRef{OperationID: "op-peer-accepted"})
		require.That(t, afterAccepted.State == "accepted" && afterAccepted.Reason == "terminal_unknown", "expected accepted + terminal_unknown after restart", afterAccepted)

		afterQueued := callResult[proto.OperationStatus](c3, proto.MethodOperationsGet, proto.OperationRef{OperationID: "op-peer-queued"})
		require.That(t, afterQueued.State == "interrupted_unsent", "expected interrupted_unsent for queued op after restart", afterQueued)
		require.That(t, peerA.Counts().NativeSends == sendsBeforeRestart, "restart automatically resent peerA operations", peerA.Counts())
	})

	t.Run("dispatch_wait_timeout_without_writer_close", func(t *testing.T) {
		store := newRequestTerminalStore()
		drv := &requestTerminalDriver{store: store, opened: make(chan *requestTerminalBinding, 1)}
		reg, err := driver.NewRegistry(driver.Instance{ID: "inst-req", Kind: "reqterm", Driver: drv, Health: driver.Ready})
		require.NoError(t, err)

		var ctrl execution.Controller
		sess, err := ctrl.Open(t.Context(), reg, "inst-req", driver.OpenRequest{CWD: "/tmp", Epoch: 1})
		require.NoError(t, err)
		defer sess.Close()

		waitCtx, cancel := context.WithTimeout(t.Context(), 60*time.Millisecond)
		defer cancel()
		admitted := make(chan struct{})
		rec, sendErr := sess.SendAdmitted(waitCtx, driver.Input{OperationID: "op-timeout-1", Text: "long turn", Intent: "next"}, admitted)
		<-admitted
		creates, resumes, totalSends := store.counts()
		require.That(t, rec.State == driver.Unknown && errors.Is(sendErr, driver.ErrDeliveryUnknown) && errors.Is(sendErr, context.DeadlineExceeded), rec, sendErr)
		require.That(t, creates == 1 && resumes == 0 && totalSends == 1 && store.opSends("op-timeout-1") == 1, creates, resumes, totalSends)
	})

	t.Run("request_terminal_success_without_early_turn_id_remains_unsettled", func(t *testing.T) {
		root := t.TempDir()
		cwd := filepath.Join(root, "proj")
		stateDir := filepath.Join(root, "state")
		require.NoError(t, os.MkdirAll(cwd, 0700))
		require.NoError(t, os.MkdirAll(stateDir, 0700))

		store := newRequestTerminalStore()
		drv := &requestTerminalDriver{store: store, opened: make(chan *requestTerminalBinding, 2)}
		reg, err := driver.NewRegistry(driver.Instance{ID: "inst-req", Kind: "reqterm", Driver: drv, Health: driver.Ready})
		require.NoError(t, err)

		f, _ := recoveryDaemon(t, daemon.Config{
			Token:       "secret",
			Cwd:         cwd,
			StateDir:    stateDir,
			Backends:    reg,
			NoPlanUsage: true,
		})
		c := recoveryPeer(t, f)
		pv := callResult[proto.ModelsPreviewResult](c, proto.MethodModelsPreview, nil)
		routeID := pv.Routes[0].RouteID

		opened := callResult[proto.SessionOpened](c, proto.MethodSessionNew, proto.SessionNewParams{
			Cwd:        cwd,
			RouteID:    routeID,
			CreationID: "create-terminal-only",
		})
		b := <-drv.opened
		meta := c.snapshot(opened.Session.Session).Meta

		req := c.send(proto.MethodSessionSubmit, proto.SubmitParams{
			Session:                  meta.Session,
			RouteID:                  routeID,
			OperationID:              "op-terminal-only",
			ExpectedSelectionVersion: &meta.SelectionVersion,
			Intent:                   "next",
			Text:                     "finish without native turnId",
		})
		<-b.inSend
		// Deliver a turn-end receipt with no native TurnID (the only response shape ACP prompt provides).
		b.finish <- driver.Receipt{State: driver.Accepted, Disposition: driver.Started, TurnID: ""}

		var sub proto.OperationStatus
		c.mustWait(req, &sub)
		got := callResult[proto.OperationStatus](c, proto.MethodOperationsGet, proto.OperationRef{OperationID: "op-terminal-only"})
		// Without UnkeyedTurns+ConfirmIdle or a RequestTurnRunner contract extension,
		// an unkeyed Started receipt stays in `accepted` rather than settling to `completed`.
		require.That(t, sub.State == "accepted" && got.State == "accepted" && store.opSends("op-terminal-only") == 1, sub, got)
	})
}
