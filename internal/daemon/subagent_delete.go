package daemon

import (
	"cmp"
	"context"
	"encoding/hex"
	"os"
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
)

// Each pass acquires and leaves the native owner's guard synchronously. Only
// the logical reservation and actor admission span multiple members.
type sessionDeletion struct {
	catalog.Session
	group    bool
	selected os.FileInfo
	missing  bool
	check    func(context.Context) error
	run      func(commit nativeCommit, preflight bool) error
	physical bool
	worktree string // identity of an exclusive checkout covered by the group token
}

func subagentsChanged() error {
	return &proto.Error{Code: proto.CodeConflict, Reason: "subagents_changed", Message: "The sessions selected for deletion changed. Review them and confirm again."}
}

// Exclude mutable display fields, including the activity ordering of Subagents.
func (s *Server) deletionGroup(ctx context.Context, parent catalog.Session, v proto.SessionsDeleteParams) ([]*sessionDeletion, string, error) {
	children, err := s.index.Subagents(ctx, parent.ID)
	if err != nil {
		return nil, "", err
	}
	slices.SortFunc(children, func(a, b catalog.Session) int { return cmp.Compare(a.ID, b.ID) })
	// Bind the address and group, not the two choices made in the dialog.
	// The parent checkout is independently validated against its recorded CWD.
	v.DeleteSubagents, v.KeepSubagents, v.RemoveWorktree = "", "", ""
	selection := []any{"deleteSubagents.v4", v}
	group := make([]*sessionDeletion, 0, len(children)+1)
	for _, member := range append(children, parent) {
		p := &sessionDeletion{Session: member, group: len(children) != 0}
		p.missing = s.missingFileOwner(ctx, member.Native) != nil
		if member.ID != parent.ID && !p.missing {
			p.worktree = s.subagentWorktreeIdentity(ctx, parent.Logical, member.Logical)
		}
		group = append(group, p)
		selection = append(selection, member.ID, member.Hidden, member.Native, p.missing, member.CWD, member.ProjectCWD, p.worktree)
		if p.group && s.backends != nil && member.Native.Present() {
			if owner, ok := s.deletionOwner(member.Native).(selectedNativeDeleter); ok {
				var identity string
				p.selected, identity, err = owner.GroupDeletionSelection(member.Native.Key)
				if err != nil {
					return nil, "", err
				}
				selection = append(selection, identity)
			}
		}
	}
	if len(children) == 0 {
		return group, "", nil
	}
	return group, hex.EncodeToString(s.index.Digest(marshal(selection))), nil
}

func countSubagentWorktrees(children []*sessionDeletion) int {
	trees := 0
	for _, child := range children {
		if child.worktree != "" {
			trees++
		}
	}
	return trees
}

func (s *Server) previewDeleteSession(ctx context.Context, v proto.SessionsDeleteParams, parent catalog.Session, missingOnly bool) (proto.SessionsDeletePreviewResult, error) {
	current, err := s.index.GetSession(ctx, parent.ID)
	if err != nil {
		return proto.SessionsDeletePreviewResult{}, err
	}
	if current.Hidden != parent.Hidden || current.Native != parent.Native {
		return proto.SessionsDeletePreviewResult{}, logicalUnavailable("delete_changed")
	}
	if v.ArchivedID != "" && !current.Hidden {
		return proto.SessionsDeletePreviewResult{}, logicalUnavailable("delete_changed")
	}
	group, token, err := s.deletionGroup(ctx, current, v)
	if err != nil {
		return proto.SessionsDeletePreviewResult{}, err
	}
	n := len(group) - 1
	target := group[n]
	if missingOnly && !target.missing {
		return proto.SessionsDeletePreviewResult{}, logicalUnavailable("unverified_identity")
	}
	// Planning only captures the selection and sets callbacks. A preview
	// never invokes them or acquires a writer.
	if err := s.planDeletion(ctx, target, v, nil); err != nil {
		return proto.SessionsDeletePreviewResult{}, err
	}
	if n == 0 {
		return proto.SessionsDeletePreviewResult{}, nil
	}
	return proto.SessionsDeletePreviewResult{
		DeleteSubagents:       token,
		SubagentCount:         n,
		SubagentWorktreeCount: countSubagentWorktrees(group[:n]),
	}, nil
}

func (s *Server) planDeletion(ctx context.Context, p *sessionDeletion, v proto.SessionsDeleteParams, identity *session.MutationIdentity) error {
	if !p.Native.Present() {
		return logicalUnavailable("identity_pending")
	}
	if v.DeleteAll != "" {
		if s.deleteAllHint(p.ID, p.Hidden, p.Native) != v.DeleteAll {
			return logicalUnavailable("delete_changed")
		}
		s.planNativeDeletion(ctx, p)
		return nil
	}
	if !backend.IndexPolicy(p.Native.Key.Kind).NativeMutation {
		return logicalUnavailable("hide_only")
	}
	if p.missing {
		s.planMissingDeletion(ctx, p, s.fileDeleteOwner(p.Native), v.LogicalID == "")
		return nil
	}
	return s.planFileDeletion(ctx, p, identity)
}

