package daemon

import (
	"cmp"
	"context"
	"errors"
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
)

// Fork the displayed native history, never the prospective model route. The
// actor captures the source; the driver verifies the cursor in a fresh read.
func (h *handle) forkRoute(p *peer, id uint64, v proto.SessionForkParams) error {
	r, m := &h.routes, h.coldMember
	switch {
	case !v.AllowLogical || !p.logical.Load() || !p.routes.Load() || h.segmented() || m.Key.Kind != "codex":
		return logicalUnavailable("unsupported_fork")
	case h.owner != "":
		return problem(proto.CodeReadOnly, "session owned by another writer")
	case r.unresolved() || r.hasDebt() || r.checkpoint != nil:
		return logicalUnavailable("reconciliation_required")
	case r.transition.Load() || r.transferCleaning || r.bindingClosing() || r.compact != nil || r.sending != nil:
		return forkProblem(proto.ForkChanged, "the session is changing; choose the turn again")
	case h.logicalID == "" || h.state.ID != m.Key.ID || h.source != m.Instance || r.historyGap || h.availability != "available" || m.Availability != "available":
		return logicalUnavailable("unsupported_fork")
	}
	if !slices.ContainsFunc(h.state.Items, func(it session.Item) bool { return it.Role == "user" && it.ID == v.Entry }) {
		return forkProblem(proto.ForkNoTurn, "the entry is not a user message of this session")
	}
	// Live user items can already be visible before native history catches up.
	if h.canDisplay() && slices.ContainsFunc(r.stream.rows, func(e driver.Event) bool { return e.Kind == driver.UserUpdated && e.ItemID == v.Entry }) {
		return forkProblem(proto.ForkBusyTurn, "that turn is still running")
	}
	inst, err := h.s.backends.Writer(m.Instance)
	if err != nil || inst.Kind != m.Key.Kind || h.s.blockedRouteWriter(m.Instance, m.Key) {
		return logicalUnavailable("unsupported_fork")
	}
	var f driver.Forker
	if w := r.writer; w != nil {
		if h.phase != proto.PhaseLive || w.Source().Key != m.Key || w.Source().Epoch != r.epoch || cmp.Or(r.writerInstance, h.source) != m.Instance {
			return forkProblem(proto.ForkChanged, "the source writer changed")
		}
		f = w
	} else {
		var ok bool
		f, ok = inst.Driver.(driver.Forker)
		if !ok || h.phase != proto.PhaseCold || !h.presentationWriterAvailable() {
			return logicalUnavailable("unsupported_fork")
		}
	}
	s, parent := h.s, h.logicalID
	req := driver.ForkRequest{Key: m.Key, CWD: h.state.Cwd, Entry: v.Entry}
	h.goWithTimeout(s.ctx, forkTimeout, func(ctx context.Context) {
		if !s.singleForkMember(ctx, parent, m) || !validExecutionCWD(req.CWD) {
			p.reply(id, nil, forkProblem(proto.ForkChanged, "the source history changed"))
			return
		}
		if err := s.index.CheckTail(ctx, parent); err != nil {
			p.reply(id, nil, routeError(err))
			return
		}
		result, err := f.Fork(ctx, req)
		if err == nil {
			child, ok := s.recordFork(ctx, parent, m, req.CWD, result)
			if ok {
				s.changed()
				p.reply(id, child, nil)
				return
			}
		}
		// A cleanup error can accompany a successful native creation. Refresh
		// discovery, but never repeat the write or offer an unverified target.
		if err == nil || result.Metadata.Key.ID != "" || errors.Is(err, driver.ErrDeliveryUnknown) {
			s.changed()
			p.reply(id, nil, forkProblem("delivery_unknown", "the fork may have been created; check history before trying again"))
			return
		}
		p.reply(id, nil, nativeForkError(err))
	})
	return nil
}

func (s *Server) singleForkMember(ctx context.Context, id string, want catalog.Member) bool {
	ms, err := s.index.Members(ctx, id)
	return err == nil && len(ms) == 1 && ms[0] == want
}

// Discovery may have observed the child first. Require the same independent
// identity and a durable parent link before offering a logical open target.
func (s *Server) recordFork(ctx context.Context, parent string, src catalog.Member, cwd string, result driver.ForkResult) (proto.SessionForked, bool) {
	var none proto.SessionForked
	m := result.Metadata
	if result.Turn < 1 || m.CWD != cwd || m.Key.Kind != src.Key.Kind || m.Key.Namespace != src.Key.Namespace || m.Key.ID == src.Key.ID {
		return none, false
	}
	child, _, err := s.index.Observe(ctx, src.Instance, m)
	if err != nil || child.ID == "" || child.ID == parent || child.CWD != cwd || child.Hidden {
		return none, false
	}
	dst := catalog.Member{Instance: src.Instance, Key: m.Key, Availability: "available"}
	if !s.singleForkMember(ctx, child.ID, dst) || !s.singleForkMember(ctx, parent, src) {
		return none, false
	}
	if _, err := s.index.NoteParent(ctx, m.Key, src.Key); err != nil {
		return none, false
	}
	row, err := s.index.Resolve(ctx, m.Key)
	if err != nil || row.ID != child.ID || row.ParentID != parent {
		return none, false
	}
	return proto.SessionForked{LogicalID: row.ID, ParentLogicalID: row.ParentID, NativeID: m.Key.ID, Name: row.Name, Cwd: row.CWD, Turn: result.Turn}, true
}

func nativeForkError(err error) error {
	switch {
	case errors.Is(err, driver.ErrBusy):
		return problem(proto.CodeReadOnly, "session owned by another writer")
	case errors.Is(err, driver.ErrForkBusyTurn):
		return forkProblem(proto.ForkBusyTurn, "that turn is still running")
	case errors.Is(err, driver.ErrForkIncompleteReply):
		return forkProblem(proto.ForkIncompleteReply, "the turn's reply did not finish")
	case errors.Is(err, driver.ErrNotFound), errors.Is(err, driver.ErrClosed), errors.Is(err, driver.ErrHistory):
		return forkProblem(proto.ForkChanged, "the native history changed; choose the turn again")
	case errors.Is(err, driver.ErrUnavailable):
		return logicalUnavailable("unsupported_fork")
	}
	return forkProblem(proto.ForkFailed, "the native fork could not be completed")
}
