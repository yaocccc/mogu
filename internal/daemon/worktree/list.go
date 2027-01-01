package worktree

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const worktreePending = "mogu: checkout incomplete"
const maxProjectWorktrees = 1 + 256 // project plus linked checkouts

func gitExited(err error, code int) bool {
	e, ok := errors.AsType[*exec.ExitError](err)
	return ok && e.ExitCode() == code
}

type project struct {
	entries    []Entry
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
func (r Runner) checkoutCommonDir(ctx context.Context, root string) (string, error) {
	out, err := r.Git(ctx, root, "rev-parse", "--is-inside-work-tree", "--show-prefix", "--path-format=absolute", "--git-common-dir")
	if gitExited(err, 128) {
		return "", nil
	}
	if err != nil {
		return "", problem(Failure, "cannot inspect project checkout")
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
func (r Runner) checkoutBacklink(ctx context.Context, root, common, main string) (bool, error) {
	if filepath.Join(root, ".git") == common {
		return root == main, nil
	}
	out, err := r.Git(ctx, root, "rev-parse", "--path-format=absolute", "--git-path", "gitdir")
	if err != nil {
		return false, problem(Failure, "cannot inspect worktree identity")
	}
	path := strings.TrimSuffix(out, "\n")
	if !filepath.IsAbs(path) {
		return false, problem(Failure, "invalid worktree identity")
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

func (r Runner) member(ctx context.Context, p project, cwd string) (bool, error) {
	root, common, main := p.entries[0].Cwd, p.common, p.registered[0]
	if cwd != root {
		dir, err := r.checkoutCommonDir(ctx, cwd)
		if err != nil || dir != common {
			return false, err
		}
	}
	// Git lists the main worktree first, before our picker reorders it.
	return r.checkoutBacklink(ctx, cwd, common, main)
}

func (r Runner) resolve(ctx context.Context, cwd string) (project, error) {
	var p project
	if !filepath.IsAbs(cwd) {
		return p, problem(Invalid, "absolute project directory required")
	}
	root, err := filepath.EvalSymlinks(cwd)
	if errors.Is(err, os.ErrNotExist) {
		return p, problem(NotFound, "project directory not found")
	}
	if info, statErr := os.Stat(root); err != nil || statErr != nil || !info.IsDir() {
		return p, problem(Invalid, "invalid project directory")
	}
	// No upward discovery from a subdirectory or Git administrative path.
	if !checkoutMarker(root) {
		return p, nil
	}
	common, err := r.checkoutCommonDir(ctx, root)
	if err != nil || common == "" {
		return p, err
	}
	data, err := r.Git(ctx, root, "worktree", "list", "--porcelain", "-z")
	if err != nil || !strings.HasSuffix(data, "\x00\x00") {
		return p, problem(Failure, "cannot list Git worktrees")
	}
	p, err = parseWorktrees(root, data)
	p.common = common
	return p, err
}

func (r Runner) inspect(ctx context.Context, cwd string) (project, error) {
	p, err := r.resolve(ctx, cwd)
	if err != nil || len(p.entries) == 0 {
		return p, err
	}
	// Probe only after enforcing the candidate limit. Even a locked entry
	// can now point at an unrelated checkout. Keep registered intact so its
	// path remains reserved even when it is no longer a project member.
	members := p.entries[:0]
	for _, w := range p.entries {
		ok, err := r.member(ctx, p, w.Cwd)
		if err != nil {
			return p, err
		}
		if ok {
			members = append(members, w)
		} else if w.Cwd == p.entries[0].Cwd {
			p.entries = members
			return p, nil
		}
	}
	p.entries = members
	return p, nil
}

// List returns verified checkouts, project first. A directory outside a
// registered checkout root has no entries.
func (r Runner) List(ctx context.Context, cwd string) ([]Entry, error) {
	p, err := r.inspect(ctx, cwd)
	if err != nil {
		// Entries can still include candidates that failed membership checks.
		return nil, err
	}
	return p.entries, nil
}

// VerifyMember rechecks the project and a distinct canonical checkout.
func (r Runner) VerifyMember(ctx context.Context, project, cwd string) error {
	p, err := r.resolve(ctx, project)
	if err != nil {
		return err
	}
	return r.checkMember(ctx, p, cwd, false)
}

func (r Runner) checkMember(ctx context.Context, p project, cwd string, forRemoval bool) error {
	invalid := problem(Invalid, "expected a distinct registered project worktree")
	// The project can itself be linked. Only Git's original order identifies main.
	if len(p.entries) == 0 || forRemoval && cwd == p.registered[0] {
		return invalid
	}
	if ok, err := r.member(ctx, p, p.entries[0].Cwd); err != nil {
		return err
	} else if !ok {
		return invalid
	}
	for _, w := range p.entries[1:] {
		if w.Cwd != cwd {
			continue
		}
		if ok, err := r.member(ctx, p, cwd); err != nil {
			return err
		} else if ok {
			return nil
		}
		break
	}
	return invalid
}

func validHash(s string) bool {
	return (len(s) == 40 || len(s) == 64) && strings.Trim(s, "0123456789abcdef") == ""
}

func parseWorktrees(root, data string) (project, error) {
	var p project
	var current Entry
	for record := range strings.SplitSeq(data, "\x00\x00") {
		if record == "" {
			continue
		}
		var w Entry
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
		if !filepath.IsAbs(w.Cwd) || !utf8.ValidString(w.Cwd) || !utf8.ValidString(w.Branch) || w.Head != "" && !validHash(w.Head) {
			return p, problem(Failure, "invalid Git worktree record")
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
			current = w
		} else {
			p.entries = append(p.entries, w)
		}
	}
	// A gitfile alone is not proof that this is a registered checkout.
	if current.Cwd == "" {
		p.entries = []Entry{}
		return p, nil
	}
	p.entries = append([]Entry{current}, p.entries...)
	if len(p.entries) > maxProjectWorktrees {
		return p, limitError()
	}
	return p, nil
}

func limitError() error {
	return problem(Invalid, "at most 256 additional worktrees are supported")
}
