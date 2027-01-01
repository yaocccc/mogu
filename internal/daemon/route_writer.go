package daemon

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/maputil"
	"github.com/yaocccc/mogu/internal/proto"
)

const startTimeout = 20 * time.Second

// Callers reserve the actor's write slot until the open completes.
func (h *handle) openRouteWriter(m catalog.NativeRef, then func(error)) {
	h.openRouteWriterLost(m, then, nil)
}

func (h *handle) openRouteWriterLost(m catalog.NativeRef, then func(error), lost func()) {
	previous := h.phase
	if h.file != "" {
		h.phase = proto.PhaseStarting
		h.publish()
	}
	epoch, ok := h.routes.reserveResume(m.Instance)
	if !ok {
		h.phase = previous
		then(driver.ErrBusy)
		return
	}
	id := h.logicalID
	req := driver.OpenRequest{
		CWD: h.state.Cwd, Epoch: epoch, Resume: &m.Key,
		NewToolUsage: h.s.plugins.newToolUsage(m.Key.Kind),
	}
	h.bindWriterTools(&req)
	h.goWithTimeout(h.s.ctx, startTimeout, func(ctx context.Context) {
		dir := h.s.bindTrustDirectory(m.Instance, req.CWD)
		var w *execution.Session
		disabled, e := h.s.disabledTools(m.Instance, m.Key.Kind)
		if e == nil {
			req.DisabledTools = disabled
			w, e = h.openBinding(ctx, m.Instance, req)
		}
		// A submit can fail live preflight before reaching the setter
		// fence. Check the resumed writer while the slot is still held.
		var drift bool
		var proofErr error
		if e == nil {
			drift, proofErr = h.s.verifyResumedSettings(id, m, w.InitialState())
		}
		if !h.post(func() {
			if e != nil {
				if h.phase == proto.PhaseStarting {
					h.phase = previous
				}
				h.routes.attachCleanup(w)
				if w != nil {
					// A stale preflight may ignore then; publish the fence regardless.
					h.publish()
				}
			} else {
				h.routes.attachWriter(w)
				h.source = m.Instance
				h.state.ID = m.Key.ID
				h.phase = proto.PhaseLive
				h.failure = ""
				h.routes.trustDir = dir
				h.watchRoute(w)
				if drift || proofErr != nil {
					h.invalidateRouteSettings(proofErr)
				}
				e = proofErr
			}
			then(e)
		}) {
			if w != nil {
				h.releaseRouteInstance(w, m.Instance)
			}
			if lost != nil {
				lost()
			}
		}
	})
}

func (h *handle) invalidateRouteSettings(err error) {
	h.routes.active, h.routes.activeThinking = "", ""
	h.routes.acceptedEpoch = 0
	h.invalidateDelivery()
	if err != nil {
		// Keep ownership and pending receipts, but don't authorize another
		// action from a certificate we could not check or revoke.
		h.phase, h.failure = proto.PhaseFailed, "settings_unconfirmed"
	}
}

// A standalone native level event can contradict a proof, never establish
// one. Compare with the actual certified level, not a tab's requested default.
func (h *handle) observeRouteThinking(key driver.NativeKey, level string) {
	if h.creation != nil || !h.ownerCapabilities().RequireVerifiedSettings {
		return
	}
	_, applied, err := h.s.index.AppliedSettings(h.s.ctx, h.logicalID, key)
	if errors.Is(err, sql.ErrNoRows) || err == nil && applied == level {
		return
	}
	if err == nil {
		err = h.s.index.FenceSettings(h.s.ctx, h.logicalID, key)
	}
	h.invalidateRouteSettings(err)
}

