package agy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/view"
)

const (
	historySettleTimeout = 2 * time.Second
	closeRPCTimeout      = 500 * time.Millisecond
)

type binding struct {
	d         *Driver
	c         *client
	src       driver.Source
	sessionID string
	config    *configState

	events    chan driver.Event
	emitMu    sync.Mutex
	seq       uint64
	closingCh chan struct{}
	pumpDone  chan struct{}

	mu           sync.Mutex
	closed       bool
	activeOp     string
	proj         *turnProjector
	dialogs      map[string]*pendingDialog
	nextDialog   uint64
	handledSeq   uint64
	handledCh    chan struct{}

	turnWG    sync.WaitGroup
	closeOnce sync.Once
	closeErr  error
}

func newBinding(d *Driver, c *client, src driver.Source, sessionID string, rawSession json.RawMessage) *binding {
	cfg := newConfigState()
	cfg.applySessionResult(rawSession)
	return &binding{
		d:         d,
		c:         c,
		src:       src,
		sessionID: sessionID,
		config:    cfg,
		events:    make(chan driver.Event, 256),
		closingCh: make(chan struct{}),
		proj:      newTurnProjector(),
		dialogs:   map[string]*pendingDialog{},
		handledCh: make(chan struct{}),
	}
}

func (b *binding) start(initialName string) {
	b.emit(driver.Event{
		Kind:  driver.IdentityReady,
		Text:  initialName,
		State: b.InitialState(),
	})
	b.pumpDone = make(chan struct{})
	go b.pumpLoop()
}

func (b *binding) pumpLoop() {
	defer close(b.pumpDone)
	for {
		select {
		case ev, ok := <-b.c.Events():
			if !ok {
				// Unexpected transport EOF: notify daemon so FencedReleaseOnEOF
				// triggers bounded cleanup even before Close() is called.
				b.emit(driver.Event{Kind: driver.BindingExited})
				return
			}
			b.handleRPCEvent(ev)
			if ev.Seq > 0 {
				b.markHandled(ev.Seq)
			}
		case <-b.closingCh:
			return
		}
	}
}

func (b *binding) markHandled(seq uint64) {
	b.mu.Lock()
	if seq > b.handledSeq {
		b.handledSeq = seq
		close(b.handledCh)
		b.handledCh = make(chan struct{})
	}
	b.mu.Unlock()
}

func (b *binding) waitHandled(target uint64) {
	if target == 0 {
		return
	}
	for {
		b.mu.Lock()
		if b.handledSeq >= target {
			b.mu.Unlock()
			return
		}
		ch := b.handledCh
		b.mu.Unlock()
		select {
		case <-ch:
		case <-b.pumpDone:
			return
		case <-b.closingCh:
			return
		}
	}
}

func (b *binding) emit(ev driver.Event) bool {
	b.emitMu.Lock()
	defer b.emitMu.Unlock()
	select {
	case <-b.closingCh:
		return false
	default:
	}
	b.seq++
	ev.Source = b.src
	ev.Seq = b.seq
	select {
	case b.events <- ev:
		return true
	case <-b.closingCh:
		return false
	}
}

func (b *binding) Source() driver.Source      { return b.src }
func (b *binding) Events() <-chan driver.Event { return b.events }

func (b *binding) isClosed() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.closed || b.c.Err() != nil
}

func (b *binding) InitialState() *driver.StateUpdate {
	return b.stateUpdate()
}

func (b *binding) stateUpdate() *driver.StateUpdate {
	modelID, thinking, _ := b.config.current()
	if modelID == "" && thinking == "" {
		return nil
	}
	st := &driver.StateUpdate{}
	if modelID != "" {
		name := modelID
		if rows, err := b.config.liveModels(); err == nil {
			for _, r := range rows {
				if r.ID == modelID && r.Name != "" {
					name = r.Name
					break
				}
			}
		}
		st.Model = &view.ModelInfo{
			Provider: providerName,
			ID:       modelID,
			Name:     name,
		}
	}
	t := thinking
	st.Thinking = &t
	return st
}

