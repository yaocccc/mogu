package daemon_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

type reqRunnerBackend struct {
	mu       sync.Mutex
	cwd      string
	nextSess int
	records  map[string][]driver.Record
	opened   chan *reqRunnerBinding
	sends    map[string]int
}

func newReqRunnerBackend(cwd string) *reqRunnerBackend {
	return &reqRunnerBackend{
		cwd:     cwd,
		records: map[string][]driver.Record{},
		opened:  make(chan *reqRunnerBinding, 8),
		sends:   map[string]int{},
	}
}

func (b *reqRunnerBackend) Namespace() string { return "req-wire-ns" }
func (b *reqRunnerBackend) Models(context.Context, string) ([]driver.RouteModel, error) {
	return []driver.RouteModel{{
		Model:    driver.Model{Provider: "local", ID: "m-req", Name: "Req Model"},
		Thinking: []string{"low", "high"},
	}}, nil
}
func (b *reqRunnerBackend) Discover(context.Context, string) (driver.Page, error) {
	return driver.Page{}, nil
}
func (b *reqRunnerBackend) ReadHistory(_ context.Context, key driver.NativeKey, span driver.Span) (driver.History, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	recs, ok := b.records[key.ID]
	if !ok {
		return driver.History{}, driver.ErrNotFound
	}
	start := 0
	if span.After != "" {
		found := false
		for i, r := range recs {
			if r.ID == span.After {
				start = i + 1
				found = true
				break
			}
		}
		if !found {
			return driver.History{}, driver.ErrHistory
		}
	}
	end := len(recs)
	if span.Through != "" {
		found := false
		for i := start; i < len(recs); i++ {
			if recs[i].ID == span.Through {
				end = i + 1
				found = true
				break
			}
		}
		if !found {
			return driver.History{}, driver.ErrHistory
		}
	}
	out := append([]driver.Record(nil), recs[start:end]...)
	through := ""
	if end > 0 {
		through = recs[end-1].ID
	}
	fp := fmt.Sprintf("fp-%d", end)
	if span.Fingerprint != "" && span.Fingerprint != fp {
		return driver.History{}, driver.ErrHistory
	}
	return driver.History{Records: out, Through: through, Fingerprint: fp, CWD: b.cwd}, nil
}

func (b *reqRunnerBackend) appendRecords(sessionID string, recs ...driver.Record) {
	b.mu.Lock()
	defer b.mu.Unlock()
	list := b.records[sessionID]
	for _, r := range recs {
		if len(list) > 0 {
			r.Parent = list[len(list)-1].ID
		}
		list = append(list, r)
	}
	b.records[sessionID] = list
}

func (b *reqRunnerBackend) Open(_ context.Context, req driver.OpenRequest) (driver.Binding, error) {
	b.mu.Lock()
	var key driver.NativeKey
	if req.Resume != nil {
		key = *req.Resume
	} else {
		b.nextSess++
		id := fmt.Sprintf("rs-%d", b.nextSess)
		key = driver.NativeKey{Kind: "reqwire", Namespace: b.Namespace(), ID: id}
		if _, exists := b.records[id]; !exists {
			b.records[id] = nil
		}
	}
	b.mu.Unlock()
	w := &reqRunnerBinding{
		parent:  b,
		src:     driver.Source{Key: key, Epoch: req.Epoch},
		events:  make(chan driver.Event, 32),
		started: make(chan reqAttempt, 8),
		stops:   make(chan string, 8),
		answers: make(chan driver.Answer, 8),
	}
	w.emit(driver.Event{Kind: driver.IdentityReady})
	b.opened <- w
	return w, nil
}

type reqAttempt struct {
	in   driver.Input
	done chan driver.RequestOutcome
}

type reqRunnerBinding struct {
	parent    *reqRunnerBackend
	src       driver.Source
	events    chan driver.Event
	seq       atomic.Uint64
	closeOnce sync.Once
	closed    atomic.Bool

	mu      sync.Mutex
	active  string
	started chan reqAttempt
	stops   chan string
	answers chan driver.Answer
}

