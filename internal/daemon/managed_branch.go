package daemon

import (
	"context"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/yaocccc/mogu/internal/proto"
)

// Worktrees can be created before a session exists. Bind ownership to the
// physical checkout, not the first session to use it, or its directory name.
func (s *Server) worktreeDigest(fields ...any) string {
	return hex.EncodeToString(s.index.Digest(marshal(fields)))
}

func (s *Server) managedCheckout(cwd string) string {
	dir, err := os.Lstat(cwd)
	if err != nil || !dir.IsDir() || !ownedByUser(dir) {
		return ""
	}
	marker, err := os.Lstat(filepath.Join(cwd, ".git"))
	if err != nil || !marker.Mode().IsRegular() || !ownedByUser(marker) {
		return ""
	}
	return s.checkoutFingerprint(cwd, dir, marker)
}

func (s *Server) recordBranch(ctx context.Context, project string, w proto.Worktree) {
	checkout := s.managedCheckout(w.Cwd)
	common, err := checkoutCommonDir(ctx, w.Cwd)
	if checkout == "" || err != nil || common == "" {
		return
	}
	if dir, err := checkoutCommonDir(ctx, project); err != nil || dir != common {
		return
	}
	ref := "refs/heads/" + w.Branch
	origin := s.branchOrigin(filepath.Join(common, "logs", ref))
	if origin == "" {
		return
	}
	// Git already created the checkout. A failed grant leaves it unmanaged;
	// never report a retryable creation failure or roll back the user's files.
	_ = s.index.RecordBranch(ctx, s.worktreeDigest(common, ref), checkout, origin, w.Head)
}

// The main checkout's local branch must independently retain the exact tip.
// In particular, two branches being deleted cannot vouch for one another.
type branchDeletion struct {
	Common, Checkout string
	Origin, Base     string
	Ref, Tip         string
	Main, MainTip    string
	removed          bool
}

// A separate token keeps worktree-only confirmations from older clients
// valid without ever treating them as permission to remove local branches.
func (s *Server) branchSelection(ctx context.Context, group []*sessionDeletion) (r proto.SessionsDeletePreviewResult) {
	select {
	case s.treeReads <- struct{}{}:
		defer func() { <-s.treeReads }()
	default:
		return r
	}
	ctx, cancel := context.WithTimeout(ctx, worktreeReadTimeout)
	defer cancel()
	parent := group[len(group)-1]
	var selected []any
	for _, p := range group {
		if p == parent {
			if p.missing || p.DelegatedBy != "" || p.ProjectCWD == "" || p.ProjectCWD == p.CWD {
				continue
			}
		} else if p.worktree == "" {
			continue
		}
		p.branch = s.branchCandidate(ctx, p.CWD)
		if p.branch == nil {
			continue
		}
		selected = append(selected, p.ID, p.branch)
		if p == parent {
			r.WorktreeBranch = true
		} else {
			r.SubagentBranchCount++
		}
	}
	if len(selected) > 0 {
		r.DeleteBranches = s.worktreeDigest("deleteBranches.v1", parent.ID, selected)
	}
	return r
}

func (s *Server) branchCandidate(ctx context.Context, cwd string) *branchDeletion {
	checkout := s.managedCheckout(cwd)
	if checkout == "" {
		return nil
	}
	common, err := checkoutCommonDir(ctx, cwd)
	if err != nil || common == "" {
		return nil
	}
	ref, err := worktreeGit(ctx, cwd, "symbolic-ref", "--quiet", "--no-recurse", "HEAD")
	ref = strings.TrimSuffix(ref, "\n")
	if err != nil || !strings.HasPrefix(ref, "refs/heads/") {
		return nil
	}
	origin, base := s.index.ManagedBranch(ctx, s.worktreeDigest(common, ref), checkout)
	if !worktreeHash(base) || origin == "" || s.branchOrigin(filepath.Join(common, "logs", ref)) != origin {
		return nil
	}
	b := &branchDeletion{Common: common, Checkout: checkout, Ref: ref, Origin: origin, Base: base}
	if !b.exclusive(ctx, cwd, cwd) || !b.untracked(ctx, cwd) || !b.retained(ctx, cwd) {
		return nil
	}
	return b
}

// Also protect commits left only in the branch reflog by a reset or rebase.
// Only pass full object IDs to rev-list, never user-provided revision syntax.
func (b *branchDeletion) retained(ctx context.Context, cwd string) bool {
	log, err := worktreeGit(ctx, cwd, "--no-replace-objects", "reflog", "show", "--no-show-signature",
		"--no-notes", "--no-decorate", "--format=%H", b.Ref, "--")
	if err != nil || !strings.HasPrefix(log, b.Tip+"\n") || !strings.HasSuffix(log, b.Base+"\n") {
		return false
	}
	for oid := range strings.SplitSeq(strings.TrimSuffix(log, "\n"), "\n") {
		if !worktreeHash(oid) {
			return false
		}
	}
	out, err := worktreeGitInput(ctx, cwd, log, "--no-replace-objects", "rev-list", "--max-count=1", "^"+b.MainTip, "--stdin")
	return err == nil && out == ""
}

