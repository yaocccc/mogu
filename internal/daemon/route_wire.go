package daemon

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/proto"
)

func routeError(err error) error {
	switch {
	case errors.Is(err, catalog.ErrSelectionConflict):
		return logicalUnavailable("selection_conflict")
	case errors.Is(err, catalog.ErrUnresolved):
		return logicalUnavailable("reconciliation_required")
	case errors.Is(err, catalog.ErrConflict):
		return problem(proto.CodeConflict, "operation conflicts with a previous request")
	case errors.Is(err, sql.ErrNoRows):
		return problem(proto.CodeNotFound, "record not found")
	case errors.Is(err, driver.ErrBusy):
		return problem(proto.CodeBusy, "writer busy")
	}
	return err
}

// Order successive receipts even if a late response races an event.
// Terminal states sort last. Uncertain completion follows acceptance.
var operationSequence = map[string]uint64{
	"registered": 1, "creating": 1, "queued": 2, "send_attempting": 3,
	"unknown": 4, "create_unknown": 4, "accepted": 5, "acknowledged": 7,
}

func statusOf(o catalog.Operation) proto.OperationStatus {
	v := proto.OperationStatus{
		Seq: cmp.Or(operationSequence[o.State], 8), Intent: o.Intent, SelectionVersion: o.Version,
		OperationID: o.ID, LogicalID: o.SubmittedID(), State: o.State, RouteID: o.Route, Thinking: o.Thinking, Reason: o.Reason,
	}
	if o.State == "accepted" && o.Reason == "terminal_unknown" {
		v.Seq = 6
	}
	if o.Kind == "submit" {
		v.NativeReceipt = o.Receipt
	}
	if o.OriginID != "" {
		v.TargetLogicalID = o.LogicalID
	}
	return v
}

func (s *Server) findRoute(ctx context.Context, cwd, id, thinking string) (proto.ModelRoute, error) {
	only := ""
	if s.scanner != nil {
		only = s.scanner.RouteInstance(id)
	}
	dir, e := s.catalogFor(ctx, cwd, "", nil, only)
	if e != nil {
		return proto.ModelRoute{}, e
	}
	return findInRoutes(dir.rows, id, thinking)
}
func supportsLegacyRoute(method string) bool {
	return method == proto.MethodSessionModels || method == proto.MethodSessionAbort || method == proto.MethodSessionClose
}

// Admission for a creation ID is ordered on the connection. Release the
// dispatcher before opening a writer so it can still receive approvals.
func (s *Server) startNew(p *peer, id uint64, v proto.SessionNewParams) error {
	if !p.routes.Load() {
		if v.RouteID != "" || v.CreationID != "" {
			return logicalUnavailable("negotiation_required")
		}
		if _, _, ok := s.legacyInstance(); !ok {
			return logicalUnavailable("not_legacy_pi")
		}
		s.createLegacyPi(p, id, v)
		return nil
	}
	if v.RouteID == "" || strings.TrimSpace(v.CreationID) == "" || v.Provider != "" || v.ModelID != "" {
		return problem(proto.CodeBadRequest, "expected creationId and routeId without legacy model fields")
	}
	release, err := s.reserveLogicalOpen(p.ctx, "create:"+v.CreationID)
	if err != nil {
		return err
	}
	s.wg.Go(func() {
		defer release()
		s.clientCreate(p, id, v)
	})
	return nil
}

func (s *Server) recordFailedOpen(id string, w *execution.Session, err error) {
	if w == nil && errors.Is(err, driver.ErrCreateNotWritten) && !errors.Is(err, driver.ErrDeliveryUnknown) {
		_ = s.index.EndUnsentCreate(s.ctx, id)
		return
	}
	_ = s.index.MarkCreateUnknown(s.ctx, id)
}

