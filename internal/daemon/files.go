package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/pirpc"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
)

// Check the whole chain, not just the final component. For creation we allow
// missing components, but never follow an existing link (including sessions/).
func (s *Server) sessionPath(path string, missingOK bool) (string, error) {
	if !filepath.IsAbs(path) || filepath.Ext(path) != ".jsonl" {
		return "", problem(proto.CodeBadRequest, "expected absolute session .jsonl path")
	}
	path = filepath.Clean(path)
	root := filepath.Join(s.cfg.AgentDir, "sessions")
	rel, err := filepath.Rel(root, path)
	if err != nil || !filepath.IsLocal(rel) || rel == "." {
		return "", problem(proto.CodeBadRequest, "file outside sessions directory")
	}
	for p := path; ; p = filepath.Dir(p) {
		st, err := os.Lstat(p)
		if err != nil {
			if !missingOK || !errors.Is(err, os.ErrNotExist) {
				return "", err
			}
		} else if st.Mode()&os.ModeSymlink != 0 || (p == path && !st.Mode().IsRegular()) || (p != path && !st.IsDir()) {
			return "", problem(proto.CodeBadRequest, "session path contains a link or non-regular component")
		}
		if p == s.cfg.AgentDir {
			break
		}
	}
	return path, nil
}
func (s *Server) open(p *peer, f proto.Frame) {
	s.disk.Lock()
	defer s.disk.Unlock()
	var file, cwd string
	var err error
	var settings []pirpc.Command
	fresh := f.Method == proto.MethodSessionNew
	var v proto.SessionNewParams
	if fresh {
		err = decode(f.Params, &v)
		if err == nil {
			settings, err = draftSettings(v)
		}
		if err == nil {
			if v.Cwd == "" {
				v.Cwd = s.cfg.Cwd
			}
			cwd, err = directory(v.Cwd)
		}
		if err == nil {
			file, err = rpc.NewSessionPath(s.cfg.AgentDir, cwd)
			if err == nil {
				file, err = s.sessionPath(file, true)
			}
		}
	} else {
		var v proto.SessionOpenParams
		err = decode(f.Params, &v)
		if err == nil {
			file, err = s.sessionPath(v.File, true) // a known, starting handle may not have its header yet
		}
	}
	if err != nil {
		p.reply(f.ID, nil, err)
		return
	}
	// One handle per file: every client opening it shares the running session.
	for range 3 {
		s.mu.Lock()
		existing := s.files[file]
		s.mu.Unlock()
		if existing == nil {
			break
		}
		if fresh {
			p.reply(f.ID, nil, logicalUnavailable("path_in_use"))
			return
		}
		if existing.post(func() {
			existing.touch() // restarts the grace of an unwatched view
			p.reply(f.ID, proto.SessionOpened{Session: existing.snapshot.Meta.SessionInfo}, nil)
			existing.probeOwner() // the owner may have changed since the last attempt
		}) {
			return
		}
		if s.ctx.Err() != nil {
			p.reply(f.ID, nil, problem(proto.CodeShuttingDown, "daemon stopping"))
			return
		}
		// It retired meanwhile (and left s.files first): open a new view.
	}
	h := newHandle(s, file, cwd)
	h.created = fresh
	if fresh && s.index != nil {
		if err := h.reserveCreation(p, v); err != nil {
			p.reply(f.ID, nil, err)
			return
		}
	}
	if !fresh {
		if err := h.preview(); err != nil {
			p.reply(f.ID, nil, err)
			return
		}
		// Report a foreign writer in the reply itself. A probe error is unknown
		// and leaves the handle without an owner, as before any attempt.
		h.probeInitialOwner()
	}
	s.mu.Lock()
	if s.ctx.Err() != nil {
		s.mu.Unlock()
		h.creationNotDispatched()
		p.reply(f.ID, nil, problem(proto.CodeShuttingDown, "daemon stopping"))
		return
	}
	s.wg.Add(1)
	s.handles[h.id] = h
	s.files[file] = h
	s.mu.Unlock()
	go h.loop()
	if !h.post(func() {
		if !fresh {
			p.reply(f.ID, proto.SessionOpened{Session: h.snapshot.Meta.SessionInfo}, nil)
			return
		}
		// session.new either returns a live handle or leaves none: failed()
		// and stop() wait for the writer to exit; a cleanup still pending is
		// retried by the loop's final Close.
		fail := func(err error) {
			if h.client != nil {
				_ = h.stop()
			}
			h.retire("failed")
			s.changed()
			p.reply(f.ID, nil, err)
		}
		h.ensureLive(func(err error) {
			if err != nil {
				fail(err)
				return
			}
			h.applySettings(settings, func(err error) {
				if err != nil {
					fail(err)
					return
				}
				s.changed()
				p.reply(f.ID, proto.SessionOpened{Session: h.snapshot.Meta.SessionInfo}, nil)
			}, func() {
				p.reply(f.ID, nil, problem(proto.CodeUnknown, "session closed while applying its settings"))
			})
		})
	}) {
		h.creationNotDispatched()
		p.reply(f.ID, nil, problem(proto.CodeShuttingDown, "daemon stopping"))
	}
}
func (h *handle) probeInitialOwner() {
	if status, err := rpc.ProbeSession(h.s.cfg.AgentDir, h.file); err == nil {
		h.setOwner(status)
	}
}
func limit(n, d int) int {
	if n <= 0 {
		return d
	}
	return min(n, 2000)
}
func (s *Server) diskQuery(f proto.Frame) (any, error) {
	switch f.Method {
	case proto.MethodSessionsList:
		var v proto.SessionsListParams
		if err := decode(f.Params, &v); err != nil {
			return nil, err
		}
		rows, err := session.List(s.cfg.AgentDir, v.Cwd)
		if err != nil {
			return nil, err
		}
		result := proto.SessionsListResult{Sessions: []proto.SessionSummary{}}
		s.mu.Lock()
		byFile := map[string]proto.SessionInfo{}
		for _, info := range s.live {
			byFile[info.File] = info
		}
		s.mu.Unlock()
		for _, r := range rows {
			if len(result.Sessions) >= limit(v.Limit, 200) {
				break
			}
			if err := s.checkFileAccess(s.ctx, r.Path); err != nil {
				continue
			}
			i := byFile[r.Path]
			result.Sessions = append(result.Sessions, proto.SessionSummary{File: r.Path, NativeID: r.ID, Cwd: r.Cwd, Name: r.Name, FirstMessage: r.FirstMessage, Modified: r.Modified, ParentFile: r.ParentSession, Session: i.Session, Status: i.Status})
		}
		return result, nil
	case proto.MethodSessionsDirs:
		var v proto.DirsParams
		if err := decode(f.Params, &v); err != nil {
			return nil, err
		}
		dirs, err := session.RecentDirectories(s.cfg.AgentDir, limit(v.Limit, 10))
		return proto.DirsResult{Dirs: dirs}, err
	default:
		var v proto.FSDirsParams
		if err := decode(f.Params, &v); err != nil {
			return nil, err
		}
		path := v.Path
		if path == "" {
			path = s.cfg.Cwd + "/"
		}
		if path == "~" || strings.HasPrefix(path, "~/") {
			path = s.info.Home + strings.TrimPrefix(path, "~")
		}
		if !filepath.IsAbs(path) {
			return nil, problem(proto.CodeBadRequest, "expected absolute directory path")
		}
		dir, prefix := filepath.Split(path)
		dir = filepath.Clean(dir)
		r := proto.FSDirsResult{Dir: dir, Entries: []string{}}
		if i, err := os.Stat(path); err == nil {
			r.Exists = i.IsDir()
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			if e.IsDir() && strings.HasPrefix(e.Name(), prefix) {
				r.Entries = append(r.Entries, e.Name())
				if len(r.Entries) >= 2000 {
					break
				}
			}
		}
		return r, nil
	}
}

