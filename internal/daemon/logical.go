package daemon

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
)

func (s *Server) discoveryChanged() {
	s.reconcileLive()
	s.notifyIndexedSessions()
}

func (s *Server) notifyIndexedSessions() {
	s.broadcast(proto.EventSessionsChanged, struct{}{})
}
func (s *Server) scanState() []proto.ScanStatus {
	var out []proto.ScanStatus
	for _, a := range s.scanner.Status() {
		out = append(out, proto.ScanStatus(a))
	}
	return out
}

// The caller has already resolved the method. Session mutations and open
// share the catalog's missing-row mapping; native handlers own deferred replies.
func (s *Server) changeSession(p *peer, f proto.Frame) {
	var err error
	switch f.Method {
	case proto.MethodSessionOpen:
		var v proto.SessionOpenParams
		if err = decode(f.Params, &v); err != nil {
			break
		}
		if (v.File == "") == (v.LogicalID == "") {
			err = problem(proto.CodeBadRequest, "provide exactly one of file or logicalId")
			break
		}
		var row catalog.Logical
		if v.LogicalID != "" {
			row, err = s.index.Get(p.ctx, v.LogicalID)
		} else {
			row, _, err = s.fileMember(p.ctx, v.File, true)
		}
		if err == nil {
			err = s.openLogical(p, f.ID, row)
			if err == nil {
				return
			}
		}
	case proto.MethodSessionsHide, proto.MethodSessionsRestore, proto.MethodSessionsRename, proto.MethodSessionsDelete:
		var v sessionMutation
		if err = decode(f.Params, &v); err != nil {
			break
		}
		archived := f.Method == proto.MethodSessionsDelete && v.ArchivedID != ""
		if archived {
			if v.LogicalID != "" || v.File != "" || v.Force {
				err = problem(proto.CodeBadRequest, "archivedId cannot be combined with logicalId, file or force")
				break
			}
			v.LogicalID = v.ArchivedID
		}
		if f.Method == proto.MethodSessionsDelete && v.DeleteAll != "" && (v.LogicalID == "" || v.File != "") {
			err = problem(proto.CodeBadRequest, "deleteAll requires logicalId only")
			break
		}
		v.rename = f.Method == proto.MethodSessionsRename
		editFile := v.rename || f.Method == proto.MethodSessionsDelete
		if editFile && v.LogicalID == "" {
			s.mutate(p, f.ID, v)
			return
		}
		if v.LogicalID == "" || v.File != "" {
			err = problem(proto.CodeBadRequest, "provide logicalId only")
			break
		}
		ms, e := s.index.Members(p.ctx, v.LogicalID)
		if e != nil {
			err = e
			break
		}
		if len(ms) == 0 {
			if _, err = s.index.Get(p.ctx, v.LogicalID); err == nil {
				err = logicalUnavailable("identity_pending")
			}
			break
		}
		if editFile {
			if v.rename && strings.TrimSpace(v.Name) == "" {
				err = problem(proto.CodeBadRequest, "empty session name")
				break
			}
			var row catalog.Logical
			if row, err = s.index.Get(p.ctx, v.LogicalID); err != nil {
				break
			}
			if archived && !row.Hidden {
				err = logicalUnavailable("delete_changed")
				break
			}
			if f.Method == proto.MethodSessionsDelete && v.DeleteAll != "" {
				err = s.deleteAll(p.ctx, row, ms, v.DeleteAll)
				break
			}
			if len(ms) == 1 && ms[0].Key.Kind == "pi" {
				if file := s.primaryPiPath(ms[0]); file != "" && !row.Hidden {
					v.File, v.LogicalID = file, row.ID
					s.mutate(p, f.ID, v)
					return
				}
				err = s.mutateLogicalPi(p.ctx, row, ms[0], v.rename, v.Name, nil)
				break
			}
			if f.Method == proto.MethodSessionsDelete {
				err = logicalUnavailable("hide_only")
				break
			}
			err = s.index.Rename(p.ctx, v.LogicalID, v.Name)
		} else {
			release, e := s.reserveLogicalOpen(p.ctx, v.LogicalID)
			if e != nil {
				err = e
				break
			}
			defer release()
			err = s.index.Hide(p.ctx, v.LogicalID, f.Method == proto.MethodSessionsHide)
		}
		if err == nil {
			s.publishLogicalEdit(v.LogicalID, f.Method)
			s.changed()
		}
	}
	if errors.Is(err, sql.ErrNoRows) {
		err = problem(proto.CodeNotFound, "unknown logical session")
	}
	p.reply(f.ID, nil, err)
}

