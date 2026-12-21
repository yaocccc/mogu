package daemon

import "github.com/yaocccc/mogu/internal/proto"

// Observe the actor after lastLeft, without creating a new subscription.
// A retained writer must have neither a scheduled nor an in-flight release.
func (s *Server) UnwatchedWriterRetained(id string) bool {
	h := s.lookupHandle(id)
	if h == nil {
		return false
	}
	retained, ok := askActor(s.ctx, h, func() bool {
		r := &h.routes
		return len(h.subs) == 0 && h.phase == proto.PhaseLive && r.writer != nil &&
			r.idle.deadline.IsZero() && !r.idle.checking && !r.closing() && !h.busy() && !r.hasWork()
	})
	return ok && retained
}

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
