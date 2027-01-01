package daemon

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/worktree"
	"github.com/yaocccc/mogu/internal/proto"
)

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
				result, err = listWorktrees(ctx, s.cfg.StateDir, v.Cwd)
			}
		}
		<-slots
		p.reply(f.ID, result, err)
	})
}

func worktreeRunner() worktree.Runner {
	return worktree.Runner{Git: worktreeGit, OwnedByUser: ownedByUser}
}

func listWorktrees(ctx context.Context, stateDir, cwd string) (proto.WorktreesListResult, error) {
	entries, err := worktreeRunner().List(ctx, cwd)
	if err != nil {
		return proto.WorktreesListResult{}, worktreeError(err)
	}
	result := proto.WorktreesListResult{Worktrees: make([]proto.Worktree, len(entries))}
	for i, entry := range entries {
		result.Worktrees[i] = proto.Worktree(entry)
	}
	if len(entries) > 0 {
		result.DefaultDir = worktree.DefaultDir(stateDir)
	}
	return result, nil
}

func createWorktree(ctx context.Context, stateDir string, v proto.WorktreeCreateParams) (proto.Worktree, error) {
	entry, err := worktreeRunner().Create(ctx, stateDir, worktree.CreateParams(v))
	return proto.Worktree(entry), worktreeError(err)
}

// Keep these identities for the distinct do-not-resend hints in agentToolError.
var (
	errWorktreeUnknown   = problem(proto.CodeUnknown, worktree.ErrUnknown.Error())
	errWorktreeAddFailed = problem(proto.CodeBackend, worktree.ErrAddFailed.Error())
)

func worktreeError(err error) error {
	switch err {
	case nil:
		return nil
	case worktree.ErrUnknown:
		return errWorktreeUnknown
	case worktree.ErrAddFailed:
		return errWorktreeAddFailed
	}
	e, ok := errors.AsType[*worktree.Error](err)
	if !ok {
		return problem(proto.CodeBackend, "cannot inspect project checkout")
	}
	code := proto.CodeBackend
	switch e.Kind {
	case worktree.Invalid:
		code = proto.CodeBadRequest
	case worktree.NotFound:
		code = proto.CodeNotFound
	case worktree.Conflict:
		code = proto.CodeConflict
	}
	return &proto.Error{Code: code, Message: e.Message, BranchHead: e.BranchHead}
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
	return worktreeError(worktreeRunner().VerifyMember(ctx, project, cwd))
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
	var owner *string
	if child {
		owner = &parent.CWD
	}
	check, ok := worktreeRunner().InspectRemoval(ctx, project, cwd, target.Created, owner)
	if !ok {
		return "", ""
	}
	if !child {
		return check.Root, cwd
	}
	return check.Root, s.checkoutIdentity(parent, target, check.Owner, check.Root, check.Common, check.Checkout, check.Marker)
}