func (s *Server) createRoute(p *peer, v proto.SessionNewParams, r proto.ModelRoute, first string) (result proto.SessionOpened, resultErr error) {
	i, e := s.backends.Writer(r.BackendID)
	if e != nil {
		return proto.SessionOpened{}, e
	}
	if s.blockedRouteWriter(i.ID, driver.NativeKey{}) {
		return proto.SessionOpened{}, logicalUnavailable("cleanup_pending")
	}
	ns := routeScope(i.Driver)
	if ns == "" {
		return proto.SessionOpened{}, logicalUnavailable("unverified_identity")
	}
	path, e := reserveNativePath(i, v.Cwd)
	if e != nil {
		return proto.SessionOpened{}, e
	}
	ctx := p.ctx
	if first != "" {
		ctx = s.ctx
	}
	d, e := s.index.BeginClientCreate(ctx, catalog.Intent{OperationID: v.CreationID, Instance: i.ID, Kind: i.Kind, Namespace: ns, CWD: v.Cwd, ReservedPath: path}, clientCreateRequest(v))
	if e != nil {
		return proto.SessionOpened{}, e
	}
	if !d.Dispatch {
		return proto.SessionOpened{}, logicalUnavailable("query_creation_operation")
	}
	defer func() { resultErr = s.recordCreateResult(v, resultErr) }()
	h := newHandle(s, "", v.Cwd)
	h.routes.first = first
	h.logicalID = d.ID
	h.logicalOnly = true
	h.source = i.ID
	h.availability = "available"
	h.routes.epoch = 1
	row, e := s.index.SelectRoute(s.ctx, d.ID, r.RouteID, v.Thinking, d.SelectionVersion)
	if e != nil {
		_ = s.index.EndUnsentCreate(s.ctx, v.CreationID)
		return proto.SessionOpened{}, e
	}
	h.setSelection(row)
	openCtx, cancel := context.WithTimeout(s.ctx, startTimeout)
	defer cancel()
	h.routes.trustDir = s.bindTrustDirectory(i.Kind, v.Cwd)
	w, e := h.routes.controller.Open(openCtx, s.backends, i.ID, driver.OpenRequest{
		CWD: v.Cwd, Epoch: 1, CreatePath: path,
		AutoTitle: first == "", HasAlias: h.routes.aliased.Load,
	})
	if e != nil {
		s.recordFailedOpen(v.CreationID, w, e)
		if w != nil {
			h.releaseRoute(w)
		}
		return proto.SessionOpened{}, e
	}
	h.routes.writer = w
	// Reserve this logical actor across publication of the newly allocated key.
	release, e := s.reserveLogicalOpen(s.ctx, d.ID)
	if e != nil {
		_ = s.index.MarkCreateUnknown(s.ctx, v.CreationID)
		h.releaseRoute(w)
		return proto.SessionOpened{}, e
	}
	defer release()
	key := w.Source().Key
	e = s.recordNativeLease(openCtx, i, v.CreationID, v.Cwd, path, key)
	if e == nil {
		_, e = s.index.CommitCreate(s.ctx, v.CreationID, i.ID, driver.Metadata{Key: key, CWD: v.Cwd})
	}
	if e != nil {
		_ = s.index.MarkCreateUnknown(s.ctx, v.CreationID)
		h.releaseRoute(w)
		return proto.SessionOpened{}, e
	}
	h.coldMember = catalog.Member{Instance: i.ID, Key: key, Availability: "available"}
	h.state.ID = key.ID
	h.phase = proto.PhaseLive
	if err := s.startHandle(h, false); err != nil {
		h.releaseRoute(w)
		return proto.SessionOpened{}, err
	}
	ch := make(chan proto.SessionInfo, 1)
	if !h.post(func() { h.watchRoute(w); h.publish(); ch <- h.snapshot.Meta.SessionInfo }) {
		return proto.SessionOpened{}, logicalUnavailable("writer_closed")
	}
	select {
	case info := <-ch:
		s.changed()
		return proto.SessionOpened{Session: info}, nil
	case <-s.ctx.Done():
		return proto.SessionOpened{}, s.ctx.Err()
	}
}
func (h *handle) setSelection(v catalog.Logical) {
	h.routes.selected, h.routes.thinking, h.routes.version = v.SelectedRoute, v.Thinking, v.SelectionVersion
	if h.client != nil && h.routes.epoch == 0 {
		h.routes.epoch = 1
	}
}
func (h *handle) routeMember(p *peer) (catalog.Member, error) {
	if c := h.creation; c != nil {
		if p != c.creator || h.phase != proto.PhaseLive {
			return catalog.Member{}, logicalUnavailable("identity_pending")
		}
		_, _, err := c.reader.CreatedMetadata(p.ctx, c.rel, h.state.ID, c.cwd, h.selected)
		return catalog.Member{Instance: c.instance}, err
	}
	if h.usesController() && h.routes.writer == nil && (h.routes.historyGap || !h.presentationWriterAvailable() || h.availability != "available") {
		return catalog.Member{}, logicalUnavailable("history_unavailable")
	}
	ms, e := h.s.index.Members(p.ctx, h.logicalID)
	if e != nil {
		return catalog.Member{}, e
	}
	if h.routes.transition.Load() {
		return catalog.Member{}, logicalUnavailable("binding_changed")
	}
	if len(ms) > 1 && h.segmented() && h.sameColdMember(ms) {
		return h.s.index.CurrentMember(p.ctx, h.logicalID)
	}
	if len(ms) != 1 || ms[0].Availability != "available" {
		return catalog.Member{}, logicalUnavailable("handoff_required")
	}
	if h.usesController() {
		if !h.sameColdMember(ms) {
			return catalog.Member{}, logicalUnavailable("binding_changed")
		}
	} else {
		l, m, e := h.s.fileMember(p.ctx, h.file, false)
		if e != nil {
			return m, e
		}
		if l.ID != h.logicalID || m.Key != ms[0].Key {
			return m, logicalUnavailable("binding_changed")
		}
	}
	return ms[0], nil
}
func (h *handle) routeRequest(p *peer, f sessionCall) {
	if !h.routes.bindingClosing() && (f.Method == proto.MethodSessionSubmit || f.Method == proto.MethodSessionSelectRoute) && h.deferRouteLookup(p, f) {
		return
	}
	h.routeRequestReady(p, f)
}

