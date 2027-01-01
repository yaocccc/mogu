package daemon

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
)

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
	var result any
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
		id := v.LogicalID
		if id == "" {
			var row catalog.Logical
			row, _, err = s.fileMember(p.ctx, v.File, true)
			id = row.ID
		}
		if err == nil {
			err = s.openLogical(p, f.ID, id)
			if err == nil {
				return
			}
		}
	case proto.MethodSessionsRename:
		var v proto.SessionsRenameParams
		if err = decode(f.Params, &v); err == nil {
			err = s.renameAlias(p.ctx, v)
			if err == nil {
				s.changed()
			}
		}
	case proto.MethodSessionsDeletePreview, proto.MethodSessionsDelete:
		var v proto.SessionsDeleteParams
		if err = decode(f.Params, &v); err != nil {
			break
		}
		sess, e := s.resolveDeleteSelector(p.ctx, &v)
		if e != nil {
			err = e
			break
		}
		if f.Method == proto.MethodSessionsDeletePreview {
			if v.File != "" {
				result, err = s.previewDeleteFile(p.ctx, v)
			} else {
				result, err = s.previewDeleteSession(p.ctx, v, sess, false)
			}
			break
		}
		if v.File != "" {
			s.deleteFile(p, f.ID, v)
			return
		}
		result, err = s.deleteSession(p.ctx, v, sess, nil, false)
		if err == nil {
			s.publishLogicalEdit(v.LogicalID, f.Method)
			s.changed()
		}
	case proto.MethodSessionsHide, proto.MethodSessionsRestore:
		var v proto.SessionsDeleteParams
		if err = decode(f.Params, &v); err != nil {
			break
		}
		if v.LogicalID == "" || v.File != "" {
			err = problem(proto.CodeBadRequest, "provide logicalId only")
			break
		}
		if _, err = s.boundSession(p.ctx, v.LogicalID); err != nil {
			break
		}
		release, e := s.reserveLogicalOpen(p.ctx, v.LogicalID)
		if e != nil {
			err = e
			break
		}
		defer release()
		err = s.index.Hide(p.ctx, v.LogicalID, f.Method == proto.MethodSessionsHide)
		if err == nil {
			s.publishLogicalEdit(v.LogicalID, f.Method)
			s.changed()
		}
	}
	if errors.Is(err, sql.ErrNoRows) {
		err = problem(proto.CodeNotFound, "unknown logical session")
	}
	p.reply(f.ID, result, err)
}

// Normalize the same address for preview and deletion. The group token
// binds this resolved selector, not the user's checkbox choices.
func (s *Server) resolveDeleteSelector(ctx context.Context, v *proto.SessionsDeleteParams) (catalog.Session, error) {
	if v.ArchivedID != "" {
		if v.LogicalID != "" || v.File != "" || v.Force {
			return catalog.Session{}, problem(proto.CodeBadRequest, "archivedId cannot be combined with logicalId, file or force")
		}
		v.LogicalID = v.ArchivedID
	}
	if v.DeleteAll != "" && (v.LogicalID == "" || v.File != "") {
		return catalog.Session{}, problem(proto.CodeBadRequest, "deleteAll requires logicalId only")
	}
	if v.LogicalID == "" {
		if v.File == "" {
			return catalog.Session{}, problem(proto.CodeBadRequest, "provide a session to delete")
		}
		return catalog.Session{}, nil
	}
	if v.File != "" {
		return catalog.Session{}, problem(proto.CodeBadRequest, "provide logicalId only")
	}
	sess, err := s.boundSession(ctx, v.LogicalID)
	if err != nil {
		return catalog.Session{}, err
	}
	if v.ArchivedID != "" && !sess.Hidden {
		if v.DeleteSubagents != "" {
			return catalog.Session{}, subagentsChanged()
		}
		return catalog.Session{}, logicalUnavailable("delete_changed")
	}
	if !sess.Hidden && v.DeleteAll == "" && backend.IndexPolicy(sess.Native.Key.Kind).NativeMutation {
		v.File = s.primaryFilePath(sess.Native)
	}
	return sess, nil
}

