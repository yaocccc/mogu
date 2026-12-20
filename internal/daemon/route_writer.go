package daemon

import (
	"cmp"
	"context"
	"database/sql"
	"errors"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/maputil"
	"github.com/yaocccc/mogu/internal/proto"
)

// Callers reserve the actor's write slot until the open completes.
func (h *handle) openRouteWriter(m catalog.Member, then func(error)) {
	h.routes.epoch++
	id, version, selected := h.logicalID, h.routes.version, h.routes.selected
	req := driver.OpenRequest{
		CWD: h.state.Cwd, Epoch: h.routes.epoch, Resume: &m.Key,
		NewToolUsage: h.s.plugins.newToolUsage,
	}
	h.goWithTimeout(h.s.ctx, startTimeout, func(ctx context.Context) {
		dir := h.s.bindTrustDirectory(m.Key.Kind, req.CWD)
		w, e := h.routes.controller.Open(ctx, h.s.backends, m.Instance, req)
		// A submit can fail live preflight before reaching the setter
		// fence. Check the resumed writer while the slot is still held.
		var drift bool
		var proofErr error
		if e == nil && selected != "" {
			drift, proofErr = h.s.verifyResumedSettings(id, version, m, w.InitialState())
		}
		if !h.post(func() {
			if w != nil {
				h.routes.writer = w
				h.routes.writerInstance = m.Instance
			}
			if e == nil {
				h.source = m.Instance
				h.state.ID = m.Key.ID
				h.phase = proto.PhaseLive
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
	h.routes.questions = nil
	// Do not display the outgoing writer's actual model or context usage as
	// evidence about the replacement. Selection is carried separately.
	h.state.Model = session.ModelInfo{}
	key := w.Source().Key
	h.routes.trustPending = 0
	if !h.routes.trustDir.current() || h.routes.trustDir.path != h.state.Cwd {
		h.routes.trustDir = trustDirectory{}
	}
	if key.Kind != "codex" || key != h.coldMember.Key || h.routes.transition.Load() {
		h.state.Stats = session.Stats{}
	}
	h.ops.Go(func() {
		for ev := range w.Events() {
			if !h.post(func() {
				if h.routes.writer != w || h.routes.releasing == w || ev.Source != w.Source() || ev.Source.Epoch != h.routes.epoch {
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
				h.routes.activity++
				if st := ev.State; ev.Kind == driver.StateUpdated && st != nil && st.Model == nil && st.Thinking != nil {
					h.observeRouteThinking(key, *st.Thinking)
				}
				if ev.Kind == driver.TurnStarted || ev.Kind == driver.UserUpdated || ev.Kind == driver.HistoryStable || ev.Kind == driver.TurnEnded {
					h.probeDraft()
				}
				if n := h.routes.notice; n != nil {
					n.observe(ev)
				}
				if ev.Kind == driver.TurnStarted || ev.Kind == driver.TurnDiagnostic {
					h.observePiRouteHistory(ev)
				}
				display := ev.Live != nil || ev.State != nil || ev.Display != nil
				if display && ev.Kind != driver.TurnStarted {
					h.displayUpdate(w, ev)
				}
				switch ev.Kind {
				case driver.ApprovalRequested, driver.ApprovalEnded:
					h.routeDialogEvent(w, ev)
				case driver.TurnStarted:
					if ev.TurnID == "" && !h.routes.unkeyedStarted {
						h.separateStartedInput()
					}
					if ev.TurnID == "" && ev.Source.Key.Kind == "pi" &&
						(h.routes.sending != nil || len(h.routes.turns[""]) > 0 || h.routes.acceptedFor(w, "")) {
						h.routes.unkeyedStarted = true
					}
					if display {
						h.displayUpdate(w, ev)
					}
				case driver.TurnEnded:
					h.finishDisplay(ev)
					if ev.TurnID == "" && !h.routes.unkeyedStarted {
						return
					}
					if ev.TurnID == "" {
						h.routes.unkeyedStarted = false
					}
					// A keyed end may cover both already accepted operations and
					// a steer still awaiting its receipt. Correlate the latter by ACK.
					if h.routes.awaitingReceipt() && (ev.TurnID != "" || w.Source().Key.Kind == "pi" && len(h.routes.turns[""]) == 0) {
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
					h.stopLiveDisplay(true)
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
			if h.routes.writer == w && h.routes.releasing != w && w.Source().Epoch == h.routes.epoch {
				h.stopLiveDisplay(true)
				h.dropRouteDialogs(w)
				_ = h.interruptRouteOperations()
				h.routes.paused = true
				h.phase = proto.PhaseFailed
				if h.routes.closing != w && w.Source().Key.Kind == "codex" {
					h.releaseClosedRoute(nil)
				}
				h.failure = "writer exited"
				h.publish()
			}
		})
	})
}

func (h *handle) releaseRoute(w *execution.Session) error {
	return h.releaseRouteInstance(w, cmp.Or(h.routes.writerInstance, h.source))
}
func (h *handle) releaseRouteInstance(w *execution.Session, instance string) error {
	e := w.Close()
	h.s.mu.Lock()
	if e != nil {
		maputil.Put(&h.s.routeCleanup, w, instance)
	} else {
		delete(h.s.routeCleanup, w)
	}
	h.s.mu.Unlock()
	return e
}
func (s *Server) blockedRouteWriter(instance string, key driver.NativeKey) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for w, i := range s.routeCleanup {
		old := w.Source().Key
		if old == key || i == instance && (key.ID == "" || old.ID == "") {
			return true
		}
	}
	return false
}
func (h *handle) endRoutes() {
	if h.routes.writer != nil {
		if err := h.releaseRoute(h.routes.writer); err == nil && h.creation != nil {
			h.routes.writer = nil
			h.finishPrivateDraft()
		}
	}
	if h.routes.queueBytes > 0 {
		h.s.queueMemory.Add(-h.routes.queueBytes)
	}
}
func (h *handle) neutralIdleCandidate() bool {
	r := &h.routes
	return r.writer != nil && r.writer.CanConfirmIdle() && r.closing == nil &&
		h.phase == proto.PhaseLive && !h.checking && len(h.subs) == 0 && !h.busy() &&
		!r.hasWork() && !r.hasDebt() && len(r.questions)+len(r.dialogs) == 0
}
func (h *handle) confirmNeutralIdle() {
	if !h.neutralIdleCandidate() {
		return
	}
	stamp := h.last
	h.checking = true
	h.probeRouteIdle(h.s.ctx, nil, func(idle bool) {
		h.checking = false
		if idle && h.last == stamp && h.neutralIdleCandidate() {
			h.releaseClosedRoute(nil)
		}
		h.touch()
	})
}
