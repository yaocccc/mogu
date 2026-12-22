package daemon

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/filematch"
	"github.com/yaocccc/mogu/internal/maputil"
	"github.com/yaocccc/mogu/internal/proto"
)

func (s *Server) sessionPath(path string, missingOK bool) (string, error) {
	_, d, ok := s.primaryFileInstance()
	if !ok {
		return "", logicalUnavailable("not_primary_store")
	}
	return d.SessionPath(path, missingOK)
}

func limit(n, d int) int {
	if n <= 0 {
		return d
	}
	return min(n, 2000)
}

func (s *Server) sessions(p *peer, f proto.Frame) (any, error) {
	if f.Method == proto.MethodSessionsDirs {
		var v proto.DirsParams
		if err := decode(f.Params, &v); err != nil {
			return nil, err
		}
		dirs, err := s.logicalDirs(p.ctx)
		if v.Limit > 0 {
			dirs = dirs[:min(len(dirs), limit(v.Limit, 2000))]
		}
		return proto.DirsResult{Dirs: dirs, Discovery: s.scanState()}, err
	}
	var v proto.SessionsListParams
	if err := decode(f.Params, &v); err != nil {
		return nil, err
	}
	return s.logicalList(p.ctx, v)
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

// containsFold reports whether strings.ToLower(s) contains lowerQuery without
// allocating when both strings are ASCII.
func containsFold(s, lowerQuery string) bool {
	if lowerQuery == "" {
		return true
	}
	if len(s) < len(lowerQuery) {
		return false
	}
	ascii := true
	for i := 0; i < len(lowerQuery); i++ {
		if lowerQuery[i] >= 0x80 {
			ascii = false
			break
		}
	}
	if ascii {
		for i := 0; i < len(s); i++ {
			if s[i] >= 0x80 {
				ascii = false
				break
			}
		}
	}
	if !ascii {
		return strings.Contains(strings.ToLower(s), lowerQuery)
	}
	first := lowerQuery[0]
	limit := len(s) - len(lowerQuery)
	for i := 0; i <= limit; i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != first {
			continue
		}
		matched := true
		for j := 1; j < len(lowerQuery); j++ {
			b := s[i+j]
			if b >= 'A' && b <= 'Z' {
				b += 'a' - 'A'
			}
			if b != lowerQuery[j] {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}

// Walk relative to the selected root. DirFS follows a symlink naming that
// root, while WalkDir skips links encountered below it.
func walkFiles(ctx context.Context, cwd string, v proto.FSFilesParams) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	count := 0
	all := needsFileRanking(v)
	maxOut := limit(v.Limit, 80)
	initialCap := min(maxOut, 256)
	if all {
		initialCap = 1024
	}
	paths := make([]string, 0, initialCap)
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
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", ".cache", ".venv":
				return fs.SkipDir
			}
		}
		if query == "" || containsFold(path, query) {
			if d.IsDir() {
				path += "/"
			}
			paths = append(paths, path)
			if !all && len(paths) >= maxOut {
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
func (s *Server) fileMutationTarget(ctx context.Context, file, expected string) (catalog.Logical, catalog.Member, error) {
	row, member, err := s.fileMember(ctx, file, expected == "")
	if expected != "" && errors.Is(err, sql.ErrNoRows) {
		return catalog.Logical{}, catalog.Member{}, logicalUnavailable("unverified_identity")
	}
	if err != nil {
		return catalog.Logical{}, catalog.Member{}, err
	}
	if expected != "" && expected != row.ID {
		return catalog.Logical{}, catalog.Member{}, logicalUnavailable("unverified_identity")
	}
	m, err := s.index.CurrentMember(ctx, row.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return catalog.Logical{}, catalog.Member{}, logicalUnavailable("unverified_identity")
	}
	if err != nil {
		return catalog.Logical{}, catalog.Member{}, err
	}
	if m.Instance != member.Instance || m.Key != member.Key || s.primaryFilePath(m) != file {
		return catalog.Logical{}, catalog.Member{}, logicalUnavailable("unverified_identity")
	}
	if s.mutationWriterBlocked(member) || s.index.CheckNativeMutation(ctx, row.ID, member.Key) != nil {
		return catalog.Logical{}, catalog.Member{}, logicalUnavailable("native_mutation_unavailable")
	}
	return row, member, nil
}

func nativeSessionName(name string) (string, error) {
	name = strings.TrimSpace(strings.NewReplacer("\r", " ", "\n", " ").Replace(name))
	if name == "" || len(name) > 4096 || strings.ContainsRune(name, 0) {
		return "", problem(proto.CodeBadRequest, "invalid session name")
	}
	return name, nil
}

// Actor-local vetoes in addition to the catalog and identity checks.
func (h *handle) scopedMutationBusy() bool {
	r := &h.routes
	return h.retired || h.phase == proto.PhaseStarting || h.phase == proto.PhaseStopping ||
		r.writer != nil || r.transition.Load() ||
		r.writeFenced() || r.nativeMutationPending || r.hasDebt() || r.hasWork() ||
		h.busy()
}

// Decode once for both the logical and file paths. Only the dispatcher
// chooses the operation and resolves a logical session to a native file.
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
	var row catalog.Logical
	var member catalog.Member
	file := v.File
	if v.File, err = s.sessionPath(file, false); err == nil {
		identity, err = session.CaptureMutationIdentity(v.File)
	}
	if !v.rename && errors.Is(err, os.ErrNotExist) && file == filepath.Clean(file) {
		s.disk.Unlock() // the logical reservation must precede the disk lock
		p.reply(id, nil, s.deleteMissingFile(p.ctx, file, v.LogicalID))
		return
	}
	if err == nil {
		row, member, err = s.fileMutationTarget(p.ctx, v.File, v.LogicalID)
	}
	if err != nil {
		s.disk.Unlock()
		p.reply(id, nil, err)
		return
	}
	s.mu.Lock()
	h := s.files[v.File]
	if h == nil {
		h = s.byLogical[row.ID]
	}
	var logicalID string
	if h != nil {
		logicalID = h.logicalID
	}
	s.mu.Unlock()
	if h != nil {
		if logicalID != row.ID || h.coldMember.Key != member.Key {
			s.disk.Unlock()
			p.reply(id, nil, problem(proto.CodeBadRequest, "session file was replaced on disk; reopen it"))
			return
		}
		// Don't queue another mutation behind a slow native command and
		// then apply it to the writer that happens to remain afterwards.
		if h.routes.transition.Load() {
			s.disk.Unlock()
			p.reply(id, nil, problem(proto.CodeBusy, "writer busy"))
			return
		}
		// File aliases must use the native actor's idle proof. Logical-open
		// reservations precede the disk lock.
		row, member, err = s.verifyFileMember(p.ctx, v.File, row.ID, member.Key)
	}
	s.disk.Unlock()
	if err == nil {
		err = s.mutateLogicalFile(p.ctx, row, member, v.rename, v.Name, &identity)
	}
	p.reply(id, nil, err)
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
	h.selected = st
	return session.SelectedMutationIdentity(h.file, st), nil
}
