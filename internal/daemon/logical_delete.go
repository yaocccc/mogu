package daemon

import (
	"context"
	"encoding/hex"
	"errors"
	"os"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
)

type nativeDeleter interface {
	OwnsDeletionKey(driver.NativeKey) bool
	WithDeletion(ctx context.Context, k driver.NativeKey, cwd string, mode driver.DeletionMode, run driver.RunDeletion) error
}

// Only the trusted deletion owner may opt into physical selection. This
// conveys no path or file-mutation authority to the daemon.
type selectedNativeDeleter interface {
	nativeDeleter
	DeletionSelection(driver.NativeKey) os.FileInfo
	GroupDeletionSelection(driver.NativeKey) (os.FileInfo, string, error)
	WithSelectedDeletion(context.Context, driver.NativeKey, string, driver.DeletionMode, os.FileInfo, driver.RunDeletion) error
}

// The owner supplies an opaque revision under its guard. Only this value,
// never the removal callback, can survive the preflight invocation.
type revisionedNativeDeleter interface {
	nativeDeleter
	WithDeletionRevision(context.Context, driver.NativeKey, string, driver.DeletionMode, func(func() error, bool, string) error) error
}

// Bind confirmation to the exact native owner. File stores use their own mutation path.
func (s *Server) deleteAllHint(id string, hidden bool, m catalog.NativeRef) string {
	if s.index == nil || s.backends == nil || !m.Present() {
		return ""
	}
	if m.Availability != "available" && !(hidden && m.Availability == "missing") || s.deletionOwner(m) == nil {
		return ""
	}
	return hex.EncodeToString(s.index.Digest(marshal([]any{"deleteAll.v1", id, [1]catalog.NativeRef{m}})))
}

func (s *Server) deletionOwner(m catalog.NativeRef) nativeDeleter {
	i, err := s.backends.Writer(m.Instance)
	d := deletionStore(i.Driver)
	if err != nil || d == nil || i.Kind != m.Key.Kind || !d.OwnsDeletionKey(m.Key) {
		return nil
	}
	return d
}

func deletionIncomplete(err error) bool {
	var e *proto.Error
	return errors.As(err, &e) && (e.Reason == "delete_partial" || e.Reason == "delete_unknown")
}

// Clean up only after the entire selection succeeded. Process the children
// first: their checkout validation still needs the parent directory.
func (s *Server) finishSessionDelete(requested string, target *sessionDeletion, children []*sessionDeletion) any {
	if requested == "" && len(children) == 0 {
		return nil
	}
	var result proto.SessionsDeleteResult
	ctx, cancel := context.WithTimeout(s.ctx, time.Minute)
	defer cancel()
	cleanup := requested != ""
	for _, child := range children {
		if child.worktree == "" {
			continue
		}
		cleanup = true
		if !child.physical || !s.removeSessionWorktree(ctx, target.Logical, child.Logical, child.worktree, child.branch) {
			result.SubagentWorktreesIncomplete = true
		} else if child.branch != nil && child.branch.removed {
			result.BranchesRemoved++
		}
	}
	if !cleanup {
		return nil
	}
	if requested != "" && target.physical && requested == target.CWD {
		result.WorktreeRemoved = s.removeSessionWorktree(ctx, target.Logical, target.Logical, requested, target.branch)
		if target.branch != nil && target.branch.removed {
			result.BranchesRemoved++
		}
	}
	return result
}

// A group selection does not supersede a handle's earlier selection. Require
// the same inode and keep the higher size floor, including growth on close.
func (p *sessionDeletion) nativeSelection(commit nativeCommit) (os.FileInfo, error) {
	if !p.group {
		return commit.selected, nil
	}
	if !commit.fromHandle || p.selected == nil || sameOrGrownFile(commit.selected, p.selected) {
		return p.selected, nil
	}
	if sameOrGrownFile(p.selected, commit.selected) {
		return commit.selected, nil
	}
	return nil, subagentsChanged()
}

func (s *Server) planNativeDeletion(ctx context.Context, p *sessionDeletion) {
	row, m := p.Logical, p.Native
	p.check = func(ctx context.Context) error {
		return s.index.CheckDeleteAll(ctx, row.ID, m)
	}
	// Selected owners require an explicit refusal if run declines removal.
	preflightOnly := errors.New("deletion preflight only")
	var checkedMissing bool
	var revision string
	p.run = func(commit nativeCommit, preflight bool) error {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		if p.check(ctx) != nil {
			return logicalUnavailable("native_mutation_unavailable")
		}
		if s.blockedRouteWriter(m.Instance, m.Key) {
			return logicalUnavailable("cleanup_pending")
		}
		d := s.deletionOwner(m)
		if d == nil {
			return logicalUnavailable("native_owner_unavailable")
		}
		selected, hasSelection := d.(selectedNativeDeleter)
		mode := driver.DeleteExisting
		if row.Hidden {
			mode = driver.DeleteOrConfirmMissing
			if m.Availability == "missing" {
				mode = driver.ConfirmMissingOnly
			}
		}
		// Native deletion can succeed even if releasing the process fails.
		confirmed := false
		run := func(remove func() error, missing bool) error {
			if p.check(ctx) != nil {
				return logicalUnavailable("native_mutation_unavailable")
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if hasSelection && p.group && missing != (p.selected == nil) {
				return subagentsChanged()
			}
			if preflight {
				checkedMissing = missing
				if missing {
					return remove() // Only re-proves absence under the owner's guard.
				}
				if hasSelection {
					return preflightOnly
				}
				return nil
			}
			if checkedMissing && !missing {
				return logicalUnavailable("delete_changed")
			}
			if err := remove(); err != nil {
				return err
			}
			confirmed = true
			p.physical = !missing
			if err := commit.record(func() error {
				return s.index.RecordDeletion(s.ctx, row.ID, m.Key)
			}); err != nil {
				return driver.ErrDeliveryUnknown
			}
			return nil
		}
		var err error
		if hasSelection && (commit.fromHandle || p.group) {
			selection, selectionErr := p.nativeSelection(commit)
			if selectionErr != nil {
				return selectionErr
			}
			err = selected.WithSelectedDeletion(ctx, m.Key, row.CWD, mode, selection, run)
			if err == preflightOnly {
				return nil
			}
		} else if p.group {
			owner, ok := d.(revisionedNativeDeleter)
			if !ok {
				return logicalUnavailable("hide_only")
			}
			err = owner.WithDeletionRevision(ctx, m.Key, row.CWD, mode, func(remove func() error, missing bool, current string) error {
				if preflight {
					revision = current
				} else if current != revision {
					return subagentsChanged()
				}
				return run(remove, missing)
			})
		} else {
			err = d.WithDeletion(ctx, m.Key, row.CWD, mode, run)
		}
		if confirmed || errors.Is(err, driver.ErrDeliveryUnknown) {
			s.changed()
		}
		switch {
		case err == nil:
			return nil
		case errors.Is(err, driver.ErrDeliveryUnknown):
			return logicalUnavailable("delete_unknown")
		case confirmed:
			return logicalUnavailable("delete_partial")
		case errors.Is(err, driver.ErrThreadReferenced):
			return logicalUnavailable("delete_referenced")
		case errors.Is(err, driver.ErrDeleteUnsupported):
			return logicalUnavailable("hide_only")
		case errors.Is(err, driver.ErrBusy):
			return problem(proto.CodeReadOnly, "Native session is busy")
		default:
			return err
		}
	}
}
