package daemon

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"io"
	"path/filepath"
	"slices"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/proto"
)

func routeError(err error) error {
	switch {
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
	"registered": 1, "creating": 1, "send_attempting": 3,
	"unknown": 4, "create_unknown": 4, "accepted": 5, "acknowledged": 7,
}

func statusOf(o catalog.Operation) proto.OperationStatus {
	v := proto.OperationStatus{
		Seq:         cmp.Or(operationSequence[o.State], 8),
		OperationID: o.ID, LogicalID: o.LogicalID, State: o.State, RouteID: o.Route, Thinking: o.Thinking, Reason: o.Reason,
	}
	if o.State == "accepted" && o.Reason == "terminal_unknown" {
		v.Seq = 6
	}
	if o.Kind == "submit" {
		v.NativeReceipt = o.Receipt
		v.NotDelivered = o.NotDelivered
	}
	return v
}

func (s *Server) findRoute(ctx context.Context, cwd, id, thinking string) (proto.ModelRoute, error) {
	only := ""
	if s.scanner != nil {
		only = s.scanner.RouteInstance(id)
	}
	var match func([]proto.ModelRoute) bool
	if only == "" {
		// Route IDs include the instance, so no peer can refine a match.
		match = func(rows []proto.ModelRoute) bool {
			_, err := findInRoutes(rows, id, thinking)
			return err == nil
		}
	}
	dir, e := s.catalogFor(ctx, catalogQuery{cwd: cwd, only: only, match: match})
	if e != nil {
		return proto.ModelRoute{}, e
	}
	return findInRoutes(dir.rows, id, thinking)
}

// Release the dispatcher before opening a writer so it can still receive approvals.
func (s *Server) startNew(p *peer, id uint64, v proto.SessionNewParams) error {
	if v.RouteID == "" {
		return problem(proto.CodeBadRequest, "expected routeId")
	}
	s.wg.Go(func() {
		s.clientCreate(p, id, v)
	})
	return nil
}

func (s *Server) recordFailedOpen(id string, w *execution.Session, err error) {
	// Reaping a partial binding leaves no runtime to retry, but cannot
	// certify the absence of a native creation.
	if w == nil && errors.Is(err, driver.ErrCreateNotWritten) &&
		!errors.Is(err, driver.ErrDeliveryUnknown) && !errors.Is(err, driver.ErrUnconfirmedExit) {
		_ = s.index.EndUnsentCreate(s.ctx, id)
		return
	}
	_ = s.index.MarkCreateUnknown(s.ctx, id)
}

type createRouteSpec struct {
	instance  driver.Instance
	namespace string
	disabled  []string
}

// prepareCreateRoute runs deterministic pre-creation checks that allocate no
// persistent state. Check before creating a worktree and again before reserving
// a native path for the final checkout.
func (s *Server) prepareCreateRoute(backendID string) (createRouteSpec, error) {
	i, e := s.backends.Writer(backendID)
	if e != nil {
		return createRouteSpec{}, e
	}
	if s.blockedRouteWriter(i.ID, driver.NativeKey{}) {
		return createRouteSpec{}, logicalUnavailable("cleanup_pending")
	}
	ns := i.Driver.Namespace()
	if ns == "" {
		return createRouteSpec{}, logicalUnavailable("unverified_identity")
	}
	disabled, e := s.disabledTools(i.ID, i.Kind)
	if e != nil {
		return createRouteSpec{}, e
	}
	return createRouteSpec{instance: i, namespace: ns, disabled: disabled}, nil
}

func (s *Server) createRoute(p *peer, v proto.SessionNewParams, r proto.ModelRoute, title string) (result proto.SessionOpened, resultErr error) {
	prep, e := s.prepareCreateRoute(r.BackendID)
	if e != nil {
		return proto.SessionOpened{}, e
	}
	i, ns, disabled := prep.instance, prep.namespace, prep.disabled
	path, e := reserveNativePath(i, v.Cwd)
	if e != nil {
		return proto.SessionOpened{}, e
	}
	store, _ := i.Driver.(driver.DraftStore)
	opID := rand.Text()
	d, e := s.index.BeginCreate(p.ctx, catalog.Intent{OperationID: opID, Instance: i.ID, Kind: i.Kind, Namespace: ns, CWD: v.Cwd, ProjectCWD: v.ProjectCwd, ReservedPath: path, DelegatedBy: p.delegateParent, Name: title})
	if e != nil {
		return proto.SessionOpened{}, e
	}
	if !d.Dispatch {
		return proto.SessionOpened{}, logicalUnavailable("creation_unconfirmed")
	}
	h := newHandle(s, "", v.Cwd)
	defer func() {
		if resultErr != nil {
			resultErr = errors.Join(logicalUnavailable("creation_unconfirmed"), resultErr)
		}
	}()
	h.logicalID, h.projectCWD, h.delegatedBy = d.ID, d.ProjectCWD, d.DelegatedBy
	epoch := h.routes.reserveCreation(i.ID)
	openCtx, cancel := context.WithTimeout(s.ctx, startTimeout)
	defer cancel()
	h.routes.trustDir = s.bindTrustDirectory(i.ID, v.Cwd)
	var recordLease func(string) error
	var checkDiscard func() error
	if path != "" && store != nil {
		recordLease = func(tag string) error {
			return s.index.RecordCreateLease(openCtx, opID, path, tag)
		}
		checkDiscard = func() error {
			return s.index.CheckDraftDiscard(openCtx, opID)
		}
	}
	req := driver.OpenRequest{
		CWD: v.Cwd, Epoch: epoch, CreatePath: path, RecordLease: recordLease,
		CheckDiscard:    checkDiscard,
		InitialModel:    driver.Model{Provider: r.Provider, ID: r.Model},
		InitialThinking: v.Thinking,
		DisabledTools:   disabled,
		NewToolUsage:    s.plugins.newToolUsage(i.Kind),
	}
	h.bindWriterTools(&req)
	w, e := h.openBinding(openCtx, i.ID, req)
	if e != nil {
		// An unpublished actor won't have a shutdown pass. Settle the
		// cleanup we inherited before judging a proven pre-create failure.
		if w != nil && h.releaseRoute(w) == nil {
			w = nil
		}
		s.recordFailedOpen(opID, w, e)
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
			e = s.recordNativeLease(openCtx, i, opID, v.Cwd, path, key)
		}
	}
	m := driver.Metadata{Key: key, CWD: v.Cwd}
	var initial driver.Span
	if e == nil && recordLease != nil {
		e = s.index.RecordDraft(openCtx, opID, i.ID, m)
		if e == nil {
			var ready bool
			if w.CanInitialLeaf() {
				// Never publish a storage tip in place of a missing live cursor.
				if leaf := w.InitialLeaf(); leaf != "" {
					initial.Through = leaf
					_, ready, e = store.InspectDraftLeaf(openCtx, key, v.Cwd, leaf)
					if e != nil {
						// A disk check can validate ownership, not a missing live leaf.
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
				h.creation = &sessionCreation{op: opID, instance: i.ID, cwd: v.Cwd, creator: p,
					store: store, key: key, nextProbe: time.Now().Add(time.Second)}
			}
		}
	}
	if e == nil && h.creation == nil {
		_, e = s.index.CommitCreate(s.ctx, opID, i.ID, m)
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
		_ = s.index.MarkCreateUnknown(s.ctx, opID)
		h.releaseRoute(w)
		return proto.SessionOpened{}, e
	}
	h.state.ID = key.ID
	h.state.IndexName = title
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

// Local calls verify the direct relationship before routing in either
// direction. Ordinary drafts remain private to the creating peer.
func (h *handle) canRouteDraft(p *peer) bool {
	return h.creation == nil || h.creation.creator == p ||
		p.delegateParent != "" && (h.delegatedBy == p.delegateParent || h.logicalID == p.delegateParent)
}

func (h *handle) routeMember(p *peer) (catalog.NativeRef, error) {
	if c := h.creation; c != nil {
		if !h.canRouteDraft(p) || h.phase != proto.PhaseLive {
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
	if !h.routes.writeFenced() && f.Method == proto.MethodSessionSubmit && h.deferRouteLookup(p, f) {
		return
	}
	h.routeRequestReady(p, f)
}

// Populate a missing candidate off-actor, then repeat normal admission,
// including ownership checks. Durable replay never needs a model lookup.
func (h *handle) deferRouteLookup(p *peer, f sessionCall) bool {
	if h.logicalID == "" || !h.canRouteDraft(p) {
		return false
	}
	// Busy admission must run now, not after discovery (when Stop or a
	// different run may have overtaken it). submitInput still checks replay
	// first and can use the current run's verified model without a scan.
	r := &h.routes
	report := f.wakeAfter != 0
	if h.inputBusy() || r.inFlight() || r.hasDebt() || r.mutating() || report && r.wakeLookup {
		return false
	}
	v := f.submit
	if v == nil || v.RouteID == "" || v.OperationID == "" {
		return false
	}
	if r.catalogWriter == r.writer && slices.ContainsFunc(r.catalog, func(row proto.ModelRoute) bool { return row.RouteID == v.RouteID }) {
		return false
	}
	// The ledger is read off the actor: !ok while that is under way, and
	// again then repeats the step that asked (see offActor).
	replay := func(again func()) (known, ok bool) {
		return offActor(h, p, f, again, func(ctx context.Context) bool {
			_, e := h.s.index.Operation(ctx, v.OperationID)
			return !errors.Is(e, sql.ErrNoRows)
		})
	}
	if known, ok := replay(func() { h.routeRequest(p, f) }); !ok || known {
		return !ok
	}
	if !validExecutionCWD(h.state.Cwd) {
		return false
	}
	owner := h.ownerInstance()
	if owner == "" {
		return false
	}
	if h.s.scanner != nil {
		if target := h.s.scanner.RouteInstance(v.RouteID); target != "" && target != owner {
			return false // reject foreign routes without probing them
		}
	}
	// Reserve only report admission. Other reports must not probe the same
	// parent concurrently or use results from a writer this report replaces.
	if report {
		r.wakeLookup = true
	}
	h.fetchModelDirectory(h.s.ctx, owner, func() { p.reply(f.ID, nil, f.gone) }, func(out proto.ModelsResult, e error) {
		w, epoch := r.writer, r.epoch
		var looked func()
		looked = func() {
			known, ok := replay(looked)
			if !ok {
				return
			}
			if report {
				r.wakeLookup = false
				defer h.signalWakeReady() // cancellation and lookup errors don't publish
			}
			if p.ctx.Err() != nil {
				return
			}
			if known || report && h.wakeBlocked() {
				h.routeRequestReady(p, f)
				return
			}
			if !r.matchesWriter(w, epoch) {
				// The directory is that of a binding replaced during the read.
				e = logicalUnavailable("binding_changed")
			}
			var found proto.ModelRoute
			if e == nil {
				found, e = findInRoutes(out.Routes, v.RouteID, "")
			}
			if e == nil && found.BackendID != owner {
				e = logicalUnavailable(proto.HandoffRequired)
			}
			if e != nil {
				p.reply(f.ID, nil, admissionError(f.Method, routeError(e)))
				return
			}
			h.rememberModelDirectory(out.Routes)
			h.routeRequestReady(p, f)
		}
		looked()
	})
	return true
}

// Every session directory is scoped to this handle's sole owner.
func (h *handle) rememberModelDirectory(rows []proto.ModelRoute) {
	h.routes.catalog, h.routes.catalogWriter = rows, h.routes.writer
}

func (h *handle) routeRequestReady(p *peer, f sessionCall) {
	switch {
	case h.wakeStopped(f.wakeAfter):
		p.reply(f.ID, nil, errStaleOperation)
		return
	case f.wakeAfter != 0 && h.wakeBlocked():
		// Only automatic results may wait for another report's turn to
		// settle. The parent could be waiting for this tool to return.
		r := &h.routes
		if p.explicitReport {
			receivingReport := r.wakeLookup || r.sending != nil && r.sending.wakeAfter != 0
			active := r.runningInput()
			if r.stopping {
				active = r.stopOperation
			}
			// A steer can owe an ACK write without owning the primary turn.
			if receivingReport || r.acceptedDebt != nil || active != "" && active == r.wakeOperation {
				p.reply(f.ID, nil, logicalUnavailable("writer_busy"))
				return
			}
		}
		// No registration or send has happened. Let the caller wait outside
		// the actor, then repeat ordinary admission with the same ID.
		if r.wakeReady == nil {
			r.wakeReady = make(chan struct{})
		}
		p.reply(f.ID, r.wakeReady, nil)
		return
	case h.routes.control.phase == controlOpening && h.routes.writer == nil && (f.Method == proto.MethodSessionAbort || f.Method == proto.MethodSessionClose):
		p.reply(f.ID, nil, problem(proto.CodeBusy, "writer opening"))
		return
	case !h.canRouteDraft(p):
		p.reply(f.ID, nil, admissionError(f.Method, logicalUnavailable("identity_pending")))
		return
	case h.logicalID == "":
		p.reply(f.ID, nil, admissionError(f.Method, logicalUnavailable("logical_session_required")))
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
		h.fetchModelDirectory(p.ctx, owner, func() { p.reply(f.ID, nil, f.gone) }, func(v proto.ModelsResult, e error) {
			if e == nil {
				h.rememberModelDirectory(v.Routes)
			}
			p.reply(f.ID, v, e)
		})
		return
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
		err = h.submitInput(p, f, func(a any, e error) {
			// After registration an error may be a lost receipt for a native
			// write. Never label it as a pre-dispatch refusal.
			if e != nil {
				e = &proto.Error{Code: proto.CodeUnknown, Reason: "reconciliation_required", Message: "submit receipt unavailable"}
			}
			p.reply(id, a, e)
		})
		if errors.Is(err, catalog.ErrUnresolved) {
			h.reconcileIdleTail()
		}
		if err == nil {
			return
		}
	case proto.MethodSessionAbort:
		if err = h.checkStopTarget(f.ref); err != nil {
			break
		}
		if h.routes.closing() || h.routes.cleanupOnly {
			err = logicalUnavailable("binding_closing")
			break
		}
		if h.routes.stopping {
			err = driver.ErrBusy
			break
		}
		if h.routes.abortPending() {
			err = logicalUnavailable("dispatch_pending")
			break
		}
		if h.routes.writer != nil {
			h.abortRouteWriter(p, f)
			return
		}
		h.stopDelegateWakes()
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
		if v.Force {
			h.stopDelegateWakes()
		}
		switch {
		case h.routes.writer == nil:
			// No native writer remains. An uncertain operation still fences a normal close.
			if !v.Force && h.routes.unresolved() {
				err = logicalUnavailable("reconciliation_required")
			}
		case v.Force:
			h.releaseRouteWriterLost(releaseForce,
				func(e error) { p.reply(f.ID, nil, e) },
				func() { p.reply(f.ID, nil, logicalUnavailable("session_closed")) })
			return
		default:
			h.confirmRouteClose(p, f.Frame)
			return
		}
	}
	if err == errReadPending {
		return
	}
	p.reply(f.ID, result, admissionError(f.Method, routeError(err)))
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

func validExecutionCWD(cwd string) bool {
	if !filepath.IsAbs(cwd) {
		return false
	}
	_, e := directory(cwd)
	return e == nil
}