// draftFiles answers fs.files for a client draft (no session): it searches
// params.cwd without starting Pi, off the connection's read loop.
func (s *Server) draftFiles(p *peer, f proto.Frame) {
	var v proto.FSFilesParams
	if err := decode(f.Params, &v); err != nil {
		p.reply(f.ID, nil, err)
		return
	}
	go func() {
		cwd, err := s.gitDirectory(v.Cwd)
		var out any
		if err == nil {
			out, err = filesIn(cwd, v)
		}
		p.reply(f.ID, out, err)
	}()
}

func filesIn(cwd string, v proto.FSFilesParams) (any, error) {
	out := proto.FSFilesResult{Files: []string{}}
	count := 0
	q := strings.ToLower(v.Query)
	err := filepath.WalkDir(cwd, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == cwd {
				return err
			}
			return nil
		}
		if path == cwd {
			return nil
		}
		count++
		if count > 20000 {
			return fs.SkipAll
		}
		if d.IsDir() && slices.Contains([]string{".git", "node_modules", ".cache", ".venv"}, d.Name()) {
			return fs.SkipDir
		}
		rel, err := filepath.Rel(cwd, path)
		if err != nil {
			return err
		}
		if strings.Contains(strings.ToLower(rel), q) {
			if d.IsDir() {
				rel += "/"
			}
			out.Files = append(out.Files, rel)
			if len(out.Files) >= limit(v.Limit, 80) {
				return fs.SkipAll
			}
		}
		return nil
	})
	return out, err
}

