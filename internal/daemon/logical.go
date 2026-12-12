package daemon

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
)

func (s *Server) discoveryChanged() {
	s.reconcileLive()
	s.mu.Lock()
	defer s.mu.Unlock()
	msg := event(proto.EventSessionsChanged, struct{}{})
	for p := range s.peers {
		if p.logical.Load() {
			p.send(msg)
		}
	}
}
func (s *Server) scanState() []proto.ScanStatus {
	var out []proto.ScanStatus
	for _, a := range s.scanner.Status() {
		out = append(out, proto.ScanStatus(a))
	}
	return out
}
func (s *Server) logicalDispatch(p *peer, f proto.Frame) bool {
	var result any
	var err error
	switch f.Method {
	case proto.MethodClientEnableFeatures:
		var v proto.ClientFeatures
		err = decode(f.Params, &v)
		if err == nil {
			if slices.Contains(v.Features, proto.FeatureLogicalSessions) {
				p.logical.Store(true)
			}
			if p.logical.Load() && slices.Contains(s.info.Features, proto.FeatureModelRoutes) && slices.Contains(v.Features, proto.FeatureModelRoutes) {
				p.routes.Store(true)
			}
			v.Features = []string{}
			if p.routes.Load() {
				v.Features = append(v.Features, proto.FeatureModelRoutes)
			}
			if p.logical.Load() {
				v.Features = append(v.Features, proto.FeatureLogicalSessions)
			}
			result = v
		}
	case proto.MethodSessionsList, proto.MethodSessionsDirs:
		if !p.logical.Load() {
			if _, _, ok := s.legacyInstance(); ok {
				return false
			}
			if f.Method == proto.MethodSessionsList {
				result = proto.SessionsListResult{Sessions: []proto.SessionSummary{}}
			} else {
				result = proto.DirsResult{Dirs: []string{}}
			}
			break
		}
		if f.Method == proto.MethodSessionsList {
			result, err = s.logicalList(p.ctx, f)
			break
		}
		var opts proto.DirsParams
		if err = decode(f.Params, &opts); err == nil {
			var dirs []string
			dirs, err = s.logicalDirs(p.ctx)
			if opts.Limit > 0 {
				dirs = dirs[:min(len(dirs), limit(opts.Limit, 2000))]
			}
			result = proto.DirsResult{Dirs: dirs, Discovery: s.scanState()}
		}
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
			if !p.logical.Load() {
				err = logicalUnavailable("feature_required")
				break
			}
			row, err = s.index.Get(p.ctx, v.LogicalID)
		} else {
			row, _, err = s.fileMember(p.ctx, v.File, true)
			if errors.Is(err, os.ErrNotExist) {
				s.mu.Lock()
				h := s.files[v.File]
				s.mu.Unlock()
				if h != nil && !h.usesController() && s.handleAccess(p, h, f.Method) == nil {
					// Only this already-known unsaved draft was authorized. If
					// it retires, do not reopen a replacement file by name.
					if h.post(func() {
						h.touch()
						p.reply(f.ID, proto.SessionOpened{Session: h.snapshot.Meta.SessionInfo}, nil)
					}) {
						return true
					}
				}
			}
		}
		if err == nil {
			err = s.openLogical(p, f.ID, row)
			if err == nil {
				return true
			}
		}
	case proto.MethodSessionsHide, proto.MethodSessionsRestore, proto.MethodSessionsRename, proto.MethodSessionsDelete:
		var v sessionMutation
		if err = decode(f.Params, &v); err != nil {
			break
		}
		if f.Method == proto.MethodSessionsDelete && v.DeleteAll != "" && (v.LogicalID == "" || v.File != "") {
			err = problem(proto.CodeBadRequest, "deleteAll requires logicalId only")
			break
		}
		v.rename = f.Method == proto.MethodSessionsRename
		editFile := v.rename || f.Method == proto.MethodSessionsDelete
		if editFile && v.LogicalID == "" {
			s.mutate(p, f.ID, v)
			return true
		}
		if !p.logical.Load() {
			err = logicalUnavailable("feature_required")
			break
		}
		if v.LogicalID == "" || v.File != "" {
			err = problem(proto.CodeBadRequest, "provide logicalId only")
			break
		}
		if editFile {
			if v.rename && strings.TrimSpace(v.Name) == "" {
				err = problem(proto.CodeBadRequest, "empty session name")
				break
			}
			var row catalog.Logical
			var ms []catalog.Member
			if row, err = s.index.Get(p.ctx, v.LogicalID); err == nil {
				ms, err = s.index.Members(p.ctx, row.ID)
			}
			if err != nil {
				break
			}
			if f.Method == proto.MethodSessionsDelete && v.DeleteAll != "" {
				err = s.deleteAll(p.ctx, row, ms, v.DeleteAll)
				break
			}
			if len(ms) == 1 && ms[0].Key.Kind == "pi" {
				if file := s.legacyPath(ms[0]); file != "" && !row.Hidden {
					// A logical delete is never a forced file-only mutation.
					v.File, v.LogicalID, v.Force = file, row.ID, false
					s.mutate(p, f.ID, v)
					return true
				}
				err = s.mutateLogicalPi(p.ctx, row, ms[0], v.rename, v.Name)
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
			s.refreshLogicalName(p.ctx, v.LogicalID)
			s.changed()
		}
	default:
		return false
	}
	if errors.Is(err, sql.ErrNoRows) {
		err = problem(proto.CodeNotFound, "unknown logical session")
	}
	p.reply(f.ID, result, err)
	return true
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

func (s *Server) refreshLogicalName(ctx context.Context, id string) {
	row, err := s.index.Get(ctx, id)
	if err != nil {
		return
	}
	s.mu.Lock()
	h := s.byLogical[id]
	s.mu.Unlock()
	if h != nil {
		askActor(ctx, h, func() struct{} {
			if h.usesController() {
				h.state.Name = row.Name
			}
			h.hidden = row.Hidden
			h.publish()
			return struct{}{}
		})
	}
}

// Resolve page membership in a snapshot; only then consult live/native display metadata.
func (s *Server) logicalList(ctx context.Context, f proto.Frame) (proto.SessionsListResult, error) {
	var v proto.SessionsListParams
	r := proto.SessionsListResult{Sessions: []proto.SessionSummary{}}
	if err := decode(f.Params, &v); err != nil {
		return r, err
	}
	var rows []catalog.Logical
	var next string
	var err error
	if v.LogicalIDs != nil {
		if len(v.LogicalIDs) > 200 || v.Cwd != "" || v.Hidden || v.Refresh || v.Cursor != "" || v.Limit != 0 {
			return r, problem(proto.CodeBadRequest, "logicalIds requires a standalone list of at most 200 IDs")
		}
		rows, err = s.index.ListByIDs(ctx, v.LogicalIDs)
	} else {
		if v.Refresh {
			s.scanner.Refresh()
		}
		rows, next, err = s.index.ListPage(ctx, v.Cwd, v.Hidden, limit(v.Limit, 200), v.Cursor)
	}
	if errors.Is(err, catalog.ErrListChanged) {
		return r, logicalUnavailable("list_changed")
	}
	if errors.Is(err, catalog.ErrListCursor) {
		return r, problem(proto.CodeBadRequest, "invalid list cursor")
	}
	r.Next = next
	if err != nil {
		return r, err
	}
	// Capture scan progress before reading individual member states. A
	// scan completing during title lookups may already have replaced them.
	r.Discovery = s.scanState()
	titles := make(map[string][]driver.TitleRequest)
	positions := make(map[driver.NativeKey]int)
	for _, v := range rows {
		ms, err := s.index.Members(ctx, v.ID)
		if err != nil {
			return r, err
		}
		a := proto.SessionSummary{SelectedRoute: v.SelectedRoute, SelectionVersion: v.SelectionVersion, LogicalID: v.ID, ParentLogicalID: v.ParentID, Cwd: v.CWD, Name: v.Name, Modified: v.Activity}
		a.Source, a.Availability = s.describe(ms)
		a.DeleteAll = s.deleteAllHint(v.ID, ms)
		var titleMember catalog.Member
		if len(ms) > 1 {
			plan, e := s.timelineEvidence(ctx, v.ID)
			if e != nil {
				return r, e
			}
			if len(plan.segments) > 0 {
				a.Availability = "available"
				// Only the original source can supply an unnamed mixed row's
				// summary. A destination may begin with a synthetic handoff.
				for _, m := range ms {
					if m.Key == plan.segments[0].Key {
						titleMember = m
						break
					}
				}
			}
		}
		if len(ms) == 1 {
			titleMember = ms[0]
			a.NativeID = ms[0].Key.ID
			a.File = s.legacyPath(ms[0])
			a.NativeDelete = a.File == "" && s.nativePiOwner(ms[0])
		}
		// Reuse an opened reader's bounded display title without parsing
		// native history during enumeration or treating cold views as live.
		s.mu.Lock()
		if h := s.logicalHandleLocked(v.ID, a.File); h != nil {
			l := h.listed
			single := len(ms) == 1 && l.NativeID == a.NativeID && (l.Source == a.Source || l.Source == "" && a.File != "" && l.File == a.File)
			if (single || len(ms) > 1 && l.LogicalID == v.ID) && running(l.Phase) {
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
			instance, state := a.Source, a.Availability
			if len(ms) > 1 {
				instance, state = s.describe([]catalog.Member{titleMember})
			}
			if state == "available" {
				key := titleMember.Key
				titles[instance] = append(titles[instance], driver.TitleRequest{Key: key, CWD: a.Cwd, Modified: a.Modified})
				positions[key] = len(r.Sessions)
			}
		}
		r.Sessions = append(r.Sessions, a)
	}
	for id, page := range titles {
		instance, _ := s.backends.Lookup(id)
		if reader, ok := instance.Driver.(driver.TitleReader); ok {
			found := reader.ReadTitles(ctx, page)
			for _, req := range page {
				if t, ok := found[req.Key]; ok {
					row := &r.Sessions[positions[req.Key]]
					row.Name, row.FirstMessage = t.Name, t.FirstMessage
				}
			}
		}
	}
	return r, nil
}
func (s *Server) describe(ms []catalog.Member) (string, string) {
	if len(ms) != 1 {
		return "mixed", "segments_unavailable"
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
	if !slices.ContainsFunc(ms, func(m catalog.Member) bool { return m.Availability != "deleted" }) {
		return problem(proto.CodeNotFound, "session deleted")
	}
	source, availability := s.describe(ms)
	var plan timelineEvidence
	reconciled := false
	if len(ms) > 1 && p.logical.Load() {
		s.reconcilePrefixes(p.ctx, row.ID, ms)
		// A successful idle observation can advance the active checkpoint.
		// Project the new checkpoint, not the pre-recovery history gap.
		if s.recoveryHandle(row.ID) == nil {
			s.reconcileOpen(p.ctx, row.ID, "", nil)
			reconciled = true
		}
		plan, err = s.timelineEvidence(p.ctx, row.ID)
		if err != nil {
			return err
		}
		if len(plan.segments) > 0 {
			availability = "available"
		}
	}
	var file string
	if len(ms) == 1 && availability == "available" {
		file = s.legacyPath(ms[0])
	}
	if !p.logical.Load() && (file == "" || !s.legacyVisible(row, ms)) {
		return logicalUnavailable("logical_session_required")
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
			if _, _, err := s.verifyFileMember(p.ctx, file, row.ID, ms[0].Key); err != nil {
				return err
			}
		}
		var reload timelineProjection
		// A handle that owns a writer (or is already reloading) maintains its own
		// projection: never replace it with this older cold read, and do not read
		// sealed history again while it streams. Only a resting reader is
		// refreshed, from fresh native evidence rather than its cached prefix.
		var version, epoch uint64
		resting := false
		if len(plan.segments) > 0 {
			var ok bool
			resting, ok = askActor(p.ctx, h, func() bool {
				r := &h.routes
				version, epoch = r.timelineVersion, r.epoch
				return r.writer == nil && !r.timelineLoading && !r.transition.Load()
			})
			if !ok {
				if err := p.ctx.Err(); err != nil {
					return err
				}
				continue
			}
			if resting {
				reload, err = s.loadTimeline(p.ctx, row.ID, ms, plan)
				if err != nil {
					return err
				}
			}
		}
		if h.post(func() {
			if h.routes.transition.Load() || len(plan.segments) > 0 && !h.sameColdMember(ms) {
				p.reply(request, nil, logicalUnavailable("binding_changed"))
				return
			}
			if len(plan.segments) > 0 {
				r := &h.routes
				if resting && r.writer == nil && !r.timelineLoading && r.timelineVersion == version && r.epoch == epoch {
					fresh, e := s.timelineEvidence(p.ctx, row.ID)
					if e != nil || !reflect.DeepEqual(fresh, plan) {
						p.reply(request, nil, logicalUnavailable("binding_changed"))
						return
					}
					h.installTimeline(reload)
					h.publish()
				}
			}
			if !p.logical.Load() && !s.legacyVisible(row, ms) {
				p.reply(request, nil, logicalUnavailable("logical_session_required"))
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
				h.hidden = row.Hidden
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
	if h.logicalOnly && len(ms) == 1 {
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
		h.probeInitialOwner()
	} else if len(plan.segments) > 0 {
		t, e := s.loadTimeline(p.ctx, row.ID, ms, plan)
		if e != nil {
			return e
		}
		h.timelineMembers = slices.Clone(ms)
		h.installTimeline(t)
	} else if len(ms) == 1 && availability == "available" {
		i, _ := s.backends.Lookup(source) // authenticated read locator, not a send selection
		span, err := readRouteSpan(p.ctx, i.Driver, ms[0].Key, driver.Span{})
		if err != nil {
			h.availability = "history_unavailable"
		} else {
			h.state.Items = span.Items
			h.state.Name, h.state.Model, h.state.Thinking = span.Name, span.Model, span.Thinking
			h.routes.stableN = len(span.Items)
			h.routes.tail = span.History.Through
			s.contexts.restore(&h.state.Stats, ms[0].Key, span.History.Fingerprint)
			h.state.MessageCount = span.MessageCount
			h.state.ID = ms[0].Key.ID
		}
	}
	if !reconciled {
		s.reconcileOpen(p.ctx, row.ID, file, h.selected)
	}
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
	if slices.ContainsFunc(plan.transfers, func(t catalog.Transfer) bool {
		return t.State == "attempting" || t.State == "unknown" || t.State == "accepted"
	}) {
		h.routes.paused = true
	}
	current, err := s.index.Get(p.ctx, row.ID)
	if err != nil {
		return err
	}
	members, err := s.index.Members(p.ctx, row.ID)
	if err != nil {
		return err
	}
	if current.SelectionVersion != row.SelectionVersion || !p.logical.Load() && !s.legacyVisible(current, members) || current.Hidden != row.Hidden || current.SelectedRoute != row.SelectedRoute || current.CWD != row.CWD || !slices.Equal(members, ms) {
		return logicalUnavailable("binding_changed")
	}
	h.hidden = current.Hidden
	if current.Name != "" {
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
	compatible := s.legacyVisible(current, members)
	if err := s.startHandle(h, !compatible); err != nil {
		return err
	}
	if !h.post(func() {
		p.reply(request, proto.SessionOpened{Session: h.snapshot.Meta.SessionInfo}, nil)
	}) {
		return logicalUnavailable("session_closed")
	}
	return nil
}