// Inspect the raw registrations: the picker deliberately hides missing and
// prunable checkouts, which must still veto removal. Git lists main first.
func (b *branchDeletion) exclusive(ctx context.Context, root, expected string) bool {
	data, err := worktreeGit(ctx, root, "worktree", "list", "--porcelain", "-z")
	if err != nil || !strings.HasSuffix(data, "\x00\x00") || !idleWorktrees(b.Common) {
		return false
	}
	found := false
	for i, record := range strings.Split(strings.TrimSuffix(data, "\x00\x00"), "\x00\x00") {
		w, ref, _ := worktreeRecord(record)
		path, head := w.Cwd, w.Head
		if i == 0 {
			if !strings.HasPrefix(ref, "refs/heads/") || ref == b.Ref || !worktreeHash(head) {
				return false
			}
			if expected != "" {
				b.Main, b.MainTip = ref, head
			} else if ref != b.Main || head != b.MainTip {
				return false
			}
		}
		if ref == b.Ref {
			if expected == "" || path != expected || found || !worktreeHash(head) {
				return false
			}
			found, b.Tip = true, head
		}
	}
	return found == (expected != "")
}

// During a rebase (including --update-refs) or bisect even a detached
// checkout can reserve a branch. Do not try to infer ownership mid-operation.
func idleWorktrees(common string) bool {
	idle := func(dir string) bool {
		for _, name := range []string{"rebase-merge", "rebase-apply", "BISECT_START"} {
			if _, err := os.Lstat(filepath.Join(dir, name)); !os.IsNotExist(err) {
				return false
			}
		}
		return true
	}
	if !idle(common) {
		return false
	}
	dir := filepath.Join(common, "worktrees")
	f, err := os.Open(dir)
	if err != nil {
		return os.IsNotExist(err)
	}
	defer f.Close()
	entries, err := f.ReadDir(maxProjectWorktrees + 1)
	if err != nil && err != io.EOF || len(entries) > maxProjectWorktrees {
		return false
	}
	for _, entry := range entries {
		if !entry.IsDir() || !idle(filepath.Join(dir, entry.Name())) {
			return false
		}
	}
	return true
}

// Preserve user configuration (including an upstream in either direction).
// Per-worktree config could hide a dependent branch in another checkout.
func (b *branchDeletion) untracked(ctx context.Context, cwd string) bool {
	refs, err := worktreeGit(ctx, cwd, "for-each-ref", "--format=%(refname)%00%(symref)%00%(upstream)")
	if err != nil {
		return false
	}
	for line := range strings.SplitSeq(strings.TrimSuffix(refs, "\n"), "\n") {
		name, rest, _ := strings.Cut(line, "\x00")
		sym, upstream, ok := strings.Cut(rest, "\x00")
		if !ok || upstream == b.Ref || sym == b.Ref || sym != "" && (name == b.Ref || name == b.Main) {
			return false
		}
	}
	out, err := worktreeGit(ctx, cwd, "config", "--null", "--get-regexp", `^(branch\.|extensions\.worktreeconfig$)`)
	if err != nil {
		return gitExited(err, 1)
	}
	prefix := "branch." + strings.TrimPrefix(b.Ref, "refs/heads/") + "."
	for item := range strings.SplitSeq(out, "\x00") {
		key, value, _ := strings.Cut(item, "\n")
		if key == "extensions.worktreeconfig" || strings.HasPrefix(key, prefix) || strings.HasSuffix(key, ".merge") && value == b.Ref {
			return false
		}
	}
	return true
}

func (b *branchDeletion) matches(ctx context.Context, cwd, checkout string) bool {
	if checkout != b.Checkout {
		return false
	}
	ref, err := worktreeGit(ctx, cwd, "symbolic-ref", "--quiet", "--no-recurse", "HEAD")
	return err == nil && ref == b.Ref+"\n"
}

func (s *Server) removeBranch(ctx context.Context, root string, b *branchDeletion) bool {
	common, err := checkoutCommonDir(ctx, root)
	if err != nil || common != b.Common {
		return false
	}
	// Prepare locks both refs at the confirmed OIDs. Recheck ownership,
	// symrefs and occupancy *under* those locks before allowing commit.
	cmd := worktreeCommand(ctx, root, "update-ref", "--no-deref", "--stdin", "-z")
	in, err := cmd.StdinPipe()
	if err != nil {
		return false
	}
	defer in.Close()
	out, err := cmd.StdoutPipe()
	if err != nil {
		return false
	}
	defer out.Close()
	// EOF aborts an explicit transaction. Let Git release its own lockfiles.
	cmd.Cancel = in.Close
	if cmd.Start() != nil {
		return false
	}
	step := func(input, reply string) bool {
		if _, err := io.WriteString(in, input); err != nil {
			return false
		}
		buf := make([]byte, len(reply))
		_, err := io.ReadFull(out, buf)
		return err == nil && string(buf) == reply
	}
	prepare := "start\x00verify " + b.Main + "\x00" + b.MainTip + "\x00delete " + b.Ref + "\x00" + b.Tip + "\x00prepare\x00"
	committed := step(prepare, "start: ok\nprepare: ok\n") &&
		s.branchOrigin(filepath.Join(common, "logs", b.Ref)) == b.Origin &&
		b.retained(ctx, root) && b.untracked(ctx, root) && b.exclusive(ctx, root, "") &&
		step("commit\x00", "commit: ok\n")
	in.Close()
	return cmd.Wait() == nil && committed
}