// The dispatch permit can precede native model and settings checks. A
// spontaneous run observed before the primary write cannot supply its
// verdict, live fragments or notification, even if consumed after its ACK.
func (r *routeState) beforePromptEvent(e driver.Event, settling bool) bool {
	switch e.Kind {
	case driver.TurnStarted:
		var op string
		switch {
		case len(r.turns[""]) != 0:
			op = r.turns[""][0].ID
		case r.sending != nil && r.sending.op.Intent == "next":
			op = r.sending.op.ID
		case r.acceptedFor(r.writer, ""):
			op = r.acceptedDebt.op.ID
		}
		r.beforePrompt = !settling && !r.unkeyedStarted && op != "" && e.AfterPrompt != op
		return r.beforePrompt
	case driver.TurnEnded:
		prior := r.beforePrompt
		r.beforePrompt = false
		return prior
	case driver.UserUpdated, driver.MessageUpdated, driver.ToolUpdated, driver.StatsUpdated:
		return r.beforePrompt
	}
	return false // session metadata and dialogs still belong to this writer
}

// watchRoute projects events only while this writer still owns the route.
func (h *handle) watchRoute(w *execution.Session) {
	h.routes.settle = nil
	h.routes.delegatedSteers = nil
	h.routes.pendingRecovery = nil
	h.routes.earlyEnd = nil
	h.routes.unkeyedStarted = false
	h.routes.beforePrompt = false
	h.routes.turnSeq = 0
	h.routes.lastStartSeq = 0
	h.routes.requestSeq = 0
	h.routes.stream = routeStream{}
	h.routes.users = turnUsers{}
	h.quiet.tools = w.DelegationTools()
	if h.routes.live.frame != nil {
		n := h.routes.stableN
		h.state.Items = h.state.Items[:n:n]
	}
	h.routes.live = routeLive{}
	h.routes.live.update(w.InitialState())
	// Do not display the outgoing writer's actual model or context usage as
	// evidence about the replacement.
	h.state.Model = session.ModelInfo{}
	key := w.Source().Key
	policy := w.ExecutionPolicy()
	h.routes.trustPending = 0
	if !h.routes.trustDir.current() || h.routes.trustDir.path != h.state.Cwd {
		h.routes.trustDir = trustDirectory{}
	}
	if !backend.ProjectionFor(key.Kind).LiveContext || key != h.nativeRef.Key || h.routes.mutating() {
		h.state.Stats = session.Stats{}
	}
	h.ops.Go(func() {
		for ev := range w.Events() {
			// BindingExited always ends the controller stream. Fold it into
			// the EOF job for a single fenced terminal release.
			if policy.EOF == driver.FencedReleaseOnEOF && ev.Kind == driver.BindingExited {
				break
			}
			if !h.post(func() {
				if !h.routes.acceptsEvent(w, ev.Source) {
					return
				}
				if w.CanStartRequest() {
					defer h.appliedRequestEvent(w, ev.Seq)
				}
				// A name or settings update can also carry the foreign run's
				// working snapshot. Keep the metadata, not its progress.
				if h.routes.beforePrompt && ev.Kind != driver.TurnStarted && ev.State != nil && ev.State.Working != nil {
					state := *ev.State
					state.Working = nil
					ev.State = &state
				}
				if ev.Kind == driver.IdentityReady || ev.Kind == driver.NameUpdated {
					changed := false
					if ev.Text != "" || (ev.Kind == driver.NameUpdated && !ev.FallbackName) {
						changed = h.applyNativeName(ev.Text)
					}
					if ev.State != nil {
						h.displayUpdate(w, ev)
					}
					if changed {
						h.publish()
						h.s.broadcast(proto.EventSessionsChanged, struct{}{})
					}
					return
				}
				if h.routes.recordActivity(ev, h.routes.tail) {
					h.endIdle()
				}
				if st := ev.State; ev.Kind == driver.StateUpdated && st != nil && st.Model == nil && st.Thinking != nil {
					h.observeRouteThinking(key, *st.Thinking)
				}
				if ev.Kind == driver.TurnStarted || ev.Kind == driver.UserUpdated || ev.Kind == driver.HistoryStable || ev.Kind == driver.TurnEnded {
					h.probeDraft()
				}
				r := &h.routes
				// Lifecycle IDs on spontaneous unkeyed runs are display metadata,
				// not receipt keys. Keep the original event for projection.
				edge := ev
				if ev.Kind == driver.TurnStarted || ev.Kind == driver.TurnEnded {
					r.turnSeq = ev.Seq
					if policy.UnkeyedTurns && policy.SpontaneousRuns {
						edge.TurnID = ""
					}
				}
				unkeyed := edge.TurnID == "" && policy.UnkeyedTurns
				_, unkeyedEarlyEnded := r.earlyEnd[""]
				unkeyedSettling := r.settle != nil || policy.UnkeyedTurns && unkeyedEarlyEnded
				if ev.Kind == driver.TurnStarted || ev.Kind == driver.TurnDiagnostic ||
					ev.Kind == driver.StateUpdated && ev.State != nil && ev.State.Compacting != nil {
					h.observeRouteHistory(ev)
				}
				if ev.Kind == driver.TurnEnded && h.file != "" {
					h.s.changed()
					h.requestGit()
				}
				if policy.SpontaneousRuns && r.beforePromptEvent(ev, unkeyedSettling) {
					// Settlement can be the only end of session compaction.
					// Project just that metadata, never the prior run's result.
					if ev.Kind == driver.TurnEnded && ev.State != nil && ev.State.Compacting != nil {
						h.liveUpdate(driver.Event{Source: ev.Source, Kind: driver.StateUpdated,
							State: &driver.StateUpdate{Compacting: ev.State.Compacting}})
					}
					return
				}
				if n := r.notice; n != nil && !unkeyedSettling && !(unkeyed && ev.Kind == driver.TurnEnded && !r.unkeyedStarted) {
					n.observe(edge)
				}
				display := ev.Live != nil || ev.State != nil || ev.Display != nil
				if ev.Kind == driver.UserUpdated || ev.Kind == driver.HistoryStable {
					h.refreshTurnUsers(ev.TurnID, ev.Kind == driver.HistoryStable)
				}
				if display && ev.Kind != driver.TurnStarted {
					h.displayUpdate(w, ev)
				}
				// Preflight reserves sending before dispatch. An unrelated
				// turn during those reads cannot supply this prompt's start or end.
				pending := unkeyed && !unkeyedSettling && (r.sending != nil && r.sending.dispatch == dispatchAwaitReceipt || r.acceptedFor(w, ""))
				switch ev.Kind {
				case driver.ApprovalRequested, driver.ApprovalEnded:
					h.routeDialogEvent(w, ev)
				case driver.TurnStarted:
					r.lastStartSeq = ev.Seq
					r.pendingRecovery = nil
					if unkeyed && policy.SpontaneousRuns && unkeyedSettling {
						// Two runs before the independent idle proof: either could
						// own the prompt. Preserve admission and the idle fence,
						// but don't attribute either verdict to the operation.
						if unkeyedEarlyEnded {
							r.earlyEnd[""] = driver.NoTurnEvidence
						}
						if r.settle != nil {
							r.settle.outcome = driver.NoTurnEvidence
						}
					}
					initial := unkeyed && !r.unkeyedStarted && !unkeyedSettling && (pending || len(r.turns[""]) > 0)
					if initial {
						r.unkeyedStarted = true
					}
					if display {
						h.displayUpdate(w, ev)
					}
				case driver.TurnEnded:
					h.finishDisplay(edge)
					turn := edge.TurnID
					if turn == "" {
						if !unkeyed || !r.unkeyedStarted {
							return
						}
						r.unkeyedStarted = false
					}
					// A keyed end may cover both already accepted operations and
					// a steer still awaiting its receipt. Correlate the latter by ACK.
					if turn != "" && r.awaitingReceipt() || pending && len(r.turns[""]) == 0 {
						if _, exists := r.earlyEnd[turn]; !exists && len(r.earlyEnd) < 16 {
							maputil.Put(&r.earlyEnd, turn, ev.Outcome)
						}
					}
					if len(r.turns[turn]) > 0 {
						h.settleRouteTurn(w, turn, ev.Outcome)
					}
				case driver.HistoryStable:
					// This cursor may already be applied by the time the ACK
					// arrives or its ledger retry succeeds. Never read backwards.
					if ev.ItemID != "" {
						turn := ev.TurnID
						if policy.SpontaneousRuns {
							turn = ""
						}
						if j := r.sending; j != nil && r.ownsDispatch(j, w) {
							j.stableTurn = new(turn)
						} else if r.acceptedFor(w, turn) {
							r.acceptedDebt.receipt.MessageID = ""
						}
					}
					h.finishDisplay(ev)
					h.readRouteThrough(ev.ItemID)
				case driver.MessageUpdated:
					if ev.Display != nil || ev.Live != nil || h.routes.mutating() {
						return
					}
					if ev.ItemID != "" && ev.TurnID != "" && len(h.routes.turns[ev.TurnID]) > 0 {
						i := h.streamIndex(ev.ItemID)
						if i < 0 {
							return
						}
						v := session.Item{ID: ev.ItemID, Role: "assistant"}
						if i < len(h.state.Items) {
							v = h.state.Items[i]
							if v.Role != "assistant" {
								return
							}
						}
						v.Text = ev.Text
						h.publishStreamItem(i, v)
					}
				case driver.BindingExited, driver.BindingError:
					h.stopLiveDisplay(ev.Kind == driver.BindingExited)
					h.dropRouteDialogs(w)
					h.interruptRouteOperations()
					h.publish()
				}
			}) {
				return
			}
		}
		h.post(func() {
			if h.routes.acceptsEvent(w, w.Source()) {
				h.stopLiveDisplay(true)
				h.dropRouteDialogs(w)
				_ = h.interruptRouteOperations()
				if policy.EOF == driver.FencedReleaseOnEOF {
					h.releaseRouteWriter(releaseExited, nil)
					return
				}
				h.phase = proto.PhaseFailed
				if !h.routes.closing() && policy.EOF == driver.ReleaseOnEOF {
					h.releaseRouteWriter(releaseGraceful, nil)
				}
				h.failure = "writer exited"
				h.publish()
			}
		})
	})
}

