package agy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/agy/store"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/view"
)

const closeRPCTimeout = 500 * time.Millisecond

var errCancelSkipped = errors.New("cancel skipped")

type binding struct {
	d         *Driver
	c         *client
	src       driver.Source
	sessionID string
	config    *configState

	events        chan driver.Event
	emitMu        sync.Mutex
	seq           atomic.Uint64 // last event successfully sent, not the ACP receive sequence
	detached      chan struct{} // stop actor delivery before draining matched replies
	closingCh     chan struct{}
	eventsDrained chan struct{}
	pumpDone      chan struct{}

	mu          sync.Mutex
	closed      bool
	proj        turnProjector
	overlap     *turnProjector // second prompt written, awaiting the first reply of the pair
	promptID    uint64         // outbound session/prompt RPC id while active and cancel not yet written
	opCancelled bool
	stopTarget  uint64 // nonzero while only this RPC's Stop fences the overlapping pair
	dialogs     map[string]*pendingDialog
	nextDialog  uint64
	handledSeq  uint64
	handledCh   chan struct{}

	turnWG           sync.WaitGroup
	closeMu          sync.Mutex
	cleanup          cleanupPhase // guarded by closeMu, independent of event-stream EOF
	sessionUntouched bool         // failed before any possible native creation or resume
}

type cleanupPhase uint8

const (
	cleanupOpen cleanupPhase = iota
	cleanupPending
	cleanupDone
)

