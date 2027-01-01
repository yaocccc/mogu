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
		s.mu.Lock()
		if s.ctx != nil && s.ctx.Err() != nil {
			s.mu.Unlock()
			work() // p.ctx is canceled, so work releases fileSlots and queued entries immediately.
			return
		}
		s.wg.Go(work)
		s.mu.Unlock()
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
		if query == "" || strings.Contains(strings.ToLower(path), query) {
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
func (s *Server) resolveFileTarget(ctx context.Context, file, expected string, importNew bool) (catalog.Logical, catalog.NativeRef, error) {
	row, member, err := s.fileMember(ctx, file, importNew && expected == "")
	if expected != "" && errors.Is(err, sql.ErrNoRows) {
		return catalog.Logical{}, catalog.NativeRef{}, logicalUnavailable("unverified_identity")
	}
	if err != nil {
		return catalog.Logical{}, catalog.NativeRef{}, err
	}
	if expected != "" && expected != row.ID {
		return catalog.Logical{}, catalog.NativeRef{}, logicalUnavailable("unverified_identity")
	}
	m, err := s.index.NativeRef(ctx, row.ID)
	if err != nil {
		return catalog.Logical{}, catalog.NativeRef{}, err
	}
	if !m.Present() || m.Instance != member.Instance || m.Key != member.Key || s.primaryFilePath(m) != file {
		return catalog.Logical{}, catalog.NativeRef{}, logicalUnavailable("unverified_identity")
	}
	return row, member, nil
}

func (s *Server) fileMutationTarget(ctx context.Context, file, expected string) (catalog.Logical, catalog.NativeRef, error) {
	row, member, err := s.resolveFileTarget(ctx, file, expected, true)
	if err != nil {
		return catalog.Logical{}, catalog.NativeRef{}, err
	}
	if !s.mutationWriterBlocked(member) {
		// A cold delivery fence gets a native evidence check under the logical
		// reservation, after confirmation. Never wait out a live writer here.
		err = s.index.CheckNativeMutation(ctx, row.ID, member.Key)
		if err == nil || errors.Is(err, catalog.ErrUnresolved) && s.openTargetHandle(row.ID, file) == nil {
			return row, member, nil
		}
	}
	return catalog.Logical{}, catalog.NativeRef{}, logicalUnavailable("native_mutation_unavailable")
}

func (s *Server) previewDeleteFile(ctx context.Context, v proto.SessionsDeleteParams) (proto.SessionsDeletePreviewResult, error) {
	file := v.File
	resolved, err := s.sessionPath(file, false)
	if errors.Is(err, os.ErrNotExist) && file == filepath.Clean(file) {
		return s.previewMissingFile(ctx, v)
	}
	if err != nil {
		return proto.SessionsDeletePreviewResult{}, err
	}
	v.File = resolved
	row, member, err := s.resolveFileTarget(ctx, v.File, v.LogicalID, false)
	if err != nil {
		if v.LogicalID == "" && errors.Is(err, sql.ErrNoRows) {
			// Unindexed file on disk cannot have cataloged subagents; never import on preview.
			return proto.SessionsDeletePreviewResult{}, nil
		}
		return proto.SessionsDeletePreviewResult{}, err
	}
	if h, logicalID := s.fileFirstHandle(v.File, row.ID); h != nil {
		if logicalID != row.ID || h.nativeRef.Key != member.Key {
			return proto.SessionsDeletePreviewResult{}, problem(proto.CodeBadRequest, "session file was replaced on disk; reopen it")
		}
	}
	return s.previewDeleteSession(ctx, v, catalog.Session{Logical: row, Native: member}, false)
}

func sessionName(name string) (string, error) {
	name = strings.TrimSpace(strings.NewReplacer("\r", " ", "\n", " ").Replace(name))
	if name == "" || len(name) > 4096 || strings.ContainsRune(name, 0) {
		return "", problem(proto.CodeBadRequest, "invalid session name")
	}
	return name, nil
}

// Actor-local vetoes in addition to the catalog and identity checks.
func (h *handle) scopedMutationBusy() bool {
	return h.mutationBlocked() || h.phase == proto.PhaseStarting || h.phase == proto.PhaseStopping ||
		h.routes.writer != nil
}

func (s *Server) deleteFile(p *peer, id uint64, v proto.SessionsDeleteParams) {
	var err error
	s.disk.Lock()
	var identity session.MutationIdentity
	var row catalog.Logical
	var member catalog.NativeRef
	file := v.File
	if v.File, err = s.sessionPath(file, false); err == nil {
		identity, err = session.CaptureMutationIdentity(v.File)
	}
	if errors.Is(err, os.ErrNotExist) && file == filepath.Clean(file) {
		s.disk.Unlock() // the logical reservation must precede the disk lock
		v.File = file
		result, err := s.deleteMissingFile(p.ctx, v)
		p.reply(id, result, err)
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
	h, logicalID := s.fileFirstHandle(v.File, row.ID)
	if h != nil {
		if logicalID != row.ID || h.nativeRef.Key != member.Key {
			s.disk.Unlock()
			p.reply(id, nil, problem(proto.CodeBadRequest, "session file was replaced on disk; reopen it"))
			return
		}
		// Don't queue another mutation behind a slow native command and
		// then apply it to the writer that happens to remain afterwards.
		if h.routes.mutating() {
			s.disk.Unlock()
			p.reply(id, nil, problem(proto.CodeBusy, "writer busy"))
			return
		}
		// File aliases must use the native actor's idle proof. Logical-open
		// reservations precede the disk lock.
		row, member, err = s.verifyFileMember(p.ctx, v.File, row.ID, member.Key)
	}
	s.disk.Unlock()
	var result any
	if err == nil {
		result, err = s.deleteSession(p.ctx, v, catalog.Session{Logical: row, Native: member}, &identity, false)
	}
	p.reply(id, result, err)
}
