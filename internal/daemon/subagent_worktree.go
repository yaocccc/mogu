package daemon

import (
	"cmp"
	"context"
	"path/filepath"
	"regexp"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/worktree"
)

// agentWorktree uses the first twelve lower-case base32 digits of rand.Text.
var agentCheckoutName = regexp.MustCompile(`^agent-[a-z2-7]{12}$`)

func (s *Server) subagentWorktreeIdentity(ctx context.Context, parent, child catalog.Logical) string {
	if child.CWD == parent.CWD || child.DelegatedBy != parent.ID {
		return ""
	}
	select {
	case s.treeReads <- struct{}{}:
		defer func() { <-s.treeReads }()
	default:
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, worktreeReadTimeout)
	defer cancel()
	_, id := s.worktreeForDeletion(ctx, parent, child, false)
	return id
}

// createSubagent inherits the parent's exact CWD unless it creates a new
// linked checkout. Neither the directory name nor native fork ancestry alone
// establishes that provenance. Recheck the same immutable facts after deletion.
func (s *Server) delegatedCheckout(ctx context.Context, parent, child catalog.Logical, deleted bool) bool {
	cwd, project := child.CWD, cmp.Or(parent.ProjectCWD, parent.CWD)
	dir := worktree.DefaultDir(s.cfg.StateDir)
	if child.DelegatedBy != parent.ID || cwd == parent.CWD || child.ProjectCWD != project ||
		dir == "" || filepath.Dir(cwd) != dir || !agentCheckoutName.MatchString(filepath.Base(cwd)) {
		return false
	}
	for _, l := range []catalog.Logical{parent, child} {
		row, err := s.index.GetSession(ctx, l.ID)
		if err != nil || !row.Native.Present() || (row.Native.Availability == "deleted") != deleted ||
			row.CWD != l.CWD || row.ProjectCWD != l.ProjectCWD || row.DelegatedBy != l.DelegatedBy || row.Created != l.Created {
			return false
		}
	}
	return worktreeRunner().CheckParent(dir, false) == nil
}