func newBinding(d *Driver, c *client, src driver.Source, sessionID string) *binding {
	return &binding{
		d:             d,
		c:             c,
		src:           src,
		sessionID:     sessionID,
		config:        newConfigState(),
		events:        make(chan driver.Event, 256),
		detached:      make(chan struct{}),
		closingCh:     make(chan struct{}),
		eventsDrained: make(chan struct{}),
		dialogs:       map[string]*pendingDialog{},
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

func (b *binding) finishPumpExited() {
	// Fence new StartRequest admissions under b.mu before waiting on
	// turnWG so Add(1) can never race Wait(), then release waitHandled
	// and wait for any active observeRequest before emitting BindingExited.
	b.mu.Lock()
	b.closed = true
	b.mu.Unlock()
	close(b.eventsDrained)
	b.turnWG.Wait()
	b.emit(driver.Event{Kind: driver.BindingExited})
}

func (b *binding) pumpLoop() {
	defer close(b.pumpDone)
	var batch [64]chunkPiece
	for {
		select {
		case ev, ok := <-b.c.Events():
			if !ok {
				b.finishPumpExited()
				return
			}
			if !ev.isTextChunk(b.sessionID) {
				b.handleRPCEvent(ev)
				if ev.Seq > 0 {
					b.markHandled(ev.Seq)
				}
				continue
			}

			// Zero-latency burst coalescing: drain only immediately buffered
			// consecutive text/thought chunks without waiting on any timer.
			n := 1
			batch[0] = ev.chunk()
			lastSeq := ev.Seq
			var nextNonChunk *rpcEvent
			streamClosed := false
			for n < len(batch) {
				select {
				case next, ok := <-b.c.Events():
					if !ok {
						streamClosed = true
						goto flush
					}
					if next.isTextChunk(b.sessionID) {
						batch[n] = next.chunk()
						n++
						if next.Seq > lastSeq {
							lastSeq = next.Seq
						}
						continue
					}
					nextNonChunk = &next
					goto flush
				default:
					goto flush
				}
			}
		flush:
			b.emitChunkBatch(batch[:n])
			if lastSeq > 0 {
				b.markHandled(lastSeq)
			}
			if nextNonChunk != nil {
				select {
				case <-b.closingCh:
					close(b.eventsDrained)
					return
				default:
				}
				b.handleRPCEvent(*nextNonChunk)
				if nextNonChunk.Seq > 0 {
					b.markHandled(nextNonChunk.Seq)
				}
			}
			if streamClosed {
				b.finishPumpExited()
				return
			}
		case <-b.closingCh:
			close(b.eventsDrained)
			return
		}
	}
}

func (b *binding) markHandled(seq uint64) {
	b.mu.Lock()
	if seq > b.handledSeq {
		b.handledSeq = seq
		if b.handledCh != nil {
			close(b.handledCh)
			b.handledCh = nil
		}
	}
	b.mu.Unlock()
}

func (b *binding) waitHandled(target uint64) error {
	return b.waitHandledCtx(context.Background(), target)
}

func (b *binding) waitHandledCtx(ctx context.Context, target uint64) error {
	if target == 0 || b.pumpDone == nil {
		return nil
	}
	for {
		b.mu.Lock()
		if b.handledSeq >= target {
			b.mu.Unlock()
			return nil
		}
		if b.handledCh == nil {
			b.handledCh = make(chan struct{})
		}
		ch := b.handledCh
		b.mu.Unlock()
		select {
		case <-ch:
			continue
		case <-ctx.Done():
			return ctx.Err()
		case <-b.eventsDrained:
		case <-b.closingCh:
		}
		// Either shutdown signal can race the final markHandled.
		b.mu.Lock()
		handled := b.handledSeq
		b.mu.Unlock()
		if handled < target {
			return driver.ErrClosed
		}
		return nil
	}
}

func (b *binding) hasPendingConfig() bool {
	b.mu.Lock()
	handled := b.handledSeq
	b.mu.Unlock()
	handled = max(handled, b.config.applied())
	return b.c.configSeq() > handled
}

func (b *binding) emit(ev driver.Event) bool {
	b.emitMu.Lock()
	defer b.emitMu.Unlock()
	select {
	case <-b.detached:
		return false
	case <-b.closingCh:
		return false
	default:
	}
	ev.Source = b.src
	ev.Seq = b.seq.Load() + 1
	select {
	case b.events <- ev:
		b.seq.Store(ev.Seq)
		return true
	case <-b.detached:
		return false
	case <-b.closingCh:
		return false
	}
}

func (b *binding) Source() driver.Source       { return b.src }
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
	modelID, modelName, thinking, _, unconfirmed := b.config.current()
	if unconfirmed || (modelID == "" && thinking == "") {
		return nil
	}
	st := &driver.StateUpdate{}
	if modelID != "" {
		st.Model = &view.ModelInfo{
			Provider: providerName,
			ID:       modelID,
			Name:     modelName,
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
	rows, err := b.config.liveModels(b.c.caps.image)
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

func (b *binding) applySettings(ctx context.Context, provider, modelID, thinking string, emitState bool) (string, string, error) {
	if provider != "" && provider != providerName {
		return "", "", fmt.Errorf("%w: unsupported provider %q", driver.ErrSettingsUnconfirmed, provider)
	}
	if err := b.waitHandledCtx(ctx, b.c.configSeq()); err != nil {
		return "", "", err
	}
	curModel, _, curThink, curLevels, unconfirmed := b.config.current()
	if b.hasPendingConfig() {
		unconfirmed = true
	}
	if unconfirmed && modelID == "" {
		return "", "", fmt.Errorf("%w: active model unconfirmed", driver.ErrSettingsUnconfirmed)
	}

	if modelID != "" && (unconfirmed || modelID != curModel) {
		if !b.config.hasModel(modelID) {
			return "", "", fmt.Errorf("%w: model %q not available on this session", driver.ErrSettingsUnconfirmed, modelID)
		}
		if err := b.setConfigOption(ctx, "model", modelID); err != nil {
			return "", "", fmt.Errorf("%w: %v", driver.ErrSettingsUnconfirmed, err)
		}
		curModel, _, curThink, curLevels, unconfirmed = b.config.current()
		if unconfirmed || curModel != modelID {
			return "", "", fmt.Errorf("%w: model remained %q instead of %q", driver.ErrSettingsUnconfirmed, curModel, modelID)
		}
	}

	if thinking != "" {
		if !slices.Contains(curLevels, thinking) {
			return "", "", fmt.Errorf("%w: thinking %q not supported for model %q", driver.ErrSettingsUnconfirmed, thinking, curModel)
		}
		if curThink != thinking {
			if err := b.setConfigOption(ctx, "thought_level", thinking); err != nil {
				return "", "", fmt.Errorf("%w: %v", driver.ErrSettingsUnconfirmed, err)
			}
			curThink = thinking
		}
	}
	if err := b.waitHandledCtx(ctx, b.c.configSeq()); err != nil {
		return "", "", err
	}
	if err := b.verifySettings(curModel, curThink); err != nil {
		return "", "", err
	}

	if emitState {
		if st := b.stateUpdate(); st != nil {
			b.emit(driver.Event{Kind: driver.StateUpdated, State: st})
		}
	}
	return curModel, curThink, nil
}

// Recheck the pair after both setters and again under the prompt write gate.
// An unhandled config_option_update not covered by a reply or the event pump
// may change the active model or thinking level.
func (b *binding) verifySettings(model, thinking string) error {
	b.mu.Lock()
	handled := b.handledSeq
	b.mu.Unlock()

	cs := b.config
	cs.mu.RLock()
	confirmed := !cs.unconfirmed && model != "" && cs.currentModel == model && cs.currentThink == thinking
	handled = max(handled, cs.appliedSeq)
	cs.mu.RUnlock()

	b.c.mu.Lock()
	defer b.c.mu.Unlock()
	if !confirmed || b.c.configRecvSeq > handled {
		return driver.ErrSettingsUnconfirmed
	}
	return nil
}

func (b *binding) setConfigOption(ctx context.Context, configID, value string) error {
	var res struct {
		ConfigOptions []configOption `json:"configOptions"`
	}
	st, seq, err := b.c.CallSeq(ctx, "session/set_config_option", map[string]string{
		"sessionId": b.sessionID,
		"configId":  configID,
		"value":     value,
	}, &res)
	if err != nil {
		if st != writeNone {
			b.config.invalidate()
		}
		return err
	}
	if !b.config.applyConfigOptions(res.ConfigOptions, seq, configID) {
		return fmt.Errorf("agy set_config_option(%s) did not confirm current settings", configID)
	}
	return nil
}

// StartRequest implements driver.RequestRunner: verifies settings, writes
// session/prompt (closing written), and returns RequestPending immediately so
// long-running turns settle asynchronously on sub.Done.
func (b *binding) StartRequest(ctx context.Context, in driver.Input, written chan<- struct{}) (driver.RequestSubmission, error) {
	if written != nil {
		defer close(written)
	}
	notWritten := func(err error) (driver.RequestSubmission, error) {
		return driver.RequestSubmission{State: driver.RequestNotWritten}, err
	}

	if err := ctx.Err(); err != nil {
		return notWritten(err)
	}
	steer := in.Intent == "steer"
	if (steer && in.ConfirmSettings != nil) || in.Speed != "" || (strings.TrimSpace(in.Text) == "" && len(in.Images) == 0) {
		return notWritten(driver.ErrUnavailable)
	}
	var viewImages []view.Image
	if len(in.Images) > 0 {
		if !b.c.caps.image {
			return notWritten(driver.ErrUnavailable)
		}
		viewImages = make([]view.Image, len(in.Images))
		for i, im := range in.Images {
			if !store.ValidEncodedImage(im.MIMEType, im.Data) {
				return notWritten(driver.ErrUnavailable)
			}
			viewImages[i] = view.Image{MimeType: im.MIMEType, Data: im.Data}
		}
	}
	promptBlocks := make([]map[string]string, 0, 1+len(in.Images))
	if in.Text != "" || len(in.Images) == 0 {
		promptBlocks = append(promptBlocks, map[string]string{"type": "text", "text": in.Text})
	}
	for _, im := range in.Images {
		promptBlocks = append(promptBlocks, map[string]string{
			"type":     "image",
			"mimeType": im.MIMEType,
			"data":     im.Data,
		})
	}

	op := in.OperationID
	if op == "" {
		op = "op"
	}

	// Reserve the projector with an unwritten RPC while settings are checked.
	rpc := promptState{replied: make(chan struct{})}
	proj := newTurnProjector(op, in.Text, viewImages)
	proj.rpc = &rpc
	b.mu.Lock()
	if b.closed || b.c.Err() != nil {
		b.mu.Unlock()
		return notWritten(driver.ErrClosed)
	}
	previous := b.promptID
	if len(b.dialogs) != 0 || b.overlap != nil ||
		(steer && (previous == 0 || b.opCancelled || b.proj.op == op)) ||
		(!steer && b.proj.op != "") {
		b.mu.Unlock()
		return notWritten(driver.ErrBusy)
	}
	if !steer {
		b.proj = proj
	}
	b.turnWG.Add(1)
	b.mu.Unlock()

	rollback := func() {
		if !steer || rpc.id != 0 {
			b.cancelDialogsForOp(op, true)
			b.finishActiveOp(op, &rpc)
		}
		b.turnWG.Done()
	}

	// Mid-turn input inherits the active settings. Never run setters or
	// confirmation callbacks while the native session is executing.
	var actualModel, actualThinking string
	var err error
	if steer {
		actualModel, _, actualThinking, _, _ = b.config.current()
		if in.Provider != "" && in.Provider != providerName ||
			in.Model != "" && in.Model != actualModel ||
			in.Thinking != "" && in.Thinking != actualThinking {
			err = driver.ErrSettingsUnconfirmed
		}
	} else {
		emitState := in.Model != "" || in.Provider != "" || in.Thinking != ""
		actualModel, actualThinking, err = b.applySettings(ctx, in.Provider, in.Model, in.Thinking, emitState)
		if err == nil && in.ConfirmSettings != nil {
			err = in.ConfirmSettings(ctx, actualThinking)
		}
	}
	if err != nil {
		rollback()
		return notWritten(err)
	}

	// Fence prompt-scoped frames at the write gate. For an overlap,
	// register the pair before either reply can be read out of pending.
	st, _, respCh, err := b.c.startCall(ctx, "session/prompt", map[string]any{
		"sessionId": b.sessionID,
		"prompt":    promptBlocks,
	}, func(id uint64) error {
		if err := b.verifySettings(actualModel, actualThinking); err != nil {
			return err
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.closed || b.c.Err() != nil {
			return driver.ErrClosed
		}
		if b.opCancelled {
			return context.Canceled
		}
		b.c.mu.Lock()
		defer b.c.mu.Unlock()
		if steer {
			if b.promptID != previous || b.c.pending[previous] == nil || b.overlap != nil ||
				len(b.dialogs) != 0 || len(b.c.requests) != 0 {
				return driver.ErrBusy
			}
			b.c.overlap = [2]uint64{previous, id}
			b.overlap = &proj
		} else {
			b.promptID = id
		}
		rpc.id, rpc.frameSeq = id, b.c.frameSeq
		return nil
	})
	if err != nil {
		close(rpc.replied)
		rollback()
		if st == writeNone {
			return notWritten(err)
		}
		return driver.RequestSubmission{State: driver.RequestUnknown}, errors.Join(driver.ErrDeliveryUnknown, err)
	}

	done := make(chan driver.RequestOutcome, 1)
	go b.observeRequest(op, &rpc, respCh, done)
	return driver.RequestSubmission{State: driver.RequestPending, Done: done}, nil
}

func (b *binding) observeRequest(op string, rpc *promptState, respCh <-chan rpcResponse, done chan<- driver.RequestOutcome) {
	defer b.turnWG.Done()
	defer close(done)

	var res rpcResponse
	select {
	case res = <-respCh:
	case <-b.closingCh:
		if !b.c.replyClaimed(rpc.id) {
			close(rpc.replied)
			b.cancelDialogsForOp(op, false)
			b.finishActiveOp(op, rpc)
			done <- driver.RequestOutcome{
				State:  driver.Unknown,
				Reason: "writer_closed",
				Err:    driver.ErrDeliveryUnknown,
			}
			return
		}
		res = <-respCh
	}
	rpc.afterSeq = res.afterSeq
	close(rpc.replied)

	drainErr := b.waitHandled(res.afterSeq)
	b.cancelDialogsForOp(op, true)
	emitted := b.finishActiveOp(op, rpc)
	latest := rpc.latest // no more updates can attach after finishActiveOp

	if res.err != nil {
		var re *remoteError
		if errors.As(res.err, &re) {
			if drainErr == nil && !rpc.lostHandoff && !emitted && isPreExecRemoteError(res.err) {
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
				Usage:  latest,
				Err:    errors.Join(driver.ErrDeliveryUnknown, res.err),
			}
			return
		}
		done <- driver.RequestOutcome{
			State:  driver.Unknown,
			Reason: "writer_closed",
			Usage:  latest,
			Err:    errors.Join(driver.ErrDeliveryUnknown, res.err),
		}
		return
	}

	var body struct {
		StopReason string          `json:"stopReason"`
		Usage      json.RawMessage `json:"usage"`
	}
	outcome := driver.NoTurnEvidence
	if json.Unmarshal(res.result, &body) == nil {
		outcome = mapStopReason(body.StopReason)
		if final := parseTurnUsage(body.Usage); final != nil {
			latest = final
		}
	}
	done <- driver.RequestOutcome{
		AfterEventSeq: b.seq.Load(),
		State:         driver.Accepted,
		Outcome:       outcome,
		Usage:         latest,
		FinalText:     rpc.finalText,
	}
}

// Only the first reply changes stream ownership. If the new RPC was
// rejected first, the original prompt and its dialogs remain active.
func (b *binding) resolveOverlapLocked(id uint64) {
	if b.overlap == nil {
		return
	}
	switch id {
	case b.proj.rpc.id:
		b.proj.rpc.emitted = b.proj.emitted
		b.proj = *b.overlap
		if b.promptID != 0 { // a session/cancel already written covers both
			b.promptID = b.proj.rpc.id
		}
	case b.overlap.rpc.id:
		// The second RPC settled first; discard only its projector.
	default:
		return
	}
	b.clearOverlapLocked(id)
}

func (b *binding) clearOverlapLocked(id uint64) {
	b.overlap = nil
	if b.stopTarget == id {
		b.opCancelled = false
	}
	b.stopTarget = 0
}

func (b *binding) finishActiveOp(op string, rpc *promptState) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	// During shutdown the drain may have stopped short of the handoff.
	// Never promote the successor while a primary batch is still in flight.
	if b.closed && b.overlap != nil && b.proj.rpc == rpc {
		// The pump may still advance handledSeq without a projector.
		b.overlap.rpc.lostHandoff = true
		b.clearOverlapLocked(rpc.id)
	} else {
		b.resolveOverlapLocked(rpc.id)
	}
	if b.proj.op == op && (b.proj.rpc == rpc || rpc.id == 0) {
		rpc.emitted = b.proj.emitted
		b.proj = turnProjector{}
		b.promptID = 0
		b.opCancelled = false
	}
	return rpc.emitted || rpc.firstDialog != 0 && rpc.firstDialog <= rpc.afterSeq
}

func (b *binding) promptActiveLocked(op string, promptID uint64) bool {
	return !b.closed && !b.opCancelled && op != "" && b.proj.op == op &&
		promptID != 0 && b.promptID == promptID && b.c.isPending(promptID)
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

// Send is unused because this binding implements driver.RequestRunner.
func (b *binding) Send(context.Context, driver.Input) (driver.Receipt, error) {
	if b.isClosed() {
		return driver.Receipt{State: driver.NotWritten}, driver.ErrClosed
	}
	return driver.Receipt{State: driver.NotWritten}, driver.ErrUnavailable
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
	op, promptID := b.proj.op, b.promptID
	var nextID, targetID uint64
	if b.overlap != nil {
		nextID = b.overlap.rpc.id
	}
	if targeted {
		switch {
		case operation == "": // No operation scope.
		case operation == op:
			targetID = promptID
		case b.overlap != nil && operation == b.overlap.op:
			targetID = nextID
		default:
			b.mu.Unlock()
			return driver.ErrBusy
		}
		if turn != "" || op == "" || (targetID != 0 && !b.c.isPending(targetID)) {
			b.mu.Unlock()
			return driver.ErrBusy
		}
	} else if op == "" {
		b.mu.Unlock()
		return nil
	}
	// Block approvals immediately, but don't let a stale Stop release a
	// concurrent session-wide Stop or one targeting the other prompt.
	if !b.opCancelled && nextID != 0 {
		b.stopTarget = targetID
	} else if b.stopTarget != targetID {
		b.stopTarget = 0
	}
	b.opCancelled = true
	b.mu.Unlock()

	var err error
	if promptID != 0 {
		_, err = b.c.notifyChecked(ctx, "session/cancel", map[string]string{"sessionId": b.sessionID}, func() error {
			b.mu.Lock()
			defer b.mu.Unlock()
			if b.closed || b.c.Err() != nil {
				return driver.ErrClosed
			}
			// The wire cancel covers the session, but a named target must
			// still be pending even if the reply marker hasn't been projected.
			if targetID != 0 && !b.c.isPending(targetID) {
				if b.stopTarget == targetID {
					b.opCancelled = false
					b.stopTarget = 0
				}
				return driver.ErrBusy
			}
			if b.promptID == 0 || (b.promptID != promptID && b.promptID != nextID) ||
				(targetID == 0 && !b.c.isPending(promptID) && !b.c.isPending(nextID)) {
				return errCancelSkipped
			}
			b.stopTarget = 0
			b.promptID = 0
			return nil
		})
		if errors.Is(err, driver.ErrBusy) {
			return err
		}
		if errors.Is(err, errCancelSkipped) {
			err = nil
		}
	}
	b.cancelDialogsForOp(op, true)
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
	return b.proj.op == "" && len(b.dialogs) == 0, nil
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
	idle, err := b.ConfirmIdle(ctx)
	if err != nil {
		return err
	}
	if !idle {
		return driver.ErrBusy
	}
	return nil
}

func (b *binding) Answer(ctx context.Context, a driver.Answer) error {
	if err := ctx.Err(); err != nil {
		return driver.ErrAnswerNotWritten
	}
	if a.Source != b.src || a.TurnID != "" || a.Confirmed != nil {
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
	isElicitation := p.elicitation != nil
	if isElicitation {
		b.mu.Unlock()
		return b.answerElicitation(ctx, a, p)
	}
	if a.Answer != nil || a.Page != nil {
		b.mu.Unlock()
		return driver.ErrAnswerNotWritten
	}
	payloads := 0
	if a.Cancelled {
		payloads++
	}
	if a.Value != nil {
		payloads++
	}
	if a.ApproveOnce {
		payloads++
	}
	if payloads != 1 {
		b.mu.Unlock()
		return driver.ErrAnswerNotWritten
	}
	if !a.Cancelled && !b.promptActiveLocked(p.op, p.promptID) {
		b.mu.Unlock()
		return driver.ErrNotFound
	}
	var optionID string
	switch {
	case a.ApproveOnce:
		// Mogu approval trust never sends allow_always; recheck that this
		// request offered a single unambiguous native allow_once option.
		if p.allowOnceID == "" {
			b.mu.Unlock()
			return driver.ErrAnswerNotWritten
		}
		optionID = p.allowOnceID
	case !a.Cancelled:
		optionID, ok = p.options[*a.Value]
		if !ok {
			b.mu.Unlock()
			return driver.ErrAnswerNotWritten
		}
	}
	b.mu.Unlock()

	return b.replyDialog(ctx, a, p, func(consume func() error) (writeStatus, error) {
		if a.Cancelled {
			return p.req.CancelPermissionChecked(ctx, consume)
		}
		return p.req.ReplyChecked(ctx, map[string]any{
			"outcome": map[string]string{
				"outcome":  "selected",
				"optionId": optionID,
			},
		}, consume)
	})
}

func (b *binding) replyDialog(ctx context.Context, a driver.Answer, p *pendingDialog, send func(consume func() error) (writeStatus, error)) error {
	// Consume the dialog atomically inside the transport write check so a
	// pre-write cancellation leaves the exact pending request intact and
	// retryable, while competing answers, cancellation, turn completion, or
	// native withdrawals are excluded before any byte is written.
	consume := func() error {
		if !a.Cancelled && b.d != nil {
			if err := b.d.store.Scope().Check(b.src.Key); err != nil {
				return err
			}
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.closed || b.c.Err() != nil {
			return driver.ErrClosed
		}
		if !a.Cancelled && !b.promptActiveLocked(p.op, p.promptID) {
			return driver.ErrNotFound
		}
		if b.dialogs[a.ID] != p {
			return driver.ErrNotFound
		}
		delete(b.dialogs, a.ID)
		return nil
	}
	st, err := send(consume)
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
		Dialog:      &driver.Dialog{ID: a.ID},
	})
	return nil
}

func (b *binding) cancelDialogsForOp(op string, emit bool) {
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
		if p.elicitation != nil {
			_ = p.req.CancelElicitation(ctx)
		} else {
			_ = p.req.CancelPermission(ctx)
		}
		cancel()
		if emit {
			b.emit(driver.Event{
				Kind:        driver.ApprovalEnded,
				OperationID: p.op,
				ItemID:      p.itemID,
				Dialog:      &driver.Dialog{ID: p.token},
			})
		}
	}
}

func (b *binding) Close() error {
	b.closeMu.Lock()
	defer b.closeMu.Unlock()
	if b.cleanup == cleanupDone {
		return nil
	}
	first := b.cleanup == cleanupOpen
	if first {
		b.detach()
	}
	err := b.c.Close()
	if first {
		if b.pumpDone != nil {
			<-b.pumpDone
		}
		b.turnWG.Wait()
		b.emitMu.Lock()
		close(b.events)
		b.emitMu.Unlock()
	}
	if err != nil {
		// Before a session RPC, keep the reservation only until reap.
		// Once the request may have reached storage the fence is durable
		// for this process, even if a later cleanup attempt succeeds.
		if first && !b.sessionUntouched && b.d != nil && b.sessionID != "" {
			b.d.fenceWriter(b.sessionID)
		}
		b.cleanup = cleanupPending
		return err
	}
	b.cleanup = cleanupDone
	if !first && !b.sessionUntouched {
		return driver.ErrUnconfirmedExit
	}
	if b.d != nil && b.sessionID != "" {
		b.d.releaseWriter(b.sessionID)
	}
	return nil
}

func (b *binding) detach() {
	b.mu.Lock()
	b.closed = true
	close(b.detached) // release blocked emits even if the actor has gone away
	// Drain already matched replies, including a handoff still queued
	// between the two prompts. Never wait for a new reply on close.
	var through uint64
	if p := b.proj.rpc; p != nil && p.id != 0 {
		b.c.mu.Lock()
		if b.c.pending[p.id] == nil || b.overlap != nil && b.c.pending[b.overlap.rpc.id] == nil {
			through = b.c.recvSeq
		}
		b.c.mu.Unlock()
	}
	b.mu.Unlock()
	if through != 0 {
		ctx, cancel := context.WithTimeout(context.Background(), drainTimeout)
		_ = b.waitHandledCtx(ctx, through)
		cancel()
	}
	close(b.closingCh)

	b.cancelDialogsForOp("", false)

	// Best-effort graceful session/close so AGY checkpoints SQLite WAL.
	if b.src.Key.ID != "" && b.c.caps.close && b.c.Err() == nil {
		ctx, cancel := context.WithTimeout(context.Background(), closeRPCTimeout)
		_, _ = b.c.Call(ctx, "session/close", map[string]string{"sessionId": b.sessionID}, nil)
		cancel()
	}
}
