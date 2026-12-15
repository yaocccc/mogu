package daemon

import (
	"context"
	"encoding/hex"
	"errors"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
)

// Bind the confirmation to the exact member set, including the progress of a
// partial deletion. Never let an old Pi confirmation expand to a new member.
func (s *Server) deleteAllHint(id string, hidden bool, ms []catalog.Member) string {
	if s.index == nil || s.backends == nil || len(ms) == 0 || len(ms) == 1 && ms[0].Key.Kind == "pi" {
		return ""
	}
	remaining := false
	for _, m := range ms {
		if m.Availability == "deleted" {
			continue
		}
		missingArchive := hidden && len(ms) == 1 && m.Key.Kind == "codex" && m.Availability == "missing"
		if m.Availability != "available" && !missingArchive || !s.nativePiOwner(m) && s.codexDeleteOwner(m) == nil {
			return ""
		}
		remaining = true
	}
	if !remaining {
		return ""
	}
	return hex.EncodeToString(s.index.Digest(marshal([]any{"deleteAll.v1", id, ms})))
}

func (s *Server) codexDeleteOwner(m catalog.Member) *codex.Driver {
	i, err := s.backends.Writer(m.Instance)
	d, ok := i.Driver.(*codex.Driver)
	if err != nil || !ok || i.Kind != "codex" || m.Key.Kind != "codex" || d.DiscoveryNamespace() != m.Key.Namespace || m.Key.Discriminator != "" {
		return nil
	}
	return d
}

func deletionIncomplete(err error) bool {
	var e *proto.Error
	return errors.As(err, &e) && (e.Reason == "delete_partial" || e.Reason == "delete_unknown")
}

type nativeRemoval struct {
	key    driver.NativeKey
	remove func() error
}

// Reaching run means every remaining member has passed its native identity
// and idle checks, or the sole archived thread was confirmed absent.
// Members are ordered by native key (Codex before Pi), so an older App Server
// can reject deletion before we unlink any Pi history.
func (s *Server) withRemovals(ctx context.Context, row catalog.Logical, members []catalog.Member, mode codex.DeletionMode, ready []nativeRemoval, run func([]nativeRemoval) error) error {
	if len(members) == 0 {
		return run(ready)
	}
	m := members[0]
	if m.Availability == "deleted" {
		return s.withRemovals(ctx, row, members[1:], mode, ready, run)
	}
	if s.blockedRouteWriter(m.Instance, m.Key) {
		return logicalUnavailable("cleanup_pending")
	}
	next := func(remove func() error) error {
		return s.withRemovals(ctx, row, members[1:], mode, append(ready, nativeRemoval{m.Key, remove}), run)
	}
	if m.Key.Kind == "pi" {
		return s.withPiMutation(ctx, row, m, func(f *session.MutationFile) error { return next(f.Delete) })
	}
	d := s.codexDeleteOwner(m)
	if d == nil {
		return logicalUnavailable("native_owner_unavailable")
	}
	return d.WithDeletion(ctx, m.Key, row.CWD, mode, next)
}

func (s *Server) deleteAll(ctx context.Context, row catalog.Logical, ms []catalog.Member, confirmation string) error {
	if confirmation == "" || s.deleteAllHint(row.ID, row.Hidden, ms) != confirmation {
		return logicalUnavailable("delete_changed")
	}
	check := func(ctx context.Context) error {
		return s.index.CheckDeleteAll(ctx, row.ID, ms)
	}
	mutate := func(commit nativeCommit) error {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		if check(ctx) != nil {
			return logicalUnavailable("native_mutation_unavailable")
		}
		// Use the full confirmed set, never the remainder of a partial deletion.
		mode := codex.DeleteExisting
		if row.Hidden && len(ms) == 1 {
			mode = codex.DeleteOrConfirmMissing
			if ms[0].Availability == "missing" {
				mode = codex.ConfirmMissingOnly
			}
		}
		removed := 0
		err := s.withRemovals(ctx, row, ms, mode, nil, func(ready []nativeRemoval) error {
			if check(ctx) != nil {
				return logicalUnavailable("native_mutation_unavailable")
			}
			for _, r := range ready {
				if err := ctx.Err(); err != nil {
					return err
				}
				if err := r.remove(); err != nil {
					return err
				}
				removed++
				if err := commit(func() error {
					return s.index.RecordMemberDeletion(s.ctx, row.ID, r.key, len(ms))
				}); err != nil {
					return driver.ErrDeliveryUnknown
				}
			}
			return nil
		})
		if removed > 0 || errors.Is(err, driver.ErrDeliveryUnknown) {
			s.changed()
		}
		switch {
		case err == nil:
			return nil
		case errors.Is(err, driver.ErrDeliveryUnknown):
			return logicalUnavailable("delete_unknown")
		case removed > 0:
			return logicalUnavailable("delete_partial")
		case errors.Is(err, codex.ErrThreadReferenced):
			return logicalUnavailable("delete_referenced")
		case errors.Is(err, codex.ErrDeleteUnsupported):
			return logicalUnavailable("hide_only")
		case errors.Is(err, driver.ErrBusy):
			return problem(proto.CodeReadOnly, "Codex session is busy")
		default:
			return err
		}
	}
	return s.withLogicalMutation(ctx, row, deleteAllMembers, "", check, mutate)
}
