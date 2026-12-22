package daemon

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/maputil"
	"github.com/yaocccc/mogu/internal/proto"
)

const (
	worktreeWriteTimeout = 15 * time.Second
	worktreeMaxRefs      = 200
)

func problemReason(code, reason, msg string) error {
	return &proto.Error{Code: code, Reason: reason, Message: msg}
}

func (s *Server) removeWorktreesTemp() {
	s.worktreesMu.Lock()
	defer s.worktreesMu.Unlock()
	if s.worktreesTemp != "" {
		_ = os.RemoveAll(s.worktreesTemp)
		s.worktreesTemp = ""
	}
}

func (s *Server) lockWorktreeRepo(commonDir string) func() {
	s.worktreesMu.Lock()
	mu := s.worktreeLocks[commonDir]
	if mu == nil {
		mu = &sync.Mutex{}
		maputil.Put(&s.worktreeLocks, commonDir, mu)
	}
	s.worktreesMu.Unlock()
	mu.Lock()
	return mu.Unlock
}

// worktreeBase creates and returns the managed root for Git worktrees:
// WorktreeRoot if configured, else StateDir/worktrees, else a private temp
// directory removed on Close.
func (s *Server) worktreeBase() (string, error) {
	s.worktreesMu.Lock()
	defer s.worktreesMu.Unlock()

	var root string
	switch {
	case s.cfg.WorktreeRoot != "":
		if !validWorktreeRootConfig(s.cfg.WorktreeRoot) {
			return "", problem(proto.CodeBadRequest, "invalid worktree root")
		}
		root = s.expandCwd(s.cfg.WorktreeRoot)
		if !filepath.IsAbs(root) || root == "/" || (s.info.Home != "" && filepath.Clean(root) == filepath.Clean(s.info.Home)) {
			return "", problem(proto.CodeBadRequest, "invalid worktree root")
		}
		root = filepath.Clean(root)
	case s.cfg.StateDir != "":
		dir, err := filepath.Abs(s.cfg.StateDir)
		if err != nil {
			return "", err
		}
		root = filepath.Join(dir, "worktrees")
	default:
		if s.worktreesTemp == "" {
			dir, err := os.MkdirTemp("", "mogu-worktrees-*")
			if err != nil {
				return "", err
			}
			s.worktreesTemp = evalOrClean(dir)
		}
		return s.worktreesTemp, nil
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return "", err
	}
	st, err := os.Lstat(root)
	if err != nil {
		return "", err
	}
	if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
		return "", problem(proto.CodeBadRequest, "worktree root must be a private directory, not a symlink")
	}
	return evalOrClean(root), nil
}

func sanitizeSlug(raw string, maxLen int, fallback string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range raw {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '.':
			b.WriteRune(r)
			prevDash = false
		default:
			if b.Len() > 0 && !prevDash {
				b.WriteByte('-')
				prevDash = true
			}
		}
		if b.Len() >= maxLen {
			break
		}
	}
	s := strings.Trim(b.String(), "-.")
	if s == "" || s == "." || s == ".." {
		return fallback
	}
	return s
}

func repoNamespace(repoRoot, commonDir string) string {
	sum := sha256.Sum256([]byte(commonDir))
	slug := sanitizeSlug(filepath.Base(repoRoot), 32, "repo")
	return slug + "-" + hex.EncodeToString(sum[:4])
}

func worktreeSlug(branch string) string {
	return sanitizeSlug(strings.TrimPrefix(branch, "mogu/"), 48, "worktree")
}