// boundSession loads a persistent session that already has an attached native
// reference. Missing logical rows return sql.ErrNoRows; unbound drafts return
// unavailable/identity_pending.
func (s *Server) boundSession(ctx context.Context, id string) (catalog.Session, error) {
	sess, err := s.index.GetSession(ctx, id)
	if err != nil {
		return catalog.Session{}, err
	}
	if !sess.Native.Present() {
		return catalog.Session{}, logicalUnavailable("identity_pending")
	}
	return sess, nil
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

// Once committed, publication belongs to the daemon. Keep the open
// reservation until the actor has applied the visibility change, even
// when the requesting peer disconnected before receiving its reply.
func (s *Server) publishLogicalEdit(id, method string) {
	if h := s.recoveryHandle(id); h != nil {
		askActor(s.ctx, h, func() struct{} {
			h.setHidden(method == proto.MethodSessionsHide)
			h.publish()
			return struct{}{}
		})
	}
}

func (h *handle) setHidden(hidden bool) {
	// A settings check made while hidden cannot certify the restored
	// session. Drop even an in-flight read of that state.
	if h.hidden && !hidden && h.ownerCapabilities().RequireVerifiedSettings {
		h.invalidateDelivery()
	}
	if hidden {
		h.routes.acceptedEpoch = 0
	}
	h.hidden = hidden
}

// Resolve page membership in a snapshot; only then consult live/native display metadata.
func (s *Server) logicalList(ctx context.Context, v proto.SessionsListParams) (proto.SessionsListResult, error) {
	var r proto.SessionsListResult
	filtered := v.Query != "" || v.Source != ""
	if v.OmitArchived && v.DelegatedBy == "" {
		return r, problem(proto.CodeBadRequest, "omitArchived requires delegatedBy")
	}
	if v.DelegatedBy != "" && (filtered || v.ByLastUser || v.LogicalIDs != nil || v.Cwd != "" || v.ProjectCwd != "" || v.Hidden || v.Refresh) {
		return r, problem(proto.CodeBadRequest, "delegatedBy only accepts indexed, omitArchived, limit and cursor")
	}
	if v.ByLastUser && (filtered || v.LogicalIDs != nil) {
		return r, problem(proto.CodeBadRequest, "byLastUser cannot be combined with query, source or logicalIds")
	}
	if v.LogicalIDs != nil && (len(v.LogicalIDs) > 200 || v.Cwd != "" || v.ProjectCwd != "" || v.Hidden || v.Refresh || v.Cursor != "" || v.Limit != 0 || filtered) {
		return r, problem(proto.CodeBadRequest, "logicalIds requires a standalone list of at most 200 IDs")
	}
	filter, err := catalog.NewListFilter(v.Cwd, v.ProjectCwd, v.Hidden)
	if err != nil {
		return r, problem(proto.CodeBadRequest, err.Error())
	}
	filter.DelegatedBy, filter.OmitArchived = v.DelegatedBy, v.OmitArchived
	v.Indexed = v.Indexed || filtered || v.DelegatedBy != ""
	v.Query = strings.ToLower(strings.TrimSpace(v.Query))
	if v.Refresh {
		s.scanner.Refresh()
	}
	// Capture scan progress before reading individual member states. A
	// scan completing during title lookups may already have replaced them.
	r.Discovery = s.scanState()
	switch {
	case v.LogicalIDs != nil:
		var rows []catalog.Session
		rows, err = s.index.ListByIDs(ctx, v.LogicalIDs)
		if err == nil {
			r.Total = len(rows)
			err = s.listSummaries(ctx, rows, v, &r)
		}
	case v.Query != "" || v.Source != "":
		err = s.searchList(ctx, v, filter, &r)
	default:
		size := 200
		if v.Indexed {
			size = 20
		}
		filter.ByLastUser = v.ByLastUser
		var page catalog.ListPage
		page, err = s.index.ListFilteredPage(ctx, filter, limit(v.Limit, size), v.Cursor)
		if err == nil {
			r.Next, r.Total = page.Next, page.Total
			err = s.listSummaries(ctx, page.Rows, v, &r)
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

// Search streams the catalog in one read-only SQLite snapshot so page one
// never fails with list_changed under concurrent writes, while retaining only
// the requested window. Even without a list generation change, a new display title
// can alter the set of matches, so authenticate the ordered matching IDs in
// the continuation.
func (s *Server) searchList(ctx context.Context, v proto.SessionsListParams, filter catalog.ListFilter, r *proto.SessionsListResult) error {
	w, err := catalog.ParseListWindow(limit(v.Limit, 20), v.Cursor)
	if err != nil {
		return err
	}
	r.Sessions = make([]proto.SessionSummary, 0, w.Limit)
	matches := sha256.New()
	identities := s.backendIdentities()
	var windowRefs []catalog.NativeRef

	overlayAndTitles := func(rows []proto.SessionSummary, refs []catalog.NativeRef) {
		s.overlaySummaryHandles(rows, refs)
		if s.fillSummaryTitles(ctx, rows, refs, true, v.Query != "") {
			r.TitlesPending = true
		}
	}

	walkFilter := filter
	if v.Source != "" {
		var src backendIdentity
		for _, b := range identities {
			if b.id == v.Source {
				src = b
			}
		}
		walkFilter = filter.WithSource(v.Source, src.kind, src.ns)
	}

	generation, err := s.index.WalkFiltered(ctx, walkFilter, 1000, func(rows []catalog.FilteredRow) error {
		if v.Query == "" {
			// Source-only matches need IDs for every row, but metadata and titles
			// only for rows inside the requested page window.
			for i := range rows {
				fr := &rows[i]
				source, avail := describeRef(fr.Native, identities)
				if v.Source != "" && v.Source != source {
					continue
				}
				io.WriteString(matches, strconv.Quote(fr.ID))
				if r.Total >= w.Offset && len(r.Sessions) < w.Limit {
					a := proto.SessionSummary{LogicalID: fr.ID, NativeID: fr.Native.Key.ID, Source: source, Availability: avail}
					r.Sessions = append(r.Sessions, a)
					windowRefs = append(windowRefs, fr.Native)
				}
				r.Total++
			}
			return nil
		}
		batch := make([]proto.SessionSummary, 0, len(rows))
		batchRefs := make([]catalog.NativeRef, 0, len(rows))
		for i := range rows {
			fr := &rows[i]
			source, avail := describeRef(fr.Native, identities)
			if v.Source != "" && v.Source != source {
				continue
			}
			a := proto.SessionSummary{
				LogicalID: fr.ID, NativeID: fr.Native.Key.ID, Cwd: fr.CWD, IndexName: fr.Name, Modified: fr.Activity,
				Source: source, Availability: avail,
			}
			batch = append(batch, a)
			batchRefs = append(batchRefs, fr.Native)
		}
		if len(batch) == 0 {
			return nil
		}
		overlayAndTitles(batch, batchRefs)
		for i := range batch {
			row := &batch[i]
			if !matchesSummary(*row, v.Query) {
				continue
			}
			io.WriteString(matches, strconv.Quote(row.LogicalID))
			if r.Total >= w.Offset && len(r.Sessions) < w.Limit {
				r.Sessions = append(r.Sessions, *row)
				windowRefs = append(windowRefs, batchRefs[i])
			}
			r.Total++
		}
		return nil
	}, func(load func([]string) (map[string]catalog.Logical, error)) error {
		if len(r.Sessions) == 0 {
			return nil
		}
		ids := make([]string, len(r.Sessions))
		for i := range r.Sessions {
			ids[i] = r.Sessions[i].LogicalID
		}
		loaded, err := load(ids)
		if err != nil {
			return err
		}
		for i := range r.Sessions {
			if lv, ok := loaded[r.Sessions[i].LogicalID]; ok {
				s.populateSummaryFields(&r.Sessions[i], lv, windowRefs[i])
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if v.Query == "" && len(r.Sessions) > 0 {
		overlayAndTitles(r.Sessions, windowRefs)
	}
	scope := fmt.Sprintf("search:%s:%q:%q:%x", filter.Scope(), v.Source, v.Query, matches.Sum(nil))
	r.Next, err = w.Next(s.index, generation, scope, r.Total)
	return err
}

func matchesSummary(row proto.SessionSummary, query string) bool {
	return query == "" ||
		strings.Contains(strings.ToLower(row.IndexName), query) ||
		strings.Contains(strings.ToLower(row.NativeName), query) ||
		strings.Contains(strings.ToLower(row.FirstMessage), query) ||
		strings.Contains(strings.ToLower(row.Cwd), query) ||
		strings.Contains(strings.ToLower(row.NativeID), query) ||
		strings.Contains(strings.ToLower(row.LogicalID), query)
}

func (s *Server) populateSummaryFields(a *proto.SessionSummary, lv catalog.Logical, ref catalog.NativeRef) {
	a.DelegatedBy, a.DelegatedAt = lv.DelegatedBy, lv.DelegatedAt()
	a.ParentLogicalID, a.Cwd, a.ProjectCwd, a.Modified = lv.ParentID, lv.CWD, lv.ProjectCWD, lv.Activity
	a.LastUserAt = lv.LastUserAt
	a.IndexName = lv.Name
	if ref.Present() {
		a.NativeID = ref.Key.ID
		// A missing file's old path could now identify another session.
		// Have clients delete the indexed owner by logical ID instead.
		if ref.Availability != "missing" && a.File == "" {
			a.File = s.primaryFilePath(ref)
		}
		a.NativeDelete = a.File == "" && s.fileDeleteOwner(ref) != nil
	}
	a.DeleteAll = s.deleteAllHint(a.LogicalID, lv.Hidden, ref)
}

// Reuse an opened reader's native metadata and search preview without
// treating cold views as live. The catalog still owns the index name.
func (s *Server) overlaySummaryHandles(rows []proto.SessionSummary, refs []catalog.NativeRef) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.byLogical) == 0 && len(s.files) == 0 {
		return
	}
	for idx := range rows {
		a := &rows[idx]
		ref := refs[idx]
		if !ref.Present() {
			continue
		}
		file := a.File
		h := s.byLogical[a.LogicalID]
		fromFile := false
		if h == nil && len(s.files) > 0 && ref.Availability != "missing" {
			if file == "" {
				file = s.primaryFilePath(ref)
			}
			if file != "" {
				h = s.files[file]
				fromFile = h != nil
			}
		}
		if h == nil {
			continue
		}
		// Never cross logical or full native identity boundaries (e.g. a
		// replacement file at the same path reusing NativeID with a new inode).
		// File fallback applies only to an unpublished draft for this exact
		// logical session and native key.
		if fromFile {
			if h.creation == nil || h.logicalID != a.LogicalID || h.nativeRef.Key != ref.Key {
				continue
			}
		} else if h.logicalID != "" && h.logicalID != a.LogicalID || h.nativeRef.Present() && h.nativeRef.Key != ref.Key {
			continue
		}
		l := h.listed
		if l.Source == "" && ref.Availability != "missing" && file == "" {
			file = s.primaryFilePath(ref)
		}
		matched := l.NativeID == a.NativeID && (l.Source == a.Source || l.Source == "" && file != "" && l.File == file)
		if !matched {
			continue
		}
		if running(l.Phase) {
			a.Session, a.Status = l.Session, l.Status
		}
		a.NativeName, a.FirstMessage = l.NativeName, h.listedFirstMessage
	}
}

func (s *Server) fillSummaryTitles(ctx context.Context, rows []proto.SessionSummary, refs []catalog.NativeRef, indexed, search bool) bool {
	var reqs map[string][]driver.TitleRequest
	var idxs map[string][]int
	for idx := range rows {
		a := &rows[idx]
		if refs[idx].Present() && refs[idx].Availability == "available" && a.Availability == "available" && a.Session == "" && a.NativeName == "" && a.FirstMessage == "" {
			if reqs == nil {
				reqs = make(map[string][]driver.TitleRequest, 2)
				idxs = make(map[string][]int, 2)
			}
			reqs[a.Source] = append(reqs[a.Source], driver.TitleRequest{Key: refs[idx].Key, CWD: a.Cwd, Modified: a.Modified})
			idxs[a.Source] = append(idxs[a.Source], idx)
		}
	}
	pending := false
	for id, sourceReqs := range reqs {
		sourceIdxs := idxs[id]
		if indexed {
			if s.fillIndexedTitles(id, sourceReqs, search, func(i int, t driver.Title) {
				row := &rows[sourceIdxs[i]]
				row.NativeName, row.FirstMessage = t.Name, t.FirstMessage
			}) {
				pending = true
			}
		} else {
			instance, _ := s.backends.Lookup(id)
			if reader, ok := instance.Driver.(driver.TitleReader); ok {
				found := reader.ReadTitles(ctx, sourceReqs)
				for i, req := range sourceReqs {
					if t, ok := found[req.Key]; ok {
						row := &rows[sourceIdxs[i]]
						row.NativeName, row.FirstMessage = t.Name, t.FirstMessage
					}
				}
			}
		}
	}
	for i := range rows {
		row := &rows[i]
		row.Title = session.Title(row.IndexName, row.NativeName, row.FirstMessage)
	}
	return pending
}

func (s *Server) listSummaries(ctx context.Context, rows []catalog.Session, params proto.SessionsListParams, r *proto.SessionsListResult) error {
	r.Sessions = make([]proto.SessionSummary, len(rows))
	if len(rows) == 0 {
		return nil
	}
	identities := s.backendIdentities()
	rowRefs := make([]catalog.NativeRef, len(rows))
	for i, v := range rows {
		ref := v.Native
		source, avail := describeRef(ref, identities)
		r.Sessions[i] = proto.SessionSummary{LogicalID: v.ID, Source: source, Availability: avail}
		s.populateSummaryFields(&r.Sessions[i], v.Logical, ref)
		// A filtered archive is present only because of outstanding work.
		// Don't present an earlier delegation's result as its current state.
		if v.DelegatedBy != "" && !(params.OmitArchived && v.Hidden) {
			op, err := s.index.LastDelegation(ctx, v.ID)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			switch op.State {
			case "completed", "failed":
				r.Sessions[i].LastDispatch = op.State
				if op.Reason == "interrupted" {
					r.Sessions[i].LastDispatch = "interrupted"
				}
			}
		}
		rowRefs[i] = ref
	}
	s.overlaySummaryHandles(r.Sessions, rowRefs)
	if s.fillSummaryTitles(ctx, r.Sessions, rowRefs, params.Indexed, false) {
		r.TitlesPending = true
	}
	return nil
}

// backendIdentity is one enabled instance and the native store it reads.
type backendIdentity struct{ id, kind, ns string }

func identityOf(i driver.Instance) backendIdentity {
	b := backendIdentity{id: i.ID, kind: i.Kind}
	if i.Driver != nil {
		b.ns = i.Driver.Namespace()
	}
	return b
}

// backendIdentities keeps configuration order, which decides alias fallback.
func (s *Server) backendIdentities() []backendIdentity {
	instances := s.backends.Instances()
	out := make([]backendIdentity, len(instances))
	for n, i := range instances {
		out[n] = identityOf(i)
	}
	return out
}

func (s *Server) describe(ref catalog.NativeRef) (string, string) {
	return describeRef(ref, s.backendIdentities())
}

// describeRef names the instance that can read ref. The recorded owner wins
// while it still reads the same store. Otherwise any enabled instance of the
// same kind on the same native store is a read locator (an alias), never a
// second owner: writes still go to ref.Instance only. Configuration forbids
// two enabled instances sharing a store, so the first match is the only one.
func describeRef(ref catalog.NativeRef, identities []backendIdentity) (string, string) {
	if !ref.Present() {
		return "", "history_unavailable"
	}
	matches := func(b backendIdentity) bool {
		return b.kind == ref.Key.Kind && b.ns != "" && b.ns == ref.Key.Namespace
	}
	found := false
	for _, b := range identities {
		if b.id == ref.Instance {
			if matches(b) {
				return ref.Instance, ref.Availability
			}
			found = true
			break
		}
	}
	for _, b := range identities {
		if matches(b) {
			return b.id, ref.Availability
		}
	}
	if !found {
		return ref.Instance, "disabled"
	}
	return ref.Instance, "unavailable"
}

func (s *Server) openLogical(p *peer, request uint64, id string) error {
	release, err := s.reserveLogicalOpen(p.ctx, id)
	if err != nil {
		return err
	}
	defer release()
	sess, err := s.index.GetSession(p.ctx, id)
	if err != nil {
		return err
	}
	row, m := sess.Logical, sess.Native
	if !m.Present() {
		return logicalUnavailable("identity_pending")
	}
	if m.Availability == "deleted" {
		return problem(proto.CodeNotFound, "session deleted")
	}
	source, availability := s.describe(m)
	if availability == "cwd_changed" && s.primaryFilePath(m) != "" {
		// Discovery already observed the same drift as verifyFileMember.
		// Do not replace the selected file handle with a fileless reader.
		return logicalUnavailable("cwd_changed")
	}
	var file string
	if availability == "available" {
		file = s.primaryFilePath(m)
	}
	var previous *handle
	for {
		s.mu.Lock()
		h := s.openTargetHandleLocked(row.ID, file)
		var (
			hLogicalID    string
			hAvailability string
			hCreating     bool
			isLive        bool
		)
		if h != nil {
			hLogicalID = h.logicalID
			hAvailability = h.availability
			hCreating = h.creation != nil
			isLive = running(h.listed.Phase)
		}
		s.mu.Unlock()
		if h == nil {
			break
		}
		// Retry only if the registry lookup made progress (including when a
		// post raced actor shutdown). Never spin while holding the reservation,
		// and never retire or duplicate a draft mid-publication.
		if h == previous || hCreating || h.routes.mutating() {
			return logicalUnavailable("binding_changed")
		}
		previous = h
		// A cold reader owns no native resources. Reopen from current evidence
		// when a read failed or ownership changed; never recycle an old
		// snapshot as if it described the new native reference. Before retiring
		// a conflicting file handle, confirm the requested target file identity
		// is actually valid so a stale open cannot evict a current reader.
		if hLogicalID != row.ID || h.file != file || hAvailability != availability || h.nativeRef != m {
			if isLive && hLogicalID == row.ID {
				return logicalUnavailable("binding_changed")
			}
			if file != "" {
				if _, _, err := s.verifyFileMember(p.ctx, file, row.ID, m.Key); err != nil {
					return err
				}
			}
			if isLive {
				return logicalUnavailable("binding_changed")
			}
			if retired, ok := askActor(p.ctx, h, func() bool {
				if !h.coldReopenable() {
					return false
				}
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
		if file != "" {
			current, _, err := s.verifyFileMember(p.ctx, file, row.ID, m.Key)
			if err != nil {
				return err
			}
			// Use the visibility verified under the logical open reservation.
			row.Hidden = current.Hidden
		}
		if h.post(func() {
			if h.routes.mutating() {
				p.reply(request, nil, logicalUnavailable("binding_changed"))
				return
			}
			h.reconcileIdleTail()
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
	h.delegatedBy, h.delegatedAt = row.DelegatedBy, row.DelegatedAt()
	h.projectCWD = row.ProjectCWD
	h.logicalID, h.parentID, h.source, h.availability = row.ID, row.ParentID, source, availability
	h.nativeRef = m
	h.modified = row.Activity
	// Read native history outside membership locks and without creating a writer.
	if file != "" {
		checked, _, err := s.verifyFileMember(p.ctx, file, row.ID, m.Key)
		if err != nil {
			return err
		}
		h.state.Cwd = checked.CWD
	}
	if availability == "available" {
		h.refreshSelectedFile()
		i, _ := s.backends.Lookup(source) // authenticated read locator
		span, err := readRouteSpan(p.ctx, i.Driver, m.Key, driver.Span{}, h.routePreparation(m.Key))
		if err != nil {
			h.availability = "history_unavailable"
		} else {
			h.installRouteHistory(span)
			s.contexts.restore(&h.state.Stats, m.Key, span.History.Fingerprint)
			h.state.ID = m.Key.ID
		}
	}
	s.reconcileOpen(p.ctx, row.ID, file, h.selected)
	pending, e := s.index.PendingOperations(p.ctx, row.ID)
	if e != nil {
		return e
	}
	// The catalog already selected unique pending rows in registration
	// order. This unpublished handle has no snapshots to copy on write.
	for _, op := range pending {
		h.routes.pending = append(h.routes.pending, statusOf(op))
	}
	current, err := s.index.GetSession(p.ctx, row.ID)
	if err != nil {
		return err
	}
	if !current.Native.Present() || current.Hidden != row.Hidden || current.CWD != row.CWD || current.ProjectCWD != row.ProjectCWD || current.Native != m {
		return logicalUnavailable("binding_changed")
	}
	h.primePresentation()
	h.hidden = current.Hidden
	h.lastUserAt = current.LastUserAt
	h.state.IndexName = current.Name
	s.disk.Lock()
	defer s.disk.Unlock()
	if file != "" {
		st, err := os.Lstat(file)
		if err != nil || !session.SameFileVersion(h.selected, st) {
			return logicalUnavailable("unverified_identity")
		}
	}
	// A cold read may outlast ColdGrace. Publish and reply on the actor
	// before its first expiry check, with a fresh interval for subscribing.
	h.onStart = func() {
		h.publish()
		h.touch()
		p.reply(request, proto.SessionOpened{Session: h.snapshot.Meta.SessionInfo}, nil)
	}
	return s.startHandle(h)
}
