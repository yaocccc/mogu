package daemon

import (
	"context"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
)

// A cold file/metadata read is not a seal. Re-acquire exactly the open member
// to authenticate its live leaf under a lease, never launch the target first.
func (h *handle) restoreTransferSource(j *routeInput) {
	m := j.member
	if h.s.blockedRouteWriter(m.Instance, m.Key) {
		h.transferFailed(j, "cleanup_pending")
		return
	}
	h.routes.epoch++
	req := driver.OpenRequest{CWD: h.state.Cwd, Resume: &m.Key, Epoch: h.routes.epoch}
	h.ops.Go(func() {
		ctx, cancel := context.WithTimeout(h.s.ctx, startTimeout)
		defer cancel()
		w, e := h.routes.controller.Open(ctx, h.s.backends, m.Instance, req)
		if !h.post(func() {
			if e != nil || h.routes.sending != j {
				h.releaseTransfer(w, nil, m.Instance, func(ce error) {
					if ce != nil {
						h.transferFailed(j, "cleanup_pending")
						return
					}
					h.transferFailed(j, "source_unavailable")
				})
				return
			}
			h.source = m.Instance
			h.routes.writerInstance = m.Instance
			h.routes.writer = w
			h.phase = proto.PhaseLive
			h.watchRoute(w)
			h.startTransfer(j)
		}) && w != nil {
			h.releaseRouteInstance(w, m.Instance)
		}
	})
}
