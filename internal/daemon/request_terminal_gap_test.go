package daemon_test

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// requestTerminalDriver models an ACP-like writer whose prompt RPC has no early
// acceptance reply or native turn ID: SendWritten stays in flight until the
// entire turn terminates, while mid-turn reverse approval requests arrive on
// the event stream before SendWritten can return a Receipt.
type requestTerminalDriver struct {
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
	key := driver.NativeKey{Kind: "reqterm", Namespace: "ns", ID: "sess-1"}
	if req.Resume != nil {
		key = *req.Resume
	}
	b := &requestTerminalBinding{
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
	src      driver.Source
	events   chan driver.Event
	done     chan struct{}
	once     sync.Once
	seq      atomic.Uint64
	sends    atomic.Int32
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
	b.sends.Add(1)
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

// TestRequestLevelTerminalPromptContractGap characterizes Mogu's exact current
// shared-contract behavior (Gate C) for backends like `agy acp` whose prompt
// RPC provides only a request-level terminal result with no early turn ID:
//  1. Unkeyed mid-turn ApprovalRequested events arriving during send_attempting
//     are immediately declined (Cancelled: true) by interaction.go rather than
//     auto-approved or presented without turn correlation.
//  2. Writer loss or timeout before the request-level reply records `unknown`
//     in the durable ledger, preserves operationId/creationId idempotency with
//     zero automatic resend across duplicate submits and daemon restarts, and
//     keeps three peer instances isolated.
func TestRequestLevelTerminalPromptContractGap(t *testing.T) {
	cwd := t.TempDir()
	stateDir := filepath.Join(cwd, "state")

	drv := &requestTerminalDriver{opened: make(chan *requestTerminalBinding, 2)}
	peerA := drivertest.New(drivertest.Config{Kind: "fakeA", Namespace: "ns-a", Models: []driver.Model{{Provider: "pa", ID: "ma"}}})
	peerB := drivertest.New(drivertest.Config{Kind: "fakeB", Namespace: "ns-b", Models: []driver.Model{{Provider: "pb", ID: "mb"}}})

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

	// Concurrent session.new with identical creationId creates at most one session.
	newParams := proto.SessionNewParams{Cwd: cwd, RouteID: reqRoute, CreationID: "create-idempotent"}
	req1 := c1.send(proto.MethodSessionNew, newParams)
	req2 := c2.send(proto.MethodSessionNew, newParams)
	var open1, open2 proto.SessionOpened
	c1.mustWait(req1, &open1)
	c2.mustWait(req2, &open2)
	require.That(t, open1.Session.LogicalID == open2.Session.LogicalID && open1.Session.NativeID == "sess-1", open1, open2)

	b := <-drv.opened
	meta := c1.snapshot(open1.Session.Session).Meta
	c2.snapshot(meta.Session)

	// Submit a prompt that stays in-flight (waiting for request-level terminal reply).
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

	// Emit an unkeyed mid-turn permission request while operation is in send_attempting:
	// interaction.go:175 (`ev.TurnID == ""`) declines it safely (Cancelled: true).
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

	// Simulate writer crash / EOF before request-level terminal reply arrives:
	// operation becomes `unknown`, sends == 1, duplicate submission does not resend.
	_ = b.Close()
	var submitStatus proto.OperationStatus
	_ = c1.wait(submitReq, &submitStatus)
	gotOp := callResult[proto.OperationStatus](c2, proto.MethodOperationsGet, proto.OperationRef{OperationID: "op-reqterm-1"})
	require.That(t, gotOp.State == "unknown" && b.sends.Load() == 1, gotOp, b.sends.Load())

	dupOp := callResult[proto.OperationStatus](c1, proto.MethodSessionSubmit, proto.SubmitParams{
		Session:                  meta.Session,
		RouteID:                  reqRoute,
		OperationID:              "op-reqterm-1",
		ExpectedSelectionVersion: &meta.SelectionVersion,
		Intent:                   "next",
		Text:                     "run task needing permission",
	})
	require.That(t, dupOp.State == "unknown" && b.sends.Load() == 1, "duplicate operationId resent prompt", dupOp, b.sends.Load())

	// Peer backend instance A continues to operate independently while inst-req session is fenced.
	// Also test:
	//   - Two clients competing to answer one correlated interaction (exactly one succeeds).
	//   - Queued operation behind an active turn + accepted in-flight turn across daemon restart
	//     producing `interrupted_unsent` and `accepted` + `terminal_unknown` alongside `unknown`,
	//     all with zero automatic resend!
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

	// Queue a second operation behind the running turn on peer A.
	queuedA := callResult[proto.OperationStatus](m1, proto.MethodSessionSubmit, proto.SubmitParams{
		Session:                  metaA.Session,
		RouteID:                  routeA,
		OperationID:              "op-peer-queued",
		ExpectedSelectionVersion: &metaA.SelectionVersion,
		Intent:                   "next",
		Text:                     "queued behind active turn",
	})
	require.That(t, queuedA.State == "queued", queuedA)

	// Emit one correlated dialog on peer A and race m1 vs m2 to answer it:
	// exactly one client succeeds, the second gets CodeNotFound, and the native
	// writer receives Answer at most once.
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

	// Restart daemon while op-reqterm-1 is `unknown`, op-peer-accepted is `accepted` (in-flight),
	// and op-peer-queued is `queued` (unsent): verify all three recovery states and zero resends!
	stopMid()
	f2, _ := recoveryDaemon(t, daemon.Config{
		Token:       "secret",
		Cwd:         cwd,
		StateDir:    stateDir,
		Backends:    makeRegistry(),
		NoPlanUsage: true,
	})
	c3 := recoveryPeer(t, f2)

	afterUnknown := callResult[proto.OperationStatus](c3, proto.MethodOperationsGet, proto.OperationRef{OperationID: "op-reqterm-1"})
	require.That(t, afterUnknown.State == "unknown" && b.sends.Load() == 1, "restart altered unknown state or resent operation", afterUnknown)

	afterAccepted := callResult[proto.OperationStatus](c3, proto.MethodOperationsGet, proto.OperationRef{OperationID: "op-peer-accepted"})
	require.That(t, afterAccepted.State == "accepted" && afterAccepted.Reason == "terminal_unknown", "expected accepted + terminal_unknown after restart", afterAccepted)

	afterQueued := callResult[proto.OperationStatus](c3, proto.MethodOperationsGet, proto.OperationRef{OperationID: "op-peer-queued"})
	require.That(t, afterQueued.State == "interrupted_unsent", "expected interrupted_unsent for queued op after restart", afterQueued)

	require.That(t, peerA.Counts().NativeSends == sendsBeforeRestart, "restart automatically resent operations", peerA.Counts())
}