// Populate a missing candidate off-actor, then repeat normal admission,
// including ownership and CAS. Durable replay never needs a model lookup.
func (h *handle) deferRouteLookup(p *peer, f sessionCall) bool {
	if h.logicalID == "" || h.creation != nil && h.creation.creator != p {
		return false
	}
	var v struct {
		RouteID, OperationID     string
		LocalRoute               bool
		ExpectedSelectionVersion *uint64
	}
	if in := f.submit; in != nil {
		v.RouteID, v.OperationID, v.LocalRoute, v.ExpectedSelectionVersion = in.RouteID, in.OperationID, in.LocalRoute, in.ExpectedSelectionVersion
	} else if decode(f.Params, &v) != nil {
		return false
	}
	if v.ExpectedSelectionVersion == nil || !v.LocalRoute && *v.ExpectedSelectionVersion != h.routes.version || v.RouteID == "" {
		return false
	}
	if h.routes.catalogClient == h.client && h.routes.catalogWriter == h.routes.writer && slices.ContainsFunc(h.routes.catalog, func(r proto.ModelRoute) bool { return r.RouteID == v.RouteID }) {
		return false
	}
	replay := func() bool {
		if f.Method != proto.MethodSessionSubmit {
			return false
		}
		_, e := h.s.index.Operation(p.ctx, v.OperationID)
		return !errors.Is(e, sql.ErrNoRows)
	}
	if !validExecutionCWD(h.state.Cwd) || f.Method == proto.MethodSessionSubmit && !v.LocalRoute && v.RouteID != h.routes.selected || replay() {
		return false
	}
	only := h.s.scanner.RouteInstance(v.RouteID)
	h.fetchModelDirectory(only, func(out proto.ModelsResult, e error) {
		if p.ctx.Err() != nil {
			return
		}
		if replay() {
			h.routeRequestReady(p, f)
			return
		}
		if e == nil && !v.LocalRoute && h.routes.version != *v.ExpectedSelectionVersion {
			e = catalog.ErrSelectionConflict
		}
		if e == nil {
			_, e = findInRoutes(out.Routes, v.RouteID, "")
		}
		if e != nil {
			p.reply(f.ID, nil, routeError(e))
			return
		}
		h.rememberModelDirectory(only, out.Routes)
		h.routeRequestReady(p, f)
	})
	return true
}
func (h *handle) rememberModelDirectory(only string, rows []proto.ModelRoute) {
	if only == "" || h.routes.catalogClient != h.client || h.routes.catalogWriter != h.routes.writer {
		h.routes.catalog = nil
	} else {
		h.routes.catalog = slices.DeleteFunc(h.routes.catalog, func(r proto.ModelRoute) bool { return r.BackendID == only })
	}
	h.routes.catalog = append(h.routes.catalog, rows...)
	h.routes.catalogClient, h.routes.catalogWriter = h.client, h.routes.writer
}
func (h *handle) routeRequestReady(p *peer, f sessionCall) {
	switch {
	case h.routes.compact != nil && h.routes.writer == nil && (f.Method == proto.MethodSessionAbort || f.Method == proto.MethodSessionClose):
		p.reply(f.ID, nil, problem(proto.CodeBusy, "writer opening"))
		return
	case h.routes.first != "" && f.Method != proto.MethodSessionModels:
		p.reply(f.ID, nil, logicalUnavailable("identity_pending"))
		return
	case h.routes.bindingClosing() && (f.Method == proto.MethodSessionSelectRoute || f.Method == proto.MethodSessionResumePending),
		h.routes.transferCleaning && (f.Method == proto.MethodSessionAbort || f.Method == proto.MethodSessionClose):
		p.reply(f.ID, nil, logicalUnavailable("binding_closing"))
		return
	case h.creation != nil && h.creation.creator != p:
		p.reply(f.ID, nil, logicalUnavailable("identity_pending"))
		return
	case h.logicalID == "":
		if supportsLegacyRoute(f.Method) {
			h.request(p, f)
		} else {
			p.reply(f.ID, nil, logicalUnavailable("logical_session_required"))
		}
		return
	}
	var err error
	var result any
	h.touch()
	switch f.Method {
	case proto.MethodSessionModels:
		if !validExecutionCWD(h.state.Cwd) {
			err = logicalUnavailable("unlocated_cwd")
			break
		}
		version := h.routes.version
		h.fetchModelDirectory("", func(v proto.ModelsResult, e error) {
			if e == nil && version != h.routes.version {
				e = routeError(catalog.ErrSelectionConflict)
			}
			if e == nil {
				h.rememberModelDirectory("", v.Routes)
			}
			p.reply(f.ID, v, e)
		})
		return
	case proto.MethodSessionSelectRoute:
		var v proto.SelectRouteParams
		if err = decode(f.Params, &v); err == nil {
			result, err = h.selectRoute(p, v)
		}
	case proto.MethodSessionCompact:
		var v proto.CompactParams
		if err = decode(f.Params, &v); err == nil {
			err = h.compactRoute(p, f.ID, v)
			if err == nil {
				return
			}
		}
	case proto.MethodSessionSubmit:
		if f.submit == nil {
			err = problem(proto.CodeBadRequest, "invalid request parameters")
			break
		}
		id := f.ID
		err = h.submitInput(p, f, func(a any, e error) { p.reply(id, a, routeError(e)) })
		if errors.Is(err, catalog.ErrUnresolved) {
			h.reconcilePiTail()
		}
		if err == nil {
			return
		}
	case proto.MethodSessionCancelPending:
		var v proto.OperationRef
		if err = decode(f.Params, &v); err == nil {
			result, err = h.cancelRoute(v.OperationID)
		}
	case proto.MethodSessionResumePending:
		if h.routes.checkpoint != nil {
			h.verifyCheckpoint(p, f)
			return
		}
		err = h.resumeQueue(p.ctx)
	case proto.MethodSessionAbort:
		if err = h.checkStopTarget(f.ref); err != nil {
			break
		}
		if h.routes.closing != nil {
			err = logicalUnavailable("binding_closing")
			break
		}
		h.routes.unverifiedTurn = ""
		h.routes.paused = true
		if h.routes.sending != nil && h.routes.sending.op.State != "send_attempting" {
			err = logicalUnavailable("dispatch_pending")
			break
		}
		if !h.usesController() {
			h.request(p, f)
			return
		}
		if w := h.routes.writer; w != nil {
			var ready chan struct{}
			if h.routes.sending != nil {
				ready = h.routes.sending.admitted
			}
			check := h.stopGuard(w, f.ref)
			h.ops.Go(func() {
				if ready != nil {
					select {
					case <-ready:
					case <-p.ctx.Done():
						p.reply(f.ID, nil, p.ctx.Err())
						return
					}
				}
				e := w.StopChecked(p.ctx, check)
				if check != nil && (errors.Is(e, execution.ErrStaleOperation) || errors.Is(e, driver.ErrClosed)) {
					e = logicalUnavailable("stale_operation")
				}
				p.reply(f.ID, nil, routeError(e))
			})
			return
		}
	case proto.MethodSessionClose:
		var v proto.SessionCloseParams
		if err = decode(f.Params, &v); err != nil {
			break
		}
		if err = h.stopFrameTarget(f); err != nil {
			break
		}
		if err = h.prepareRouteClose(p.ctx, v.Force); err != nil {
			break
		}
		switch {
		case !h.usesController():
			h.request(p, f)
			return
		case h.routes.writer == nil:
			// No native writer remains. An uncertain operation still fences a normal close.
			if !v.Force && h.routes.unresolved() {
				err = logicalUnavailable("reconciliation_required")
			}
		case v.Force:
			h.releaseClosingRoute(true, func(e error) { p.reply(f.ID, nil, e) })
			return
		default:
			h.confirmRouteClose(p, f.Frame)
			return
		}
	}
	p.reply(f.ID, result, routeError(err))
}

