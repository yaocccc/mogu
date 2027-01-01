package worktree

import (
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

// Git cannot store both a branch and a namespace of the same name. Check
// both directions before creating any directories. Only an exact, unused
// local ref can be reset, and only at the tip the user confirmed.
func (r Runner) checkBranch(ctx context.Context, p project, branch, overwriteHead string) error {
	root := p.entries[0].Cwd
	if branch == "HEAD" || strings.HasPrefix(branch, "-") || strings.ContainsFunc(branch, unicode.IsControl) {
		return problem(Invalid, "invalid branch")
	}
	// Check the literal ref, not --branch's previous-checkout shorthand.
	if _, err := r.Git(ctx, root, "check-ref-format", "refs/heads/"+branch); err != nil {
		if gitExited(err, 1) {
			return problem(Invalid, "invalid branch")
		}
		return problem(Failure, "cannot validate branch")
	}
	conflicts := func(other string) bool {
		return branch == other || strings.HasPrefix(other, branch+"/") || strings.HasPrefix(branch, other+"/")
	}
	for _, other := range p.branches { // unborn branches have no ref yet
		if conflicts(other) {
			return problem(Conflict, "branch conflicts with a checkout")
		}
	}
	first, _, _ := strings.Cut(branch, "/")
	const format = "%(refname:strip=2) %(objectname) %(symref)"
	refs, err := r.Git(ctx, root, "for-each-ref", "--format="+format, "refs/heads/"+first)
	if err != nil {
		return problem(Failure, "cannot check branch")
	}
	for record := range strings.SplitSeq(refs, "\n") {
		other, rest, _ := strings.Cut(record, " ")
		if !conflicts(other) {
			continue
		}
		head, symref, _ := strings.Cut(rest, " ")
		if branch != other || symref != "" || !validHash(head) {
			return problem(Conflict, "branch conflicts with an existing ref")
		}
		if err := checkRebaseRefs(p.common, branch); err != nil {
			return err
		}
		if overwriteHead == "" {
			return &Error{Kind: Conflict, Message: "local branch already exists", BranchHead: head}
		}
		if overwriteHead == head {
			return nil
		}
		break
	}
	if overwriteHead != "" {
		return problem(Conflict, "branch changed since confirmation")
	}
	return nil
}

// A paused rebase --update-refs reserves additional branches that neither
// worktree list nor worktree add reports. Each ref occupies its own line.
func checkRebaseRefs(common, branch string) error {
	failed := problem(Failure, "cannot check rebase state")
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
				return problem(Conflict, "branch reserved by a rebase")
			}
		}
	}
	return nil
}

// DefaultDir returns the managed parent, or an empty string without a state directory.
func DefaultDir(stateDir string) string {
	if !filepath.IsAbs(stateDir) {
		return ""
	}
	return filepath.Join(stateDir, "worktrees")
}

// CheckParent rejects redirection of the daemon-managed parent. Only the
// final directory may be missing, and only before creation.
func (r Runner) CheckParent(dir string, allowMissing bool) error {
	for _, path := range []string{filepath.Dir(dir), dir} {
		info, err := os.Lstat(path)
		if allowMissing && path == dir && errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil || !info.IsDir() || !r.OwnedByUser(info) || info.Mode().Perm()&0o022 != 0 {
			return problem(Failure, "unsafe worktree parent")
		}
	}
	return nil
}

