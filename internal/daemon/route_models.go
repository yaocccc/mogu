package daemon

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/proto"
)

// routeSelection holds catalog selection, active writer settings and the
// cached model directory for one session actor.
type routeSelection struct {
	selected, thinking, active, activeThinking string
	version                                    uint64
	catalog                                    []proto.ModelRoute
	catalogWriter                              *execution.Session
}

// done runs on the actor. If the actor is gone, only lost may run on the worker.
func (h *handle) fetchModelDirectory(only string, lost func(), done func(proto.ModelsResult, error)) {
	h.fetchModelDirectoryCtx(h.s.ctx, only, nil, lost, done)
}

func (h *handle) fetchModelDirectoryCtx(parent context.Context, only string, doneProbe func(), lost func(), done func(proto.ModelsResult, error)) {
	w, epoch := h.routes.writer, h.routes.epoch
	cwd := h.state.Cwd
	instance := h.source
	if h.creation != nil {
		instance = h.creation.instance
	}
	current := h.state.Model
	if m := h.routes.live.state.Model; w != nil && m != nil {
		current = *m
	}
	var live driver.LiveCatalog
	if w != nil {
		instance = cmp.Or(h.routes.writerInstance, instance)
		live = w
	}
	h.ops.Go(func() {
		handedOff := false
		defer func() {
			if !handedOff && doneProbe != nil {
				doneProbe()
			}
		}()
		ctx := parent
		if w != nil {
			i, _ := h.s.backends.Lookup(instance)
			if d, ok := i.Driver.(interface {
				CatalogContext(context.Context, driver.Model) context.Context
			}); ok {
				ctx = d.CatalogContext(ctx, driver.Model{Provider: current.Provider, ID: current.ID})
			}
		}
		var dir routeDirectory
		var e error
		if ctx.Err() != nil {
			e = ctx.Err()
		} else {
			dir, e, handedOff = h.s.catalogForTracked(ctx, cwd, instance, live, only, doneProbe)
		}
		out := proto.ModelsResult{Current: current, Models: dir.display.Models, Scoped: dir.display.Scoped}
		out.Routes = dir.rows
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
	if slices.ContainsFunc(h.routes.catalog, func(r proto.ModelRoute) bool { return r.RouteID == id }) {
		return findInRoutes(h.routes.catalog, id, thinking)
	}
	// A binding change may have evicted picker rows since registration.
	// At dequeue the immutable operation carries its original model metadata.
	// The destination binding still has to validate it before the native write.
	if j := h.routes.sending; j != nil && j.route.RouteID == id && j.op.Thinking == thinking {
		return j.route, nil
	}
	return proto.ModelRoute{}, logicalUnavailable("route_unavailable")
}

// Keep a failed directory read distinct from a missing model on registered
// operations too: dispatch rechecks the route after admission.
func modelCheckReason(err error, fallback string) string {
	if e, ok := errors.AsType[*proto.Error](err); ok && e.Reason != "" {
		return e.Reason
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
	// query the routed catalog. Previewing a file never changes selection.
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
		dir, e := s.catalogFor(p.ctx, v.Cwd, "", nil, "")
		dir.applyPreview(&out, v.File)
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
		cur, e := s.index.CurrentMember(s.ctx, row.ID)
		if errors.Is(e, sql.ErrNoRows) {
			return empty, logicalUnavailable("binding_changed")
		}
		if e != nil {
			return empty, e
		}
		if cur.Key != m.Key {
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
