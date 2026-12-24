package daemon

import (
	"cmp"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/proto"
)

const maxProjectWorktrees = 1 + 256 // project plus linked checkouts
const worktreeReadTimeout = 5 * time.Second

// Keep both filesystem checks and Git off the request reader. An admitted
// checkout belongs to the daemon: losing the connection must not abort it.
func (s *Server) requestWorktrees(p *peer, f proto.Frame) {
	slots, parent, timeout := s.treeReads, p.ctx, worktreeReadTimeout
	if f.Method == proto.MethodWorktreesCreate {
		slots, parent, timeout = s.treeWrite, s.ctx, 60*time.Second
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil {
		return
	}
	select {
	case slots <- struct{}{}:
	default:
		p.reply(f.ID, nil, problem(proto.CodeBusy, "worktree operation busy"))
		return
	}
	s.wg.Go(func() {
		ctx, cancel := context.WithTimeout(parent, timeout)
		defer cancel()
		var result any
		var err error
		if f.Method == proto.MethodWorktreesCreate {
			var v proto.WorktreeCreateParams
			if err = decode(f.Params, &v); err == nil {
				result, err = createWorktree(ctx, s.cfg.StateDir, v)
			}
		} else {
			var v proto.WorktreesListParams
			if err = decode(f.Params, &v); err == nil {
				var project worktreeProject
				project, err = inspectWorktrees(ctx, v.Cwd)
				if len(project.Worktrees) > 0 {
					project.DefaultDir = defaultWorktreeDir(s.cfg.StateDir)
				}
				result = project.WorktreesListResult
			}
		}
		<-slots
		p.reply(f.ID, result, err)
	})
}

// Unlike status queries, these commands can check out files. Disable hooks,
// user/system config, transports and implicit fetches even in child Git commands.
// Never forward stderr, partial output or exec errors to the client.
func worktreeGit(ctx context.Context, cwd string, args ...string) (string, error) {
	argv := []string{"-C", cwd, "-c", "core.hooksPath=" + os.DevNull, "-c", "core.fsmonitor=false",
		"-c", "gc.auto=0", "-c", "submodule.recurse=false",
		// Config-based hooks are independent of core.hooksPath.
		"-c", "hook.reference-transaction.enabled=false", "-c", "hook.post-index-change.enabled=false",
		"-c", "hook.post-checkout.enabled=false"}
	cmd := exec.CommandContext(ctx, "git", append(argv, args...)...)
	cmd.Env = append(gitEnvironment(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=")
	out := &cappedGitOutput{limit: 2 << 20}
	cmd.Stdout = out
	cmd.WaitDelay = 250 * time.Millisecond
	if err := cmd.Run(); err != nil {
		return "", err
	}
	if out.truncated {
		return "", errors.New("worktree output too large")
	}
	return out.buf.String(), nil
}

func gitExited(err error, code int) bool {
	e, ok := errors.AsType[*exec.ExitError](err)
	return ok && e.ExitCode() == code
}

type worktreeProject struct {
	proto.WorktreesListResult
	registered []string // includes bare and stale entries; never reuse their paths
}

func checkoutMarker(root string) bool {
	i, err := os.Lstat(filepath.Join(root, ".git"))
	return err == nil && (i.IsDir() || i.Mode().IsRegular())
}

// Check the checkout root and identify its shared administration directory and
// per-worktree gitdir path in a single Git invocation when neither path
// contains an embedded newline (falling back to two separate calls otherwise).
func inspectCheckout(ctx context.Context, root string) (common, gitdir string, err error) {
	out, e := worktreeGit(ctx, root, "rev-parse", "--is-inside-work-tree", "--show-prefix", "--path-format=absolute", "--git-common-dir", "--git-path", "gitdir")
	if gitExited(e, 128) {
		return "", "", nil
	}
	if e != nil {
		return "", "", problem(proto.CodeBackend, "cannot inspect project checkout")
	}
	rest, ok := strings.CutPrefix(out, "true\n\n")
	if !ok {
		return "", "", nil
	}
	if strings.Count(rest, "\n") == 2 {
		c, g, _ := strings.Cut(rest, "\n")
		return c, strings.TrimSuffix(g, "\n"), nil
	}
	// At least one path contains a literal newline; query each path separately.
	common, err = checkoutCommonDir(ctx, root)
	return common, "", err
}

// Check the checkout root and identify its shared administration directory in
// one invocation. The path comes last because it may contain newlines.
func checkoutCommonDir(ctx context.Context, root string) (string, error) {
	out, err := worktreeGit(ctx, root, "rev-parse", "--is-inside-work-tree", "--show-prefix", "--path-format=absolute", "--git-common-dir")
	if gitExited(err, 128) {
		return "", nil
	}
	if err != nil {
		return "", problem(proto.CodeBackend, "cannot inspect project checkout")
	}
	dir, ok := strings.CutPrefix(out, "true\n\n")
	if !ok {
		return "", nil
	}
	return strings.TrimSuffix(dir, "\n"), nil
}

// A copied .git file can name another checkout in the same repository.
// Ask Git for the per-worktree backlink rather than guessing an admin path
// from the checkout name. One admin directory can point back to only one root.
func checkoutBacklink(ctx context.Context, root, gitdirPath, common, main string) (bool, error) {
	if filepath.Join(root, ".git") == common {
		return root == main, nil
	}
	path := gitdirPath
	if path == "" {
		out, err := worktreeGit(ctx, root, "rev-parse", "--path-format=absolute", "--git-path", "gitdir")
		if err != nil {
			return false, problem(proto.CodeBackend, "cannot inspect worktree identity")
		}
		path = strings.TrimSuffix(out, "\n")
	}
	if !filepath.IsAbs(path) {
		return false, problem(proto.CodeBackend, "invalid worktree identity")
	}
	admin := filepath.Dir(path)
	if admin == common || root == main {
		return admin == common && root == main, nil
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 64<<10 {
		return false, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false, nil
	}
	marker := strings.TrimSuffix(string(data), "\n")
	if !filepath.IsAbs(marker) { // Git also supports relative worktree links.
		marker = filepath.Join(admin, marker)
	}
	return marker == filepath.Join(root, ".git"), nil
}

func resolveWorktreeCandidates(ctx context.Context, cwd string) (p worktreeProject, root, common, rootGitdir string, err error) {
	p = worktreeProject{WorktreesListResult: proto.WorktreesListResult{Worktrees: []proto.Worktree{}}}
	if !filepath.IsAbs(cwd) {
		return p, "", "", "", problem(proto.CodeBadRequest, "absolute project directory required")
	}
	root, err = filepath.EvalSymlinks(cwd)
	if errors.Is(err, os.ErrNotExist) {
		return p, "", "", "", problem(proto.CodeNotFound, "project directory not found")
	}
	if info, statErr := os.Stat(root); err != nil || statErr != nil || !info.IsDir() {
		return p, "", "", "", problem(proto.CodeBadRequest, "invalid project directory")
	}
	// No upward discovery from a subdirectory or Git administrative path.
	if !checkoutMarker(root) {
		return p, root, "", "", nil
	}
	common, rootGitdir, err = inspectCheckout(ctx, root)
	if err != nil || common == "" {
		return p, root, common, rootGitdir, err
	}
	data, err := worktreeGit(ctx, root, "worktree", "list", "--porcelain", "-z")
	if err != nil || !strings.HasSuffix(data, "\x00\x00") {
		return p, root, common, rootGitdir, problem(proto.CodeBackend, "cannot list Git worktrees")
	}
	p, err = parseWorktrees(root, data)
	return p, root, common, rootGitdir, err
}

func inspectWorktrees(ctx context.Context, cwd string) (worktreeProject, error) {
	p, root, common, rootGitdir, err := resolveWorktreeCandidates(ctx, cwd)
	if err != nil || len(p.Worktrees) == 0 {
		return p, err
	}
	// Probe only after enforcing the candidate limit. Even a locked entry
	// can now point at an unrelated checkout. Keep registered intact so its
	// path remains reserved even when it is no longer a project member.
	members := p.Worktrees[:0]
	for _, w := range p.Worktrees {
		gitdir := rootGitdir
		if w.Cwd != root {
			var dir string
			dir, gitdir, err = inspectCheckout(ctx, w.Cwd)
			if err != nil {
				return p, err
			}
			if dir != common {
				continue
			}
		}
		// Git lists the main worktree first, before our picker reorders it.
		ok, err := checkoutBacklink(ctx, w.Cwd, gitdir, common, p.registered[0])
		if err != nil {
			return p, err
		}
		if ok {
			members = append(members, w)
		} else if w.Cwd == root {
			p.Worktrees = members
			return p, nil
		}
	}
	p.Worktrees = members
	return p, nil
}

// A worktrees.list reply is not a lease. Check the canonical selection again
// before admitting a new writer, using the same read budget as the picker.
func (s *Server) checkSessionWorktree(ctx context.Context, project, cwd string) error {
	if !filepath.IsAbs(cwd) {
		return problem(proto.CodeBadRequest, "explicit absolute worktree directory required")
	}
	select {
	case s.treeReads <- struct{}{}:
		defer func() { <-s.treeReads }()
	default:
		return problem(proto.CodeBusy, "worktree operation busy")
	}
	ctx, cancel := context.WithTimeout(ctx, worktreeReadTimeout)
	defer cancel()
	p, root, common, rootGitdir, err := resolveWorktreeCandidates(ctx, project)
	if err != nil {
		return err
	}
	if len(p.Worktrees) == 0 {
		return problem(proto.CodeBadRequest, "expected a distinct registered project worktree")
	}
	ok, err := checkoutBacklink(ctx, root, rootGitdir, common, p.registered[0])
	if err != nil {
		return err
	}
	if !ok {
		return problem(proto.CodeBadRequest, "expected a distinct registered project worktree")
	}
	for i := 1; i < len(p.Worktrees); i++ {
		if p.Worktrees[i].Cwd != cwd {
			continue
		}
		dir, gitdir, err := inspectCheckout(ctx, cwd)
		if err != nil {
			return err
		}
		if dir != common {
			break
		}
		ok, err := checkoutBacklink(ctx, cwd, gitdir, common, p.registered[0])
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
		break
	}
	return problem(proto.CodeBadRequest, "expected a distinct registered project worktree")
}

func worktreeHash(s string) bool {
	return (len(s) == 40 || len(s) == 64) && isGitHash(s)
}

func parseWorktrees(root, data string) (worktreeProject, error) {
	var p worktreeProject
	var project proto.Worktree
	for record := range strings.SplitSeq(data, "\x00\x00") {
		if record == "" {
			continue
		}
		var w proto.Worktree
		var skip bool
		for field := range strings.SplitSeq(record, "\x00") {
			key, value, _ := strings.Cut(field, " ")
			switch key {
			case "worktree":
				w.Cwd = value
			case "HEAD":
				if strings.Trim(value, "0") != "" { // all zeroes for an unborn branch
					w.Head = value
				}
			case "branch":
				w.Branch = strings.TrimPrefix(value, "refs/heads/")
			case "bare", "prunable":
				skip = true
			}
		}
		if !filepath.IsAbs(w.Cwd) || !utf8.ValidString(w.Cwd) || !utf8.ValidString(w.Branch) || w.Head != "" && !worktreeHash(w.Head) {
			return p, problem(proto.CodeBackend, "invalid Git worktree record")
		}
		real, err := filepath.EvalSymlinks(w.Cwd)
		// Resolve aliases on caller input, not on registrations. A locked
		// path replaced by a symlink must not relabel the real checkout.
		p.registered = append(p.registered, w.Cwd)
		if err == nil && real != w.Cwd {
			p.registered = append(p.registered, real)
			continue
		}
		if skip || err != nil || !checkoutMarker(real) {
			continue
		}
		if real == root {
			project = w
		} else {
			p.Worktrees = append(p.Worktrees, w)
		}
	}
	// A gitfile alone is not proof that this is a registered checkout.
	if project.Cwd == "" {
		p.Worktrees = []proto.Worktree{}
		return p, nil
	}
	p.Worktrees = append([]proto.Worktree{project}, p.Worktrees...)
	if len(p.Worktrees) > maxProjectWorktrees {
		return p, worktreeLimitError()
	}
	return p, nil
}

func worktreeLimitError() error {
	return problem(proto.CodeBadRequest, "at most 256 additional worktrees are supported")
}

// Git cannot store both a branch and a namespace of the same name. Check
// both directions before creating any directories. -b remains the final guard.
func (p worktreeProject) checkBranch(ctx context.Context, branch string) error {
	root := p.Worktrees[0].Cwd
	if branch == "HEAD" || strings.HasPrefix(branch, "-") || strings.ContainsFunc(branch, unicode.IsControl) {
		return problem(proto.CodeBadRequest, "invalid branch")
	}
	// Check the literal ref, not --branch's previous-checkout shorthand.
	if _, err := worktreeGit(ctx, root, "check-ref-format", "refs/heads/"+branch); err != nil {
		if gitExited(err, 1) {
			return problem(proto.CodeBadRequest, "invalid branch")
		}
		return problem(proto.CodeBackend, "cannot validate branch")
	}
	conflicts := func(other string) bool {
		return branch == other || strings.HasPrefix(other, branch+"/") || strings.HasPrefix(branch, other+"/")
	}
	for _, w := range p.Worktrees { // unborn branches have no ref yet
		if conflicts(w.Branch) {
			return problem(proto.CodeConflict, "branch conflicts with a checkout")
		}
	}
	first, _, _ := strings.Cut(branch, "/")
	refs, err := worktreeGit(ctx, root, "for-each-ref", "--format=%(refname:strip=2)", "refs/heads/"+first)
	if err != nil {
		return problem(proto.CodeBackend, "cannot check branch")
	}
	for other := range strings.SplitSeq(refs, "\n") {
		if conflicts(other) {
			return problem(proto.CodeConflict, "branch conflicts with an existing ref")
		}
	}
	return nil
}

func defaultWorktreeDir(stateDir string) string {
	if !filepath.IsAbs(stateDir) {
		return ""
	}
	return filepath.Join(stateDir, "worktrees")
}

// Unlike explicit paths, the daemon-managed parent must not redirect checkout.
func checkWorktreeParent(dir string, allowMissing bool) error {
	for _, path := range []string{filepath.Dir(dir), dir} {
		info, err := os.Lstat(path)
		if allowMissing && path == dir && errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil || !info.IsDir() || !ownedByUser(info) || info.Mode().Perm()&0o022 != 0 {
			return problem(proto.CodeBackend, "unsafe worktree parent")
		}
	}
	return nil
}

func createWorktree(ctx context.Context, stateDir string, v proto.WorktreeCreateParams) (proto.Worktree, error) {
	var zero proto.Worktree
	if strings.TrimSpace(v.Name) == "" || v.Name == "." || v.Name == ".." || strings.EqualFold(v.Name, ".git") ||
		strings.ContainsAny(v.Name, `/\`) || strings.ContainsFunc(v.Name, unicode.IsControl) {
		return zero, problem(proto.CodeBadRequest, "expected one worktree directory name")
	}
	p, err := inspectWorktrees(ctx, v.Cwd)
	if err != nil {
		return zero, err
	}
	if len(p.Worktrees) == 0 {
		return zero, problem(proto.CodeBadRequest, "project must be a Git checkout root")
	}
	if len(p.Worktrees) == maxProjectWorktrees {
		return zero, worktreeLimitError()
	}
	root := p.Worktrees[0].Cwd
	dest := v.Path
	if dest == "" {
		dir := defaultWorktreeDir(stateDir)
		if dir == "" {
			return zero, problem(proto.CodeBadRequest, "explicit worktree path required")
		}
		if err := checkWorktreeParent(dir, true); err != nil {
			return zero, err
		}
		dest = filepath.Join(dir, v.Name)
	}
	path, err := p.destination(dest)
	if err != nil {
		return zero, err
	}
	branch := cmp.Or(v.Branch, v.Name)
	if err := p.checkBranch(ctx, branch); err != nil {
		return zero, err
	}
	base := cmp.Or(v.Base, "HEAD")
	if strings.HasPrefix(base, "-") || strings.ContainsFunc(base, unicode.IsControl) {
		return zero, problem(proto.CodeBadRequest, "invalid base")
	}
	out, err := worktreeGit(ctx, root, "rev-parse", "--verify", "--end-of-options", base+"^{commit}")
	head := strings.TrimSuffix(out, "\n")
	if err != nil && !gitExited(err, 128) {
		return zero, problem(proto.CodeBackend, "cannot resolve base")
	}
	if !worktreeHash(head) {
		return zero, problem(proto.CodeBadRequest, "base must resolve to a local commit")
	}
	// Repository-local filters can run arbitrary commands during checkout.
	if _, err := worktreeGit(ctx, root, "config", "--name-only", "--get-regexp", `^filter\..*\.(smudge|process)$`); !gitExited(err, 1) {
		return zero, problem(proto.CodeBackend, "cannot guarantee a filter-free checkout")
	}
	// Git accepts existing empty directories. Claim this one exclusively
	// before handing it to Git; never clean up or retry a failed operation.
	if v.Path == "" {
		dir := filepath.Dir(dest)
		if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return zero, problem(proto.CodeBackend, "cannot prepare worktree parent")
		}
		if err := checkWorktreeParent(dir, false); err != nil {
			return zero, err
		}
	} else if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return zero, problem(proto.CodeBackend, "cannot prepare worktree parent")
	}
	if err := os.Mkdir(path, 0o755); errors.Is(err, os.ErrExist) {
		return zero, problem(proto.CodeConflict, "worktree path already exists")
	} else if err != nil {
		return zero, problem(proto.CodeBackend, "cannot create worktree directory")
	}
	if _, err := worktreeGit(ctx, root, "worktree", "add", "--quiet", "--no-track", "-b", branch, "--", path, head); err != nil {
		if ctx.Err() != nil {
			return zero, problem(proto.CodeUnknown, "worktree creation outcome unknown; inspect before retrying")
		}
		return zero, problem(proto.CodeBackend, "Git worktree creation failed; inspect branch and path")
	}
	return proto.Worktree{Cwd: path, Branch: branch, Head: head}, nil
}

// Resolve the existing prefix before checking containment, including symlinks
// above missing parent directories. Never follow an existing final symlink.
func (p worktreeProject) destination(path string) (string, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.ContainsFunc(path, unicode.IsControl) {
		return "", problem(proto.CodeBadRequest, "expected an absolute worktree path")
	}
	if _, err := os.Lstat(path); err == nil {
		return "", problem(proto.CodeConflict, "worktree path already exists")
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", problem(proto.CodeBadRequest, "invalid worktree path")
	}
	parent, tail := filepath.Dir(path), filepath.Base(path)
	for {
		real, err := filepath.EvalSymlinks(parent)
		if err == nil {
			path = filepath.Join(real, tail)
			break
		}
		if !errors.Is(err, os.ErrNotExist) || parent == filepath.Dir(parent) {
			return "", problem(proto.CodeBadRequest, "invalid worktree parent")
		}
		tail = filepath.Join(filepath.Base(parent), tail)
		parent = filepath.Dir(parent)
	}
	for part := range strings.SplitSeq(path, string(filepath.Separator)) {
		if strings.EqualFold(part, ".git") {
			return "", problem(proto.CodeBadRequest, "invalid worktree path")
		}
	}
	for _, dir := range p.registered {
		if dir == path {
			return "", problem(proto.CodeConflict, "worktree path already registered")
		}
		if rel, err := filepath.Rel(dir, path); err == nil && filepath.IsLocal(rel) {
			return "", problem(proto.CodeBadRequest, "worktree path inside existing checkout")
		}
	}
	return path, nil
}