// Only for live identity checks, not arbitrary history reads.
func writerIdentityLost(err error) bool {
	return errors.Is(err, driver.ErrHistory) || errors.Is(err, driver.ErrNotFound)
}

// Actor only. Never finalize a draft or project a cold session on identity
// loss. A caller with a pending read can defer its reply until release.
func (h *handle) failRouteIdentity(w *execution.Session, done func()) {
	r := &h.routes
	var release bindingClose
	var ok bool
	if h.phase == proto.PhaseLive && !r.mutating() {
		release, ok = r.beginIdentityRelease(w)
	}
	if !ok {
		if done != nil {
			done()
		}
		return
	}
	r.history.cancelNext()
	h.stopLiveDisplay(true)
	h.dropRouteDialogs(w)
	_ = h.interruptRouteOperations()
	h.phase = proto.PhaseStopping
	h.publish()
	instance := cmp.Or(r.writerInstance, h.source)
	h.ops.Go(func() {
		err := h.releaseRouteInstance(w, instance)
		h.post(func() {
			if done != nil {
				defer done()
			}
			if !r.finishIdentityRelease(release, err, h.creation != nil) {
				return
			}
			h.endFailed(errors.New("unexpected native session identity"))
		})
	})
}

// A failed create or resume can leave a resource without a verified key.
// Fence its scope before waiting for either the actor or a Close retry.
func (h *handle) openBinding(ctx context.Context, instance string, req driver.OpenRequest) (*execution.Session, error) {
	w, err := h.routes.controller.Open(ctx, h.s.backends, instance, req)
	if err != nil && w != nil {
		h.s.mu.Lock()
		maputil.Put(&h.s.routeCleanup, w, instance)
		h.s.mu.Unlock()
	}
	return w, err
}

