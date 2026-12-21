package daemon

import (
	"context"
	"database/sql"
	"errors"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
)

// explicitOwner checks settings-dependent native actions. In particular a
// model picker or the presence of a cold history never starts a writer.
func (h *handle) explicitOwner(p *peer) (catalog.Member, error) {
	return h.nativeOwner(p, true)
}

// Withdrawing already admitted input does not depend on the next selection.
func (h *handle) nativeOwner(p *peer, requireSettings bool) (catalog.Member, error) {
	r := &h.routes
	switch {
	case r.writeFenced() || r.transition.Load() || r.nativeMutationPending:
		return catalog.Member{}, logicalUnavailable("binding_closing")
	case r.hasDebt() || r.unresolved():
		return catalog.Member{}, catalog.ErrUnresolved
	case !h.ownerAvailable():
		return catalog.Member{}, logicalUnavailable("history_unavailable")
	case r.writer == nil && h.phase != proto.PhaseCold || r.writer != nil && h.phase != proto.PhaseLive:
		return catalog.Member{}, logicalUnavailable("binding_changed")
	case !validExecutionCWD(h.state.Cwd):
		return catalog.Member{}, logicalUnavailable("unlocated_cwd")
	}
	m, err := h.routeMember(p)
	if err != nil {
		return m, err
	}
	i, err := h.s.backends.Writer(m.Instance)
	if err != nil || i.Kind != m.Key.Kind || h.creation == nil && m.Availability != "available" {
		return m, logicalUnavailable("read_only")
	}
	if h.s.blockedRouteWriter(m.Instance, m.Key) {
		return m, logicalUnavailable("cleanup_pending")
	}
	if requireSettings && h.creation == nil && i.Capabilities.RequireAppliedSelection && !h.s.index.SelectionApplied(p.ctx, h.logicalID, m.Key) {
		return m, logicalUnavailable("logical_session_required")
	}
	return m, nil
}

// The certificate can authorize resume, not override a new writer's actual
// settings. Keep the listing itself readable, but fence subsequent actions.
func (s *Server) verifyResumedSettings(id string, version uint64, m catalog.Member, st *driver.StateUpdate) (drift bool, err error) {
	i, err := s.backends.Writer(m.Instance)
	if err != nil || !i.Capabilities.RequireAppliedSelection {
		return false, err
	}
	route, thinking, err := s.index.AppliedSettings(s.ctx, id, version, m.Key)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if st != nil && st.Model != nil && st.Thinking != nil && *st.Thinking == thinking &&
		actualRoute(i, st.Model.Provider, st.Model.ID) == route {
		return false, nil
	}
	return true, s.index.FenceSettings(s.ctx, id, m.Key)
}

func (h *handle) routeCommands(p *peer, request uint64) error {
	r := &h.routes
	if !h.ownerCapabilities().Commands {
		return logicalUnavailable("read_only")
	}
	if r.control.opensWriter() {
		return driver.ErrBusy
	}
	m, err := h.explicitOwner(p)
	if err != nil {
		return err
	}
	version := r.version
	start := func(err error) {
		if r.control.phase == controlOpening {
			r.control = routeControl{}
		}
		w, epoch := r.writer, r.epoch
		if err == nil && (w == nil || w.Source().Key != m.Key || w.Source().Epoch != epoch ||
			version != r.version || !h.ownerCapabilities().Commands) {
			err = logicalUnavailable("binding_changed")
		}
		if err != nil {
			h.publish()
			p.reply(request, nil, routeError(err))
			return
		}
		h.inflight++
		h.publish()
		h.goWithTimeout(p.ctx, startTimeout, func(ctx context.Context) {
			commands, err := w.Commands(ctx)
			h.post(func() {
				h.inflight--
				h.publish()
				if r.writer != w || epoch != r.epoch || version != r.version || r.writeFenced() ||
					!h.ownerCapabilities().Commands {
					p.reply(request, nil, logicalUnavailable("binding_changed"))
					return
				}
				if current, e := h.routeMember(p); e != nil || current.Key != m.Key || current.Instance != m.Instance {
					p.reply(request, nil, logicalUnavailable("binding_changed"))
					return
				}
				if err != nil {
					p.reply(request, nil, routeError(err))
					return
				}
				out := proto.CommandsResult{Commands: make([]proto.Command, len(commands))}
				for n, cmd := range commands {
					out.Commands[n] = proto.Command{Name: cmd.Name, Source: cmd.Source, Description: cmd.Description}
				}
				p.reply(request, out, nil)
			})
		})
	}
	if r.writer == nil {
		if r.hasWork() {
			return driver.ErrBusy
		}
		r.control = routeControl{phase: controlOpening}
		h.openRouteWriter(m, start)
		h.publish()
	} else {
		start(nil)
	}
	return nil
}