func (w *reqRunnerBinding) Source() driver.Source       { return w.src }
func (w *reqRunnerBinding) Events() <-chan driver.Event { return w.events }
func (w *reqRunnerBinding) emit(ev driver.Event) {
	ev.Source = w.src
	ev.Seq = w.seq.Add(1)
	w.events <- ev
}
func (w *reqRunnerBinding) LiveModels(context.Context, *driver.ModelList) ([]driver.RouteModel, error) {
	return w.parent.Models(context.Background(), w.parent.cwd)
}
func (w *reqRunnerBinding) ConfirmIdle(context.Context) (bool, error) {
	if w.closed.Load() {
		return false, driver.ErrClosed
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.active == "", nil
}
func (w *reqRunnerBinding) Send(context.Context, driver.Input) (driver.Receipt, error) {
	return driver.Receipt{State: driver.NotWritten}, errors.New("Send unused when RequestRunner implemented")
}
func (w *reqRunnerBinding) StartRequest(ctx context.Context, in driver.Input, written chan<- struct{}) (driver.RequestSubmission, error) {
	if w.closed.Load() {
		if written != nil {
			close(written)
		}
		return driver.RequestSubmission{State: driver.RequestNotWritten}, driver.ErrClosed
	}
	if in.ConfirmSettings != nil {
		if err := in.ConfirmSettings(ctx, in.Thinking); err != nil {
			if written != nil {
				close(written)
			}
			return driver.RequestSubmission{State: driver.RequestNotWritten}, err
		}
	}
	w.mu.Lock()
	w.active = in.OperationID
	w.mu.Unlock()
	w.parent.mu.Lock()
	w.parent.sends[in.OperationID]++
	w.parent.mu.Unlock()
	if written != nil {
		close(written)
	}
	done := make(chan driver.RequestOutcome, 1)
	w.started <- reqAttempt{in: in, done: done}
	return driver.RequestSubmission{State: driver.RequestPending, Done: done}, nil
}
func (w *reqRunnerBinding) clearActive() {
	w.mu.Lock()
	w.active = ""
	w.mu.Unlock()
}
func (w *reqRunnerBinding) Stop(context.Context) error {
	if w.closed.Load() {
		return driver.ErrClosed
	}
	w.stops <- ""
	return nil
}
func (w *reqRunnerBinding) StopOperation(_ context.Context, op, _ string) error {
	if w.closed.Load() {
		return driver.ErrClosed
	}
	w.stops <- op
	return nil
}
func (w *reqRunnerBinding) Answer(_ context.Context, a driver.Answer) error {
	if w.closed.Load() {
		return driver.ErrClosed
	}
	w.answers <- a
	return nil
}
func (w *reqRunnerBinding) Close() error {
	w.closeOnce.Do(func() {
		w.closed.Store(true)
		close(w.events)
	})
	return nil
}

func TestRequestRunnerWireLifecycleStreamingDialogAndAbort(t *testing.T) {
	cwd := t.TempDir()
	b := newReqRunnerBackend(cwd)
	f := dialogFixture(t, cwd, driver.Instance{
		ID:           "reqwire",
		Kind:         "reqwire",
		Driver:       b,
		Health:       driver.Ready,
		Capabilities: driver.Capabilities{SetThinking: true, RequireVerifiedSettings: true, Steer: true},
	})
	c := f.connect(t)
	pv := callResult[proto.ModelsPreviewResult](c, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: cwd})
	require.That(t, len(pv.Routes) == 1, pv)
	routeID := pv.Routes[0].RouteID

	opened := callResult[proto.SessionOpened](c, proto.MethodSessionNew, proto.SessionNewParams{
		Cwd: cwd, RouteID: routeID, Thinking: "high",
	})
	h := opened.Session.Session
	c.snapshot(h)
	w := <-b.opened

	// 1. Submit first message: must return send_attempting immediately without waiting for turn end.
	op1 := callResult[proto.OperationStatus](c, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: h, OperationID: "op-1", RouteID: routeID, Thinking: "high", Text: "first prompt",
	})
	require.That(t, op1.State == "send_attempting", op1)
	att1 := <-w.started
	require.That(t, att1.in.OperationID == "op-1" && att1.in.Text == "first prompt", att1.in)

	// 2. Emit streaming LiveFrame while op-1 is still send_attempting (ledger must NOT advance to accepted!).
	w.emit(driver.Event{
		Kind:        driver.MessageUpdated,
		OperationID: "op-1",
		Live: &driver.LiveFrame{
			MessageCount: 2,
			Items: []view.Item{
				{ID: "u-1", Role: "user", Text: "first prompt", MessageIndex: 1},
				{ID: "a-1", Role: "assistant", Text: "streaming reply...", MessageIndex: 2},
			},
		},
	})
	snap := c.until(h, 2*time.Second, func(s proto.Snapshot) bool {
		return len(s.Items) >= 2 && s.Items[1].Text == "streaming reply..."
	})
	require.That(t, snap.Meta.Busy, snap.Meta)
	// Verify ledger still holds send_attempting (display is never an ACK).
	status1 := callResult[proto.OperationStatus](c, proto.MethodOperationsGet, proto.OperationRef{OperationID: "op-1"})
	require.That(t, status1.State == "send_attempting", status1)

	// 3. Emit reverse permission dialog correlated to op-1 (empty TurnID!) and answer it.
	w.emit(driver.Event{
		Kind:        driver.ApprovalRequested,
		OperationID: "op-1",
		ItemID:      "tool-1",
		Dialog: &driver.Dialog{
			ID:      "perm-1",
			Method:  "select",
			Title:   "Allow command?",
			Message: "Run echo hi",
			Options: []string{"Allow once", "Reject once"},
		},
	})
	dlg := c.singleRouteDialog(h, 2*time.Second)
	require.That(t, dlg.Title == "Allow command?", dlg)
	c.fails(proto.CodeBusy, proto.MethodSessionSubmit, proto.SubmitParams{Session: h, OperationID: "during-dialog", RouteID: routeID, Thinking: "high", Text: "not an answer"})
	c.fails(proto.CodeNotFound, proto.MethodOperationsGet, proto.OperationRef{OperationID: "during-dialog"})
	allow := "Allow once"
	epoch := dlg.BindingEpoch
	c.call(proto.MethodSessionDialog, proto.DialogResponse{
		Session: h, Dialog: dlg.ID, BindingEpoch: &epoch, Value: &allow,
	}, nil)
	ans := <-w.answers
	require.That(t, ans.ID == "perm-1" && ans.OperationID == "op-1" && ans.Value != nil && *ans.Value == "Allow once", ans)
	w.emit(driver.Event{Kind: driver.ApprovalEnded, OperationID: "op-1", ItemID: "tool-1", Dialog: &driver.Dialog{ID: "perm-1"}})

	// A settings change cannot be injected or saved for later.
	c.until(h, 2*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 0 })
	second := proto.SubmitParams{Session: h, OperationID: "op-2", RouteID: routeID, Thinking: "low", Text: "second prompt"}
	mismatch := c.wait(c.send(proto.MethodSessionSubmit, second), nil)
	require.That(t, mismatch != nil && mismatch.Code == proto.CodeUnavailable && mismatch.Reason == "active_route_mismatch", mismatch)
	c.fails(proto.CodeNotFound, proto.MethodOperationsGet, proto.OperationRef{OperationID: "op-2"})

	// Complete op-1 and verify history before explicitly sending op-2.
	b.appendRecords(w.src.Key.ID,
		driver.Record{ID: "step-0", Role: "user", Text: "first prompt"},
		driver.Record{ID: "step-1", Role: "assistant", Text: "done first"},
	)
	w.clearActive()
	att1.done <- driver.RequestOutcome{State: driver.Accepted, Outcome: driver.TurnCompleted, FinalAnswer: "done first"}

	c.until(h, 2*time.Second, func(s proto.Snapshot) bool {
		return !s.Meta.Busy && len(s.Items) == 2 && s.Items[1].Text == "done first"
	})
	// The display has only received "streaming reply..." when Done wins.
	// Never publish this intermediate text as the completed answer.
	require.That(t, awaitInbox(t, c, "unread")[0].Summary == "done first")
	c.fails(proto.CodeNotFound, proto.MethodOperationsGet, proto.OperationRef{OperationID: "op-2"})
	op2 := callResult[proto.OperationStatus](c, proto.MethodSessionSubmit, second)
	require.That(t, op2.State == "send_attempting", op2)
	att2 := <-w.started
	require.That(t, att2.in.OperationID == "op-2" && att2.in.Text == "second prompt" && att2.in.Thinking == "low", att2.in)
	status1 = callResult[proto.OperationStatus](c, proto.MethodOperationsGet, proto.OperationRef{OperationID: "op-1"})
	require.That(t, status1.State == "completed", status1)

	// Stale abort targeting op-1 while op-2 runs on the same bindingEpoch
	// must fail with stale_operation and leave op-2 untouched.
	errStale := c.wait(c.send(proto.MethodSessionAbort, proto.SessionRef{Session: h, BindingEpoch: &epoch, Operation: "op-1"}), nil)
	require.That(t, errStale != nil && errStale.Reason == "stale_operation", errStale)
	select {
	case badStop := <-w.stops:
		t.Fatalf("stale abort interrupted active op-2: %q", badStop)
	default:
	}

	// Abort op-2 with its exact send_attempting operation ID -> StopOperation receives "op-2".
	c.call(proto.MethodSessionAbort, proto.SessionRef{Session: h, BindingEpoch: &epoch, Operation: "op-2"}, nil)
	stoppedOp := <-w.stops
	require.That(t, stoppedOp == "op-2", stoppedOp)
	w.clearActive()
	att2.done <- driver.RequestOutcome{State: driver.Accepted, Outcome: driver.TurnInterrupted}

	c.until(h, 2*time.Second, func(s proto.Snapshot) bool {
		return !s.Meta.Busy
	})
	status2 := callResult[proto.OperationStatus](c, proto.MethodOperationsGet, proto.OperationRef{OperationID: "op-2"})
	require.That(t, status2.State == "failed" && status2.Reason == "interrupted", status2)

	// Verify exact send counts (no duplicate resends!).
	b.mu.Lock()
	require.That(t, len(b.sends) == 2 && b.sends["op-1"] == 1 && b.sends["op-2"] == 1, b.sends)
	b.mu.Unlock()
}

