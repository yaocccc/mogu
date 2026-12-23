package daemon

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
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
		m, e := s.index.CurrentMember(p.ctx, v.LogicalID)
		if errors.Is(e, sql.ErrNoRows) {
			if _, err = s.index.Get(p.ctx, v.LogicalID); err == nil {
				err = logicalUnavailable("identity_pending")
			}
			break
		}
		if e != nil {
			err = e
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
				err = s.deleteAll(p.ctx, row, m, v.DeleteAll)
				break
			}
			if backend.IndexPolicy(m.Key.Kind).NativeMutation {
				if file := s.primaryFilePath(m); file != "" && !row.Hidden {
					v.File, v.LogicalID = file, row.ID
					s.mutate(p, f.ID, v)
					return
				}
				err = s.mutateLogicalFile(p.ctx, row, m, v.rename, v.Name, nil)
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
				if name != "" {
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
	if v.LogicalIDs != nil && (len(v.LogicalIDs) > 200 || v.Cwd != "" || v.ProjectCwd != "" || v.Hidden || v.Refresh || v.Cursor != "" || v.Limit != 0 || filtered) {
		return r, problem(proto.CodeBadRequest, "logicalIds requires a standalone list of at most 200 IDs")
	}
	filter, err := catalog.NewListFilter(v.Cwd, v.ProjectCwd, v.Hidden)
	if err != nil {
		return r, problem(proto.CodeBadRequest, err.Error())
	}
	v.Indexed = v.Indexed || filtered
	v.Query = strings.ToLower(strings.TrimSpace(v.Query))
	if v.Refresh {
		s.scanner.Refresh()
	}
	// Capture scan progress before reading individual member states. A
	// scan completing during title lookups may already have replaced them.
	r.Discovery = s.scanState()
	switch {
	case v.LogicalIDs != nil:
		var rows []catalog.Logical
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
// the requested window. Even without a list_clock change, a new display title
// can alter the set of matches, so authenticate the ordered matching IDs in
// the continuation.
func (s *Server) searchList(ctx context.Context, v proto.SessionsListParams, filter catalog.ListFilter, r *proto.SessionsListResult) error {
	w, err := catalog.ParseListWindow(limit(v.Limit, 20), v.Cursor)
	if err != nil {
		return err
	}
	r.Sessions = make([]proto.SessionSummary, 0, w.Limit)
	matches := sha256.New()
	var qbuf [128]byte
	var batch []proto.SessionSummary
	var batchMembers []catalog.Member
	var batchHasMember []bool
	var windowMembers []catalog.Member
	var windowHasMember []bool
	var titleReqs map[string][]driver.TitleRequest
	var titleIdxs map[string][]int

	overlayAndTitles := func(rows []proto.SessionSummary, members []catalog.Member, hasMember []bool) {
		s.mu.Lock()
		if len(s.byLogical) > 0 || len(s.files) > 0 {
			for idx := range rows {
				a := &rows[idx]
				h := s.byLogical[a.LogicalID]
				if h == nil && len(s.files) > 0 && hasMember[idx] && members[idx].Availability != "missing" {
					if a.File == "" {
						a.File = s.primaryFilePath(members[idx])
					}
					if a.File != "" {
						h = s.files[a.File]
					}
				}
				if h != nil {
					l := h.listed
					if l.Source == "" && hasMember[idx] && members[idx].Availability != "missing" && a.File == "" {
						a.File = s.primaryFilePath(members[idx])
					}
					single := hasMember[idx] && l.NativeID == a.NativeID && (l.Source == a.Source || l.Source == "" && a.File != "" && l.File == a.File)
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
			}
		}
		s.mu.Unlock()
		for id := range titleReqs {
			titleReqs[id] = titleReqs[id][:0]
			titleIdxs[id] = titleIdxs[id][:0]
		}
		for idx := range rows {
			a := &rows[idx]
			if hasMember[idx] && members[idx].Availability == "available" && a.Availability == "available" && a.Name == "" && a.FirstMessage == "" {
				if titleReqs == nil {
					titleReqs = make(map[string][]driver.TitleRequest, 2)
					titleIdxs = make(map[string][]int, 2)
				}
				reqs := titleReqs[a.Source]
				if reqs == nil {
					reqs = make([]driver.TitleRequest, 0, len(rows)-idx)
					titleIdxs[a.Source] = make([]int, 0, len(rows)-idx)
				}
				titleReqs[a.Source] = append(reqs, driver.TitleRequest{Key: members[idx].Key, CWD: a.Cwd, Modified: a.Modified})
				titleIdxs[a.Source] = append(titleIdxs[a.Source], idx)
			}
		}
		for id, reqs := range titleReqs {
			if len(reqs) == 0 {
				continue
			}
			idxs := titleIdxs[id]
			if s.fillIndexedTitles(id, reqs, v.Query != "", func(i int, t driver.Title) {
				row := &rows[idxs[i]]
				row.Name, row.FirstMessage = t.Name, t.FirstMessage
			}) {
				r.TitlesPending = true
			}
		}
	}

	populateWindowFields := func(a *proto.SessionSummary, lv catalog.Logical, m catalog.Member, hasMember bool) {
		a.SelectedRoute, a.SelectionVersion = lv.SelectedRoute, lv.SelectionVersion
		a.ParentLogicalID, a.Cwd, a.ProjectCwd, a.Modified = lv.ParentID, lv.CWD, lv.ProjectCWD, lv.Activity
		if a.Name == "" {
			a.Name = lv.Name
		}
		if hasMember {
			if m.Availability != "missing" && a.File == "" {
				a.File = s.primaryFilePath(m)
			}
			a.NativeDelete = a.File == "" && s.fileDeleteOwner(m) != nil
		}
		a.DeleteAll = s.deleteAllHint(a.LogicalID, lv.Hidden, m)
	}

	generation, err := s.index.WalkFiltered(ctx, filter, v.Query != "", 1000, func(rows []catalog.FilteredRow, aliases func(driver.NativeKey) ([]string, error)) error {
		if v.Query == "" {
			// Source-only matches need IDs for every row, but metadata and titles
			// only for rows inside the requested page window.
			for i := range rows {
				fr := &rows[i]
				source, avail := s.describeWith(fr.Member, fr.HasMember, aliases)
				if v.Source != "" && v.Source != source {
					continue
				}
				matches.Write(strconv.AppendQuote(qbuf[:0], fr.ID))
				if r.Total >= w.Offset && len(r.Sessions) < w.Limit {
					a := proto.SessionSummary{LogicalID: fr.ID, Source: source, Availability: avail}
					if fr.HasMember {
						a.NativeID = fr.Member.Key.ID
					}
					r.Sessions = append(r.Sessions, a)
					windowMembers = append(windowMembers, fr.Member)
					windowHasMember = append(windowHasMember, fr.HasMember)
				}
				r.Total++
			}
			return nil
		}

		if cap(batch) < len(rows) {
			batch = make([]proto.SessionSummary, 0, len(rows))
			batchMembers = make([]catalog.Member, 0, len(rows))
			batchHasMember = make([]bool, 0, len(rows))
		} else {
			batch = batch[:0]
			batchMembers = batchMembers[:0]
			batchHasMember = batchHasMember[:0]
		}
		for i := range rows {
			fr := &rows[i]
			source, avail := s.describeWith(fr.Member, fr.HasMember, aliases)
			if v.Source != "" && v.Source != source {
				continue
			}
			a := proto.SessionSummary{
				LogicalID: fr.ID, Cwd: fr.CWD, Name: fr.Name, Modified: fr.Activity,
				Source: source, Availability: avail,
			}
			if fr.HasMember {
				a.NativeID = fr.Member.Key.ID
			}
			batch = append(batch, a)
			batchMembers = append(batchMembers, fr.Member)
			batchHasMember = append(batchHasMember, fr.HasMember)
		}
		if len(batch) == 0 {
			return nil
		}
		overlayAndTitles(batch, batchMembers, batchHasMember)
		for i := range batch {
			row := &batch[i]
			if !matchesSummary(*row, v.Query) {
				continue
			}
			matches.Write(strconv.AppendQuote(qbuf[:0], row.LogicalID))
			if r.Total >= w.Offset && len(r.Sessions) < w.Limit {
				r.Sessions = append(r.Sessions, *row)
				windowMembers = append(windowMembers, batchMembers[i])
				windowHasMember = append(windowHasMember, batchHasMember[i])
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
				populateWindowFields(&r.Sessions[i], lv, windowMembers[i], windowHasMember[i])
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if v.Query == "" && len(r.Sessions) > 0 {
		overlayAndTitles(r.Sessions, windowMembers, windowHasMember)
	}
	scope := fmt.Sprintf("search:%s:%q:%q:%x", filter.Scope(), v.Source, v.Query, matches.Sum(nil))
	r.Next, err = w.Next(s.index, generation, scope, r.Total)
	return err
}

func matchesSummary(row proto.SessionSummary, query string) bool {
	return query == "" ||
		containsFold(row.Name, query) ||
		containsFold(row.FirstMessage, query) ||
		containsFold(row.Cwd, query) ||
		containsFold(row.NativeID, query) ||
		containsFold(row.LogicalID, query)
}

func (s *Server) listSummaries(ctx context.Context, rows []catalog.Logical, params proto.SessionsListParams, r *proto.SessionsListResult) error {
	members, err := s.index.PageMembers(ctx, rows)
	if err != nil {
		return err
	}
	r.Sessions = make([]proto.SessionSummary, 0, len(rows))
	for _, v := range rows {
		m, hasMember := members[v.ID]
		a := proto.SessionSummary{SelectedRoute: v.SelectedRoute, SelectionVersion: v.SelectionVersion, LogicalID: v.ID, ParentLogicalID: v.ParentID, Cwd: v.CWD, ProjectCwd: v.ProjectCWD, Name: v.Name, Modified: v.Activity}
		a.Source, a.Availability = s.describe(m, hasMember)
		if params.Source != "" && params.Source != a.Source {
			continue
		}
		a.DeleteAll = s.deleteAllHint(v.ID, v.Hidden, m)
		if hasMember {
			a.NativeID = m.Key.ID
			// A missing file's old path could now identify another session.
			// Have clients delete the indexed owner by logical ID instead.
			if m.Availability != "missing" {
				a.File = s.primaryFilePath(m)
			}
			a.NativeDelete = a.File == "" && s.fileDeleteOwner(m) != nil
		}
		r.Sessions = append(r.Sessions, a)
	}
	// Reuse an opened reader's bounded display title without parsing
	// native history during enumeration or treating cold views as live.
	s.mu.Lock()
	if len(s.byLogical) > 0 || len(s.files) > 0 {
		for idx := range r.Sessions {
			a := &r.Sessions[idx]
			if h := s.logicalHandleLocked(a.LogicalID, a.File); h != nil {
				_, hasMember := members[a.LogicalID]
				l := h.listed
				single := hasMember && l.NativeID == a.NativeID && (l.Source == a.Source || l.Source == "" && a.File != "" && l.File == a.File)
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
		}
	}
	s.mu.Unlock()
	var titles map[string][]driver.TitleRequest
	var positions map[string][]int
	for idx := range r.Sessions {
		a := &r.Sessions[idx]
		m, hasMember := members[a.LogicalID]
		if hasMember && m.Availability == "available" && a.Availability == "available" && a.Name == "" && a.FirstMessage == "" {
			if titles == nil {
				titles = make(map[string][]driver.TitleRequest, 2)
				positions = make(map[string][]int, 2)
			}
			titles[a.Source] = append(titles[a.Source], driver.TitleRequest{Key: m.Key, CWD: a.Cwd, Modified: a.Modified})
			positions[a.Source] = append(positions[a.Source], idx)
		}
	}
	for id, page := range titles {
		idxs := positions[id]
		if params.Indexed {
			if s.fillIndexedTitles(id, page, false, func(i int, t driver.Title) {
				row := &r.Sessions[idxs[i]]
				row.Name, row.FirstMessage = t.Name, t.FirstMessage
			}) {
				r.TitlesPending = true
			}
		} else {
			instance, _ := s.backends.Lookup(id)
			if reader, ok := instance.Driver.(driver.TitleReader); ok {
				found := reader.ReadTitles(ctx, page)
				for i, req := range page {
					if t, ok := found[req.Key]; ok {
						row := &r.Sessions[idxs[i]]
						row.Name, row.FirstMessage = t.Name, t.FirstMessage
					}
				}
			}
		}
	}
	return nil
}

func (s *Server) describe(m catalog.Member, ok bool) (string, string) {
	return s.describeWith(m, ok, func(k driver.NativeKey) ([]string, error) {
		return s.index.Aliases(s.ctx, k)
	})
}

func (s *Server) describeWith(m catalog.Member, ok bool, loadAliases func(driver.NativeKey) ([]string, error)) (string, string) {
	if !ok {
		return "", "history_unavailable"
	}
	i, found := s.backends.Lookup(m.Instance)
	if found && driverMatchesKey(i, m.Key, false) {
		return m.Instance, m.Availability
	}
	aliases, err := loadAliases(m.Key)
	if err == nil {
		for _, id := range aliases {
			if candidate, on := s.backends.Lookup(id); on && driverMatchesKey(candidate, m.Key, true) {
				return id, m.Availability
			}
		}
	}
	if !found {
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
	m, err := s.index.CurrentMember(p.ctx, row.ID)
	if errors.Is(err, sql.ErrNoRows) {
		// A writer may acknowledge a prompt before publishing its first native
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
	if err != nil {
		return err
	}
	if m.Availability == "deleted" {
		return problem(proto.CodeNotFound, "session deleted")
	}
	source, availability := s.describe(m, true)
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
		h := s.logicalHandleLocked(row.ID, file)
		var hAvailability string
		if h != nil {
			hAvailability = h.availability
		}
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
		if h.file != file || hAvailability != availability || h.coldMember != m {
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
		if file != "" {
			current, _, err := s.verifyFileMember(p.ctx, file, row.ID, m.Key)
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
	h.projectCWD = row.ProjectCWD
	h.logicalID, h.parentID, h.source, h.availability = row.ID, row.ParentID, source, availability
	h.setSelection(row)
	h.coldMember = m
	h.modified = row.Activity
	// Read native history outside membership locks and without creating a writer.
	if file != "" {
		if _, err := s.sessionPath(file, false); err != nil {
			return err
		}
		checked, _, err := s.verifyFileMember(p.ctx, file, row.ID, m.Key)
		if err != nil {
			return err
		}
		h.state.Cwd = checked.CWD
	}
	if availability == "available" {
		h.refreshSelectedFile()
		i, _ := s.backends.Lookup(source) // authenticated read locator, not a send selection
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
	currentMember, err := s.index.CurrentMember(p.ctx, row.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return logicalUnavailable("binding_changed")
	}
	if err != nil {
		return err
	}
	if current.SelectionVersion != row.SelectionVersion || current.Hidden != row.Hidden || current.SelectedRoute != row.SelectedRoute || current.CWD != row.CWD || current.ProjectCWD != row.ProjectCWD || currentMember != m {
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
