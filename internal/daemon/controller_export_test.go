package daemon

import "github.com/yaocccc/mogu/internal/proto"

// Inspect the actor's actual binding, not instance order or file presence.
func (s *Server) ExecutionPath(id string) string {
	h := s.lookupHandle(id)
	if h == nil {
		return "missing"
	}
	path, _ := askActor(s.ctx, h, func() string {
		r := &h.routes
		if w := r.writer; w != nil {
			if src := w.Source(); h.phase == proto.PhaseLive && src.Epoch == r.epoch && src.Key == h.coldMember.Key {
				return "controller"
			}
		} else if h.phase == proto.PhaseCold {
			return "controller-cold"
		}
		return "conflict"
	})
	return path
}