func TestRequestRunnerWireWriterCrashBecomesUnknownAndDeclinesUnrelatedDialog(t *testing.T) {
	cwd := t.TempDir()
	b := newReqRunnerBackend(cwd)
	f := dialogFixture(t, cwd, driver.Instance{
		ID:           "reqwire",
		Kind:         "reqwire",
		Driver:       b,
		Health:       driver.Ready,
		Capabilities: driver.Capabilities{SetThinking: true},
	})
	c := f.connect(t)
	pv := callResult[proto.ModelsPreviewResult](c, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: cwd})
	routeID := pv.Routes[0].RouteID

	opened := callResult[proto.SessionOpened](c, proto.MethodSessionNew, proto.SessionNewParams{
		Cwd: cwd, RouteID: routeID,
	})
	h := opened.Session.Session
	c.snapshot(h)
	w := <-b.opened

	// Uncorrelated dialog while idle must be automatically declined.
	w.emit(driver.Event{
		Kind:        driver.ApprovalRequested,
		OperationID: "wrong-op",
		Dialog:      &driver.Dialog{ID: "perm-rogue", Method: "select", Title: "Rogue", Options: []string{"Allow once"}},
	})
	declined := <-w.answers
	require.That(t, declined.ID == "perm-rogue" && declined.Cancelled, declined)

	// Start a request, then simulate writer exit before reply -> must become unknown/writer_closed.
	op := callResult[proto.OperationStatus](c, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: h, OperationID: "op-crash", RouteID: routeID, Text: "crash me",
	})
	require.That(t, op.State == "send_attempting", op)
	<-w.started

	w.emit(driver.Event{Kind: driver.BindingExited})
	_ = w.Close()

	c.until(h, 2*time.Second, func(s proto.Snapshot) bool {
		return s.Meta.SwitchState == "unknown"
	})
	status := callResult[proto.OperationStatus](c, proto.MethodOperationsGet, proto.OperationRef{OperationID: "op-crash"})
	require.That(t, status.State == "unknown" && status.Reason == "writer_closed", status)
}