// Keep manual aliases, pins and LastUsed in the project service. Derived
// directories are display rows; a scan must not edit projects.json.
func (s *Server) logicalDirs(ctx context.Context) ([]string, error) {
	projects, err := s.listProjects()
	if err != nil {
		return nil, err
	}
	dirs, err := s.index.Dirs(ctx)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	out := []string{}
	add := func(d string) {
		if !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	for _, p := range projects {
		add(p.Cwd)
	}
	for _, d := range dirs {
		add(d)
	}
	return out, nil
}

// Prefer the durable identity. The file is only a fallback for a draft
// that has not published its logical alias yet. Caller holds s.mu.
func (s *Server) logicalHandleLocked(id, file string) *handle {
	if h := s.byLogical[id]; h != nil || file == "" {
		return h
	}
	return s.files[file]
}

// Once committed, publication belongs to the daemon. Keep the open
// reservation until the actor has applied the visibility change, even
// when the requesting peer disconnected before receiving its reply.
func (s *Server) publishLogicalEdit(id, method string) {
	var name string
	if method == proto.MethodSessionsRename {
		row, err := s.index.Get(s.ctx, id)
		if err != nil {
			return
		}
		name = row.Name
	}
	s.mu.Lock()
	h := s.byLogical[id]
	s.mu.Unlock()
	if h != nil {
		askActor(s.ctx, h, func() struct{} {
			switch method {
			case proto.MethodSessionsRename:
				if h.usesController() && name != "" {
					h.routes.aliased.Store(true)
					h.state.Name = name
				}
			case proto.MethodSessionsHide, proto.MethodSessionsRestore:
				h.setHidden(method == proto.MethodSessionsHide)
			}
			h.publish()
			return struct{}{}
		})
	}
}

func (h *handle) setHidden(hidden bool) {
	// A settings check made while hidden cannot certify the restored
	// session. Drop even an in-flight read of that state.
	if h.hidden && !hidden && h.ownerCapabilities().RequireAppliedSelection {
		h.invalidateDelivery()
	}
	h.hidden = hidden
}

// Resolve page membership in a snapshot; only then consult live/native display metadata.
func (s *Server) logicalList(ctx context.Context, v proto.SessionsListParams) (proto.SessionsListResult, error) {
	var r proto.SessionsListResult
	filtered := v.Query != "" || v.Source != ""
	if v.LogicalIDs != nil && (len(v.LogicalIDs) > 200 || v.Cwd != "" || v.Hidden || v.Refresh || v.Cursor != "" || v.Limit != 0 || filtered) {
		return r, problem(proto.CodeBadRequest, "logicalIds requires a standalone list of at most 200 IDs")
	}
	v.Indexed = v.Indexed || filtered
	v.Query = strings.ToLower(strings.TrimSpace(v.Query))
	if v.Refresh {
		s.scanner.Refresh()
	}
	// Capture scan progress before reading individual member states. A
	// scan completing during title lookups may already have replaced them.
	r.Discovery = s.scanState()
	var err error
	switch {
	case v.LogicalIDs != nil:
		var rows []catalog.Logical
		rows, err = s.index.ListByIDs(ctx, v.LogicalIDs)
		if err == nil {
			r.Total = len(rows)
			err = s.listSummaries(ctx, rows, v, &r, nil)
		}
	case v.Query != "" || v.Source != "":
		err = s.searchList(ctx, v, &r)
	default:
		size := 200
		if v.Indexed {
			size = 20
		}
		var page catalog.ListPage
		page, err = s.index.ListPage(ctx, v.Cwd, v.Hidden, limit(v.Limit, size), v.Cursor)
		if err == nil {
			r.Next, r.Total = page.Next, page.Total
			err = s.listSummaries(ctx, page.Rows, v, &r, nil)
		}
	}
	if errors.Is(err, catalog.ErrListChanged) {
		return proto.SessionsListResult{}, logicalUnavailable("list_changed")
	}
	if errors.Is(err, catalog.ErrListCursor) {
		return proto.SessionsListResult{}, problem(proto.CodeBadRequest, "invalid list cursor")
	}
	return r, err
}

// Search batches catalog reads but retains only the requested window. Even
// without a list_clock change, a new display title can alter the set of
// matches, so authenticate the ordered matching IDs in the continuation.
func (s *Server) searchList(ctx context.Context, v proto.SessionsListParams, r *proto.SessionsListResult) error {
	w, err := catalog.ParseListWindow(limit(v.Limit, 20), v.Cursor)
	if err != nil {
		return err
	}
	r.Sessions = make([]proto.SessionSummary, 0, w.Limit)
	matches := sha256.New()
	cursor := ""
	for {
		page, err := s.index.ListPage(ctx, v.Cwd, v.Hidden, 1000, cursor)
		if err != nil {
			return err
		}
		// Source-only filtering needs IDs to count and authenticate the
		// matches, but must not enqueue off-page titles for background I/O.
		var needDetails func(int) bool
		if v.Query == "" {
			needDetails = func(i int) bool {
				return r.Total+i >= w.Offset && r.Total+i < w.Offset+w.Limit
			}
		}
		var batch proto.SessionsListResult
		if err := s.listSummaries(ctx, page.Rows, v, &batch, needDetails); err != nil {
			return err
		}
		r.TitlesPending = r.TitlesPending || batch.TitlesPending
		for _, row := range batch.Sessions {
			if !matchesSummary(row, v.Query) {
				continue
			}
			fmt.Fprintf(matches, "%q", row.LogicalID)
			if r.Total >= w.Offset && len(r.Sessions) < w.Limit {
				r.Sessions = append(r.Sessions, row)
			}
			r.Total++
		}
		if page.Next == "" {
			scope := fmt.Sprintf("search:%t:%q:%q:%q:%x", v.Hidden, v.Cwd, v.Source, v.Query, matches.Sum(nil))
			r.Next, err = w.Next(s.index, page.Generation, scope, r.Total)
			return err
		}
		cursor = page.Next
	}
}

func matchesSummary(row proto.SessionSummary, query string) bool {
	return query == "" || slices.ContainsFunc([]string{row.Name, row.FirstMessage, row.Cwd, row.NativeID, row.LogicalID}, func(field string) bool {
		return strings.Contains(strings.ToLower(field), query)
	})
}

func (s *Server) listSummaries(ctx context.Context, rows []catalog.Logical, params proto.SessionsListParams, r *proto.SessionsListResult, needDetails func(int) bool) error {
	members, err := s.index.PageMembers(ctx, rows)
	if err != nil {
		return err
	}
	r.Sessions = make([]proto.SessionSummary, 0, len(rows))
	titles := make(map[string][]driver.TitleRequest)
	positions := make(map[driver.NativeKey]int, len(rows))
	for _, v := range rows {
		ms := members[v.ID]
		a := proto.SessionSummary{SelectedRoute: v.SelectedRoute, SelectionVersion: v.SelectionVersion, LogicalID: v.ID, ParentLogicalID: v.ParentID, Cwd: v.CWD, Name: v.Name, Modified: v.Activity}
		a.Source, a.Availability = s.describe(ms)
		if params.Source != "" && params.Source != a.Source {
			continue
		}
		if needDetails != nil && !needDetails(len(r.Sessions)) {
			r.Sessions = append(r.Sessions, a)
			continue
		}
		a.DeleteAll = s.deleteAllHint(v.ID, v.Hidden, ms)
		var titleMember catalog.Member
		if len(ms) == 1 {
			titleMember = ms[0]
			a.NativeID = ms[0].Key.ID
			// A missing file's old path could now identify another session.
			// Have clients delete the indexed owner by logical ID instead.
			if ms[0].Availability != "missing" {
				a.File = s.primaryPiPath(ms[0])
			}
			a.NativeDelete = a.File == "" && s.nativePiOwner(ms[0])
		}
		// Reuse an opened reader's bounded display title without parsing
		// native history during enumeration or treating cold views as live.
		s.mu.Lock()
		if h := s.logicalHandleLocked(v.ID, a.File); h != nil {
			l := h.listed
			single := len(ms) == 1 && l.NativeID == a.NativeID && (l.Source == a.Source || l.Source == "" && a.File != "" && l.File == a.File)
			if single && running(l.Phase) {
				a.Session, a.Status = l.Session, l.Status
			}
			if single && a.Name == "" {
				a.Name = l.Name
				if a.Name == "" && l.Title != "New session" {
					a.FirstMessage = l.Title
				}
			}
		}
		s.mu.Unlock()
		if titleMember.Availability == "available" && a.Availability == "available" && a.Name == "" && a.FirstMessage == "" {
			key := titleMember.Key
			titles[a.Source] = append(titles[a.Source], driver.TitleRequest{Key: key, CWD: a.Cwd, Modified: a.Modified})
			positions[key] = len(r.Sessions)
		}
		r.Sessions = append(r.Sessions, a)
	}
	for id, page := range titles {
		var found map[driver.NativeKey]driver.Title
		if params.Indexed {
			var pending bool
			found, pending = s.indexedTitles(id, page, params.Query != "")
			r.TitlesPending = r.TitlesPending || pending
		} else {
			instance, _ := s.backends.Lookup(id)
			if reader, ok := instance.Driver.(driver.TitleReader); ok {
				found = reader.ReadTitles(ctx, page)
			}
		}
		for _, req := range page {
			if t, ok := found[req.Key]; ok {
				row := &r.Sessions[positions[req.Key]]
				row.Name, row.FirstMessage = t.Name, t.FirstMessage
			}
		}
	}
	return nil
}

func (s *Server) describe(ms []catalog.Member) (string, string) {
	if len(ms) != 1 {
		return "", "history_unavailable"
	}
	m := ms[0]
	i, ok := s.backends.Lookup(m.Instance)
	matches := func(i driver.Instance, alias bool) bool {
		if i.Kind != m.Key.Kind || i.Driver == nil {
			return false
		}
		ns, scoped := i.Driver.(interface{ DiscoveryNamespace() string })
		if scoped {
			return ns.DiscoveryNamespace() == m.Key.Namespace
		}
		return !alias
	}
	if ok && matches(i, false) {
		return m.Instance, m.Availability
	}
	aliases, err := s.index.Aliases(s.ctx, m.Key)
	if err == nil {
		for _, id := range aliases {
			if candidate, on := s.backends.Lookup(id); on && matches(candidate, true) {
				return id, m.Availability
			}
		}
	}
	if !ok {
		return m.Instance, "disabled"
	}
	return m.Instance, "unavailable"
}

func (s *Server) reserveLogicalOpen(ctx context.Context, id string) (func(), error) {
	for {
		s.mu.Lock()
		wait := s.opening[id]
		if wait == nil {
			wait = make(chan struct{})
			s.opening[id] = wait
			s.mu.Unlock()
			return func() { s.mu.Lock(); delete(s.opening, id); close(wait); s.mu.Unlock() }, nil
		}
		s.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}
func (s *Server) openLogical(p *peer, request uint64, row catalog.Logical) error {
	release, err := s.reserveLogicalOpen(p.ctx, row.ID)
	if err != nil {
		return err
	}
	defer release()
	ms, err := s.index.Members(p.ctx, row.ID)
	if err != nil {
		return err
	}
	if len(ms) == 0 {
		// Pi may acknowledge a prompt before publishing its first JSONL
		// entry. Only its creator can follow that live reservation.
		if h := s.recoveryHandle(row.ID); h != nil && h.post(func() {
			if c := h.creation; c != nil && !c.handoff {
				p.reply(request, nil, logicalUnavailable("identity_pending"))
				return
			} else if c != nil && c.creator != p {
				if c.creator.ctx.Err() == nil || c.creator.device != p.device {
					p.reply(request, nil, logicalUnavailable("identity_pending"))
					return
				}
				h.adoptDraft(p)
			}
			h.touch()
			p.reply(request, proto.SessionOpened{Session: h.snapshot.Meta.SessionInfo}, nil)
		}) {
			return nil
		}
		return logicalUnavailable("identity_pending")
	}
	if len(ms) != 1 {
		return logicalUnavailable("binding_changed")
	}
	if ms[0].Availability == "deleted" {
		return problem(proto.CodeNotFound, "session deleted")
	}
	source, availability := s.describe(ms)
	var file string
	if availability == "available" {
		file = s.primaryPiPath(ms[0])
	}
	var previous *handle
	for {
		s.mu.Lock()
		h := s.logicalHandleLocked(row.ID, file)
		s.mu.Unlock()
		if h == nil {
			break
		}
		// Retry only if the registry lookup made progress (including when a
		// post raced actor shutdown). Never spin while holding the reservation.
		if h == previous || h.routes.transition.Load() {
			return logicalUnavailable("binding_changed")
		}
		previous = h
		// A cold reader owns no native resources. Reopen from current evidence
		// when a read failed or ownership changed; never recycle an old
		// snapshot as if it described the new membership.
		if h.usesController() && (file != "" || h.availability != availability || !h.sameColdMember(ms)) {
			s.mu.Lock()
			isLive := running(h.listed.Phase)
			s.mu.Unlock()
			if isLive {
				return logicalUnavailable("binding_changed")
			}
			if retired, ok := askActor(p.ctx, h, func() bool {
				h.retire("binding_changed")
				return h.retired
			}); ok && !retired {
				return logicalUnavailable("binding_changed")
			}
			if p.ctx.Err() != nil {
				return p.ctx.Err()
			}
			continue
		}
		if h.usesController() != (file == "") {
			return logicalUnavailable("binding_changed")
		}
		if file != "" {
			current, _, err := s.verifyFileMember(p.ctx, file, row.ID, ms[0].Key)
			if err != nil {
				return err
			}
			// The initial lookup can precede a hide or restore. Use the
			// visibility verified under the logical open reservation.
			row.Hidden = current.Hidden
		}
		if h.post(func() {
			if h.routes.transition.Load() {
				p.reply(request, nil, logicalUnavailable("binding_changed"))
				return
			}
			if !h.usesController() {
				if h.logicalID != "" && h.logicalID != row.ID || !h.matchesPiFile(ms[0].Key) {
					p.reply(request, nil, logicalUnavailable("unverified_identity"))
					return
				}
				s.mu.Lock()
				h.logicalID = row.ID
				s.byLogical[row.ID] = h
				s.mu.Unlock()
				h.parentID, h.source, h.availability = row.ParentID, source, availability
				h.setHidden(row.Hidden)
				if row.SelectionVersion > h.routes.version {
					h.setSelection(row)
				}
				h.publish()
			}
			h.reconcilePiTail()
			h.touch()
			p.reply(request, proto.SessionOpened{Session: h.snapshot.Meta.SessionInfo}, nil)
		}) {
			return nil
		}
		if p.ctx.Err() != nil {
			return p.ctx.Err()
		}
	}
	h := newHandle(s, file, row.CWD)
	h.logicalID, h.parentID, h.source, h.availability = row.ID, row.ParentID, source, availability
	h.setSelection(row)
	h.logicalOnly = file == ""
	if h.logicalOnly {
		h.coldMember = ms[0]
	}
	h.modified = row.Activity
	// Read native history outside membership locks and without creating a writer.
	if file != "" {
		if _, err := s.sessionPath(file, false); err != nil {
			return err
		}
		if err := h.preview(); err != nil {
			return err
		}
		checked, m, err := s.verifyFileMember(p.ctx, file, row.ID, ms[0].Key)
		if err != nil {
			return err
		}
		if h.state.ID != m.Key.ID {
			return logicalUnavailable("unverified_identity")
		}
		h.state.Cwd = checked.CWD
	} else if availability == "available" {
		h.refreshSelectedFile()
		i, _ := s.backends.Lookup(source) // authenticated read locator, not a send selection
		span, err := readRouteSpan(p.ctx, i.Driver, ms[0].Key, driver.Span{}, h.routePreparation(ms[0].Key))
		if err != nil {
			h.availability = "history_unavailable"
		} else {
			h.state.Items = span.Items
			h.state.Name, h.state.Model, h.state.Thinking = span.Name, span.Model, span.Thinking
			h.routes.stableN = len(span.Items)
			h.routes.recordForkCursors(span)
			h.routes.tail = span.History.Through
			h.routeContext = span.RouteContext
			h.state.Stats = span.Stats
			s.contexts.restore(&h.state.Stats, ms[0].Key, span.History.Fingerprint)
			h.state.MessageCount = span.MessageCount
			h.state.ID = ms[0].Key.ID
		}
	}
	s.reconcileOpen(p.ctx, row.ID, file, h.selected)
	pending, e := s.index.PendingOperations(p.ctx, row.ID)
	if e != nil {
		return e
	}
	for _, op := range pending {
		h.cacheOperation(op)
		if op.State == "unknown" || op.Reason == "terminal_unknown" {
			h.routes.paused = true
		}
	}
	current, err := s.index.Get(p.ctx, row.ID)
	if err != nil {
		return err
	}
	members, err := s.index.Members(p.ctx, row.ID)
	if err != nil {
		return err
	}
	if current.SelectionVersion != row.SelectionVersion || current.Hidden != row.Hidden || current.SelectedRoute != row.SelectedRoute || current.CWD != row.CWD || !slices.Equal(members, ms) {
		return logicalUnavailable("binding_changed")
	}
	h.primePresentation()
	h.hidden = current.Hidden
	if current.Name != "" {
		h.routes.aliased.Store(true)
		h.state.Name = current.Name
	}
	s.disk.Lock()
	defer s.disk.Unlock()
	if file != "" {
		st, err := os.Lstat(file)
		if err != nil || !session.SameFileVersion(h.selected, st) {
			return logicalUnavailable("unverified_identity")
		}
	}
	if err := s.startHandle(h); err != nil {
		return err
	}
	if !h.post(func() {
		p.reply(request, proto.SessionOpened{Session: h.snapshot.Meta.SessionInfo}, nil)
	}) {
		return logicalUnavailable("session_closed")
	}
	return nil
}
