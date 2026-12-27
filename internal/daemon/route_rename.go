package daemon

import (
	"context"
	"os"

	"github.com/yaocccc/mogu/internal/proto"
)

// A file is only a locator. Changing an alias never needs native write access.
func (s *Server) renameAlias(ctx context.Context, v proto.SessionsRenameParams) error {
	if (v.File == "") == (v.LogicalID == "") {
		return problem(proto.CodeBadRequest, "provide exactly one of file or logicalId")
	}
	name, err := sessionName(v.Name)
	if err != nil {
		return err
	}
	id := v.LogicalID
	if v.File != "" {
		row, _, err := s.fileMember(ctx, v.File, true)
		if err != nil {
			return err
		}
		id = row.ID
	}
	release, err := s.reserveLogicalOpen(ctx, id)
	if err != nil {
		return err
	}
	defer release()
	sess, err := s.boundSession(ctx, id)
	if err != nil {
		return err
	}
	m := sess.Native
	if m.Availability == "deleted" || m.Availability == "missing" {
		return problem(proto.CodeNotFound, "session not found")
	}
	if v.File != "" {
		if s.primaryFilePath(m) != v.File {
			return logicalUnavailable("unverified_identity")
		}
		row, _, err := s.verifyFileMember(ctx, v.File, id, m.Key)
		if err != nil {
			return err
		}
		if row.Hidden {
			return logicalUnavailable("unverified_identity")
		}
	}
	h := s.openTargetHandle(id, v.File)
	if h == nil {
		if err := s.index.Rename(ctx, id, name); err != nil {
			return err
		}
		s.refreshInbox(id)
		return nil
	}
	// Order the index write and its projection together with native name events.
	err, ok := askActor(s.ctx, h, func() error {
		if v.File != "" {
			st, err := os.Lstat(v.File)
			if err != nil || h.file != v.File || !sameOrGrownFile(h.selected, st) {
				return problem(proto.CodeBadRequest, "session file was replaced on disk; reopen it")
			}
		}
		if h.retired || h.creation != nil || h.logicalID != id || h.nativeRef.Key != m.Key {
			return logicalUnavailable("binding_changed")
		}
		if err := s.index.Rename(ctx, id, name); err != nil {
			return err
		}
		h.routes.aliased = true
		h.state.Name = name
		h.publish()
		if !running(h.phase) {
			s.refreshInbox(id)
		}
		return nil
	})
	if !ok {
		return logicalUnavailable("session_closed")
	}
	return err
}

// Only explicit changes from the current writer supersede a manual alias.
// Even a matching name must release the alias so future reads follow the owner.
func (h *handle) applyNativeName(name string) bool {
	if h.retired {
		return false
	}
	if h.routes.aliased {
		if err := h.s.index.Rename(h.s.ctx, h.logicalID, ""); err != nil {
			return false
		}
		h.routes.aliased = false
	} else if h.state.Name == name {
		return false
	}
	h.state.Name = name
	return true
}
