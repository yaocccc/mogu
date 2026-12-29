package daemon

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
)

var forkTimeout = 30 * time.Second

func forkProblem(reason, msg string) *proto.Error {
	return &proto.Error{Code: proto.CodeUnavailable, Message: msg, Reason: reason}
}

func (s *Server) forkSession(p *peer, f proto.Frame) {
	v, ok := requestParams[proto.SessionForkParams](p, f)
	if !ok {
		return
	}
	if v.Session == "" || v.Entry == "" || strings.HasPrefix(v.Entry, "/") {
		p.reply(f.ID, nil, problem(proto.CodeBadRequest, "session and entry are required"))
		return
	}
	h := s.lookupHandle(v.Session)
	if h != nil {
		if err := s.handleAccess(p, h, f.Method); err != nil {
			p.reply(f.ID, nil, err)
			return
		}
	}
	gone := problem(proto.CodeNotFound, "unknown session")
	if h == nil || !h.deliver(p, f, gone, func() {
		if err := h.checkActionTarget(v.Target); err != nil {
			p.reply(f.ID, nil, err)
		} else if !h.ownerCapabilities().Fork {
			p.reply(f.ID, nil, logicalUnavailable("unsupported_fork"))
		} else if err := h.forkRoute(p, f.ID, v); err != nil {
			p.reply(f.ID, nil, err)
		}
	}) {
		p.reply(f.ID, nil, gone)
	}
}

// Only verified native history contributes cursors. Stream aliases, message
// ordinals and matching text are not evidence of a user entry.
func (r *routeState) recordForkCursors(data session.ProjectedSpan) {
	if len(data.ItemEntries) != len(data.Items) || data.History.Fingerprint == "" ||
		r.tail != "" && (r.forkPrefix.Through != r.tail || data.AfterFingerprint != r.forkPrefix.Fingerprint) {
		r.forkEntries, r.forkPrefix = nil, driver.Span{}
		return
	}
	r.forkPrefix = driver.Span{Through: data.History.Through, Fingerprint: data.History.Fingerprint}
	for i, v := range data.Items {
		if v.Role != "user" || v.ID == "" || data.ItemEntries[i] == "" {
			continue
		}
		if r.forkEntries == nil {
			r.forkEntries = make(map[string]string)
		}
		if _, duplicate := r.forkEntries[v.ID]; duplicate {
			r.forkEntries[v.ID] = ""
			continue
		}
		r.forkEntries[v.ID] = data.ItemEntries[i]
	}
}

// A short ID is only a display alias. Resolve it uniquely, then use the
// full item's authenticated cursor, never the prefix itself, for the fork.
func (h *handle) forkDisplayUser(entry string) (id string, stable bool) {
	for i, item := range h.state.Items {
		short, _, _ := strings.Cut(item.ID, "/")
		if item.ID != entry && short != entry {
			continue
		}
		if item.Role != "user" || h.quiet.hidden(item) || id != "" {
			return "", false
		}
		id, stable = item.ID, i < h.routes.stableN
	}
	return id, stable
}