func (b *binding) LiveModels(ctx context.Context, list *driver.ModelList) ([]driver.RouteModel, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if b.isClosed() {
		return nil, driver.ErrClosed
	}
	rows, err := b.config.liveModels()
	if err != nil {
		return nil, err
	}
	if list != nil {
		infos := make([]view.ModelInfo, 0, len(rows))
		for _, r := range rows {
			infos = append(infos, view.ModelInfo{
				Provider: r.Provider,
				ID:       r.ID,
				Name:     r.Name,
			})
		}
		list.Models = infos
	}
	return rows, nil
}

func (b *binding) ReadLiveHistory(ctx context.Context, after string) (driver.History, error) {
	if err := ctx.Err(); err != nil {
		return driver.History{}, err
	}
	if b.isClosed() {
		return driver.History{}, driver.ErrClosed
	}
	return b.d.store.ReadHistory(ctx, b.src.Key, driver.Span{After: after})
}

func (b *binding) applySettings(ctx context.Context, provider, modelID, thinking string, emitState bool) (string, error) {
	if provider != "" && provider != providerName {
		return "", fmt.Errorf("%w: unsupported provider %q", driver.ErrSettingsUnconfirmed, provider)
	}
	curModel, curThink, curLevels := b.config.current()

	if modelID != "" && modelID != curModel {
		if !b.config.hasModel(modelID) {
			return "", fmt.Errorf("%w: model %q not available on this session", driver.ErrSettingsUnconfirmed, modelID)
		}
		if err := b.setConfigOption(ctx, "model", modelID); err != nil {
			return "", fmt.Errorf("%w: %v", driver.ErrSettingsUnconfirmed, err)
		}
		curModel, curThink, curLevels = b.config.current()
		if curModel != modelID {
			return "", fmt.Errorf("%w: model remained %q instead of %q", driver.ErrSettingsUnconfirmed, curModel, modelID)
		}
	}

	if thinking != "" {
		if !slices.Contains(curLevels, thinking) {
			return "", fmt.Errorf("%w: thinking %q not supported for model %q", driver.ErrSettingsUnconfirmed, thinking, curModel)
		}
		if curThink != thinking {
			if err := b.setConfigOption(ctx, "thought_level", thinking); err != nil {
				return "", fmt.Errorf("%w: %v", driver.ErrSettingsUnconfirmed, err)
			}
			_, curThink, _ = b.config.current()
			if curThink != thinking {
				return "", fmt.Errorf("%w: thinking remained %q instead of %q", driver.ErrSettingsUnconfirmed, curThink, thinking)
			}
		}
	}

	if emitState {
		if st := b.stateUpdate(); st != nil {
			b.emit(driver.Event{Kind: driver.StateUpdated, State: st})
		}
	}
	return curThink, nil
}

func (b *binding) setConfigOption(ctx context.Context, configID, value string) error {
	var res struct {
		ConfigOptions []configOption `json:"configOptions"`
	}
	_, err := b.c.Call(ctx, "session/set_config_option", map[string]string{
		"sessionId": b.sessionID,
		"configId":  configID,
		"value":     value,
	}, &res)
	if err != nil {
		return err
	}
	b.config.applyConfigOptions(res.ConfigOptions)
	return nil
}

