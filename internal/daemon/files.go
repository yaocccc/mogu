package daemon

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yaocccc/mogu/internal/daemon/backend/pirpc"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/filematch"
	"github.com/yaocccc/mogu/internal/maputil"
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

func limit(n, d int) int {
	if n <= 0 {
		return d
	}
	return min(n, 2000)
}

// A legacy connection can only enumerate a supported Pi store. Keep an
// empty result for unsupported lists, including clients with older parameters.
func (s *Server) sessions(p *peer, f proto.Frame) (any, error) {
	logical := p.logical.Load()
	legacy := false
	if !logical {
		_, _, legacy = s.legacyInstance()
	}
	if f.Method == proto.MethodSessionsDirs {
		if !logical && !legacy {
			return proto.DirsResult{Dirs: []string{}}, nil
		}
		var v proto.DirsParams
		if err := decode(f.Params, &v); err != nil {
			return nil, err
		}
		if legacy {
			dirs, err := session.RecentDirectories(s.cfg.AgentDir, limit(v.Limit, 10))
			return proto.DirsResult{Dirs: dirs}, err
		}
		dirs, err := s.logicalDirs(p.ctx)
		if v.Limit > 0 {
			dirs = dirs[:min(len(dirs), limit(v.Limit, 2000))]
		}
		return proto.DirsResult{Dirs: dirs, Discovery: s.scanState()}, err
	}
	result := proto.SessionsListResult{Sessions: []proto.SessionSummary{}}
	if !logical && !legacy {
		return result, nil
	}
	var v proto.SessionsListParams
	if err := decode(f.Params, &v); err != nil {
		return nil, err
	}
	if logical {
		return s.logicalList(p.ctx, v)
	}
	if v.Indexed || v.Query != "" || v.Source != "" {
		return nil, problem(proto.CodeBadRequest, "indexed lists require logicalSessionsV1")
	}
	rows, err := session.List(s.cfg.AgentDir, v.Cwd)
	if err != nil {
		return result, err
	}
	s.mu.Lock()
	byFile := map[string]proto.SessionInfo{}
	for _, info := range s.live {
		byFile[info.File] = info
	}
	s.mu.Unlock()
	for _, r := range rows {
		if err := s.checkFileAccess(p.ctx, r.Path); err != nil {
			continue
		}
		result.Total++
		if len(result.Sessions) >= limit(v.Limit, 200) {
			continue
		}
		i := byFile[r.Path]
		result.Sessions = append(result.Sessions, proto.SessionSummary{File: r.Path, NativeID: r.ID, Cwd: r.Cwd, Name: r.Name, FirstMessage: r.FirstMessage, Modified: r.Modified, ParentFile: r.ParentSession, Session: i.Session, Status: i.Status})
	}
	return result, nil
}

func (s *Server) directories(v proto.FSDirsParams) (any, error) {
	path := s.expandCwd(cmp.Or(v.Path, s.cfg.Cwd+"/"))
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

type fileQuery struct {
	id     uint64
	params proto.FSFilesParams
}

func needsFileRanking(v proto.FSFilesParams) bool { return v.Fuzzy && v.Query != "" }

// Every nonempty fuzzy query walks the same tree. Share an in-flight walk
// on this connection, but rank each tab's request independently.
func (s *Server) searchFiles(p *peer, f proto.Frame, cwd string) {
	v, ok := requestParams[proto.FSFilesParams](p, f)
	if !ok || p.ctx.Err() != nil {
		return
	}
	if v.Session == "" {
		cwd = s.expandCwd(v.Cwd)
	}
	if !filepath.IsAbs(cwd) {
		p.reply(f.ID, nil, problem(proto.CodeBadRequest, "expected absolute directory path"))
		return
	}
	if work := s.fileSearchJob(p, filepath.Clean(cwd), fileQuery{f.ID, v}); work != nil {
		go work()
	}
}

// Admission must not block a session actor or spawn a goroutine for each
// keystroke. A nil job means we joined a walk or already sent an error.
func (s *Server) fileSearchJob(p *peer, cwd string, query fileQuery) func() {
	v := query.params
	shared := needsFileRanking(v)
	if shared {
		p.fileMu.Lock()
		defer p.fileMu.Unlock()
		if waiting := p.fileQueries[cwd]; len(waiting) > 0 {
			if len(waiting) >= 16 {
				// Keep the newest keystrokes. Never silently drop an RPC.
				p.reply(waiting[0].id, nil, problem(proto.CodeBusy, "file search busy"))
				waiting = slices.Delete(waiting, 0, 1)
			}
			p.fileQueries[cwd] = append(waiting, query)
			return nil
		}
	}
	select {
	case s.fileSlots <- struct{}{}:
	default:
		p.reply(query.id, nil, problem(proto.CodeBusy, "file search busy"))
		return nil
	}
	queries := []fileQuery{query}
	if shared {
		maputil.Put(&p.fileQueries, cwd, queries)
	}
	return func() {
		defer func() { <-s.fileSlots }()
		paths, err := walkFiles(p.ctx, cwd, v)
		if shared {
			p.fileMu.Lock()
			queries = p.fileQueries[cwd]
			delete(p.fileQueries, cwd)
			p.fileMu.Unlock()
		}
		for _, q := range queries {
			if p.ctx.Err() != nil {
				return
			}
			if err != nil {
				p.reply(q.id, nil, err)
				continue
			}
			p.reply(q.id, fileResults(paths, q.params), nil)
		}
	}
}

// Walk relative to the selected root. DirFS follows a symlink naming that
// root, while WalkDir skips links encountered below it.
func walkFiles(ctx context.Context, cwd string, v proto.FSFilesParams) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	paths := []string{}
	count := 0
	all := needsFileRanking(v)
	var query string
	if !all {
		query = strings.ToLower(v.Query)
	}
	err := fs.WalkDir(os.DirFS(cwd), ".", func(path string, d fs.DirEntry, err error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if path == "." {
			if err == nil && !d.IsDir() {
				return problem(proto.CodeBadRequest, "not a directory")
			}
			return err
		}
		if err != nil {
			return nil
		}
		count++
		if count > 20000 {
			return fs.SkipAll
		}
		if d.IsDir() && slices.Contains([]string{".git", "node_modules", ".cache", ".venv"}, d.Name()) {
			return fs.SkipDir
		}
		if query == "" || strings.Contains(strings.ToLower(path), query) {
			if d.IsDir() {
				path += "/"
			}
			paths = append(paths, path)
			if !all && len(paths) >= limit(v.Limit, 80) {
				return fs.SkipAll
			}
		}
		return nil
	})
	return paths, err
}

