package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/pirpc"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
)

// Preserve native setter order without letting a later request slip between
// its predecessor's native acknowledgement and its selection CAS. Only keep
// small setter requests here; never retain an unbounded input payload.
func (h *handle) compatRequest(p *peer, f sessionCall) {
	if h.routes.legacySetting && (f.Method == proto.MethodSessionSetThinking || f.Method == proto.MethodSessionSetModel) {
		if len(h.routes.legacyWait) >= 32 || len(f.Params) > 8192 {
			p.reply(f.ID, nil, problem(proto.CodeBusy, "too many pending setters"))
			return
		}
		h.routes.legacyWait = append(h.routes.legacyWait, func() { h.compatRequest(p, f) })
		return
	}
	if h.creation != nil && h.routes.selected != "" && !p.routes.Load() && f.Method != proto.MethodSessionUnsubscribe {
		p.reply(f.ID, nil, logicalUnavailable("identity_pending"))
		return
	}
	if e := h.s.handleAccess(p, h, f.Method); e != nil {
		// A subscriber may still inspect the failure of its original pure Pi
		// writer. Never start another writer from this recovery path.
		if _, sub := h.subs[p]; (sub || h.routes.failedSetter == p) && h.phase == proto.PhaseFailed && h.routes.selected == "" && h.failure != "" {
			id := h.logicalID
			pure, ok := offActor(h, p, f, func() { h.compatRequest(p, f) }, func(ctx context.Context) []catalog.Member {
				ms, err := h.s.index.Members(ctx, id)
				v, ve := h.s.index.Get(ctx, id)
				if err != nil || ve != nil || v.Hidden || v.SelectionVersion != 0 {
					return nil
				}
				return ms
			})
			if !ok {
				return
			}
			if len(pure) == 1 && h.s.primaryPiPath(pure[0]) == h.file {
				if f.Method == proto.MethodSessionSubscribe {
					h.request(p, f)
					return
				}
				if f.Method == proto.MethodSessionPrompt {
					p.reply(f.ID, nil, problem(proto.CodeBackend, h.failure))
					return
				}
			}
		}
		p.reply(f.ID, nil, e)
		return
	}
	if f.Method == proto.MethodSessionDialog && !p.routes.Load() && h.legacyRestricted() {
		if _, ok := h.subs[p]; !ok {
			p.reply(f.ID, nil, logicalUnavailable("logical_session_required"))
			return
		}
	}
	h.request(p, f)
}

// Actor-side recheck. The peer's initial file/handle check may predate a
// queued selection, or an asynchronous ensureLive/fast preparation.
func (h *handle) legacyRestricted() bool {
	if h.logicalID == "" || h.creation != nil {
		return h.routes.selected != ""
	}
	ms, e := h.s.index.Members(h.s.ctx, h.logicalID)
	return e != nil || len(ms) != 1 || h.s.primaryPiPath(ms[0]) == "" || !h.s.index.CompatiblePi(h.s.ctx, h.logicalID, ms[0].Key)
}
func (h *handle) updateLegacyView() {
	blocked := h.legacyRestricted()
	h.s.mu.Lock()
	changed := h.s.legacyBlocked[h.id] != blocked
	h.s.legacyBlocked[h.id] = blocked
	if changed {
		h.s.broadcastLiveLocked()
		h.s.broadcastLocked(event(proto.EventSessionsChanged, struct{}{}))
	}
	h.s.mu.Unlock()
}

// readSeq identifies the identity-checked get_state, including partial
// replies. seq is nonzero only for a complete model and level; routed
// dispatch always requires this stronger evidence.
type piObservation struct {
	seq, readSeq              uint64
	provider, model, thinking string
}

func (h *handle) actualPiRoute(provider, model string) string {
	i, _, ok := h.s.primaryPiInstance()
	if !ok {
		return ""
	}
	rows, e := instanceRoutes(i, []driver.RouteModel{{Model: driver.Model{Provider: provider, ID: model}}})
	if e != nil || len(rows) != 1 {
		return ""
	}
	return rows[0].RouteID
}

// A certificate survives an actor restart, but cannot override the state of
// the newly opened process. Revoke it before releasing the start waiters.
func (h *handle) checkAppliedPi(snapshot *session.PreparedSnapshot) error {
	if h.logicalID == "" || h.routes.selected == "" || h.creation != nil || h.routes.legacySetting || h.routes.sending != nil {
		return nil
	}
	ms, e := h.s.index.Members(h.s.ctx, h.logicalID)
	if e != nil || len(ms) != 1 {
		return e
	}
	route, thinking, e := h.s.index.AppliedPi(h.s.ctx, h.logicalID, h.routes.version, ms[0].Key)
	if errors.Is(e, sql.ErrNoRows) {
		return nil
	}
	if e != nil {
		return e
	}
	provider, model, level, ok := snapshot.LiveSettings()
	if !ok || h.actualPiRoute(provider, model) != route || level != thinking {
		if e = h.s.index.FencePiSettings(h.s.ctx, h.logicalID, ms[0].Key, false, h.routes.version); e != nil {
			return e
		}
		h.routes.active, h.routes.activeThinking = "", ""
		h.updateLegacyView()
		h.detachLegacyRouteReaders()
	}
	return nil
}

// Keep the old setter a real native RPC. Capture the version *before* the
// RPC, then attest only a subsequent, identity-checked snapshot of that
// client. A delayed acknowledgement cannot overwrite a new client's choice.
func (h *handle) legacySetter(p *peer, f proto.Frame, cmd pirpc.Command, verify func(piObservation) bool) {
	m, e := h.routeMember(p)
	if e != nil {
		p.reply(f.ID, nil, e)
		return
	}
	version := h.routes.version
	if h.routes.legacySetting || h.routes.hasWork() || h.inflight >= 32 {
		p.reply(f.ID, nil, logicalUnavailable("writer_busy"))
		return
	}
	if e = h.s.index.FencePiSettings(p.ctx, h.logicalID, m.Key, true, version); e != nil {
		p.reply(f.ID, nil, routeError(e))
		return
	}
	h.routes.legacySetting = true
	h.updateLegacyView()
	c := h.client
	done := func(e error) {
		h.routes.legacySetting = false
		h.updateLegacyView()
		h.publish()
		p.reply(f.ID, nil, routeError(e))
		waiting := h.routes.legacyWait
		h.routes.legacyWait = nil
		for _, run := range waiting {
			run()
		}
	}
	h.call(cmd, 30*time.Second, func(_ json.RawMessage, e error) {
		if e != nil {
			done(e)
			return
		}
		seq := h.refreshSeq + 1
		h.requestRefresh(func() {
			if h.client != c || h.phase != proto.PhaseLive {
				h.routes.failedSetter = p
				done(nil)
				return
			} // only the native setter is acknowledged, the proof stays fenced
			obs := h.routes.piObservation
			if obs.seq < seq || !verify(obs) {
				done(logicalUnavailable("settings_unconfirmed"))
				return
			}
			row, e := h.s.index.ConfirmPi(h.s.ctx, h.logicalID, m.Key, h.actualPiRoute(obs.provider, obs.model), obs.thinking, version, true)
			if e == nil {
				h.setSelection(row)
				if !h.runActive() {
					h.routes.active, h.routes.activeThinking = row.SelectedRoute, row.Thinking
				}
			}
			done(e)
		})
	}, func() { p.reply(f.ID, nil, logicalUnavailable("writer_closed")) })
}
