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
	WithSelectedDeletion(context.Context, driver.NativeKey, string, driver.DeletionMode, os.FileInfo, driver.RunDeletion) error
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

// Only a completed physical deletion authorizes the optional Git operation.
func (s *Server) finishSessionDelete(requested string, row catalog.Logical, physical bool) any {
	s.refreshInbox(row.ID, "", "")
	if requested == "" {
		return nil
	}
	var result proto.SessionsDeleteResult
	if physical && requested == row.CWD && row.ProjectCWD != "" && row.ProjectCWD != row.CWD {
		result.WorktreeRemoved = s.removeSessionWorktree(row.ProjectCWD, row.CWD, row.Created)
	}
	return result
}

func (s *Server) deleteAll(ctx context.Context, row catalog.Logical, m catalog.NativeRef, confirmation string) (bool, error) {
	if confirmation == "" || s.deleteAllHint(row.ID, row.Hidden, m) != confirmation {
		return false, logicalUnavailable("delete_changed")
	}
	check := func(ctx context.Context) error {
		return s.index.CheckDeleteAll(ctx, row.ID, m)
	}
	var physical bool
	mutate := func(commit nativeCommit) error {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		if check(ctx) != nil {
			return logicalUnavailable("native_mutation_unavailable")
		}
		if s.blockedRouteWriter(m.Instance, m.Key) {
			return logicalUnavailable("cleanup_pending")
		}
		d := s.deletionOwner(m)
		if d == nil {
			return logicalUnavailable("native_owner_unavailable")
		}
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
			if check(ctx) != nil {
				return logicalUnavailable("native_mutation_unavailable")
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := remove(); err != nil {
				return err
			}
			confirmed = true
			physical = !missing
			if err := commit.record(func() error {
				return s.index.RecordDeletion(s.ctx, row.ID, m.Key)
			}); err != nil {
				return driver.ErrDeliveryUnknown
			}
			return nil
		}
		var err error
		if owner, ok := d.(selectedNativeDeleter); ok && commit.fromHandle {
			err = owner.WithSelectedDeletion(ctx, m.Key, row.CWD, mode, commit.selected, run)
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
	err := s.withLogicalMutation(ctx, row, false, check, mutate)
	return err == nil && physical, err
}
