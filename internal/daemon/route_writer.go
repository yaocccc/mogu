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

// Callers reserve the actor's write slot until the open completes.
func (h *handle) openRouteWriter(m catalog.Member, then func(error)) {
	previous := h.phase
	if h.file != "" {
		h.phase = proto.PhaseStarting
		h.publish()
	}
	h.routes.epoch++
	id, version, selected := h.logicalID, h.routes.version, h.routes.selected
	req := driver.OpenRequest{
		CWD: h.state.Cwd, Epoch: h.routes.epoch, Resume: &m.Key,
		NewToolUsage: h.s.plugins.newToolUsage(m.Key.Kind),
		IssueMCP:     h.s.mcp.issue,
	}
	h.goWithTimeout(h.s.ctx, startTimeout, func(ctx context.Context) {
		dir := h.s.bindTrustDirectory(m.Instance, req.CWD)
		var w *execution.Session
		disabled, e := h.s.disabledTools(m.Instance, m.Key.Kind)
		if e == nil {
			req.DisabledTools = disabled
			w, e = h.routes.controller.Open(ctx, h.s.backends, m.Instance, req)
		}
		// A submit can fail live preflight before reaching the setter
		// fence. Check the resumed writer while the slot is still held.
		var drift bool
		var proofErr error
		if e == nil && selected != "" {
			drift, proofErr = h.s.verifyResumedSettings(id, version, m, w.InitialState())
		}
		if !h.post(func() {
			if e != nil && h.phase == proto.PhaseStarting {
				h.phase = previous
			}
			if w != nil {
				h.routes.writer = w
				h.routes.writerInstance = m.Instance
			}
			if e == nil {
				h.source = m.Instance
				h.state.ID = m.Key.ID
				h.phase = proto.PhaseLive
				if w.ExecutionPolicy().ResetFailureOnOpen {
					h.failure = ""
				}
				h.routes.trustDir = dir
				h.watchRoute(w)
				if drift || proofErr != nil {
					h.invalidateRouteSettings(proofErr)
				}
				e = proofErr
			}
			then(e)
		}) && w != nil {
			h.releaseRouteInstance(w, m.Instance)
		}
	})
}

func (h *handle) invalidateRouteSettings(err error) {
	h.routes.active, h.routes.activeThinking = "", ""
	h.routes.presentation.applied = false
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
	if h.creation != nil || h.routes.selected == "" || !h.ownerCapabilities().RequireAppliedSelection {
		return
	}
	_, applied, err := h.s.index.AppliedSettings(h.s.ctx, h.logicalID, h.routes.version, key)
	if errors.Is(err, sql.ErrNoRows) || err == nil && applied == level {
		return
	}
	if err == nil {
		err = h.s.index.FenceSettings(h.s.ctx, h.logicalID, key)
	}
	h.invalidateRouteSettings(err)
}