func strictManagedChild(managedBase, repoKey, slug string) (string, error) {
	if repoKey == "" || slug == "" || strings.ContainsAny(repoKey, `/\`) || strings.ContainsAny(slug, `/\`) {
		return "", problem(proto.CodeBadRequest, "invalid managed worktree path")
	}
	target := filepath.Join(managedBase, repoKey, slug)
	rel, err := filepath.Rel(managedBase, target)
	if err != nil || !filepath.IsLocal(rel) || rel != filepath.Join(repoKey, slug) {
		return "", problem(proto.CodeBadRequest, "worktree path escapes managed root")
	}
	return target, nil
}

func evalOrClean(path string) string {
	path = filepath.Clean(path)
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return filepath.Clean(real)
	}
	return path
}

// gitEntry is one record of `git worktree list --porcelain`.
type gitEntry struct {
	path, head, branch               string
	detached, bare, locked, prunable bool
}

// repoInfo describes the repository containing a directory. prefix is the
// directory's repo-relative subdirectory ("" at the repository root).
type repoInfo struct {
	isGit     bool
	commonDir string
	repoKey   string
	prefix    string
	canCreate bool
	entries   []gitEntry
}

func (s *Server) inspectRepo(parent context.Context, cwd string) repoInfo {
	ctx, cancel := context.WithTimeout(parent, gitQueryTimeout)
	defer cancel()
	out, cut, err := gitQuery(ctx, cwd, "rev-parse", "--path-format=absolute", "--git-common-dir", "--is-bare-repository", "--show-prefix")
	if err != nil || cut {
		return repoInfo{}
	}
	lines := strings.Split(strings.TrimRight(string(out), "\r\n"), "\n")
	if len(lines) < 2 || strings.TrimSpace(lines[1]) == "true" {
		return repoInfo{} // bare repositories have no project directory
	}
	info := repoInfo{isGit: true, commonDir: evalOrClean(strings.TrimSpace(lines[0]))}
	if len(lines) >= 3 {
		info.prefix = strings.Trim(strings.TrimSpace(lines[2]), "/")
	}
	wtOut, wtCut, wtErr := gitQuery(ctx, cwd, "worktree", "list", "--porcelain")
	if wtErr != nil || wtCut {
		return repoInfo{}
	}
	info.entries = parseGitWorktreeList(wtOut)
	if len(info.entries) == 0 {
		return repoInfo{}
	}
	info.repoKey = repoNamespace(info.entries[0].path, info.commonDir)
	_, _, headErr := gitQuery(ctx, cwd, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	info.canCreate = headErr == nil
	return info
}

// targetCwd is the directory a session uses inside a worktree: the
// worktree root plus the project's repo subdirectory. The second result is
// the reason it is unusable.
func targetCwd(e gitEntry, prefix string) (string, string) {
	if e.prunable {
		return "", "missing"
	}
	dir := filepath.Join(e.path, filepath.FromSlash(prefix))
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		if prefix == "" {
			return "", "missing"
		}
		return "", "no_subdir"
	}
	return dir, ""
}

func parseGitWorktreeList(data []byte) []gitEntry {
	var out []gitEntry
	var cur *gitEntry
	flush := func() {
		if cur != nil && cur.path != "" {
			out = append(out, *cur)
		}
		cur = nil
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		line = strings.TrimRight(line, "\r")
		switch {
		case line == "":
			flush()
		case strings.HasPrefix(line, "worktree "):
			flush()
			cur = &gitEntry{path: filepath.Clean(strings.TrimPrefix(line, "worktree "))}
		case cur == nil:
		case strings.HasPrefix(line, "HEAD "):
			if h := strings.TrimSpace(strings.TrimPrefix(line, "HEAD ")); isGitHash(h) && strings.Trim(h, "0") != "" {
				cur.head = h[:min(8, len(h))]
			}
		case strings.HasPrefix(line, "branch "):
			cur.branch = strings.TrimPrefix(strings.TrimSpace(strings.TrimPrefix(line, "branch ")), "refs/heads/")
		case line == "detached":
			cur.detached = true
		case line == "bare":
			cur.bare = true
		case line == "locked" || strings.HasPrefix(line, "locked "):
			cur.locked = true
		case line == "prunable" || strings.HasPrefix(line, "prunable "):
			cur.prunable = true
		}
	}
	flush()
	return out
}

func (info repoInfo) checkedOut() map[string]string {
	m := make(map[string]string, len(info.entries))
	for _, e := range info.entries {
		if e.branch != "" && !e.prunable {
			m[e.branch] = e.path
		}
	}
	return m
}

func readGitRefs(ctx context.Context, cwd, current string, checkedOut map[string]string) []proto.GitRef {
	// Full %(refname) avoids the "heads/<name>" disambiguation of short names.
	out, _, err := gitQuery(ctx, cwd, "for-each-ref", "--sort=-committerdate",
		fmt.Sprintf("--count=%d", worktreeMaxRefs), "--format=%(refname)", "refs/heads", "refs/remotes")
	if err != nil {
		return nil
	}
	var refs []proto.GitRef
	seenCurrent := false
	for full := range strings.SplitSeq(string(out), "\n") {
		full = strings.TrimRight(full, "\r")
		if full == "" || strings.HasSuffix(full, "/HEAD") {
			continue
		}
		r := proto.GitRef{Ref: full}
		switch {
		case strings.HasPrefix(full, "refs/heads/"):
			r.Name, r.Kind = strings.TrimPrefix(full, "refs/heads/"), "local"
			r.Current = r.Name == current
			r.CheckedOutAt = checkedOut[r.Name]
			seenCurrent = seenCurrent || r.Current
		case strings.HasPrefix(full, "refs/remotes/"):
			r.Name, r.Kind = strings.TrimPrefix(full, "refs/remotes/"), "remote"
		default:
			continue
		}
		if r.Name != "" {
			refs = append(refs, r)
		}
	}
	// The checked-out branch is the default base: never let the limit drop it.
	if current != "" && !seenCurrent {
		refs = append(refs, proto.GitRef{Ref: "refs/heads/" + current, Name: current, Kind: "local", Current: true, CheckedOutAt: checkedOut[current]})
	}
	slices.SortStableFunc(refs, func(a, b proto.GitRef) int {
		rank := func(r proto.GitRef) int {
			switch {
			case r.Current:
				return 0
			case r.Kind == "local":
				return 1
			}
			return 2
		}
		return cmp.Compare(rank(a), rank(b))
	})
	return refs[:min(len(refs), worktreeMaxRefs)]
}

func (s *Server) gitWorktrees(ctx context.Context, v proto.FSGitWorktreesParams) (proto.FSGitWorktreesResult, error) {
	cwd, err := s.existingDirectory(v.Cwd)
	if err != nil {
		return proto.FSGitWorktreesResult{}, err
	}
	info := s.inspectRepo(ctx, cwd)
	if !info.isGit {
		return proto.FSGitWorktreesResult{}, nil
	}
	res := proto.FSGitWorktreesResult{IsGit: true, CanCreate: info.canCreate}
	if !info.canCreate {
		res.CannotReason = "unborn_head"
	}
	project := evalOrClean(cwd)
	for _, e := range info.entries {
		if e.bare {
			continue
		}
		dir, unavailable := targetCwd(e, info.prefix)
		res.Worktrees = append(res.Worktrees, proto.GitWorktree{
			Path: e.path, Cwd: dir, Branch: e.branch, Head: e.head, Locked: e.locked,
			Unavailable: unavailable, Current: dir != "" && evalOrClean(dir) == project,
		})
	}
	qctx, cancel := context.WithTimeout(ctx, gitQueryTimeout)
	defer cancel()
	var current string
	// Read the full symbolic ref: --short turns a branch sharing a tag name into "heads/<name>".
	if out, cut, err := gitQuery(qctx, cwd, "symbolic-ref", "--quiet", "HEAD"); err == nil && !cut {
		current = strings.TrimPrefix(strings.TrimSpace(string(out)), "refs/heads/")
	}
	switch {
	case current != "":
		res.DefaultBase = "refs/heads/" + current
	case info.canCreate:
		res.DefaultBase = "HEAD"
	}
	res.Refs = readGitRefs(qctx, cwd, current, info.checkedOut())
	return res, nil
}

func validGitArg(raw string) bool {
	return raw != "" && !strings.HasPrefix(raw, "-") && utf8.ValidString(raw) && !strings.ContainsFunc(raw, unicode.IsControl)
}

func generateAutoBranch() string {
	var b [2]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("mogu/%s-%s", time.Now().Format("20060102"), hex.EncodeToString(b[:]))
}

func gitWrite(ctx context.Context, cwd string, args ...string) error {
	argv := append([]string{"-c", "core.fsmonitor=false", "-c", "gc.auto=0", "-C", cwd}, args...)
	cmd := exec.CommandContext(ctx, "git", argv...)
	cmd.Env = gitEnvironment()
	if observe := gitQueryObserver.Load(); observe != nil {
		(*observe)(args)
	}
	cmd.Stdout = &cappedGitOutput{limit: 4096}
	cmd.Stderr = &cappedGitOutput{limit: 4096}
	cmd.WaitDelay = 250 * time.Millisecond
	return cmd.Run()
}

func gitCommit(ctx context.Context, cwd, ref string) string {
	out, cut, err := gitQuery(ctx, cwd, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	if err != nil || cut {
		return ""
	}
	if oid := strings.TrimSpace(string(out)); isGitHash(oid) {
		return oid
	}
	return ""
}

// resolveGitBase accepts HEAD, a full ref or, for third-party clients, a
// short branch name, preferring branches over a colliding tag.
func resolveGitBase(ctx context.Context, cwd, base string) (string, error) {
	base = cmp.Or(base, "HEAD")
	if !validGitArg(base) {
		return "", problemReason(proto.CodeBadRequest, "invalid_base_ref", "invalid base reference")
	}
	candidates := []string{base}
	if base != "HEAD" && !strings.HasPrefix(base, "refs/") {
		candidates = []string{"refs/heads/" + base, "refs/remotes/" + base, base}
	}
	for _, c := range candidates {
		if gitCommit(ctx, cwd, c) != "" {
			return c, nil
		}
	}
	return "", problemReason(proto.CodeNotFound, "invalid_base_ref", "base branch or commit not found")
}

func gitRefHasDir(ctx context.Context, cwd, ref, prefix string) bool {
	if prefix == "" {
		return true
	}
	out, cut, err := gitQuery(ctx, cwd, "cat-file", "-t", ref+":"+prefix)
	return err == nil && !cut && strings.TrimSpace(string(out)) == "tree"
}

// gitWorktreeAdd checks out Branch in a new managed worktree: an existing
// unattached local branch is checked out, otherwise Branch (or an automatic
// name) is created from Base.
func (s *Server) gitWorktreeAdd(parent context.Context, v proto.FSGitWorktreeAddParams) (proto.FSGitWorktreeAddResult, error) {
	cwd, err := s.existingDirectory(v.Cwd)
	if err != nil {
		return proto.FSGitWorktreeAddResult{}, err
	}
	info := s.inspectRepo(parent, cwd)
	if !info.isGit {
		return proto.FSGitWorktreeAddResult{}, problemReason(proto.CodeBadRequest, "not_git_repo", "directory is not a Git repository")
	}
	if !info.canCreate {
		return proto.FSGitWorktreeAddResult{}, problemReason(proto.CodeBadRequest, "unborn_head", "repository has no commits yet")
	}
	unlock := s.lockWorktreeRepo(info.commonDir)
	defer unlock()
	// Re-inspect under the lock so checkout checks see concurrent additions.
	info = s.inspectRepo(parent, cwd)
	managedBase, err := s.worktreeBase()
	if err != nil {
		return proto.FSGitWorktreeAddResult{}, err
	}

	ctx, cancel := context.WithTimeout(parent, worktreeWriteTimeout)
	defer cancel()
	branch := strings.TrimSpace(v.Branch)
	create, base, baseOID := true, "", ""
	switch {
	case branch == "":
		for range 8 {
			if c := generateAutoBranch(); gitCommit(ctx, cwd, "refs/heads/"+c) == "" {
				branch = c
				break
			}
		}
		if branch == "" {
			return proto.FSGitWorktreeAddResult{}, problemReason(proto.CodeConflict, "branch_exists", "could not allocate an unused branch name")
		}
	case !validGitArg(branch):
		return proto.FSGitWorktreeAddResult{}, problemReason(proto.CodeBadRequest, "invalid_branch", "invalid Git branch name")
	default:
		if _, _, err := gitQuery(ctx, cwd, "check-ref-format", "--branch", branch); err != nil {
			return proto.FSGitWorktreeAddResult{}, problemReason(proto.CodeBadRequest, "invalid_branch", "invalid Git branch name")
		}
		if gitCommit(ctx, cwd, "refs/heads/"+branch) != "" {
			if info.checkedOut()[branch] != "" {
				return proto.FSGitWorktreeAddResult{}, problemReason(proto.CodeConflict, "branch_checked_out", "branch is already checked out in another worktree")
			}
			create = false
		}
	}
	checkRef := "refs/heads/" + branch
	if create {
		if base, err = resolveGitBase(ctx, cwd, v.Base); err != nil {
			return proto.FSGitWorktreeAddResult{}, err
		}
		checkRef, baseOID = base, gitCommit(ctx, cwd, base)
	}
	if !gitRefHasDir(ctx, cwd, checkRef, info.prefix) {
		return proto.FSGitWorktreeAddResult{}, problemReason(proto.CodeConflict, "missing_subdir", "target branch does not contain project subdirectory "+info.prefix)
	}

	var target string
	for i := 1; i <= 32 && target == ""; i++ {
		slug := worktreeSlug(branch)
		if i > 1 {
			slug = fmt.Sprintf("%s-%d", slug, i)
		}
		candidate, err := strictManagedChild(managedBase, info.repoKey, slug)
		if err != nil {
			return proto.FSGitWorktreeAddResult{}, err
		}
		if _, err := os.Lstat(candidate); errors.Is(err, os.ErrNotExist) {
			target = candidate
		}
	}
	if target == "" {
		return proto.FSGitWorktreeAddResult{}, problemReason(proto.CodeConflict, "path_exists", "managed worktree path already exists")
	}
	if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		return proto.FSGitWorktreeAddResult{}, err
	}
	args := []string{"worktree", "add", "--", target, branch}
	if create {
		args = []string{"worktree", "add", "-b", branch, "--", target, base}
	}
	if gitWrite(ctx, cwd, args...) != nil {
		return proto.FSGitWorktreeAddResult{}, problemReason(proto.CodeBackend, "worktree_failed", "failed to create Git worktree")
	}
	target = evalOrClean(target)
	entry := gitEntry{path: target, branch: branch}
	dir, _ := targetCwd(entry, info.prefix)
	if dir == "" {
		// A sparse checkout can omit the subdirectory. Roll back only what
		// this call created, and report anything that could not be removed.
		var left []string
		if gitWrite(ctx, cwd, "worktree", "remove", "--force", "--", target) != nil {
			left = append(left, "worktree "+target)
			if create {
				left = append(left, "branch "+branch)
			}
		} else if create && (baseOID == "" || gitWrite(ctx, cwd, "update-ref", "-d", "refs/heads/"+branch, baseOID) != nil) {
			left = append(left, "branch "+branch)
		}
		msg := "worktree does not contain project subdirectory " + info.prefix
		if len(left) > 0 {
			msg += " (left behind: " + strings.Join(left, ", ") + ")"
		}
		return proto.FSGitWorktreeAddResult{}, problemReason(proto.CodeConflict, "missing_subdir", msg)
	}
	wt := proto.GitWorktree{Path: target, Cwd: dir, Branch: branch}
	if out, cut, err := gitQuery(ctx, target, "rev-parse", "--short=8", "HEAD"); err == nil && !cut {
		if h := strings.TrimSpace(string(out)); isGitHash(h) {
			wt.Head = h
		}
	}
	return proto.FSGitWorktreeAddResult{Worktree: wt, Cwd: dir}, nil
}

// verifyWorktreeTarget checks that cwd is still an active worktree directory
// of project's repository, with the same repo subdirectory. A path can be
// removed and reused by an unrelated repository while a draft waits.
func (s *Server) verifyWorktreeTarget(ctx context.Context, project, cwd string) error {
	mismatch := problemReason(proto.CodeConflict, "worktree_mismatch", "target worktree is no longer valid for this project")
	projDir, err := s.existingDirectory(project)
	if err != nil {
		return mismatch
	}
	p, t := s.inspectRepo(ctx, projDir), s.inspectRepo(ctx, cwd)
	if !p.isGit || !t.isGit || p.commonDir != t.commonDir || p.prefix != t.prefix {
		return mismatch
	}
	want := evalOrClean(cwd)
	for _, e := range p.entries {
		if dir, _ := targetCwd(e, p.prefix); !e.bare && dir != "" && evalOrClean(dir) == want {
			return nil
		}
	}
	return mismatch
}

// sessionWorktree labels a session that runs outside its project directory.
// The label is the worktree directory name: cwd without the trailing path
// components it shares with the project (its repo subdirectory).
func sessionWorktree(cwd, project string, checkExists bool) *proto.SessionWorktree {
	if cwd == "" || project == "" || filepath.Clean(cwd) == filepath.Clean(project) {
		return nil
	}
	c := strings.Split(strings.Trim(filepath.ToSlash(filepath.Clean(cwd)), "/"), "/")
	p := strings.Split(strings.Trim(filepath.ToSlash(filepath.Clean(project)), "/"), "/")
	for len(c) > 1 && len(p) > 1 && c[len(c)-1] == p[len(p)-1] {
		c, p = c[:len(c)-1], p[:len(p)-1]
	}
	w := &proto.SessionWorktree{Label: c[len(c)-1]}
	if checkExists {
		if st, err := os.Stat(cwd); err != nil || !st.IsDir() {
			w.Removed = true
		}
	}
	return w
}
