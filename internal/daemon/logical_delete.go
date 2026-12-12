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
func (s *Server) deleteAllHint(id string, ms []catalog.Member) string {
	if s.index == nil || s.backends == nil || len(ms) == 0 || len(ms) == 1 && ms[0].Key.Kind == "pi" {
		return ""
	}
	remaining := false
	for _, m := range ms {
		if m.Availability == "deleted" {
			continue
		}
		if m.Availability != "available" || !s.nativePiOwner(m) && s.codexDeleteOwner(m) == nil {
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

// Each callback holds its lease until the whole batch returns. Reaching run
// means every remaining member has passed its native identity and idle checks.
// Members are ordered by native key (Codex before Pi), so an older App Server
// can reject deletion before we unlink any Pi history.
func (s *Server) withRemovals(ctx context.Context, row catalog.Logical, members []catalog.Member, ready []nativeRemoval, run func([]nativeRemoval) error) error {
	if len(members) == 0 {
		return run(ready)
	}
	m := members[0]
	if m.Availability == "deleted" {
		return s.withRemovals(ctx, row, members[1:], ready, run)
	}
	if s.blockedRouteWriter(m.Instance, m.Key) {
		return logicalUnavailable("cleanup_pending")
	}
	next := func(remove func() error) error {
		return s.withRemovals(ctx, row, members[1:], append(ready, nativeRemoval{m.Key, remove}), run)
	}
	if m.Key.Kind == "pi" {
		return s.withPiMutation(ctx, row, m, func(f *session.MutationFile) error { return next(f.Delete) })
	}
	d := s.codexDeleteOwner(m)
	if d == nil {
		return logicalUnavailable("native_owner_unavailable")
	}
	return d.WithDeletion(ctx, m.Key, row.CWD, next)
}

func (s *Server) deleteAll(ctx context.Context, row catalog.Logical, ms []catalog.Member, confirmation string) error {
	if confirmation == "" || s.deleteAllHint(row.ID, ms) != confirmation {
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
		removed := 0
		err := s.withRemovals(ctx, row, ms, nil, func(ready []nativeRemoval) error {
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
	return s.withLogicalMutation(ctx, row.ID, deleteAllMembers, "", check, mutate)
}