// A logical request names an owner, not whoever next occupies the path.
// Keep that identity across the actor queue, lease acquisition and native ACK.
type piMutationTarget struct {
	id     string
	key    driver.NativeKey
	scoped bool // negotiated native mutation, not a legacy file capability
}

func (s *Server) mutationTarget(ctx context.Context, file, expected string) (piMutationTarget, error) {
	return s.piMutationTarget(ctx, file, expected, false)
}

func (s *Server) piMutationTarget(ctx context.Context, file, expected string, scoped bool) (piMutationTarget, error) {
	row, member, err := s.fileMember(ctx, file, expected == "")
	if expected != "" && errors.Is(err, sql.ErrNoRows) {
		return piMutationTarget{}, logicalUnavailable("unverified_identity")
	}
	if err != nil {
		return piMutationTarget{}, err
	}
	if expected != "" && expected != row.ID {
		return piMutationTarget{}, logicalUnavailable("unverified_identity")
	}
	if scoped {
		ms, err := s.index.Members(ctx, row.ID)
		if err != nil {
			return piMutationTarget{}, err
		}
		if len(ms) != 1 || ms[0].Instance != member.Instance || ms[0].Key != member.Key || s.legacyPath(ms[0]) != file {
			return piMutationTarget{}, logicalUnavailable("unverified_identity")
		}
		if err := s.index.CheckPiMutation(ctx, row.ID, member.Key); err != nil {
			return piMutationTarget{}, logicalUnavailable("native_mutation_unavailable")
		}
		return piMutationTarget{id: row.ID, key: member.Key, scoped: true}, nil
	}
	owner, err := s.pureMember(ctx, row)
	if err != nil {
		return piMutationTarget{}, err
	}
	if owner.Instance != member.Instance || owner.Key != member.Key {
		return piMutationTarget{}, logicalUnavailable("unverified_identity")
	}
	return piMutationTarget{id: row.ID, key: member.Key}, nil
}

func (s *Server) verifyMutationTarget(file string, target piMutationTarget) error {
	if target.id == "" {
		return nil // no logical index
	}
	current, err := s.piMutationTarget(s.ctx, file, target.id, target.scoped)
	if err == nil && current != target {
		return logicalUnavailable("unverified_identity")
	}
	return err
}

func (s *Server) recordRename(file string, target piMutationTarget, name string) error {
	if target.id == "" {
		return nil
	}
	row, m, err := s.fileMember(s.ctx, file, false)
	if err != nil {
		return err
	}
	if row.ID != target.id || m.Key != target.key {
		return logicalUnavailable("unverified_identity")
	}
	if target.scoped {
		return s.index.RecordScopedPiName(s.ctx, target.id, target.key, name)
	}
	return s.index.RecordPiName(s.ctx, target.id, target.key, name)
}

func nativeSessionName(name string) (string, error) {
	name = strings.TrimSpace(strings.NewReplacer("\r", " ", "\n", " ").Replace(name))
	if name == "" || len(name) > 4096 || strings.ContainsRune(name, 0) {
		return "", problem(proto.CodeBadRequest, "invalid session name")
	}
	return name, nil
}

// Actor-local vetoes in addition to the catalog/lease checks. The explicit
// file-only force option can stop a legacy prompt, never bypass routed debt.
func (h *handle) scopedMutationBusy(forceFile bool) bool {
	r := &h.routes
	return h.retired || h.phase == proto.PhaseStarting || h.phase == proto.PhaseStopping ||
		h.client != nil && h.phase != proto.PhaseLive || r.writer != nil || r.transition.Load() ||
		r.checkpoint != nil || r.cleanupFenced || r.acceptedDebt != nil || r.legacySetting || r.closing != nil || r.piClosing != nil ||
		r.sending != nil || len(r.terminalDebt)+len(r.queue)+len(r.turns) != 0 || !forceFile && (h.busy() || h.routeAdmissionBusy())
}

