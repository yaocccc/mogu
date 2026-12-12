package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sort"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi"
	"github.com/yaocccc/mogu/internal/daemon/backend/pirpc"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

// Read-only calls against the already owned legacy writer. The route picker
// must not open a second Pi to learn which models this Pi currently supports.
type piOwnedCatalog struct {
	c        *rpc.Client
	current  view.ModelInfo
	patterns []string
	result   chan proto.ModelsResult
}

func (l *piOwnedCatalog) LiveModels(ctx context.Context) ([]driver.RouteModel, error) {
	raw, e := pirpc.Models().Write(ctx, l.c, nil)
	if e != nil {
		return nil, e
	}
	var data struct {
		Models []struct {
			view.ModelInfo
			Input            []string
			ThinkingLevelMap map[string]json.RawMessage
		}
	}
	if e = json.Unmarshal(raw, &data); e != nil || data.Models == nil {
		return nil, errors.New("invalid Pi model catalog")
	}
	currentLevels := []string(nil)
	if b, e := pirpc.ThinkingLevels().Write(ctx, l.c, nil); e == nil {
		var v proto.ThinkingLevelsResult
		if json.Unmarshal(b, &v) == nil {
			currentLevels = v.Levels
		}
	}
	var rows []driver.RouteModel
	out := proto.ModelsResult{Current: l.current, Models: []view.ModelInfo{}}
	for _, m := range data.Models {
		m.BaseURL = ""
		out.Models = append(out.Models, m.ModelInfo)
		if len(l.patterns) > 0 && len(pi.ConfiguredModels([]view.ModelInfo{m.ModelInfo}, l.patterns)) == 0 {
			continue
		}
		levels := []string(nil)
		for level, raw := range m.ThinkingLevelMap {
			if string(raw) != "null" {
				levels = append(levels, level)
			}
		}
		sort.Strings(levels)
		if m.ID == l.current.ID && m.Provider == l.current.Provider {
			levels = currentLevels
		}
		rows = append(rows, driver.RouteModel{Model: driver.Model{Provider: m.Provider, ID: m.ID, Name: m.Name}, Thinking: levels, Images: slices.Contains(m.Input, "image")})
	}
	if len(l.patterns) > 0 {
		out.Scoped = pi.ConfiguredModels(out.Models, l.patterns)
	}
	l.result <- out
	return rows, nil
}

// Dispatch must revalidate only the frozen target. The picker explicitly asks
// for all instances; an unrelated unavailable model/list is not a send fence.
func (h *handle) fetchRouteModels(done func(proto.ModelsResult, error)) {
	j := h.routes.sending
	if j == nil || j.route.BackendID == "" {
		done(proto.ModelsResult{}, logicalUnavailable("route_unavailable"))
		return
	}
	h.fetchModelDirectory(j.route.BackendID, done)
}

func (h *handle) fetchModelDirectory(only string, done func(proto.ModelsResult, error)) {
	c, w, epoch := h.client, h.routes.writer, h.routes.epoch
	cwd := h.state.Cwd
	instance := h.source
	if h.creation != nil {
		instance = h.creation.instance
	}
	current := view.ModelInfo(h.state.Model)
	current.BaseURL = ""
	var live driver.LiveCatalog
	var owned *piOwnedCatalog
	if c != nil {
		if i, _, ok := h.s.legacyInstance(); ok {
			instance = i.ID
		}
		owned = &piOwnedCatalog{c: c, current: current, patterns: pi.EnabledModels(h.s.cfg.AgentDir, cwd), result: make(chan proto.ModelsResult, 1)}
		live = owned
	} else if w != nil {
		if h.routes.writerInstance != "" {
			instance = h.routes.writerInstance
		}
		live = w
	}
	h.ops.Go(func() {
		dir, e := h.s.catalogFor(h.s.ctx, cwd, instance, live, only)
		out := proto.ModelsResult{Current: current, Models: []view.ModelInfo{}}
		if owned != nil {
			select {
			case out = <-owned.result:
			default:
			}
		}
		out.Routes = dir.rows
		h.post(func() {
			if h.client != c || h.routes.writer != w || h.routes.epoch != epoch {
				done(out, logicalUnavailable("binding_changed"))
				return
			}
			done(out, e)
		})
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
	routed := p.routes.Load()
	var out proto.ModelsPreviewResult
	var err error
	if _, _, legacy := s.legacyInstance(); legacy {
		out, err = s.piPreview(v, routed)
	} else if !routed || v.File != "" {
		err = logicalUnavailable("not_legacy_pi")
	}
	if !routed {
		p.reply(f.ID, out, err)
		return
	}
	// Recheck ownership after the file preview before using its cwd to
	// query the routed catalog. Previewing a file never changes selection.
	if err == nil && v.File != "" {
		row, _, e := s.fileMember(p.ctx, v.File, false)
		v.Cwd, err = row.CWD, e
	}
	if err == nil {
		v.Cwd, err = s.gitDirectory(v.Cwd)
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

func (s *Server) piPreview(v proto.ModelsPreviewParams, routed bool) (proto.ModelsPreviewResult, error) {
	var empty proto.ModelsPreviewResult
	if v.File != "" {
		if routed {
			row, m, e := s.fileMember(s.ctx, v.File, false)
			if e != nil {
				return empty, e
			}
			ms, e := s.index.Members(s.ctx, row.ID)
			if e != nil {
				return empty, e
			}
			if len(ms) != 1 || ms[0].Key != m.Key {
				return empty, logicalUnavailable("mixed_history")
			}
		} else if err := s.checkFileAccess(s.ctx, v.File); err != nil {
			return empty, err
		}
		file, err := s.sessionPath(v.File, false)
		if err != nil {
			return empty, err
		}
		st, c, err := pi.PreviewFile(s.cfg.AgentDir, file)
		if err != nil {
			return empty, err
		}
		return c.Result(&st), nil
	}
	cwd, err := s.gitDirectory(v.Cwd) // absolute or "~", existing; empty = default
	if err != nil {
		return empty, err
	}
	var st session.State
	c := pi.ReadPreviewConfig(s.cfg.AgentDir, cwd)
	c.Apply(&st)
	return c.Result(&st), nil
}