// Fork the displayed native history, never the prospective model route. The
// actor captures the source; the driver verifies the cursor in a fresh read.
func (h *handle) forkRoute(p *peer, id uint64, v proto.SessionForkParams) error {
	r, m := &h.routes, h.nativeRef
	switch {
	case h.hidden:
		return logicalUnavailable("logical_session_required")
	case r.unresolved() || r.hasDebt():
		return logicalUnavailable("reconciliation_required")
	case r.mutating() || r.writeFenced() || r.control.phase != controlIdle || r.sending != nil || len(r.requests) != 0:
		return forkProblem(proto.ForkChanged, "the session is changing; choose the turn again")
	case h.logicalID == "" || h.state.ID != m.Key.ID || h.source != m.Instance || h.availability != "available" || m.Availability != "available":
		return logicalUnavailable("unsupported_fork")
	}
	display, stable := h.forkDisplayUser(v.Entry)
	if display == "" {
		return forkProblem(proto.ForkNoTurn, "the entry is not a user message of this session")
	}
	// Live user items can already be visible before native history catches up.
	if !stable || h.canDisplay() && slices.ContainsFunc(r.stream.rows, func(e driver.Event) bool { return e.Kind == driver.UserUpdated && e.ItemID == display }) {
		return forkProblem(proto.ForkBusyTurn, "that turn is still running")
	}
	entry := r.forkEntries[display]
	if entry == "" || r.forkPrefix.Through == "" {
		return forkProblem(proto.ForkChanged, "the source history changed")
	}
	inst, err := h.s.backends.Writer(m.Instance)
	if err != nil || !inst.Capabilities.Fork || !driverMatchesKey(inst, m.Key) || h.s.blockedRouteWriter(m.Instance, m.Key) {
		return logicalUnavailable("unsupported_fork")
	}
	var f driver.Forker
	if w := r.writer; w != nil {
		if h.phase != proto.PhaseLive || !h.writerMatchesRef(m) {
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
	pinWorktree := h.delegatedBy != "" && h.projectCWD != "" && h.projectCWD != h.state.Cwd
	writer, epoch, prefix := r.writer, r.epoch, r.forkPrefix
	req := driver.ForkRequest{Key: m.Key, CWD: h.state.Cwd, Entry: entry, Displayed: prefix, Name: session.DisplayName(h.state), TrackUsers: h.quietUsers()}
	req.Validate = func(ctx context.Context, latest bool) error {
		if !s.visibleForkSource(ctx, parent, m) || s.index.CheckTail(ctx, parent) != nil || s.blockedRouteWriter(m.Instance, m.Key) {
			return driver.ErrHistory
		}
		err, ok := askActor(ctx, h, func() error {
			current, stable := h.forkDisplayUser(v.Entry)
			if h.retired || h.hidden || h.logicalID != parent || h.nativeRef != m || h.source != m.Instance ||
				r.writer != writer || r.epoch != epoch || !stable || current != display || r.forkEntries[display] != entry ||
				r.ownerBlocked() ||
				r.control.phase != controlIdle || !h.ownerCapabilities().Fork || h.checkActionTarget(v.Target) != nil {
				return driver.ErrHistory
			}
			if latest && (h.routeAdmissionBusy() || r.forkPrefix != prefix) {
				return driver.ErrForkBusyTurn
			}
			return nil
		})
		if !ok {
			return driver.ErrClosed
		}
		return err
	}
	h.goWithTimeout(s.ctx, forkTimeout, func(ctx context.Context) {
		if !s.visibleForkSource(ctx, parent, m) || !validExecutionCWD(req.CWD) {
			p.reply(id, nil, forkProblem(proto.ForkChanged, "the source history changed"))
			return
		}
		if err := s.index.CheckTail(ctx, parent); err != nil {
			p.reply(id, nil, routeError(err))
			return
		}
		release := func() {}
		if pinWorktree {
			unpin, err := s.index.PinForkWorktree(ctx, parent, req.CWD)
			if err != nil {
				p.reply(id, nil, forkProblem(proto.ForkChanged, "the source history changed"))
				return
			}
			release = unpin
		}
		result, err := f.Fork(ctx, req)
		if err == nil {
			child, ok := s.recordFork(ctx, parent, m, req.CWD, result)
			if ok {
				release()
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
		release() // known rejection, not delivery_unknown
		p.reply(id, nil, nativeForkError(err))
	})
	return nil
}

// A fork creates an independently visible child. Check the catalog as well
// as the actor: a hide may have committed before its update was published.
func (s *Server) visibleForkSource(ctx context.Context, id string, want catalog.NativeRef) bool {
	sess, err := s.index.GetSession(ctx, id)
	return err == nil && !sess.Hidden && sess.Native.Present() && sess.Native == want
}

func (s *Server) matchesNativeRef(ctx context.Context, id string, want catalog.NativeRef) bool {
	ref, err := s.index.NativeRef(ctx, id)
	return err == nil && ref.Present() && ref == want
}

// Discovery may have observed the child first. Require the same independent
// identity and a durable parent link before offering a logical open target.
func (s *Server) recordFork(ctx context.Context, parent string, src catalog.NativeRef, cwd string, result driver.ForkResult) (proto.SessionForked, bool) {
	var none proto.SessionForked
	m := result.Metadata
	if result.Turn < 1 || m.CWD != cwd || m.Key.Kind != src.Key.Kind || m.Key.Namespace != src.Key.Namespace || m.Key.ID == src.Key.ID {
		return none, false
	}
	child, _, err := s.index.Observe(ctx, src.Instance, m)
	if err != nil || child.ID == "" || child.ID == parent || child.CWD != cwd || child.Hidden {
		return none, false
	}
	// Serialize with a discovery-first open until its actor has the same
	// ancestry and project ownership as the catalog.
	release, err := s.reserveLogicalOpen(ctx, child.ID)
	if err != nil {
		return none, false
	}
	defer release()
	dst := catalog.NativeRef{Instance: src.Instance, Key: m.Key, Availability: "available"}
	if !s.matchesNativeRef(ctx, child.ID, dst) || !s.matchesNativeRef(ctx, parent, src) {
		return none, false
	}
	if err := s.index.NoteFork(ctx, m.Key, src.Key); err != nil {
		return none, false
	}
	if len(result.CopiedUsers) > 0 {
		var keys []string
		for _, id := range result.CopiedUsers {
			keys = append(keys, quietUser(id))
		}
		if err := s.index.RememberQuiet(ctx, child.ID, keys); err != nil {
			return none, false
		}
	}
	row, err := s.index.Resolve(ctx, m.Key)
	if err != nil || row.ID != child.ID || row.ParentID != parent {
		return none, false
	}
	if h := s.logicalHandle(row.ID); h != nil {
		askActor(s.ctx, h, func() struct{} {
			h.parentID, h.projectCWD = row.ParentID, row.ProjectCWD
			if len(result.CopiedUsers) > 0 {
				h.restoreQuiet(h.state.Items[:h.routes.stableN])
			}
			h.publish()
			return struct{}{}
		})
	}
	out := proto.SessionForked{NativeID: m.Key.ID, Name: cmp.Or(result.Name, row.Name), Cwd: row.CWD, Turn: result.Turn}
	if file := s.primaryFilePath(dst); file != "" {
		out.File, out.ParentFile = file, s.primaryFilePath(src)
	} else {
		out.LogicalID, out.ParentLogicalID = row.ID, row.ParentID
	}
	return out, true
}

func nativeForkError(err error) error {
	switch {
	case errors.Is(err, driver.ErrBusy):
		return problem(proto.CodeReadOnly, "native writer unavailable")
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