// Create checks the destination, base and branch before claiming a new directory.
func (r Runner) Create(ctx context.Context, stateDir string, v CreateParams) (Entry, error) {
	var zero Entry
	if strings.TrimSpace(v.Name) == "" || v.Name == "." || v.Name == ".." || strings.EqualFold(v.Name, ".git") ||
		strings.ContainsAny(v.Name, `/\`) || strings.ContainsFunc(v.Name, unicode.IsControl) {
		return zero, problem(Invalid, "expected one worktree directory name")
	}
	p, err := r.inspect(ctx, v.Cwd)
	if err != nil {
		return zero, err
	}
	if len(p.entries) == 0 {
		return zero, problem(Invalid, "project must be a Git checkout root")
	}
	if len(p.entries) == maxProjectWorktrees {
		return zero, limitError()
	}
	root := p.entries[0].Cwd
	dest := v.Path
	if dest == "" {
		dir := DefaultDir(stateDir)
		if dir == "" {
			return zero, problem(Invalid, "explicit worktree path required")
		}
		if err := r.CheckParent(dir, true); err != nil {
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
		return zero, problem(Invalid, "invalid base")
	}
	out, err := r.Git(ctx, root, "rev-parse", "--verify", "--end-of-options", base+"^{commit}")
	head := strings.TrimSuffix(out, "\n")
	if err != nil && !gitExited(err, 128) {
		return zero, problem(Failure, "cannot resolve base")
	}
	if !validHash(head) {
		return zero, problem(Invalid, "base must resolve to a local commit")
	}
	if !r.filterFree(ctx, root) {
		return zero, problem(Failure, "cannot guarantee a filter-free checkout")
	}
	branch := cmp.Or(v.Branch, v.Name)
	if err := r.checkBranch(ctx, p, branch, v.OverwriteBranchHead); err != nil {
		return zero, err
	}
	// Git accepts existing empty directories. Claim this one exclusively
	// before handing it to Git; never clean up or retry a failed operation.
	if v.Path == "" {
		dir := filepath.Dir(dest)
		if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return zero, problem(Failure, "cannot prepare worktree parent")
		}
		if err := r.CheckParent(dir, false); err != nil {
			return zero, err
		}
	} else if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return zero, problem(Failure, "cannot prepare worktree parent")
	}
	if err := os.Mkdir(path, 0o755); errors.Is(err, os.ErrExist) {
		return zero, problem(Conflict, "worktree path already exists")
	} else if err != nil {
		return zero, problem(Failure, "cannot create worktree directory")
	}
	if err := r.checkout(ctx, root, path, branch, head, v.OverwriteBranchHead); err != nil {
		if ctx.Err() != nil {
			return zero, ErrUnknown
		}
		return zero, ErrAddFailed
	}
	return Entry{Cwd: path, Branch: branch, Head: head}, nil
}

// Repository-local filters can run arbitrary commands during checkout.
func (r Runner) filterFree(ctx context.Context, cwd string) bool {
	_, err := r.Git(ctx, cwd, "config", "--name-only", "--get-regexp", `^filter\..*\.(smudge|process)$`)
	return gitExited(err, 1)
}

func (r Runner) checkout(ctx context.Context, root, path, branch, head, old string) error {
	// Claim the branch without force. Conditional includes can change Git
	// configuration in the new checkout, so inspect it before writing files.
	args := []string{"worktree", "add", "--quiet", "--no-checkout", "--lock", "--reason", worktreePending}
	if old == "" {
		args = append(args, "--no-track", "-b", branch, "--", path, head)
	} else {
		args = append(args, "--", path, branch)
	}
	if _, err := r.Git(ctx, root, args...); err != nil {
		return err
	}
	ref := "refs/heads/" + branch
	if out, err := r.Git(ctx, path, "symbolic-ref", "--no-recurse", "HEAD"); err != nil || out != ref+"\n" {
		return ErrAddFailed
	}
	if !r.filterFree(ctx, path) {
		return ErrAddFailed
	}
	if _, err := r.Git(ctx, path, "read-tree", "-m", "-u", head); err != nil {
		return err
	}
	// Unlike worktree add -B, move the branch only after checkout succeeds
	// and only if its tip still matches the user's confirmation.
	if old != "" {
		if _, err := r.Git(ctx, path, "update-ref", "--no-deref", "-m", "mogu: reset branch for worktree", ref, head, old); err != nil {
			return err
		}
	}
	_, err := r.Git(ctx, root, "worktree", "unlock", "--", path)
	return err
}

// Resolve the existing prefix before checking containment, including symlinks
// above missing parent directories. Never follow an existing final symlink.
func (p project) destination(path string) (string, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.ContainsFunc(path, unicode.IsControl) {
		return "", problem(Invalid, "expected an absolute worktree path")
	}
	if _, err := os.Lstat(path); err == nil {
		return "", problem(Conflict, "worktree path already exists")
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", problem(Invalid, "invalid worktree path")
	}
	parent, tail := filepath.Dir(path), filepath.Base(path)
	for {
		real, err := filepath.EvalSymlinks(parent)
		if err == nil {
			path = filepath.Join(real, tail)
			break
		}
		if !errors.Is(err, os.ErrNotExist) || parent == filepath.Dir(parent) {
			return "", problem(Invalid, "invalid worktree parent")
		}
		tail = filepath.Join(filepath.Base(parent), tail)
		parent = filepath.Dir(parent)
	}
	for part := range strings.SplitSeq(path, string(filepath.Separator)) {
		if strings.EqualFold(part, ".git") {
			return "", problem(Invalid, "invalid worktree path")
		}
	}
	for _, dir := range p.registered {
		if dir == path {
			return "", problem(Conflict, "worktree path already registered")
		}
		if rel, err := filepath.Rel(dir, path); err == nil && filepath.IsLocal(rel) {
			return "", problem(Invalid, "worktree path inside existing checkout")
		}
	}
	return path, nil
}
