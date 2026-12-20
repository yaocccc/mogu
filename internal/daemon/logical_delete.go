package daemon

import (
	"context"
	"encoding/hex"
	"errors"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
)

// Bind confirmation to the exact native owner. Pi uses its file mutation path.
func (s *Server) deleteAllHint(id string, hidden bool, ms []catalog.Member) string {
	if s.index == nil || s.backends == nil || len(ms) != 1 {
		return ""
	}
	m := ms[0]
	if m.Availability != "available" && !(hidden && m.Availability == "missing") || s.codexDeleteOwner(m) == nil {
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
		m := ms[0]
		if s.blockedRouteWriter(m.Instance, m.Key) {
			return logicalUnavailable("cleanup_pending")
		}
		d := s.codexDeleteOwner(m)
		if d == nil {
			return logicalUnavailable("native_owner_unavailable")
		}
		mode := codex.DeleteExisting
		if row.Hidden {
			mode = codex.DeleteOrConfirmMissing
			if m.Availability == "missing" {
				mode = codex.ConfirmMissingOnly
			}
		}
		// Native deletion can succeed even if releasing the process fails.
		removed := false
		err := d.WithDeletion(ctx, m.Key, row.CWD, mode, func(remove func() error) error {
			if check(ctx) != nil {
				return logicalUnavailable("native_mutation_unavailable")
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := remove(); err != nil {
				return err
			}
			removed = true
			if err := commit.record(func() error {
				return s.index.RecordMemberDeletion(s.ctx, row.ID, m.Key, 1)
			}); err != nil {
				return driver.ErrDeliveryUnknown
			}
			return nil
		})
		if removed || errors.Is(err, driver.ErrDeliveryUnknown) {
			s.changed()
		}
		switch {
		case err == nil:
			return nil
		case errors.Is(err, driver.ErrDeliveryUnknown):
			return logicalUnavailable("delete_unknown")
		case removed:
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
