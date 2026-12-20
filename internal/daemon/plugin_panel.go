package daemon

import (
	"context"
	"encoding/json"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/execution"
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

// Only an opted-in command causes a lookup. Session reads never fall
// through to an extension provider, even on the same plugin.
func (s *Server) pluginReader(p *peer, v proto.PluginRunParams) plugin.SnapshotReader {
	if v.Session == "" {
		return nil
	}
	return func(ctx context.Context, id string, source plugin.SnapshotSource) (json.RawMessage, string) {
		h := s.lookupHandle(v.Session)
		if h == nil || v.BindingEpoch == nil {
			return nil, "unavailable"
		}
		switch source {
		case plugin.SnapshotSession, plugin.SnapshotContext:
			return h.pluginSession(ctx, p, *v.BindingEpoch, source)
		case plugin.SnapshotExtension:
		default:
			return nil, "unavailable"
		}
		// Reserve time for the Lua fallback, including both access checks.
		ctx, cancel := context.WithTimeout(ctx, pluginReadBudget)
		defer cancel()
		binding := func() pluginBinding { return h.pluginBinding(ctx, p, *v.BindingEpoch) }
		before, ok := capturePlugin(ctx, h, binding)
		if !ok {
			return nil, "unavailable"
		}
		if before.reader == nil {
			return nil, before.reason
		}
		raw, err := before.reader.PluginSnapshot(ctx, id)
		if writerIdentityLost(err) {
			h.failPluginWriter(ctx, before)
		}
		if err != nil {
			return nil, "unavailable"
		}
		after, ok := capturePlugin(ctx, h, binding)
		if !ok || before != after {
			return nil, "unavailable"
		}
		return raw, ""
	}
}

type pluginBinding struct {
	reader *execution.Session
	reason string
}

// A routed Pi snapshot checks the native identity on both sides of the
// request. Losing that identity is a writer failure, not a provider miss.
// Unlike a normal close, never publish a cold session or finalize a draft.
func (h *handle) failPluginWriter(ctx context.Context, b pluginBinding) {
	done := make(chan struct{})
	if !h.post(func() {
		w := h.routes.writer
		if w == nil || w != b.reader {
			close(done)
			return
		}
		h.failRouteIdentity(w, func() { close(done) })
	}) {
		return
	}
	select {
	case <-done:
	case <-ctx.Done():
	case <-h.done:
	}
}

// Actor only. All sources require the current subscription and history access.
func (h *handle) pluginReadable(ctx context.Context, p *peer, epoch uint64) bool {
	_, subscribed := h.subs[p]
	return subscribed && h.routes.epoch == epoch && !h.retired && !h.routes.bindingClosing() &&
		!h.routes.transition.Load() && p.ctx.Err() == nil && h.s.handleAccessContext(ctx, p, h, proto.MethodSessionHistory) == nil
}

func (h *handle) pluginBinding(ctx context.Context, p *peer, epoch uint64) pluginBinding {
	if !h.pluginReadable(ctx, p, epoch) {
		return pluginBinding{reason: "unavailable"}
	}
	if h.phase != proto.PhaseLive {
		return pluginBinding{reason: "not_live"}
	}
	if w := h.routes.writer; w != nil {
		if w.Source().Key.Kind != "pi" {
			return pluginBinding{reason: "unsupported"}
		}
		return pluginBinding{reader: w}
	}
	return pluginBinding{reason: "not_live"}
}
