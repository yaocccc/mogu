package daemon

import (
	"cmp"
	"context"
	"errors"
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/proto"
)

// routeModels keeps requested turn identity separate from observed native settings.
type routeModels struct {
	active, activeThinking string
	acceptedEpoch          uint64           // display state can outlive the writer that accepted input
	runModel               proto.ModelRoute // verified before dispatch, independent of picker refreshes
	catalog                []proto.ModelRoute
	catalogWriter          *execution.Session
}

// done runs on the actor. If the actor is gone, only lost may run on the worker.
func (h *handle) fetchModelDirectory(ctx context.Context, only string, lost func(), done func(proto.ModelsResult, error)) {
	w, epoch := h.routes.writer, h.routes.epoch
	current := h.state.Model
	if m := h.routes.live.state.Model; w != nil && m != nil {
		current = *m
	}
	q := catalogQuery{cwd: h.state.Cwd, only: only}
	if w != nil && w.CanLiveModels() && cmp.Or(h.routes.writerInstance, h.ownerInstance()) == only {
		q.live = w
		q.current = driver.Model{Provider: current.Provider, ID: current.ID}
	}
	h.ops.Go(func() {
		dir, e := h.s.catalogFor(ctx, q)
		out := proto.ModelsResult{Current: current, Models: dir.display.Models, Scoped: dir.display.Scoped, Routes: dir.rows}
		if !h.post(func() {
			if h.routes.writer != w || h.routes.epoch != epoch {
				done(out, logicalUnavailable("binding_changed"))
				return
			}
			done(out, e)
		}) && lost != nil {
			lost()
		}
	})
}
func (h *handle) resolveRoute(ctx context.Context, id, thinking string) (proto.ModelRoute, error) {
	if err := ctx.Err(); err != nil {
		return proto.ModelRoute{}, err
	}
	r := &h.routes
	if r.runningInput() != "" && r.active == id && r.activeThinking == thinking && r.runModel.RouteID == id {
		return r.runModel, nil
	}
	return findInRoutes(r.catalog, id, thinking)
}

// Expose a stable reason to both registered operations and local tools,
// never a backend diagnostic.
func routeReason(err error, fallback string) string {
	if e, ok := errors.AsType[*proto.Error](err); ok {
		if e.Reason != "" {
			return e.Reason
		}
		if e.Code == proto.CodeBusy {
			return "writer_busy"
		}
	}
	return fallback
}

func findInRoutes(rows []proto.ModelRoute, id, thinking string) (proto.ModelRoute, error) {
	for _, r := range rows {
		if r.RouteID == id && r.Available {
			if thinking != "" && !slices.Contains(r.Thinking, thinking) {
				return r, logicalUnavailable("unsupported_thinking")
			}
			return r, nil
		}
	}
	return proto.ModelRoute{}, logicalUnavailable("route_unavailable")
}

func (s *Server) previewModels(p *peer, f proto.Frame) {
	v, ok := requestParams[proto.ModelsPreviewParams](p, f)
	if !ok {
		return
	}
	var out proto.ModelsPreviewResult
	var err error
	if _, d, primary := s.primaryFileInstance(); primary {
		out, err = s.filePreview(d, v)
	} else if v.File != "" {
		err = logicalUnavailable("not_primary_store")
	}
	// Recheck ownership after the file preview before using its cwd to
	// query the routed catalog.
	if err == nil && v.File != "" {
		row, _, e := s.fileMember(p.ctx, v.File, false)
		v.Cwd, err = row.CWD, e
	}
	if err == nil {
		v.Cwd, err = s.existingDirectory(v.Cwd)
	}
	if err != nil {
		p.reply(f.ID, nil, routeError(err))
		return
	}
	s.wg.Go(func() {
		dir, e := s.catalogFor(p.ctx, catalogQuery{cwd: v.Cwd, draft: v.File == ""})
		out.Routes = dir.rows
		p.reply(f.ID, out, routeError(e))
	})
}

func (s *Server) filePreview(d nativeFileStore, v proto.ModelsPreviewParams) (proto.ModelsPreviewResult, error) {
	var empty proto.ModelsPreviewResult
	if v.File != "" {
		row, m, e := s.fileMember(s.ctx, v.File, false)
		if e != nil {
			return empty, e
		}
		cur, e := s.index.NativeRef(s.ctx, row.ID)
		if e != nil {
			return empty, e
		}
		if !cur.Present() || cur.Key != m.Key {
			return empty, logicalUnavailable("binding_changed")
		}
		file, err := s.sessionPath(v.File, false)
		if err != nil {
			return empty, err
		}
		return d.PreviewFile(file)
	}
	cwd, err := s.existingDirectory(v.Cwd) // absolute or "~", existing; empty = default
	if err != nil {
		return empty, err
	}
	return d.PreviewCWD(cwd), nil
}
