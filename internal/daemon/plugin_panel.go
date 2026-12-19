package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/pirpc"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/plugin"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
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
		if !before.verify(ctx, h) {
			return nil, "unavailable"
		}
		raw, err := before.reader.PluginSnapshot(ctx, id)
		if !before.verify(ctx, h) || err != nil {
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
	reader         driver.PluginSnapshotReader
	file, nativeID string
	reason         string
}

// Off actor. Routed writers already verify identity inside PluginSnapshot.
func (b pluginBinding) verify(ctx context.Context, h *handle) bool {
	c, ok := b.reader.(*rpc.Client)
	if !ok {
		return true
	}
	err := pirpc.VerifyIdentity(ctx, c, b.file, b.nativeID)
	var drift *pirpc.IdentityError
	if errors.As(err, &drift) {
		h.post(func() {
			if h.client == c {
				h.failed(drift)
			}
		})
	}
	return err == nil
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
	if h.client != nil {
		return pluginBinding{reader: h.client, file: h.file, nativeID: h.state.ID}
	}
	if w := h.routes.writer; w != nil {
		if w.Source().Key.Kind != "pi" {
			return pluginBinding{reason: "unsupported"}
		}
		return pluginBinding{reader: w}
	}
	return pluginBinding{reason: "not_live"}
}