func (s *Server) mutate(p *peer, f proto.Frame, expected string) {
	var v struct {
		File, Name string
		Force      bool
	}
	if err := decode(f.Params, &v); err != nil {
		p.reply(f.ID, nil, err)
		return
	}
	rename := f.Method == proto.MethodSessionsRename
	if rename {
		var err error
		v.Name, err = nativeSessionName(v.Name)
		if err != nil {
			p.reply(f.ID, nil, err)
			return
		}
	}
	s.disk.Lock()
	file, err := s.sessionPath(v.File, false)
	if err != nil {
		s.disk.Unlock()
		p.reply(f.ID, nil, err)
		return
	}
	identity, err := session.CaptureMutationIdentity(file)
	var target piMutationTarget
	if err == nil && s.index != nil {
		if p.logical.Load() {
			target, err = s.piMutationTarget(p.ctx, file, expected, true)
		} else {
			target, err = s.mutationTarget(p.ctx, file, expected)
		}
	}
	if err != nil {
		s.disk.Unlock()
		p.reply(f.ID, nil, err)
		return
	}
	s.mu.Lock()
	h := s.files[file]
	if target.scoped && h == nil {
		h = s.byLogical[target.id]
	}
	s.mu.Unlock()
	if target.scoped && h != nil && h.usesController() {
		// A file alias can name a controller-backed reader; use its native
		// idle proof and its logical-open reservation, never bypass that actor.
		row, m, e := s.fileMember(p.ctx, file, false)
		s.disk.Unlock() // logical-open reservations precede the disk lock
		if e == nil && (row.ID != target.id || m.Key != target.key) {
			e = logicalUnavailable("unverified_identity")
		}
		if e == nil {
			e = s.mutateLogicalPi(p.ctx, row, m, rename, v.Name)
		}
		p.reply(f.ID, nil, e)
		return
	}
	defer s.disk.Unlock()
	if h == nil {
		err = s.mutateFile(file, target.key.ID, identity, rename, v.Name, target, expected != "" && !rename)
		if err == nil {
			s.changed()
		}
		p.reply(f.ID, nil, err)
		return
	}
	// The selection is the history this handle shows, not whatever occupies
	// the path now: a replacement with the same native id must be rejected.
	if !h.post(func() {
		if !target.scoped && h.legacyRestricted() {
			p.reply(f.ID, nil, logicalUnavailable("logical_session_required"))
			return
		}
		selected, err := h.selectedIdentity(identity)
		if err != nil {
			p.reply(f.ID, nil, err)
			return
		}
		if target.id != "" && (h.state.ID != target.key.ID || h.logicalID != "" && h.logicalID != target.id) {
			p.reply(f.ID, nil, logicalUnavailable("unverified_identity"))
			return
		}
		forceFile := !rename && expected == "" && v.Force
		if target.scoped && h.scopedMutationBusy(forceFile) {
			p.reply(f.ID, nil, problem(proto.CodeBusy, "writer busy"))
			return
		}
		if rename && h.client != nil && h.phase == proto.PhaseLive {
			c, epoch := h.client, h.routes.epoch
			renameLive := func(err error) {
				if err == nil && target.scoped && (c != h.client || epoch != h.routes.epoch || h.scopedMutationBusy(false)) {
					err = problem(proto.CodeBusy, "writer busy")
				}
				if err == nil {
					err = s.verifyMutationTarget(file, target)
				}
				if err != nil {
					p.reply(f.ID, nil, err)
					return
				}
				h.command(p, f.ID, pirpc.Rename(v.Name), true, func(json.RawMessage) (any, error) {
					if h.client != c || h.state.Name != v.Name {
						return nil, logicalUnavailable("rename_not_confirmed")
					}
					return nil, s.recordRename(file, target, v.Name)
				})
			}
			if target.scoped {
				h.mayClose(false, renameLive) // obtain fresh idle evidence from this writer
			} else {
				renameLive(nil)
			}
			return
		}
		finish := func() {
			err := s.mutateFile(file, h.state.ID, selected, rename, v.Name, target, expected != "" && !rename)
			if err == nil {
				if rename {
					err = h.preview()
					h.publish()
				} else {
					h.retire("deleted")
				}
				s.changed()
			}
			p.reply(f.ID, nil, err)
		}
		if rename {
			finish()
			return
		}
		c, epoch := h.client, h.routes.epoch
		h.mayClose(forceFile, func(err error) {
			if err != nil {
				p.reply(f.ID, nil, err)
				return
			}
			if target.scoped && (h.client != c || h.routes.epoch != epoch || h.scopedMutationBusy(forceFile) || s.verifyMutationTarget(file, target) != nil) {
				p.reply(f.ID, nil, problem(proto.CodeBusy, "writer busy"))
				return
			}
			if !target.scoped && h.legacyRestricted() {
				p.reply(f.ID, nil, logicalUnavailable("logical_session_required"))
				return
			}
			if err := h.stop(); err != nil {
				p.reply(f.ID, nil, err)
				return
			}
			// The writer flushed and exited: bind to the grown, same file.
			if selected, err = h.selectedIdentity(selected); err != nil {
				p.reply(f.ID, nil, err)
				return
			}
			finish()
		})
	}) {
		p.reply(f.ID, nil, problem(proto.CodeNotFound, "session closed"))
	}
}

