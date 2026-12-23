package daemon

import (
	"context"
	"database/sql"
	"errors"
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
	m, err := s.index.CurrentMember(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		if _, err := s.index.Get(ctx, id); err != nil {
			return err
		}
		return logicalUnavailable("identity_pending")
	}
	if err != nil {
		return err
	}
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
	s.mu.Lock()
	h := s.logicalHandleLocked(id, v.File)
	s.mu.Unlock()
	if h == nil {
		return s.index.Rename(ctx, id, name)
	}
	// Order the index write and its projection together with native name events.
	err, ok := askActor(s.ctx, h, func() error {
		if v.File != "" {
			st, err := os.Lstat(v.File)
			if err != nil || h.file != v.File || h.selected == nil || !os.SameFile(st, h.selected) || st.Size() < h.selected.Size() {
				return problem(proto.CodeBadRequest, "session file was replaced on disk; reopen it")
			}
		}
		if h.retired || h.logicalID != id || h.coldMember.Key != m.Key {
			return logicalUnavailable("binding_changed")
		}
		if err := s.index.Rename(ctx, id, name); err != nil {
			return err
		}
		h.routes.aliased.Store(true)
		h.state.Name = name
		h.publish()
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
	if h.routes.aliased.Load() {
		if err := h.s.index.Rename(h.s.ctx, h.logicalID, ""); err != nil {
			return false
		}
		h.routes.aliased.Store(false)
	} else if h.state.Name == name {
		return false
	}
	h.state.Name = name
	return true
}