// StartRequest implements driver.RequestRunner: verifies settings, writes
// session/prompt (closing written), and returns RequestPending immediately so
// long-running turns settle asynchronously on sub.Done.
func (b *binding) StartRequest(ctx context.Context, in driver.Input, written chan<- struct{}) (driver.RequestSubmission, error) {
	signalWritten := func() {
		if written != nil {
			close(written)
			written = nil
		}
	}
	defer signalWritten()

	notWritten := func(err error) (driver.RequestSubmission, error) {
		signalWritten()
		return driver.RequestSubmission{State: driver.RequestNotWritten}, err
	}

	if err := ctx.Err(); err != nil {
		return notWritten(err)
	}
	if len(in.Images) > 0 || in.Intent == "steer" || in.Speed != "" {
		return notWritten(driver.ErrUnavailable)
	}

	op := in.OperationID
	if op == "" {
		op = "op"
	}

	b.mu.Lock()
	if b.closed || b.c.Err() != nil {
		b.mu.Unlock()
		return notWritten(driver.ErrClosed)
	}
	if b.activeOp != "" || len(b.dialogs) > 0 {
		b.mu.Unlock()
		return notWritten(driver.ErrBusy)
	}
	b.activeOp = op
	b.proj.reset(op)
	b.turnWG.Add(1)
	b.mu.Unlock()

	rollback := func() {
		b.mu.Lock()
		if b.activeOp == op {
			b.activeOp = ""
		}
		b.mu.Unlock()
		b.turnWG.Done()
	}

	// Verify model and thinking before writing session/prompt.
	actualThinking := ""
	if in.Model != "" || in.Provider != "" || in.Thinking != "" {
		var err error
		actualThinking, err = b.applySettings(ctx, in.Provider, in.Model, in.Thinking, true)
		if err != nil {
			rollback()
			return notWritten(err)
		}
	} else {
		_, actualThinking, _ = b.config.current()
	}
	if in.ConfirmSettings != nil {
		if err := in.ConfirmSettings(ctx, actualThinking); err != nil {
			rollback()
			return notWritten(err)
		}
	}

	// Write session/prompt and hand barrier ownership to StartCall.
	barrier := written
	written = nil
	st, respCh, err := b.c.StartCall(ctx, "session/prompt", map[string]any{
		"sessionId": b.sessionID,
		"prompt": []map[string]string{
			{"type": "text", "text": in.Text},
		},
	}, barrier)
	if err != nil {
		rollback()
		if st == writeNone {
			return driver.RequestSubmission{State: driver.RequestNotWritten}, err
		}
		return driver.RequestSubmission{State: driver.RequestUnknown}, errors.Join(driver.ErrDeliveryUnknown, err)
	}

	done := make(chan driver.RequestOutcome, 1)
	go b.observeRequest(op, respCh, done)
	return driver.RequestSubmission{State: driver.RequestPending, Done: done}, nil
}

func (b *binding) observeRequest(op string, respCh <-chan rpcResponse, done chan<- driver.RequestOutcome) {
	defer b.turnWG.Done()
	defer close(done)

	var res rpcResponse
	select {
	case res = <-respCh:
	case <-b.closingCh:
		b.cancelDialogsForOp(op)
		b.finishActiveOp(op)
		done <- driver.RequestOutcome{
			State:  driver.Unknown,
			Reason: "writer_closed",
			Err:    driver.ErrDeliveryUnknown,
		}
		return
	}

	b.waitHandled(res.afterSeq)
	b.cancelDialogsForOp(op)
	emitted := b.finishActiveOp(op)

	if res.err != nil {
		var re *remoteError
		if errors.As(res.err, &re) {
			if !emitted && isPreExecRemoteError(res.err) {
				// Leave Reason empty so finishRequest persists standard
				// "not_accepted", preserving client draft restoration.
				done <- driver.RequestOutcome{
					State: driver.Rejected,
					Err:   res.err,
				}
				return
			}
			done <- driver.RequestOutcome{
				State:  driver.Unknown,
				Reason: "rpc_error",
				Err:    errors.Join(driver.ErrDeliveryUnknown, res.err),
			}
			return
		}
		done <- driver.RequestOutcome{
			State:  driver.Unknown,
			Reason: "writer_closed",
			Err:    errors.Join(driver.ErrDeliveryUnknown, res.err),
		}
		return
	}

	var body struct {
		StopReason string `json:"stopReason"`
	}
	if json.Unmarshal(res.result, &body) != nil {
		done <- driver.RequestOutcome{
			State:   driver.Accepted,
			Outcome: driver.NoTurnEvidence,
		}
		return
	}
	outcome := mapStopReason(body.StopReason)
	through := b.readSettledLeaf()
	done <- driver.RequestOutcome{
		State:   driver.Accepted,
		Outcome: outcome,
		Through: through,
	}
}