func (h *handle) selectRoute(p *peer, v proto.SelectRouteParams) (any, error) {
	switch {
	case v.ExpectedSelectionVersion == nil:
		return nil, problem(proto.CodeBadRequest, "selection version required")
	case *v.ExpectedSelectionVersion != h.routes.version:
		return nil, catalog.ErrSelectionConflict
	case !validExecutionCWD(h.state.Cwd):
		return nil, logicalUnavailable("unlocated_cwd")
	}
	var err error
	if !h.routes.transition.Load() && !h.usesController() && h.client == nil {
		status, e := rpc.ProbeSession(h.s.cfg.AgentDir, h.file)
		if e != nil || status.Uncertain {
			return nil, logicalUnavailable("unverified_owner")
		}
		h.setOwner(status)
	}
	if h.owner != "" {
		return nil, problem(proto.CodeReadOnly, "another writer owns this session")
	}
	if h.routes.transition.Load() {
		if !h.logicalTransition() || h.routes.acceptedDebt != nil {
			return nil, catalog.ErrUnresolved
		}
		err = h.s.index.CheckDelivery(p.ctx, h.logicalID)
	} else {
		_, err = h.routeMember(p)
	}
	if err == nil {
		_, err = findInRoutes(h.routes.catalog, v.RouteID, v.Thinking)
	}
	if err != nil {
		return nil, err
	}
	row, err := h.s.index.SelectRoute(p.ctx, h.logicalID, v.RouteID, v.Thinking, *v.ExpectedSelectionVersion)
	if err != nil {
		return nil, err
	}
	h.setSelection(row)
	if h.timelineMembers != nil && !h.routes.historyGap && !h.routes.paused {
		ms := slices.Clone(h.timelineMembers)
		h.routes.membership.Store(&ms)
	}
	h.detachLegacyRouteReaders()
	h.s.mu.Lock()
	h.s.legacyBlocked[h.id] = true
	h.s.mu.Unlock()
	h.publish()
	// Selection invalidates list metadata, not the native discovery index.
	h.s.broadcast(proto.EventSessionsChanged, struct{}{})
	return proto.SelectionResult{SelectionVersion: row.SelectionVersion}, nil
}

func (h *handle) resumeQueue(ctx context.Context) error {
	switch {
	case h.routes.hasDebt():
		return catalog.ErrUnresolved
	case h.routes.inFlight():
		return logicalUnavailable("writer_busy")
	}
	if err := h.s.index.CheckTail(ctx, h.logicalID); err != nil {
		if errors.Is(err, catalog.ErrUnresolved) {
			h.reconcilePiTail()
		}
		return err
	}
	if h.routes.unresolved() {
		return logicalUnavailable("reconciliation_required")
	}
	h.routes.paused = false
	h.pumpRoute()
	h.publish()
	return nil
}

func (h *handle) detachLegacyRouteReaders() {
	if !h.legacyRestricted() || len(h.dialogs) > 0 {
		return
	}
	for p := range h.subs {
		if !p.routes.Load() {
			delete(h.subs, p)
			p.send(event(proto.EventSessionClosed, proto.SessionClosed{Session: h.id, Reason: "logical_session_required"}))
		}
	}
}
func validExecutionCWD(cwd string) bool {
	if !filepath.IsAbs(cwd) {
		return false
	}
	_, e := directory(cwd)
	return e == nil
}