func (h *handle) releaseRoute(w *execution.Session) error {
	return h.releaseRouteInstance(w, cmp.Or(h.routes.writerInstance, h.source))
}
func (h *handle) releaseRouteInstance(w *execution.Session, instance string) error {
	err := w.Close()
	h.s.mu.Lock()
	if driver.BindingReleased(err) {
		delete(h.s.routeCleanup, w)
	} else {
		maputil.Put(&h.s.routeCleanup, w, instance)
	}
	h.s.mu.Unlock()
	return err
}
func (s *Server) blockedRouteWriter(instance string, key driver.NativeKey) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for w, i := range s.routeCleanup {
		old := w.Source().Key
		// An unknown identity fences its instance, not every new session.
		sameNative := old.ID != "" && old == key
		if sameNative || i == instance && (key.ID == "" || old.ID == "") {
			return true
		}
	}
	return false
}
func (h *handle) endRoutes() {
	if h.routes.handoffCancel != nil {
		h.routes.handoffCancel()
		h.routes.handoffCancel = nil
	}
	if j := h.routes.sending; j != nil {
		j.endPreflight()
	}
	if w := h.routes.writer; w != nil {
		if err := h.releaseRoute(w); err == nil && h.creation != nil && !h.routes.cleanupFenced {
			// Shutdown can join a release whose actor callback never ran.
			// An idempotent resource close is not a fresh storage proof.
			d, _ := h.creation.store.(driver.MutationFencer)
			if d == nil || !d.MutationFenced(w.Source().Key) {
				h.routes.detachWriter()
				h.finishPrivateDraft()
			}
		}
	}
}
func (h *handle) neutralIdleCandidate() bool {
	r := &h.routes
	return r.writer != nil && r.writer.CanConfirmIdle() &&
		h.phase == proto.PhaseLive && !h.mutationBlocked() && r.settle == nil
}
func (h *handle) confirmNeutralIdle() {
	period := &h.routes.idle
	if period.checking || !h.neutralIdleCandidate() {
		return
	}
	generation, early := period.beginCheck()
	h.probeRouteIdle(h.s.ctx, nil, func(idle bool) {
		// A short operation may have started and ended during the probe.
		// Never release or restart the timer for a newer idle period.
		if !period.finishCheck(generation) || !h.neutralIdleCandidate() {
			return
		}
		now := time.Now()
		if !idle {
			h.deferIdleCheck(early)
			return
		}
		if h.leaveIdle(now.Before(period.deadline)) {
			h.releaseRouteWriter(releaseGraceful, nil)
		}
	})
}

