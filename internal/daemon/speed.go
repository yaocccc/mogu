package daemon

import (
	"cmp"
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
)

func preference(i driver.Instance) driver.SpeedPreference {
	if p, ok := i.Driver.(driver.SpeedProvider); ok && i.Capabilities.SharedSpeed && i.Health == driver.Ready {
		return p.SpeedPreference()
	}
	return nil
}

func (s *Server) watchSpeeds() {
	for _, i := range s.backends.Instances() {
		if pref := preference(i); pref != nil {
			pref.Watch(func(level string, rev uint64) {
				s.broadcast(proto.EventSpeedChanged, proto.SpeedState{BackendID: i.ID, Level: level, Revision: rev})
			})
		}
	}
}

func speedState(id string, pref driver.SpeedPreference) proto.SpeedState {
	level, rev := pref.State()
	return proto.SpeedState{BackendID: id, Level: level, Revision: rev}
}

func (s *Server) speeds() []proto.SpeedState {
	states := []proto.SpeedState{}
	for _, i := range s.backends.Instances() {
		if pref := preference(i); pref != nil {
			states = append(states, speedState(i.ID, pref))
		}
	}
	slices.SortFunc(states, func(a, b proto.SpeedState) int { return cmp.Compare(a.BackendID, b.BackendID) })
	return states
}

func (s *Server) setSpeed(p *peer, id uint64, v proto.SpeedSetParams) {
	i, err := s.backends.Writer(v.BackendID)
	pref := preference(i)
	if err != nil || pref == nil {
		p.reply(id, nil, logicalUnavailable("unsupported_speed"))
		return
	}
	s.wg.Go(func() {
		if err := pref.Set(s.ctx, v.Level); err != nil {
			p.reply(id, nil, routeError(err))
			return
		}
		p.reply(id, speedState(i.ID, pref), nil)
	})
}

// The direct path owns its process, but shares the adapter's writer policy
// with other instances. Never use a different instance's preference.
func (h *handle) attachSpeed() {
	i, _, ok := h.s.primaryPiInstance()
	if ok {
		if modes, ok := preference(i).(*pi.SpeedModes); ok {
			h.speed, h.speedWake = modes.Attach(h.client)
		}
	}
}

func (h *handle) closeSpeed() {
	if h.speed != nil {
		h.speed.Close()
	}
	h.speed, h.speedWake, h.syncingSpeed = nil, nil, false
}

func (h *handle) effectiveSpeed() string {
	if h.speed == nil || h.client == nil || h.phase != proto.PhaseLive {
		return ""
	}
	return h.speed.Effective()
}

func (h *handle) syncSpeed() {
	w := h.speed
	if w == nil || h.syncingSpeed || h.phase != proto.PhaseLive || h.routes.piClosing != nil || !w.NeedsSync() {
		return
	}
	h.syncingSpeed = true
	h.ops.Go(func() {
		err := w.Sync(h.s.ctx)
		h.post(func() {
			if w != h.speed {
				return
			}
			h.syncingSpeed = false
			if err != nil {
				h.notify(err)
			} else {
				h.syncSpeed()
			}
			h.publish()
		})
	})
}

// Hold the prepared level through the actual write, not the potentially
// turn-long reply. The actor rechecks ownership and settings after this wait.
func (h *handle) prepareSpeed(j *routeInput, ready func(release func())) {
	w := h.speed
	if w == nil {
		if j.v.Speed != "" {
			h.routeNotWritten(j, "unsupported_speed")
			return
		}
		ready(func() {})
		return
	}
	h.inflight++
	h.ops.Go(func() {
		release, err := w.Acquire(h.s.ctx, j.v.Speed)
		if !h.post(func() {
			h.inflight--
			if w != h.speed || h.routes.sending != j || h.routes.piClosing != nil {
				if err == nil {
					release()
				}
				if h.routes.sending == j {
					h.routeNotWritten(j, "binding_changed")
				}
				return
			}
			if err != nil {
				h.routeNotWritten(j, "preparation_failed")
				return
			}
			ready(release)
		}) && err == nil {
			release()
		}
	})
}