// selectedIdentity checks that the file at the handle's path is still the
// one the handle opened (same inode, not truncated) and returns its identity.
func (h *handle) selectedIdentity(current session.MutationIdentity) (session.MutationIdentity, error) {
	if h.selected == nil {
		return session.MutationIdentity{}, problem(proto.CodeBadRequest, "session file not yet created")
	}
	st, err := os.Lstat(h.file)
	if err != nil {
		return session.MutationIdentity{}, err
	}
	if !current.Matches(st) || !os.SameFile(st, h.selected) || st.Size() < h.selected.Size() {
		return session.MutationIdentity{}, problem(proto.CodeBadRequest, "session file was replaced on disk; reopen it")
	}
	return session.SelectedMutationIdentity(h.file, st), nil
}

// Short mutation leases whose release could not yet be recorded stay owned by
// the daemon: they are retried until released and reported at shutdown. The
// file change itself is never repeated.
var (
	leaseClose      = (*rpc.SessionLease).Close
	leaseRetryDelay = time.Second
)

func (s *Server) mutateFile(file, id string, identity session.MutationIdentity, rename bool, name string, target piMutationTarget, logicalDelete bool) error {
	return s.withMutationLease(s.cfg.AgentDir, file, func() error {
		if logicalDelete && s.index.CheckPiMutation(s.ctx, target.id, target.key) != nil {
			return logicalUnavailable("native_mutation_unavailable")
		}
		m, err := session.InspectSelectedMutationFile(file, id, identity)
		if err == nil {
			err = s.verifyMutationTarget(file, target)
		}
		if err == nil {
			if rename {
				err = m.Rename(name)
				if err == nil {
					err = s.recordRename(file, target, name)
				}
			} else {
				err = m.Delete()
				if err == nil && target.id != "" {
					err = s.index.RecordPiDeletion(s.ctx, target.id, target.key)
				}
			}
		}
		return err
	})
}

func (s *Server) withMutationLease(agentDir, file string, mutate func() error) error {
	lease, err := rpc.AcquireSession(agentDir, file)
	if err != nil {
		return err
	}
	err = mutate()
	if cerr := leaseClose(lease); cerr != nil {
		if !lease.Released() {
			s.retryLease(lease)
		}
		if err != nil {
			return errors.Join(err, cerr) // only lease cleanup is retried
		}
		// Performed: the change is durable. Only the release is pending.
	}
	return err
}

func (s *Server) retryLease(lease *rpc.SessionLease) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil { // Close is already waiting; report instead
		s.cleanupErr = errors.Join(s.cleanupErr, errors.New("session lease release pending at shutdown"))
		return
	}
	s.pendingLeases = append(s.pendingLeases, lease)
	if s.leaseRetrying {
		return
	}
	s.leaseRetrying = true
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		for {
			select {
			case <-s.ctx.Done():
			case <-time.After(leaseRetryDelay):
			}
			stopping := s.ctx.Err() != nil
			s.mu.Lock()
			leases := s.pendingLeases
			s.mu.Unlock()
			var keep []*rpc.SessionLease
			var errs error
			for _, l := range leases {
				if err := leaseClose(l); err != nil && !l.Released() {
					keep = append(keep, l)
					errs = errors.Join(errs, err)
				}
			}
			s.mu.Lock()
			// Leases added while closing were appended after the snapshot.
			s.pendingLeases = append(keep, s.pendingLeases[len(leases):]...)
			if len(s.pendingLeases) == 0 || stopping {
				if stopping && errs != nil {
					s.cleanupErr = errors.Join(s.cleanupErr, fmt.Errorf("session lease release pending: %w", errs))
				}
				s.leaseRetrying = false
				s.mu.Unlock()
				return
			}
			s.mu.Unlock()
		}
	}()
}
