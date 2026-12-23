package daemon

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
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
		OperationID: o.ID, LogicalID: o.LogicalID, State: o.State, RouteID: o.Route, Thinking: o.Thinking, Reason: o.Reason,
	}
	if o.State == "accepted" && o.Reason == "terminal_unknown" {
		v.Seq = 6
	}
	if o.Kind == "submit" {
		v.NativeReceipt = o.Receipt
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

// Admission for a creation ID is ordered on the connection. Release the
// dispatcher before opening a writer so it can still receive approvals.
func (s *Server) startNew(p *peer, id uint64, v proto.SessionNewParams) error {
	if v.RouteID == "" || strings.TrimSpace(v.CreationID) == "" {
		return problem(proto.CodeBadRequest, "expected creationId and routeId")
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

func (s *Server) createRoute(p *peer, v proto.SessionNewParams, r proto.ModelRoute) (result proto.SessionOpened, resultErr error) {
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
	disabled, e := s.disabledTools(i.ID, i.Kind)
	if e != nil {
		return proto.SessionOpened{}, e
	}
	path, e := reserveNativePath(i, v.Cwd)
	if e != nil {
		return proto.SessionOpened{}, e
	}
	primary, _, ok := s.primaryFileInstance()
	isPrimary := ok && i.ID == primary.ID
	store, _ := i.Driver.(driver.DraftStore)
	d, e := s.index.BeginClientCreate(p.ctx, catalog.Intent{OperationID: v.CreationID, Instance: i.ID, Kind: i.Kind, Namespace: ns, CWD: v.Cwd, ProjectCWD: v.ProjectCwd, ReservedPath: path}, clientCreateRequest(v))
	if e != nil {
		return proto.SessionOpened{}, e
	}
	if !d.Dispatch {
		return proto.SessionOpened{}, logicalUnavailable("query_creation_operation")
	}
	h := newHandle(s, "", v.Cwd)
	defer func() { resultErr = h.recordCreateResult(v, resultErr) }()
	h.logicalID, h.projectCWD = d.ID, d.ProjectCWD
	epoch := h.routes.reserveCreation(i.ID)
	row, e := s.index.SelectRoute(s.ctx, d.ID, r.RouteID, v.Thinking, d.SelectionVersion)
	if e != nil {
		_ = s.index.EndUnsentCreate(s.ctx, v.CreationID)
		return proto.SessionOpened{}, e
	}
	h.setSelection(row)
	openCtx, cancel := context.WithTimeout(s.ctx, startTimeout)
	defer cancel()
	h.routes.trustDir = s.bindTrustDirectory(i.ID, v.Cwd)
	var recordLease func(string) error
	if path != "" && store != nil {
		recordLease = func(tag string) error {
			return s.index.RecordCreateLease(openCtx, v.CreationID, path, tag)
		}
	}
	req := driver.OpenRequest{
		CWD: v.Cwd, Epoch: epoch, CreatePath: path, RecordLease: recordLease,
		AutoTitle: true, HasAlias: h.routes.aliased.Load,
		DisabledTools: disabled,
		NewToolUsage:  s.plugins.newToolUsage(i.Kind),
		IssueMCP:      s.mcp.issue,
	}
	if isPrimary {
		req.InitialModel = driver.Model{Provider: r.Provider, ID: r.Model}
		req.InitialThinking = v.Thinking
		req.CheckDiscard = func() error { return s.index.CheckDraftDiscard(openCtx, v.CreationID) }
	}
	w, e := h.routes.controller.Open(openCtx, s.backends, i.ID, req)
	if e != nil {
		s.recordFailedOpen(v.CreationID, w, e)
		if w != nil {
			h.releaseRoute(w)
		}
		return proto.SessionOpened{}, e
	}
	h.routes.attachWriter(w)
	// Reserve this logical actor across publication of the newly allocated key.
	var key driver.NativeKey
	release, e := s.reserveLogicalOpen(s.ctx, d.ID)
	if e == nil {
		defer release()
		key = w.Source().Key
		if recordLease == nil {
			e = s.recordNativeLease(openCtx, i, v.CreationID, v.Cwd, path, key)
		}
	}
	m := driver.Metadata{Key: key, CWD: v.Cwd}
	var initial driver.Span
	if e == nil && recordLease != nil {
		e = s.index.RecordDraft(openCtx, v.CreationID, i.ID, m)
		if e == nil {
			var ready bool
			if req.InitialModel.ID != "" {
				// Never publish a storage tip in place of a missing live cursor.
				if leaf := w.InitialLeaf(); leaf != "" {
					initial.Through = leaf
					_, ready, e = store.InspectDraftLeaf(openCtx, key, v.Cwd, leaf)
					if e != nil {
						// A selected but as yet unwritten leaf must stay private.
						// A disk check can validate ownership, not this selection.
						_, _, e = store.InspectDraft(openCtx, key, v.Cwd)
						ready = false
					}
				} else {
					_, _, e = store.InspectDraft(openCtx, key, v.Cwd)
				}
				if errors.Is(e, io.ErrUnexpectedEOF) {
					e = nil // an incomplete header cannot authorize a write
				}
			} else {
				m, initial, ready, e = liveDraft(openCtx, store, w, v.Cwd)
			}
			if e == nil && !ready {
				h.creation = &sessionCreation{op: v.CreationID, instance: i.ID, cwd: v.Cwd, creator: p,
					store: store, key: key, nextProbe: time.Now().Add(time.Second)}
			}
		}
	}
	if e == nil && h.creation == nil {
		_, e = s.index.CommitCreate(s.ctx, v.CreationID, i.ID, m)
		h.source, h.availability = i.ID, "available"
	}
	h.nativeRef = catalog.NativeRef{Instance: i.ID, Key: key, Availability: "available"}
	if e == nil && initial.Through != "" && h.creation == nil {
		span, err := readRouteSpan(openCtx, i.Driver, key, initial, h.routePreparation(key))
		if err == nil {
			h.installRouteHistory(span)
		} else {
			e = err
		}
	}
	if e != nil {
		_ = s.index.MarkCreateUnknown(s.ctx, v.CreationID)
		h.releaseRoute(w)
		return proto.SessionOpened{}, e
	}
	h.state.ID = key.ID
	h.file = s.primaryFilePath(h.nativeRef)
	h.refreshSelectedFile()
	h.phase = proto.PhaseLive
	ch := make(chan proto.SessionInfo, 1)
	h.onStart = func() {
		h.watchRoute(w)
		h.publish()
		ch <- h.snapshot.Meta.SessionInfo
	}
	if err := s.startHandle(h); err != nil {
		h.releaseRoute(w)
		return proto.SessionOpened{}, err
	}
	select {
	case info := <-ch:
		s.changed()
		return proto.SessionOpened{Session: info}, nil
	case <-h.done:
		return proto.SessionOpened{}, logicalUnavailable("writer_closed")
	case <-s.ctx.Done():
		return proto.SessionOpened{}, s.ctx.Err()
	}
}
func (h *handle) setSelection(v catalog.Logical) {
	if h.routes.version != v.SelectionVersion {
		h.routes.presentation.applied = false
		h.routes.presentation.refresh()
	}
	h.routes.selected, h.routes.thinking, h.routes.version = v.SelectedRoute, v.Thinking, v.SelectionVersion
}
func (h *handle) routeMember(p *peer) (catalog.NativeRef, error) {
	if c := h.creation; c != nil {
		if p != c.creator || h.phase != proto.PhaseLive {
			return catalog.NativeRef{}, logicalUnavailable("identity_pending")
		}
		m, err := h.draftMetadata(p.ctx)
		return catalog.NativeRef{Instance: c.instance, Key: m.Key}, err
	}
	if h.routes.writer == nil && (!h.presentationWriterAvailable() || h.availability != "available") {
		return catalog.NativeRef{}, logicalUnavailable("history_unavailable")
	}
	m, e := h.s.index.NativeRef(p.ctx, h.logicalID)
	if e != nil {
		return catalog.NativeRef{}, e
	}
	if !m.Present() {
		return catalog.NativeRef{}, logicalUnavailable("history_unavailable")
	}
	if h.routes.mutating() {
		return catalog.NativeRef{}, logicalUnavailable("binding_changed")
	}
	if m.Availability == "cwd_changed" {
		return catalog.NativeRef{}, logicalUnavailable("cwd_changed")
	}
	if m.Availability != "available" {
		return catalog.NativeRef{}, logicalUnavailable("history_unavailable")
	}
	if h.file != "" {
		if _, _, err := h.s.verifyFileMember(p.ctx, h.file, h.logicalID, m.Key); err != nil {
			return catalog.NativeRef{}, err
		}
	}
	if h.nativeRef != m {
		return catalog.NativeRef{}, logicalUnavailable("binding_changed")
	}
	return m, nil
}
func (h *handle) routeRequest(p *peer, f sessionCall) {
	if !h.routes.writeFenced() && (f.Method == proto.MethodSessionSubmit || f.Method == proto.MethodSessionSelectRoute) && h.deferRouteLookup(p, f) {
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
	if h.routes.catalogWriter == h.routes.writer && slices.ContainsFunc(h.routes.catalog, func(r proto.ModelRoute) bool { return r.RouteID == v.RouteID }) {
		return false
	}
	// The ledger is read off the actor: !ok while that is under way, and
	// again then repeats the step that asked (see offActor).
	replay := func(again func()) (known, ok bool) {
		if f.Method != proto.MethodSessionSubmit {
			return false, true
		}
		return offActor(h, p, f, again, func(ctx context.Context) bool {
			_, e := h.s.index.Operation(ctx, v.OperationID)
			return !errors.Is(e, sql.ErrNoRows)
		})
	}
	if !validExecutionCWD(h.state.Cwd) || f.Method == proto.MethodSessionSubmit && !v.LocalRoute && v.RouteID != h.routes.selected {
		return false
	}
	if known, ok := replay(func() { h.routeRequest(p, f) }); !ok || known {
		return !ok
	}
	only := ""
	if h.s.scanner != nil {
		only = h.s.scanner.RouteInstance(v.RouteID)
	}
	owner := h.ownerInstance()
	if owner != "" {
		if only != "" && only != owner {
			// Foreign instance routes are rejected directly by admission without probing.
			return false
		}
		only = owner
	}
	h.fetchModelDirectory(only, func() { p.reply(f.ID, nil, f.gone) }, func(out proto.ModelsResult, e error) {
		w, epoch := h.routes.writer, h.routes.epoch
		var looked func()
		looked = func() {
			if p.ctx.Err() != nil {
				return
			}
			known, ok := replay(looked)
			if !ok {
				return
			}
			if known {
				h.routeRequestReady(p, f)
				return
			}
			if !h.routes.matchesWriter(w, epoch) {
				// The directory is that of a binding replaced during the read.
				e = logicalUnavailable("binding_changed")
			}
			if e == nil && !v.LocalRoute && h.routes.version != *v.ExpectedSelectionVersion {
				e = catalog.ErrSelectionConflict
			}
			var found proto.ModelRoute
			if e == nil {
				found, e = findInRoutes(out.Routes, v.RouteID, "")
			}
			if e == nil && owner != "" && found.BackendID != owner {
				e = logicalUnavailable(proto.HandoffRequired)
			}
			if e != nil {
				p.reply(f.ID, nil, routeError(e))
				return
			}
			if owner != "" {
				owned := make([]proto.ModelRoute, 0, len(out.Routes))
				for _, r := range out.Routes {
					if r.BackendID == owner {
						owned = append(owned, r)
					}
				}
				h.rememberModelDirectory(owner, owned)
			} else {
				h.rememberModelDirectory(only, out.Routes)
			}
			h.routeRequestReady(p, f)
		}
		looked()
	})
	return true
}
func (h *handle) rememberModelDirectory(only string, rows []proto.ModelRoute) {
	if only == "" || h.routes.catalogWriter != h.routes.writer {
		h.routes.catalog = nil
	} else {
		h.routes.catalog = slices.DeleteFunc(h.routes.catalog, func(r proto.ModelRoute) bool { return r.BackendID == only })
	}
	h.routes.catalog = append(h.routes.catalog, rows...)
	h.routes.catalogWriter = h.routes.writer
	// The selected route may have just appeared, disappeared or changed
	// its available inputs. Do not wait for an unrelated native event.
	h.publish()
}
func (h *handle) routeRequestReady(p *peer, f sessionCall) {
	switch {
	case h.routes.control.opensWriter() && h.routes.writer == nil && (f.Method == proto.MethodSessionAbort || f.Method == proto.MethodSessionClose):
		p.reply(f.ID, nil, problem(proto.CodeBusy, "writer opening"))
		return
	case h.routes.writeFenced() && (f.Method == proto.MethodSessionSelectRoute || f.Method == proto.MethodSessionResumePending):
		p.reply(f.ID, nil, logicalUnavailable("binding_closing"))
		return
	case h.creation != nil && h.creation.creator != p:
		p.reply(f.ID, nil, logicalUnavailable("identity_pending"))
		return
	case h.logicalID == "":
		p.reply(f.ID, nil, logicalUnavailable("logical_session_required"))
		return
	}
	var err error
	var result any
	h.touch()
	tail := func() error { return h.checkTail(p, f, func() { h.routeRequestReady(p, f) }) }
	switch f.Method {
	case proto.MethodSessionModels:
		if !validExecutionCWD(h.state.Cwd) {
			err = logicalUnavailable("unlocated_cwd")
			break
		}
		owner := h.ownerInstance()
		if owner == "" {
			err = logicalUnavailable("history_unavailable")
			break
		}
		version := h.routes.version
		h.fetchModelDirectory(owner, func() { p.reply(f.ID, nil, f.gone) }, func(v proto.ModelsResult, e error) {
			if e == nil && version != h.routes.version {
				e = routeError(catalog.ErrSelectionConflict)
			}
			if e == nil {
				h.rememberModelDirectory(owner, v.Routes)
			}
			p.reply(f.ID, v, e)
		})
		return
	case proto.MethodSessionSelectRoute:
		var v proto.SelectRouteParams
		if err = decode(f.Params, &v); err == nil {
			result, err = h.selectRoute(p, v)
		}
	case proto.MethodSessionDequeue:
		err = h.routeDequeue(p, f.ID)
		if err == nil {
			return
		}
	case proto.MethodSessionCommands:
		err = h.routeCommands(p, f.ID)
		if err == nil {
			return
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
			h.reconcileIdleTail()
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
		err = h.resumeQueue(tail)
	case proto.MethodSessionAbort:
		if err = h.checkStopTarget(f.ref); err != nil {
			break
		}
		if h.routes.closing() {
			err = logicalUnavailable("binding_closing")
			break
		}
		if h.routes.stopping || h.routes.control.phase == controlWithdrawal {
			err = driver.ErrBusy
			break
		}
		pending := h.routes.sending != nil && h.routes.sending.op.State != "send_attempting"
		if !pending && h.routes.writer != nil {
			h.abortRouteWriter(p, f)
			return
		}
		h.routes.paused = true
		h.publish()
		if pending {
			err = logicalUnavailable("dispatch_pending")
			break
		}
	case proto.MethodSessionClose:
		var v proto.SessionCloseParams
		if err = decode(f.Params, &v); err != nil {
			break
		}
		if err = h.checkCloseTarget(f.ref); err != nil {
			break
		}
		if err = h.prepareRouteClose(v.Force, tail); err != nil {
			break
		}
		switch {
		case h.routes.writer == nil:
			// No native writer remains. An uncertain operation still fences a normal close.
			if !v.Force && h.routes.unresolved() {
				err = logicalUnavailable("reconciliation_required")
			}
		case v.Force:
			h.releaseRouteWriter(releaseForce, func(e error) { p.reply(f.ID, nil, e) })
			return
		default:
			h.confirmRouteClose(p, f.Frame)
			return
		}
	}
	if err == errReadPending {
		return
	}
	p.reply(f.ID, result, routeError(err))
}

var errReadPending = errors.New("index read pending")

// checkTail is the ledger's tail check for the request f. It reports
// errReadPending while the read is under way: the request then repeats
// through again with the result (see offActor).
func (h *handle) checkTail(p *peer, f sessionCall, again func()) error {
	id := h.logicalID
	err, ok := offActor(h, p, f, again, func(ctx context.Context) error { return h.s.ledger.CheckTail(ctx, id) })
	if !ok {
		return errReadPending
	}
	return err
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
	if h.routes.mutating() {
		return nil, catalog.ErrUnresolved
	}
	m, err := h.routeMember(p)
	if err == nil {
		if h.s.scanner != nil {
			if inst := h.s.scanner.RouteInstance(v.RouteID); inst != "" && inst != m.Instance {
				return nil, logicalUnavailable(proto.HandoffRequired)
			}
		}
		var r proto.ModelRoute
		r, err = findInRoutes(h.routes.catalog, v.RouteID, v.Thinking)
		if err == nil && r.BackendID != m.Instance {
			return nil, logicalUnavailable(proto.HandoffRequired)
		}
	}
	if err != nil {
		return nil, err
	}
	row, err := h.s.index.SelectRoute(p.ctx, h.logicalID, v.RouteID, v.Thinking, *v.ExpectedSelectionVersion)
	if err != nil {
		return nil, err
	}
	h.setSelection(row)
	h.publish()
	// Selection invalidates list metadata, not the native discovery index.
	h.s.broadcast(proto.EventSessionsChanged, struct{}{})
	return proto.SelectionResult{SelectionVersion: row.SelectionVersion}, nil
}

func (h *handle) resumeQueue(tail func() error) error {
	switch {
	case h.routes.hasDebt():
		return catalog.ErrUnresolved
	case h.routes.inFlight():
		return logicalUnavailable("writer_busy")
	}
	if err := tail(); err != nil {
		if errors.Is(err, catalog.ErrUnresolved) {
			h.reconcileIdleTail()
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

func validExecutionCWD(cwd string) bool {
	if !filepath.IsAbs(cwd) {
		return false
	}
	_, e := directory(cwd)
	return e == nil
}