// Rank before limiting so a strong match late in walk order survives.
func fileResults(paths []string, v proto.FSFilesParams) proto.FSFilesResult {
	if needsFileRanking(v) {
		paths = filematch.Top(paths, v.Query, limit(v.Limit, 80))
	}
	return proto.FSFilesResult{Files: paths, Fuzzy: v.Fuzzy}
}

// A logical request names an owner, not whoever next occupies the path.
// Keep that identity across the actor queue and native ACK.
type piMutationTarget struct {
	id     string
	key    driver.NativeKey
	scoped bool // negotiated native mutation, not a legacy file capability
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
	if _, _, err := s.verifyFileMember(s.ctx, file, target.id, target.key); err != nil {
		return err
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

// Actor-local vetoes in addition to the catalog and identity checks. The explicit
// file-only force option can stop a legacy prompt, never bypass routed debt.
func (h *handle) scopedMutationBusy(forceFile bool) bool {
	r := &h.routes
	return h.retired || h.phase == proto.PhaseStarting || h.phase == proto.PhaseStopping ||
		h.client != nil && h.phase != proto.PhaseLive || r.writer != nil || r.transition.Load() ||
		r.checkpoint != nil || r.bindingClosing() || r.legacySetting || r.hasDebt() || r.hasWork() ||
		!forceFile && h.busy()
}

// Decode once for both the logical and file paths. Only the dispatcher
// chooses the operation and resolves a logical session to a Pi file.
type sessionMutation struct {
	LogicalID, ArchivedID, File, Name, DeleteAll string
	Force                                        bool
	rename                                       bool
}

func (s *Server) mutate(p *peer, id uint64, v sessionMutation) {
	var err error
	if v.rename {
		if v.Name, err = nativeSessionName(v.Name); err != nil {
			p.reply(id, nil, err)
			return
		}
	}
	s.disk.Lock()
	var identity session.MutationIdentity
	var target piMutationTarget
	file := v.File
	if v.File, err = s.sessionPath(file, false); err == nil {
		identity, err = session.CaptureMutationIdentity(v.File)
	}
	if !v.rename && p.logical.Load() && errors.Is(err, os.ErrNotExist) && file == filepath.Clean(file) {
		s.disk.Unlock() // the logical reservation must precede the disk lock
		p.reply(id, nil, s.deleteMissingPiFile(p.ctx, file, v.LogicalID))
		return
	}
	if err == nil {
		target, err = s.piMutationTarget(p.ctx, v.File, v.LogicalID, p.logical.Load())
	}
	if err != nil {
		s.disk.Unlock()
		p.reply(id, nil, err)
		return
	}
	s.mu.Lock()
	h := s.files[v.File]
	if target.scoped && h == nil {
		h = s.byLogical[target.id]
	}
	s.mu.Unlock()
	if target.scoped && h != nil && h.usesController() {
		// File aliases must use the native actor's idle proof. Logical-open
		// reservations precede the disk lock.
		row, m, e := s.verifyFileMember(p.ctx, v.File, target.id, target.key)
		s.disk.Unlock()
		if e == nil {
			e = s.mutateLogicalPi(p.ctx, row, m, v.rename, v.Name)
		}
		p.reply(id, nil, e)
		return
	}
	defer s.disk.Unlock()
	if h == nil {
		err = s.mutateFile(v, target.key.ID, identity, target)
		if err == nil {
			s.changed()
		}
		p.reply(id, nil, err)
	} else if gone := problem(proto.CodeNotFound, "session closed"); !h.post(func() {
		h.admit(p, id, len(v.Name), gone, func() { h.mutateSelected(p, id, v, identity, target) })
	}) {
		p.reply(id, nil, gone)
	}
}

// Bind the edit to the file originally selected by this actor. Even a
// replacement with the same native ID must not receive the mutation.
func (h *handle) mutateSelected(p *peer, id uint64, v sessionMutation, identity session.MutationIdentity, target piMutationTarget) {
	reply := func(e error) { p.reply(id, nil, e) }
	if !target.scoped && h.legacyRestricted() {
		reply(logicalUnavailable("logical_session_required"))
		return
	}
	selected, err := h.selectedIdentity(identity)
	force := !v.rename && v.LogicalID == "" && v.Force
	busy := func() error { return problem(proto.CodeBusy, "writer busy") }
	switch {
	case err != nil:
		reply(err)
		return
	case target.id != "" && (h.state.ID != target.key.ID || h.logicalID != "" && h.logicalID != target.id):
		reply(logicalUnavailable("unverified_identity"))
		return
	case target.scoped && h.scopedMutationBusy(force):
		reply(busy())
		return
	}

	c, epoch := h.client, h.routes.epoch
	liveRename := v.rename && c != nil
	// Even legacy file renames must go through Pi while it owns the file.
	if liveRename && h.phase != proto.PhaseLive {
		reply(busy())
		return
	}
	checkIdle := !v.rename || liveRename && target.scoped
	commit := func(err error) {
		if err != nil {
			reply(err)
			return
		}
		if target.scoped && checkIdle && (c != h.client || epoch != h.routes.epoch || h.scopedMutationBusy(force)) {
			reply(busy())
			return
		}
		if liveRename {
			if err = h.s.verifyMutationTarget(v.File, target); err != nil {
				reply(err)
				return
			}
			h.command(p, id, pirpc.Rename(v.Name), true, func(json.RawMessage) (any, error) {
				if h.client != c || h.state.Name != v.Name {
					return nil, logicalUnavailable("rename_not_confirmed")
				}
				return nil, h.s.recordRename(v.File, target, v.Name)
			})
			return
		}
		mutate := func() {
			err := h.s.mutateFile(v, h.state.ID, selected, target)
			if err == nil {
				if v.rename {
					err = h.preview()
					h.publish()
				} else {
					h.retire("deleted")
				}
				h.s.changed()
			}
			reply(err)
		}
		if v.rename {
			mutate()
			return
		}
		if target.scoped && h.s.verifyMutationTarget(v.File, target) != nil {
			reply(busy())
			return
		}
		if !target.scoped && h.legacyRestricted() {
			reply(logicalUnavailable("logical_session_required"))
			return
		}
		// Nothing new starts on this handle while Pi exits. mutateFile checks
		// the index and the file again before it deletes.
		h.stop(func(err error) {
			if err == nil && h.retired {
				err = problem(proto.CodeNotFound, "session closed")
			}
			// The writer flushed and exited: bind to the grown, same file.
			if err == nil {
				selected, err = h.selectedIdentity(selected)
			}
			if err != nil {
				reply(err)
				return
			}
			mutate()
		})
	}
	if checkIdle {
		h.mayClose(force, commit)
	} else {
		commit(nil)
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

func (s *Server) mutateFile(v sessionMutation, id string, identity session.MutationIdentity, target piMutationTarget) error {
	if !v.rename && v.LogicalID != "" && s.index.CheckPiMutation(s.ctx, target.id, target.key) != nil {
		return logicalUnavailable("native_mutation_unavailable")
	}
	m, err := session.InspectSelectedMutationFile(v.File, id, identity)
	if err != nil {
		return err
	}
	if err = s.verifyMutationTarget(v.File, target); err != nil {
		return err
	}
	if v.rename {
		if err = m.Rename(v.Name); err != nil {
			return err
		}
		return s.recordRename(v.File, target, v.Name)
	}
	if err = m.Delete(); err != nil || target.id == "" {
		return err
	}
	return s.index.RecordPiDeletion(s.ctx, target.id, target.key)
}
