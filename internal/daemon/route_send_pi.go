package daemon

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/pirpc"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/maputil"
	"github.com/yaocccc/mogu/internal/proto"
)

const (
	piRefreshAttempts    = 3
	piRefreshRetryWindow = 2 * time.Second
)

// sendPiRoute verifies native state before attempting a routed Pi prompt.
func (h *handle) sendPiRoute(j *routeInput) {
	h.ensureLive(func(e error) {
		if e != nil {
			h.routeNotWritten(j, "writer_unavailable")
			return
		}
		h.fastReady(true, func(e error) {
			if e != nil {
				h.routeNotWritten(j, "preparation_failed")
				return
			}
			h.checkRouteModel(j, "", func() {
				h.refreshPiRoute(j, piRefreshAttempts, time.Now().Add(piRefreshRetryWindow))
			})
		})
	})
}

func (obs piObservation) matchesRoute(j *routeInput) bool {
	return obs.provider == j.route.Provider && obs.model == j.route.Model && (j.op.Thinking == "" || obs.thinking == j.op.Thinking)
}

// A next input can lose its idle slot while the preflight read is in
// progress. Keep the original operation ahead of later inputs. This is only
// safe before any setter or prompt has been attempted.
func (h *handle) requeuePiRoute(j *routeInput, reason string) {
	r := &h.routes
	if j.op.Intent != "next" || j.op.State != "registered" && j.op.State != "queued" ||
		j.redirected || j.op.OriginID != "" || r.transition.Load() || h.creation != nil || j.member.Key.ID == "" {
		h.routeNotWritten(j, reason)
		return
	}
	if !h.reserveRouteQueue(j) {
		h.routeNotWritten(j, reason) // a known not-written reason clients restore
		return
	}
	if j.op.State == "registered" && h.advance(j, "queued", "", "") != nil {
		// Hold the reservation through a delayed readback. endRoutes also
		// releases it if the daemon stops before the read can complete.
		r.queueBytes += j.bytes
		h.readFailedTransition(j, "queued", reason)
		return
	}
	h.restoreQueueHead(j)
	if r.piSettlement == nil {
		p := &piSettlement{client: h.client, queueOnly: true, delay: j.piBackoff}
		r.piSettlement = p
		h.deferPiSettlement(p, true)
		j.piBackoff = p.delay
	}
	h.publish()
	j.respond(statusOf(j.op), nil)
}

func (h *handle) refreshPiRoute(j *routeInput, remaining int, deadline time.Time) {
	c, seq := h.client, h.refreshSeq+1
	h.requestRefresh(func() {
		if c == nil || c != h.client || h.phase != proto.PhaseLive {
			h.routeNotWritten(j, "writer_unavailable")
			return
		}
		h.applyPiRoute(j, seq, remaining, deadline)
	})
}

// A failed settlement can overtake either the refresh or the final model
// check. Recheck before setters and again before attempting the prompt.
func (h *handle) piRouteStillValid(j *routeInput) bool {
	if h.routes.sending != j {
		return false
	}
	if j.v.Intent != "next" && h.routes.piSettlement.stopped() {
		h.routeNotWritten(j, "writer_busy")
		return false
	}
	return true
}