func (b *binding) finishActiveOp(op string) (emitted bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	emitted = b.proj.emitted
	if b.activeOp == op {
		b.activeOp = ""
	}
	return emitted
}

func (b *binding) readSettledLeaf() string {
	ctx, cancel := context.WithTimeout(context.Background(), historySettleTimeout)
	defer cancel()
	hist, err := b.d.store.ReadHistory(ctx, b.src.Key, driver.Span{})
	if err != nil {
		return ""
	}
	return hist.Through
}

func mapStopReason(reason string) driver.TurnOutcome {
	switch strings.ToLower(strings.TrimSpace(reason)) {
	case "end_turn":
		return driver.TurnCompleted
	case "cancelled", "canceled":
		return driver.TurnInterrupted
	case "refusal", "max_tokens", "max_turn_requests", "error":
		return driver.TurnFailed
	default:
		return driver.NoTurnEvidence
	}
}

// Send and SendWritten wrap StartRequest for callers/contract suites that use
// the synchronous driver.Binding / driver.WriteBarrier path directly.
func (b *binding) Send(ctx context.Context, in driver.Input) (driver.Receipt, error) {
	return b.SendWritten(ctx, in, nil)
}

func (b *binding) SendWritten(ctx context.Context, in driver.Input, written chan<- struct{}) (driver.Receipt, error) {
	sub, err := b.StartRequest(ctx, in, written)
	if err != nil || sub.State != driver.RequestPending || sub.Done == nil {
		switch sub.State {
		case driver.RequestNotWritten:
			return driver.Receipt{State: driver.NotWritten}, err
		case driver.RequestRejected:
			return driver.Receipt{State: driver.Rejected}, err
		default:
			return driver.Receipt{State: driver.Unknown}, err
		}
	}
	select {
	case out, ok := <-sub.Done:
		if !ok {
			return driver.Receipt{State: driver.Unknown}, driver.ErrDeliveryUnknown
		}
		if out.State == driver.Accepted {
			return driver.Receipt{State: driver.Accepted, Disposition: driver.Handled}, nil
		}
		return driver.Receipt{State: out.State}, out.Err
	case <-ctx.Done():
		return driver.Receipt{State: driver.Unknown}, errors.Join(driver.ErrDeliveryUnknown, ctx.Err())
	}
}

func (b *binding) Stop(ctx context.Context) error {
	return b.stopScoped(ctx, "", "", false)
}

func (b *binding) StopOperation(ctx context.Context, operation, turn string) error {
	return b.stopScoped(ctx, operation, turn, true)
}

func (b *binding) stopScoped(ctx context.Context, operation, turn string, targeted bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b.mu.Lock()
	if b.closed || b.c.Err() != nil {
		b.mu.Unlock()
		return driver.ErrClosed
	}
	op := b.activeOp
	if targeted {
		if turn != "" || op == "" || (operation != "" && op != operation) {
			b.mu.Unlock()
			return driver.ErrBusy
		}
	} else if op == "" {
		b.mu.Unlock()
		return nil
	}
	b.mu.Unlock()

	b.cancelDialogsForOp(op)
	_, err := b.c.Notify(ctx, "session/cancel", map[string]string{"sessionId": b.sessionID})
	return err
}

func (b *binding) ConfirmIdle(ctx context.Context) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed || b.c.Err() != nil {
		return false, driver.ErrClosed
	}
	return b.activeOp == "" && len(b.dialogs) == 0, nil
}

func (b *binding) BackgroundIdle(ctx context.Context) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if b.isClosed() {
		return false, driver.ErrClosed
	}
	return b.d.store.CheckBackgroundIdle(ctx, b.src.Key)
}

func (b *binding) CheckNext(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed || b.c.Err() != nil {
		return driver.ErrClosed
	}
	if b.activeOp != "" || len(b.dialogs) > 0 {
		return driver.ErrBusy
	}
	return nil
}

