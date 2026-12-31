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

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/proto"
)

const worktreePending = "mogu: checkout incomplete"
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
	common     string   // shared Git directory
	registered []string // includes bare and stale entries; never reuse their paths
	branches   []string // reserved even when the checkout isn't offered in the picker
}

func checkoutMarker(root string) bool {
	i, err := os.Lstat(filepath.Join(root, ".git"))
	return err == nil && (i.IsDir() || i.Mode().IsRegular())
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
func checkoutBacklink(ctx context.Context, root, common, main string) (bool, error) {
	if filepath.Join(root, ".git") == common {
		return root == main, nil
	}
	out, err := worktreeGit(ctx, root, "rev-parse", "--path-format=absolute", "--git-path", "gitdir")
	if err != nil {
		return false, problem(proto.CodeBackend, "cannot inspect worktree identity")
	}
	path := strings.TrimSuffix(out, "\n")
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

func verifyWorktreeMember(ctx context.Context, cwd, root, common, main string) (bool, error) {
	if cwd != root {
		dir, err := checkoutCommonDir(ctx, cwd)
		if err != nil || dir != common {
			return false, err
		}
	}
	// Git lists the main worktree first, before our picker reorders it.
	return checkoutBacklink(ctx, cwd, common, main)
}

func resolveWorktreeCandidates(ctx context.Context, cwd string) (p worktreeProject, root, common string, err error) {
	p = worktreeProject{WorktreesListResult: proto.WorktreesListResult{Worktrees: []proto.Worktree{}}}
	if !filepath.IsAbs(cwd) {
		return p, "", "", problem(proto.CodeBadRequest, "absolute project directory required")
	}
	root, err = filepath.EvalSymlinks(cwd)
	if errors.Is(err, os.ErrNotExist) {
		return p, "", "", problem(proto.CodeNotFound, "project directory not found")
	}
	if info, statErr := os.Stat(root); err != nil || statErr != nil || !info.IsDir() {
		return p, "", "", problem(proto.CodeBadRequest, "invalid project directory")
	}
	// No upward discovery from a subdirectory or Git administrative path.
	if !checkoutMarker(root) {
		return p, root, "", nil
	}
	common, err = checkoutCommonDir(ctx, root)
	if err != nil || common == "" {
		return p, root, common, err
	}
	data, err := worktreeGit(ctx, root, "worktree", "list", "--porcelain", "-z")
	if err != nil || !strings.HasSuffix(data, "\x00\x00") {
		return p, root, common, problem(proto.CodeBackend, "cannot list Git worktrees")
	}
	p, err = parseWorktrees(root, data)
	p.common = common
	return p, root, common, err
}

func inspectWorktrees(ctx context.Context, cwd string) (worktreeProject, error) {
	p, root, common, err := resolveWorktreeCandidates(ctx, cwd)
	if err != nil || len(p.Worktrees) == 0 {
		return p, err
	}
	// Probe only after enforcing the candidate limit. Even a locked entry
	// can now point at an unrelated checkout. Keep registered intact so its
	// path remains reserved even when it is no longer a project member.
	members := p.Worktrees[:0]
	for _, w := range p.Worktrees {
		ok, err := verifyWorktreeMember(ctx, w.Cwd, root, common, p.registered[0])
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
	_, err := sessionWorktreeRoot(ctx, project, cwd, false)
	return err
}

// Both explicit session deletion and delegated cleanup use the same fence,
// checkout validation and Git command. Only the source of consent differs:
// the selected session's exact cwd, or a child identity bound to the group.
func (s *Server) removeSessionWorktree(ctx context.Context, parent, target catalog.Logical, consent string) bool {
	if consent == "" {
		return false
	}
	select {
	case s.treeWrite <- struct{}{}:
		defer func() { <-s.treeWrite }()
	default:
		return false
	}
	release := s.index.ReserveWorktree(ctx, target.CWD)
	if release == nil {
		return false
	}
	defer release()
	root, identity := s.worktreeForDeletion(ctx, parent, target, true)
	if identity != consent {
		return false
	}
	_, err := worktreeGit(ctx, root, "worktree", "remove", "--force", "--", target.CWD)
	return err == nil
}

// During preview only the selected child may still reference its checkout.
// After deletion even that reference must be gone.
func (s *Server) worktreeForDeletion(ctx context.Context, parent, target catalog.Logical, deleted bool) (string, string) {
	cwd, project := target.CWD, target.ProjectCWD
	if parent.ID == "" || parent.DelegatedBy != "" || project == "" || cwd == project {
		return "", ""
	}
	child := target.ID != parent.ID
	if child && !s.delegatedCheckout(ctx, parent, target, deleted) {
		return "", ""
	}
	if !child && (target.DelegatedBy != "" || !deleted) {
		return "", ""
	}
	exclude := ""
	if !deleted {
		exclude = target.ID
	}
	if !s.index.WorktreeExclusive(ctx, cwd, exclude) {
		return "", ""
	}
	p, root, common, err := resolveWorktreeCandidates(ctx, project)
	if err != nil {
		return "", ""
	}
	if _, err := p.sessionWorktreeRoot(ctx, root, common, cwd, true); err != nil {
		return "", ""
	}
	// A forced removal must not take another registered checkout with it.
	for _, other := range p.registered {
		if rel, err := filepath.Rel(cwd, other); err != nil || rel != "." && filepath.IsLocal(rel) {
			return "", ""
		}
	}
	// A replacement at the old path can pass Git's membership checks.
	// The checkout's gitfile must predate the session.
	checkout, err := os.Lstat(cwd)
	if err != nil || !checkout.IsDir() || !ownedByUser(checkout) {
		return "", ""
	}
	marker, err := os.Lstat(filepath.Join(cwd, ".git"))
	if err != nil || !marker.Mode().IsRegular() || !ownedByUser(marker) || marker.ModTime().UnixMilli() >= target.Created {
		return "", ""
	}
	if !child {
		return root, cwd
	}
	owner, err := filepath.EvalSymlinks(parent.CWD)
	if err != nil || owner == cwd {
		return "", ""
	}
	if owner != root {
		if _, err := p.sessionWorktreeRoot(ctx, root, common, owner, false); err != nil {
			return "", ""
		}
	}
	return root, s.checkoutIdentity(parent, target, owner, root, common, checkout, marker)
}

func sessionWorktreeRoot(ctx context.Context, project, cwd string, forRemoval bool) (string, error) {
	p, root, common, err := resolveWorktreeCandidates(ctx, project)
	if err != nil {
		return "", err
	}
	return p.sessionWorktreeRoot(ctx, root, common, cwd, forRemoval)
}

func (p worktreeProject) sessionWorktreeRoot(ctx context.Context, root, common, cwd string, forRemoval bool) (string, error) {
	invalid := problem(proto.CodeBadRequest, "expected a distinct registered project worktree")
	// The project can itself be linked. Only Git's original order identifies main.
	if len(p.Worktrees) == 0 || forRemoval && cwd == p.registered[0] {
		return "", invalid
	}
	if ok, err := verifyWorktreeMember(ctx, root, root, common, p.registered[0]); err != nil {
		return "", err
	} else if !ok {
		return "", invalid
	}
	for _, w := range p.Worktrees[1:] {
		if w.Cwd != cwd {
			continue
		}
		if ok, err := verifyWorktreeMember(ctx, cwd, root, common, p.registered[0]); err != nil {
			return "", err
		} else if ok {
			return root, nil
		}
		break
	}
	return "", invalid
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
			case "locked":
				// Reserve the path and branch, but never offer a partial checkout.
				skip = skip || value == worktreePending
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
		if w.Branch != "" {
			p.branches = append(p.branches, w.Branch)
		}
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
// both directions before creating any directories. Only an exact, unused
// local ref can be reset, and only at the tip the user confirmed.
func (p worktreeProject) checkBranch(ctx context.Context, branch, overwriteHead string) error {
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
	for _, other := range p.branches { // unborn branches have no ref yet
		if conflicts(other) {
			return problem(proto.CodeConflict, "branch conflicts with a checkout")
		}
	}
	first, _, _ := strings.Cut(branch, "/")
	const format = "%(refname:strip=2) %(objectname) %(symref)"
	refs, err := worktreeGit(ctx, root, "for-each-ref", "--format="+format, "refs/heads/"+first)
	if err != nil {
		return problem(proto.CodeBackend, "cannot check branch")
	}
	for record := range strings.SplitSeq(refs, "\n") {
		other, rest, _ := strings.Cut(record, " ")
		if !conflicts(other) {
			continue
		}
		head, symref, _ := strings.Cut(rest, " ")
		if branch != other || symref != "" || !worktreeHash(head) {
			return problem(proto.CodeConflict, "branch conflicts with an existing ref")
		}
		if err := checkRebaseRefs(p.common, branch); err != nil {
			return err
		}
		if overwriteHead == "" {
			return &proto.Error{Code: proto.CodeConflict, Message: "local branch already exists", BranchHead: head}
		}
		if overwriteHead == head {
			return nil
		}
		break
	}
	if overwriteHead != "" {
		return problem(proto.CodeConflict, "branch changed since confirmation")
	}
	return nil
}

// A paused rebase --update-refs reserves additional branches that neither
// worktree list nor worktree add reports. Each ref occupies its own line.
func checkRebaseRefs(common, branch string) error {
	failed := problem(proto.CodeBackend, "cannot check rebase state")
	linked := filepath.Join(common, "worktrees")
	entries, err := os.ReadDir(linked)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return failed
	}
	dirs := []string{common}
	for _, entry := range entries {
		if entry.IsDir() {
			dirs = append(dirs, filepath.Join(linked, entry.Name()))
		}
	}
	for _, dir := range dirs {
		path := filepath.Join(dir, "rebase-merge", "update-refs")
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() || info.Size() > 2<<20 {
			return failed
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return failed
		}
		for ref := range strings.SplitSeq(string(data), "\n") {
			if ref == "refs/heads/"+branch {
				return problem(proto.CodeConflict, "branch reserved by a rebase")
			}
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

var (
	errWorktreeUnknown   = problem(proto.CodeUnknown, "worktree creation outcome unknown; inspect before retrying")
	errWorktreeAddFailed = problem(proto.CodeBackend, "Git worktree creation failed; inspect branch and path")
)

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
	if !filterFree(ctx, root) {
		return zero, problem(proto.CodeBackend, "cannot guarantee a filter-free checkout")
	}
	branch := cmp.Or(v.Branch, v.Name)
	if err := p.checkBranch(ctx, branch, v.OverwriteBranchHead); err != nil {
		return zero, err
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
	if err := checkoutWorktree(ctx, root, path, branch, head, v.OverwriteBranchHead); err != nil {
		if ctx.Err() != nil {
			return zero, errWorktreeUnknown
		}
		return zero, errWorktreeAddFailed
	}
	return proto.Worktree{Cwd: path, Branch: branch, Head: head}, nil
}

// Repository-local filters can run arbitrary commands during checkout.
func filterFree(ctx context.Context, cwd string) bool {
	_, err := worktreeGit(ctx, cwd, "config", "--name-only", "--get-regexp", `^filter\..*\.(smudge|process)$`)
	return gitExited(err, 1)
}

func checkoutWorktree(ctx context.Context, root, path, branch, head, old string) error {
	// Claim the branch without force. Conditional includes can change Git
	// configuration in the new checkout, so inspect it before writing files.
	args := []string{"worktree", "add", "--quiet", "--no-checkout", "--lock", "--reason", worktreePending}
	if old == "" {
		args = append(args, "--no-track", "-b", branch, "--", path, head)
	} else {
		args = append(args, "--", path, branch)
	}
	if _, err := worktreeGit(ctx, root, args...); err != nil {
		return err
	}
	ref := "refs/heads/" + branch
	if out, err := worktreeGit(ctx, path, "symbolic-ref", "--no-recurse", "HEAD"); err != nil || out != ref+"\n" {
		return errWorktreeAddFailed
	}
	if !filterFree(ctx, path) {
		return errWorktreeAddFailed
	}
	if _, err := worktreeGit(ctx, path, "read-tree", "-m", "-u", head); err != nil {
		return err
	}
	// Unlike worktree add -B, move the branch only after checkout succeeds
	// and only if its tip still matches the user's confirmation.
	if old != "" {
		if _, err := worktreeGit(ctx, path, "update-ref", "--no-deref", "-m", "mogu: reset branch for worktree", ref, head, old); err != nil {
			return err
		}
	}
	_, err := worktreeGit(ctx, root, "worktree", "unlock", "--", path)
	return err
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