type pathCreation interface {
	ReserveCreatePath(string) (string, error)
	CreatedLease(driver.NativeKey, string, string) (string, error)
}

// Fresh drafts with a file locator reserve a path before opening the writer.
// Other backends allocate their own identities.
func reserveNativePath(i driver.Instance, cwd string) (string, error) {
	if backend.IndexPolicy(i.Kind).Locator == nil {
		return "", nil
	}
	d, ok := i.Driver.(pathCreation)
	if !ok {
		return "", driver.ErrUnavailable
	}
	path, err := d.ReserveCreatePath(cwd)
	if path == "" && err == nil {
		return "", driver.ErrHistory
	}
	return path, err
}

func (s *Server) recordNativeLease(ctx context.Context, i driver.Instance, op, cwd, path string, key driver.NativeKey) error {
	if backend.IndexPolicy(i.Kind).Locator == nil {
		return nil
	}
	d, ok := i.Driver.(pathCreation)
	if !ok || path == "" {
		return driver.ErrHistory
	}
	lease, err := d.CreatedLease(key, cwd, path)
	if err != nil {
		return err
	}
	return s.index.RecordCreateLease(ctx, op, path, lease)
}

func checkWriterIdle(ctx context.Context, w *execution.Session) error {
	ok, e := w.ConfirmIdle(ctx)
	if e == nil && !ok {
		return driver.ErrBusy
	}
	return e
}