// watchRoute projects events only while this writer still owns the route.
func (h *handle) watchRoute(w *execution.Session) {
	h.clearRouteSettlement()
	h.routes.earlyEnd = nil
	h.routes.unkeyedStarted = false
	h.routes.stream = routeStream{}
	if h.routes.live.frame != nil {
		n := h.routes.stableN
		h.state.Items = h.state.Items[:n:n]
	}
	h.routes.live = routeLive{}
	h.routes.live.update(w.InitialState())
	// Do not display the outgoing writer's actual model or context usage as
	// evidence about the replacement. Selection is carried separately.
	h.state.Model = session.ModelInfo{}
	key := w.Source().Key
	policy := w.ExecutionPolicy()
	h.routes.trustPending = 0
	if !h.routes.trustDir.current() || h.routes.trustDir.path != h.state.Cwd {
		h.routes.trustDir = trustDirectory{}
	}
	if !backend.ProjectionFor(key.Kind).LiveContext || key != h.coldMember.Key || h.routes.transition.Load() {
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
				if h.routes.writer != w || h.routes.releasing(w) || ev.Source != w.Source() || ev.Source.Epoch != h.routes.epoch {
					return
				}
				if ev.Kind == driver.IdentityReady || ev.Kind == driver.NameUpdated {
					changed := (ev.Text != "" || ev.Kind == driver.NameUpdated) && ev.Text != h.state.Name && !h.routes.aliased.Load()
					if changed {
						h.state.Name = ev.Text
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
				// Presentation and delayed proof of the displayed leaf still
				// project normally, but neither invalidates foreground idle.
				panelOnly := ev.Kind == driver.StateUpdated && ev.Live == nil && ev.State != nil &&
					ev.State.Panel != nil && *ev.State == (driver.StateUpdate{Panel: ev.State.Panel})
				sameLeaf := ev.Kind == driver.HistoryStable && policy.DelayedHistoryStable && ev.ItemID != "" && ev.ItemID == h.routes.tail
				if !panelOnly && !sameLeaf {
					h.routes.activity++
					h.endIdle()
				}
				if st := ev.State; ev.Kind == driver.StateUpdated && st != nil && st.Model == nil && st.Thinking != nil {
					h.observeRouteThinking(key, *st.Thinking)
				}
				if ev.Kind == driver.TurnStarted || ev.Kind == driver.UserUpdated || ev.Kind == driver.HistoryStable || ev.Kind == driver.TurnEnded {
					h.probeDraft()
				}
				if n := h.routes.notice; n != nil {
					n.observe(ev)
				}
				if ev.Kind == driver.TurnStarted || ev.Kind == driver.TurnDiagnostic ||
					ev.Kind == driver.StateUpdated && ev.State != nil && ev.State.Compacting != nil {
					h.observeRouteHistory(ev)
				}
				display := ev.Live != nil || ev.State != nil || ev.Display != nil
				if display && ev.Kind != driver.TurnStarted {
					h.displayUpdate(w, ev)
				}
				// Preflight reserves sending before dispatch. An unrelated
				// turn during those reads cannot supply this prompt's start or end.
				r := &h.routes
				unkeyed := ev.TurnID == "" && policy.UnkeyedTurns
				pending := unkeyed && (r.sending != nil && r.sending.dispatch == dispatchAwaitReceipt || r.acceptedFor(w, ""))
				switch ev.Kind {
				case driver.ApprovalRequested, driver.ApprovalEnded:
					h.routeDialogEvent(w, ev)
				case driver.TurnStarted:
					if unkeyed && !h.routes.unkeyedStarted {
						h.separateStartedInput()
					}
					if unkeyed && (pending || len(r.turns[""]) > 0) {
						h.routes.unkeyedStarted = true
					}
					if display {
						h.displayUpdate(w, ev)
					}
				case driver.TurnEnded:
					if h.file != "" {
						h.s.changed()
						h.requestGit()
					}
					h.finishDisplay(ev)
					if ev.TurnID == "" {
						if !unkeyed || !r.unkeyedStarted {
							return
						}
						r.unkeyedStarted = false
					}
					// A keyed end may cover both already accepted operations and
					// a steer still awaiting its receipt. Correlate the latter by ACK.
					if ev.TurnID != "" && r.awaitingReceipt() || pending && len(r.turns[""]) == 0 {
						if len(h.routes.earlyEnd) < 16 {
							maputil.Put(&h.routes.earlyEnd, ev.TurnID, ev.Text == "")
						}
					}
					if len(h.routes.turns[ev.TurnID]) > 0 {
						h.settleRouteTurn(w, ev.TurnID, ev.Text == "")
					}
				case driver.HistoryStable:
					h.finishDisplay(ev)
					h.readRouteThrough(ev.ItemID)
				case driver.MessageUpdated:
					if ev.Display != nil || ev.Live != nil || h.routes.transition.Load() {
						return
					}
					if ev.ItemID != "" && ev.TurnID != "" && len(h.routes.turns[ev.TurnID]) > 0 {
						i := streamIndex(h.state.Items, ev.ItemID)
						v := session.Item{ID: ev.ItemID, Role: "assistant"}
						if i < len(h.state.Items) {
							v = h.state.Items[i]
							if i < h.routes.stableN || v.Role != "assistant" {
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
					h.routes.paused = true
					h.publish()
				}
			}) {
				return
			}
		}
		h.post(func() {
			if h.routes.writer == w && !h.routes.releasing(w) && w.Source().Epoch == h.routes.epoch {
				h.stopLiveDisplay(true)
				h.dropRouteDialogs(w)
				_ = h.interruptRouteOperations()
				h.routes.paused = true
				if policy.EOF == driver.FencedReleaseOnEOF {
					h.routes.activity++ // invalidate any outstanding idle probe
					h.releaseRouteWriter(false, true, nil)
					return
				}
				h.phase = proto.PhaseFailed
				if !h.routes.closing() && policy.EOF == driver.ReleaseOnEOF {
					h.releaseClosedRoute(nil)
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
	if r.writer == w && w.Source().Epoch == r.epoch && h.phase == proto.PhaseLive &&
		!r.cleanupFenced && !r.transition.Load() {
		release, ok = r.beginRelease()
	}
	if !ok {
		if done != nil {
			done()
		}
		return
	}
	r.activity++ // invalidate outstanding idle and history reads
	r.cleanupFenced, r.paused = true, true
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
			if !r.finishClose(release) {
				return
			}
			if err == nil {
				r.writer = nil
				// A bound session may re-open from disk on a new explicit
				// write. Keep the queue paused and private drafts fenced.
				r.cleanupFenced = h.creation != nil
			}
			h.endFailed(errors.New("unexpected native session identity"))
		})
	})
}

func (h *handle) releaseRoute(w *execution.Session) error {
	return h.releaseRouteInstance(w, cmp.Or(h.routes.writerInstance, h.source))
}
func (h *handle) releaseRouteInstance(w *execution.Session, instance string) error {
	e := w.Close()
	cleanup := e
	if e == driver.ErrUnconfirmedExit {
		// Only the runtime-confirmed reaping verdict permits this retry.
		// Join controller calls and release its slot, without converting
		// the failed shutdown to success for the actor or draft.
		cleanup = w.Close()
	}
	h.s.mu.Lock()
	if cleanup != nil {
		maputil.Put(&h.s.routeCleanup, w, instance)
	} else {
		delete(h.s.routeCleanup, w)
	}
	h.s.mu.Unlock()
	return cmp.Or(cleanup, e)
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
	if w := h.routes.writer; w != nil {
		if err := h.releaseRoute(w); err == nil && h.creation != nil && !h.routes.cleanupFenced {
			// Shutdown can join a release whose actor callback never ran.
			// An idempotent resource close is not a fresh storage proof.
			d, _ := h.creation.store.(interface{ MutationFenced(driver.NativeKey) bool })
			if d == nil || !d.MutationFenced(w.Source().Key) {
				h.routes.writer = nil
				h.finishPrivateDraft()
			}
		}
	}
	if h.routes.queueBytes > 0 {
		h.s.queueMemory.Add(-h.routes.queueBytes)
	}
}
func (h *handle) neutralIdleCandidate() bool {
	r := &h.routes
	return r.writer != nil && r.writer.CanConfirmIdle() &&
		h.phase == proto.PhaseLive && !r.writeFenced() && !r.nativeMutationPending && !r.transition.Load() &&
		!h.busy() && !r.hasWork() && !r.hasDebt() && r.settle == nil
}
func (h *handle) confirmNeutralIdle() {
	if h.checking || !h.neutralIdleCandidate() {
		return
	}
	deadline, wake := h.idleDeadline, h.idleWake
	early := time.Now().Before(deadline)
	h.checking = true
	h.probeRouteIdle(h.s.ctx, nil, func(idle bool) {
		h.checking = false
		// A short operation may have started and ended during the probe.
		// Never release or restart the timer for a newer idle period.
		if h.idleDeadline != deadline || h.idleWake != wake || !h.neutralIdleCandidate() {
			return
		}
		now := time.Now()
		if !idle {
			h.deferIdleCheck(early)
			return
		}
		if h.leaveIdle(now.Before(deadline)) {
			h.releaseClosedRoute(nil)
		}
	})
}
