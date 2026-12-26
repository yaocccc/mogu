package daemon

import (
	"context"
	"encoding/json"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/plugin"
	"github.com/yaocccc/mogu/internal/proto"
)

const pluginReadBudget = 1500 * time.Millisecond

// Unlike askActor, include the handoff in the read budget. A queued job
// can outlive its caller; don't start a catalog query in that case.
func capturePlugin[T any](ctx context.Context, h *handle, fn func() T) (result T, ok bool) {
	done := make(chan T, 1)
	select {
	case <-ctx.Done():
	case <-h.done:
	case <-h.s.ctx.Done():
	case h.jobs <- func() {
		if ctx.Err() == nil {
			done <- fn()
		}
	}:
		select {
		case v := <-done:
			return v, ctx.Err() == nil
		case <-ctx.Done():
		}
	}
	return result, false
}

// Only an opted-in command causes a lookup.
func (s *Server) pluginReader(p *peer, v proto.PluginRunParams) plugin.SnapshotReader {
	if v.Session == "" {
		return nil
	}
	return func(ctx context.Context, _ string, source plugin.SnapshotSource) (json.RawMessage, string) {
		h := s.lookupHandle(v.Session)
		if h == nil || v.BindingEpoch == nil {
			return nil, "unavailable"
		}
		switch source {
		case plugin.SnapshotSession, plugin.SnapshotContext:
			return h.pluginSession(ctx, p, *v.BindingEpoch, source)
		case plugin.SnapshotExtension:
			ctx, cancel := context.WithTimeout(ctx, pluginReadBudget)
			defer cancel()
			reason, ok := capturePlugin(ctx, h, func() string {
				if !h.readableEpoch(ctx, p, *v.BindingEpoch) {
					return "unavailable"
				}
				if h.phase != proto.PhaseLive || h.routes.writer == nil {
					return "not_live"
				}
				return "unsupported"
			})
			if !ok {
				return nil, "unavailable"
			}
			return nil, reason
		default:
			return nil, "unavailable"
		}
	}
}

// Actor only. All sources require the current subscription and history access.
func (h *handle) readableEpoch(ctx context.Context, p *peer, epoch uint64) bool {
	_, subscribed := h.subs[p]
	return subscribed && h.routes.epoch == epoch && !h.retired && !h.routes.writeFenced() &&
		!h.routes.mutating() && p.ctx.Err() == nil && h.s.handleAccessContext(ctx, p, h, proto.MethodSessionHistory) == nil
}
