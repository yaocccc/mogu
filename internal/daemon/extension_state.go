package daemon

import (
	"bytes"
	"context"
	"slices"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/pirpc"
	"github.com/yaocccc/mogu/internal/daemon/plugin"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/proto"
)

// Immutable, ordered allowlist. Keep a declaration's identity across unrelated
// edits, but not across removal and re-enabling, even if actor wakeups coalesce.
type extensionConfig []*plugin.BackendSubscription

// Called at startup and under reloadMu. Actors never need a plugin lock or
// access to a VM, and plugin updates never wait for an actor or a Pi reply.
func (s *Server) refreshBackendSubscriptions() {
	var prev, next extensionConfig
	if old := s.plugins.backend.Load(); old != nil {
		prev = *old
	}
	for _, sub := range s.plugins.manager.BackendSubscriptions() {
		if sub.Driver != "pi" {
			continue
		}
		decl := &sub
		for _, old := range prev {
			if *old == sub {
				decl = old
				break
			}
		}
		next = append(next, decl)
	}
	if slices.Equal(prev, next) {
		return
	}
	s.plugins.backend.Store(&next)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, h := range s.handles {
		select {
		case h.extensionWake <- struct{}{}:
		default:
		}
	}
}

// Only the handle actor accesses the cache. A stream is pinned to both the
// declaration and this particular writer/subscriber lifetime.
type handleExtensions struct {
	client *rpc.Client
	epoch  uint64
	config *extensionConfig
	byKey  map[string]*extensionStream
}

type extensionStream struct {
	decl   *plugin.BackendSubscription
	cancel context.CancelFunc
	view   proto.ExtensionView
}

func (h *handle) syncExtensions() {
	e := &h.extensions
	var cfg *extensionConfig
	if h.client != nil && h.phase == proto.PhaseLive && !h.retired && len(h.subs) > 0 {
		cfg = h.s.plugins.backend.Load()
	}
	if cfg == nil || len(*cfg) == 0 {
		for _, old := range e.byKey {
			old.cancel()
		}
		*e = handleExtensions{}
		return
	}
	sameWriter := e.client == h.client && e.epoch == h.routes.epoch
	if sameWriter && cfg == e.config {
		return
	}
	next := make(map[string]*extensionStream, len(*cfg))
	for _, decl := range *cfg {
		if old := e.byKey[decl.Key]; sameWriter && old != nil && old.decl == decl {
			next[decl.Key] = old
		} else {
			next[decl.Key] = h.readExtension(decl)
		}
	}
	for key, old := range e.byKey {
		if next[key] != old {
			old.cancel()
		}
	}
	*e = handleExtensions{client: h.client, epoch: h.routes.epoch, config: cfg, byKey: next}
}

func (h *handle) readExtension(decl *plugin.BackendSubscription) *extensionStream {
	ctx, cancel := context.WithTimeout(h.s.ctx, 5*time.Second)
	stream := &extensionStream{decl: decl, cancel: cancel}
	c := h.client
	h.ops.Go(func() {
		defer cancel()
		state, err := pirpc.ReadExtensionState(ctx, c, decl.Key)
		if err != nil || ctx.Err() != nil {
			return // optional capability; never fail or retry the user's turn
		}
		h.post(func() {
			h.syncExtensions()
			if h.extensions.byKey[decl.Key] == stream && stream.apply(state) {
				h.publish()
			}
		})
	})
	return stream
}

// A snapshot and an event are both complete replacements. Remember a null's
// revision to prevent a late response from resurrecting a removed view.
func (s *extensionStream) apply(state pirpc.ExtensionState) bool {
	if state.Key != s.decl.Key || state.Revision <= s.view.Revision {
		return false
	}
	s.view = proto.ExtensionView{Key: s.decl.Key, Renderer: s.decl.Renderer, Revision: state.Revision}
	if !bytes.Equal(state.Data, []byte("null")) {
		s.view.Data = state.Data // owned by the decoder; never modified in place
	}
	return true
}

func (h *handle) acceptExtension(state pirpc.ExtensionState) {
	h.syncExtensions()
	if stream := h.extensions.byKey[state.Key]; stream != nil {
		stream.apply(state)
	}
}

func (h *handle) extensionViews() []proto.ExtensionView {
	e := &h.extensions
	var views []proto.ExtensionView
	if e.config != nil {
		for _, decl := range *e.config {
			if v := e.byKey[decl.Key].view; v.Data != nil {
				views = append(views, v)
			}
		}
	}
	return views
}
