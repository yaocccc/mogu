package daemon

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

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
	var settings []map[string]any
	fresh := f.Method == proto.MethodSessionNew
	if fresh {
		var v proto.SessionNewParams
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
	if !fresh {
		if err := h.preview(); err != nil {
			p.reply(f.ID, nil, err)
			return
		}
		// Report a foreign writer in the reply itself. A probe error is unknown
		// and leaves the handle without an owner, as before any attempt.
		if status, err := rpc.ProbeSession(s.cfg.AgentDir, file); err == nil {
			h.setOwner(status)
		}
	}
	s.mu.Lock()
	if s.ctx.Err() != nil {
		s.mu.Unlock()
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
		p.reply(f.ID, nil, problem(proto.CodeShuttingDown, "daemon stopping"))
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
		defer s.mu.Unlock()
		byFile := map[string]proto.SessionInfo{}
		for _, info := range s.live {
			byFile[info.File] = info
		}
		for _, r := range rows[:min(len(rows), limit(v.Limit, 200))] {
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
func (s *Server) mutate(p *peer, f proto.Frame) {
	var v struct {
		File, Name string
		Force      bool
	}
	if err := decode(f.Params, &v); err != nil {
		p.reply(f.ID, nil, err)
		return
	}
	rename := f.Method == proto.MethodSessionsRename
	if rename && strings.TrimSpace(v.Name) == "" {
		p.reply(f.ID, nil, problem(proto.CodeBadRequest, "empty session name"))
		return
	}
	s.disk.Lock()
	defer s.disk.Unlock()
	file, err := s.sessionPath(v.File, false)
	if err != nil {
		p.reply(f.ID, nil, err)
		return
	}
	identity, err := session.CaptureMutationIdentity(file)
	if err != nil {
		p.reply(f.ID, nil, err)
		return
	}
	s.mu.Lock()
	h := s.files[file]
	s.mu.Unlock()
	if h == nil {
		err = s.mutateFile(file, "", identity, rename, v.Name)
		if err == nil {
			s.changed()
		}
		p.reply(f.ID, nil, err)
		return
	}
	// The selection is the history this handle shows, not whatever occupies
	// the path now: a replacement with the same native id must be rejected.
	if !h.post(func() {
		selected, err := h.selectedIdentity(identity)
		if err != nil {
			p.reply(f.ID, nil, err)
			return
		}
		if rename && h.client != nil && h.phase == proto.PhaseLive {
			h.command(p, f.ID, map[string]any{"type": "set_session_name", "name": v.Name}, true, nil)
			return
		}
		finish := func() {
			err := s.mutateFile(file, h.state.ID, selected, rename, v.Name)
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
		h.mayClose(v.Force, func(err error) {
			if err == nil {
				err = h.stop()
			}
			if err != nil {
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

func (s *Server) mutateFile(file, id string, identity session.MutationIdentity, rename bool, name string) error {
	lease, err := rpc.AcquireSession(s.cfg.AgentDir, file)
	if err != nil {
		return err
	}
	m, err := session.InspectSelectedMutationFile(file, id, identity)
	if err == nil {
		if rename {
			err = m.Rename(name)
		} else {
			err = m.Delete()
		}
	}
	if cerr := leaseClose(lease); cerr != nil {
		if !lease.Released() {
			s.retryLease(lease)
		}
		if err != nil {
			return errors.Join(err, cerr) // not performed; the lease is retried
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
