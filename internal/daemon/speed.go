package daemon

import (
	"cmp"
	"slices"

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