func (s *Server) deleteSession(ctx context.Context, v proto.SessionsDeleteParams, parent catalog.Session, identity *session.MutationIdentity, missingOnly bool) (any, error) {
	release, err := s.reserveLogicalOpen(ctx, parent.ID)
	if err != nil {
		return nil, err
	}
	defer release()
	unfreeze := s.reserveDelegation(parent.ID, true)
	if unfreeze == nil {
		return nil, logicalUnavailable("writer_busy")
	}
	defer unfreeze()
	current, err := s.index.GetSession(ctx, parent.ID)
	if err != nil {
		return nil, err
	}
	confirmation := cmp.Or(v.DeleteSubagents, v.KeepSubagents)
	if current.Hidden != parent.Hidden || current.Native != parent.Native {
		if confirmation != "" {
			return nil, subagentsChanged()
		}
		return nil, logicalUnavailable("delete_changed")
	}
	group, token, err := s.deletionGroup(ctx, current, v)
	if err != nil {
		return nil, err
	}
	n := len(group) - 1
	if confirmation != "" && confirmation != token ||
		v.KeepSubagents != "" && v.DeleteSubagents != "" {
		return nil, subagentsChanged()
	}
	target := group[n]
	if missingOnly && !target.missing {
		return nil, logicalUnavailable("unverified_identity")
	}
	if err := s.planDeletion(ctx, target, v, identity); err != nil {
		return nil, err
	}
	if n == 0 || v.KeepSubagents != "" {
		// Retained children are not mutation targets: no idle checks, actor
		// retirement or directory cleanup for them.
		err = s.withLogicalMutation(ctx, current.Logical, target.missing, target.check, func(commit nativeCommit) error {
			return target.run(commit, false)
		})
		if err != nil {
			return nil, err
		}
		return s.finishSessionDelete(v.RemoveWorktree, target, nil), nil
	}
	if v.DeleteSubagents == "" {
		return nil, &proto.Error{
			Code: proto.CodeConflict, Reason: "confirm_subagents",
			Message:         "Choose whether to also delete all subagents, their native histories and their exclusive worktrees.",
			DeleteSubagents: token, SubagentCount: n, SubagentWorktreeCount: countSubagentWorktrees(group[:n]),
		}
	}
	// Delegation is one level deep. Always reserve the parent first, then
	// direct children in ID order. No actor or disk lock is held while waiting.
	for _, child := range group[:n] {
		release, err := s.reserveLogicalOpen(ctx, child.ID)
		if err != nil {
			return nil, err
		}
		defer release()
	}
	if _, fresh, err := s.deletionGroup(ctx, current, v); err != nil || fresh != token {
		return nil, subagentsChanged()
	}
	for _, child := range group[:n] {
		// The group confirmation authorizes the child's own native delete
		// mode. Never forward the parent's deleteAll or removeWorktree.
		params := proto.SessionsDeleteParams{LogicalID: child.ID, DeleteAll: s.deleteAllHint(child.ID, child.Hidden, child.Native)}
		if err := s.planDeletion(ctx, child, params, nil); err != nil {
			return nil, err
		}
	}
	if err := s.runDeletionGroup(ctx, group); err != nil {
		return nil, err
	}
	return s.finishSessionDelete(v.RemoveWorktree, target, group[:n]), nil
}

func (s *Server) runDeletionGroup(ctx context.Context, group []*sessionDeletion) error {
	commits := make([]nativeCommit, len(group))
	defer func() {
		// Never retire an untouched member on another member's failure.
		for _, c := range commits {
			if c.finish != nil {
				c.finish(logicalUnavailable("delete_cancelled"))
			}
		}
	}()
	for i, p := range group {
		c, err := s.prepareLogicalMutation(ctx, p.ID, p.missing, p.check)
		if err != nil {
			return err
		}
		commits[i] = c
		if err := p.run(c, true); err != nil {
			return err
		}
	}
	// Discovery can change availability even while opens and submits are
	// fenced. Check the full selection again before the first removal.
	for _, p := range group {
		current, err := s.index.GetSession(ctx, p.ID)
		if err != nil || current.Native != p.Native || current.Hidden != p.Hidden || current.DelegatedBy != p.DelegatedBy ||
			current.CWD != p.CWD || current.ProjectCWD != p.ProjectCWD {
			return subagentsChanged()
		}
	}
	for i, p := range group {
		c := commits[i]
		mutationErr := p.run(c, false)
		err := c.finish(mutationErr)
		commits[i] = nativeCommit{}
		if err != nil {
			if (i != 0 || mutationErr == nil) && !deletionIncomplete(err) {
				return logicalUnavailable("delete_partial")
			}
			return err
		}
	}
	return nil
}