func (b *binding) Answer(ctx context.Context, a driver.Answer) error {
	if err := ctx.Err(); err != nil {
		return driver.ErrAnswerNotWritten
	}
	if a.Source != b.src || a.TurnID != "" || a.ApproveOnce || a.Answer != nil || a.Page != nil || a.Confirmed != nil {
		return driver.ErrAnswerNotWritten
	}
	if a.Cancelled && a.Value != nil || !a.Cancelled && a.Value == nil {
		return driver.ErrAnswerNotWritten
	}

	b.mu.Lock()
	if b.closed || b.c.Err() != nil {
		b.mu.Unlock()
		return driver.ErrClosed
	}
	p, ok := b.dialogs[a.ID]
	if !ok || p.op != a.OperationID || p.itemID != a.ItemID {
		b.mu.Unlock()
		return driver.ErrNotFound
	}
	var optionID string
	if !a.Cancelled {
		optionID, ok = p.options[*a.Value]
		if !ok {
			b.mu.Unlock()
			return driver.ErrAnswerNotWritten
		}
	}
	b.mu.Unlock()

	// Consume the dialog atomically inside the transport write check so a
	// pre-write cancellation leaves the exact pending request intact and
	// retryable, while competing answers or native withdrawals are excluded.
	consume := func() error {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.closed || b.c.Err() != nil {
			return driver.ErrClosed
		}
		if b.dialogs[a.ID] != p {
			return driver.ErrNotFound
		}
		delete(b.dialogs, a.ID)
		return nil
	}

	var (
		st  writeStatus
		err error
	)
	if a.Cancelled {
		st, err = p.req.CancelPermissionChecked(ctx, consume)
	} else {
		st, err = p.req.ReplyChecked(ctx, map[string]any{
			"outcome": map[string]string{
				"outcome":  "selected",
				"optionId": optionID,
			},
		}, consume)
	}
	if err != nil {
		if st == writeNone {
			switch {
			case errors.Is(err, driver.ErrNotFound):
				return driver.ErrNotFound
			case errors.Is(err, driver.ErrClosed) || b.isClosed():
				return driver.ErrClosed
			default:
				return driver.ErrAnswerNotWritten
			}
		}
		return errors.Join(driver.ErrDeliveryUnknown, err)
	}
	b.emit(driver.Event{
		Kind:        driver.ApprovalEnded,
		OperationID: p.op,
		ItemID:      p.itemID,
		Dialog:      &driver.Dialog{ID: p.token},
	})
	return nil
}

func (b *binding) cancelDialogsForOp(op string) {
	b.mu.Lock()
	var list []*pendingDialog
	for k, p := range b.dialogs {
		if op == "" || p.op == op {
			list = append(list, p)
			delete(b.dialogs, k)
		}
	}
	b.mu.Unlock()

	for _, p := range list {
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		_ = p.req.CancelPermission(ctx)
		cancel()
		b.emit(driver.Event{
			Kind:        driver.ApprovalEnded,
			OperationID: p.op,
			ItemID:      p.itemID,
			Dialog:      &driver.Dialog{ID: p.token},
		})
	}
}

func (b *binding) Close() error {
	b.closeOnce.Do(func() {
		b.cancelDialogsForOp("")

		b.mu.Lock()
		b.closed = true
		b.mu.Unlock()

		// Best-effort graceful session/close so AGY checkpoints SQLite WAL.
		if b.c.caps.close && b.c.Err() == nil {
			ctx, cancel := context.WithTimeout(context.Background(), closeRPCTimeout)
			_, _ = b.c.Call(ctx, "session/close", map[string]string{"sessionId": b.sessionID}, nil)
			cancel()
		}

		close(b.closingCh)
		cleanupErr := b.c.Close()

		if b.pumpDone != nil {
			<-b.pumpDone
		}
		b.turnWG.Wait()

		b.emitMu.Lock()
		close(b.events)
		b.emitMu.Unlock()

		if cleanupErr != nil {
			b.d.fenceWriter(b.sessionID)
			b.closeErr = errors.Join(driver.ErrUnconfirmedExit, cleanupErr)
		} else {
			b.d.releaseWriter(b.sessionID)
		}
	})
	return b.closeErr
}