func (h *handle) applyPiRoute(j *routeInput, seq uint64, remaining int, deadline time.Time) {
	if !h.piRouteStillValid(j) {
		return
	}
	var settings []pirpc.Command
	switchModel := h.state.Model.Provider != j.route.Provider || h.state.Model.ID != j.route.Model
	if switchModel {
		settings = append(settings, pirpc.SetModel(j.route.Provider, j.route.Model))
	}
	// Pi re-derives the level when the model changes, so the previous level
	// says nothing about the level after set_model.
	if j.op.Thinking != "" && (switchModel || j.op.Thinking != h.state.Thinking) {
		settings = append(settings, pirpc.SetThinking(j.op.Thinking))
	}
	// Events can overtake the history refresh even though get_state verified
	// this client's settings. Only steer/followUp without setters can use
	// that observation alone. Retry only the read, never a setter or prompt.
	needsIdle := len(settings) > 0 || j.v.Intent == "next"
	obs := h.routes.piObservation
	if j.v.Intent == "next" && obs.seq >= seq && h.busy() {
		h.requeuePiRoute(j, "writer_busy")
		return
	}
	canUseObservation := !needsIdle && obs.seq >= seq && obs.matchesRoute(j)
	if h.routes.lastVerified < seq && !canUseObservation {
		switch {
		case obs.seq < seq:
			h.routeNotWritten(j, "writer_unavailable")
		case remaining > 1 && j.piBackoff == 0 && time.Now().Before(deadline):
			h.refreshPiRoute(j, remaining-1, deadline)
		default:
			h.requeuePiRoute(j, "writer_unavailable")
		}
		return
	}
	if needsIdle && h.busy() {
		h.routeNotWritten(j, "writer_busy")
		return
	}
	if j.member.Key.ID != "" {
		if err := h.s.index.FencePiSettings(h.s.ctx, h.logicalID, j.member.Key, false, j.op.Version); err != nil {
			h.routeNotWritten(j, "binding_changed")
			return
		}
	}
	c := h.client
	h.applySettings(settings, func(e error) {
		if e != nil || h.client != c || h.phase != proto.PhaseLive || h.state.Model.Provider != j.route.Provider || h.state.Model.ID != j.route.Model || j.op.Thinking != "" && h.state.Thinking != j.op.Thinking {
			h.routeNotWritten(j, "settings_unconfirmed")
			return
		}
		if j.op.Thinking != "" {
			h.fetchRouteModels(func(v proto.ModelsResult, e error) {
				if _, err := findInRoutes(v.Routes, j.op.Route, j.op.Thinking); err != nil || e != nil {
					h.routeNotWritten(j, modelCheckReason(e, "unsupported_thinking"))
					return
				}
				h.writePiRoute(j, seq, len(settings) > 0)
			})
			return
		}
		h.writePiRoute(j, seq, len(settings) > 0)
	}, func() {
		if j.reply != nil {
			j.reply(nil, logicalUnavailable("writer_closed"))
		}
	})
}

func (h *handle) writePiRoute(j *routeInput, seq uint64, appliedSettings bool) {
	if !h.piRouteStillValid(j) {
		return
	}
	needsIdle := appliedSettings || j.v.Intent == "next"
	obs := h.routes.piObservation
	if h.phase != proto.PhaseLive || obs.seq < seq || (needsIdle && obs.seq != h.routes.lastVerified) || !obs.matchesRoute(j) || h.state.Thinking != obs.thinking {
		h.routeNotWritten(j, "settings_unconfirmed")
		return
	}
	if j.member.Key.ID != "" && (j.v.LocalRoute || h.routes.version == j.op.Version) {
		if _, e := h.s.index.ConfirmPi(h.s.ctx, h.logicalID, j.member.Key, j.route.RouteID, obs.thinking, h.routes.version, false); e != nil {
			h.routeNotWritten(j, "settings_unconfirmed")
			return
		}
	}
	// The asynchronous model check can race with a new run or dialog too.
	if needsIdle && h.busy() {
		if appliedSettings {
			h.routeNotWritten(j, "writer_busy")
		} else {
			h.requeuePiRoute(j, "writer_busy")
		}
		return
	}
	if !h.attemptRoute(j) {
		return
	}
	v := proto.PromptParams{Text: j.v.Text, Images: j.v.Images}
	if j.v.Intent == proto.BehaviorSteer || j.v.Intent == proto.BehaviorFollowUp {
		v.Behavior = j.v.Intent
	}
	h.piRoutePrompt(j, pirpc.RoutedPrompt(v))
}
func (h *handle) piRoutePrompt(j *routeInput, cmd pirpc.Command) {
	if j.op.Intent == "next" {
		h.clearPiSettlement() // an earlier run cannot certify this write
	}
	c, settled := h.client, h.settled
	h.writePi(2*time.Minute, cmd.Write, func(raw json.RawMessage, e error) {
		r := driver.Receipt{}
		var rejected *rpc.ResponseError
		current := c == h.client && h.routes.piClosing == nil
		if current {
			if e == nil {
				r.State = driver.Accepted
				if j.op.Intent != "next" && pirpc.Disposition(raw) == "queued" {
					maputil.Put(&h.routes.piQueued, j.op.ID, sha256.Sum256([]byte(j.v.Text)))
				}
				if pirpc.PromptHandled(raw) && h.settled == settled && !h.state.Busy {
					h.dropNotice(j.op.ID)
				}
				if pirpc.PromptStarted(raw) && h.settled == settled {
					h.pendingRun = true
				}
			} else if errors.As(e, &rejected) {
				r.State = driver.Rejected
			}
		}
		h.finishRoute(j, r, "")
		if current && e == nil && h.settled == settled && pirpc.PromptHandled(raw) && (len(h.routes.turns[""]) > 0 || h.routes.acceptedDebt != nil) && h.routes.piSettlement == nil {
			h.routes.piSettlement = &piSettlement{client: c}
			h.checkPiSettlement()
		}
		if h.settled > settled {
			h.checkPiSettlement()
		}
	}, nil)
}
