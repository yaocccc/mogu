package daemon

import (
	"context"
	"slices"

	"github.com/yaocccc/mogu/internal/maputil"
	"github.com/yaocccc/mogu/internal/proto"
)

// Runtime handle registry and lookup boundaries on Server (all guarded by s.mu):
//
// Lookup indexes:
//   - handles:   every active actor by temporary handle.id, including unpublished drafts.
//   - byLogical: published handles by durable logicalId; unpublished drafts stay absent.
//   - files:     primary file-store handles by canonical file path, including unpublished
//                file-backed drafts so path conflicts and disk replacements are detected.
//
// Coordination and fences:
//   - opening:      per-logicalId open/mutation serialization channel.
//   - routeCleanup: retired writers still closing asynchronously; fences new writers and
//                   native mutations on the same native session.
//
// Display projections (not lookup indexes; maintained in server.go and logical.go):
//   - live and handle.listed: last published SessionInfo snapshots for sessions.live and
//                             sessions.list overlay.

// startHandle publishes the lookup keys and registers the actor with Close
// under the same lock. Unpublished drafts stay out of byLogical until publishHandle.
func (s *Server) startHandle(h *handle) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ctx.Err(); err != nil {
		return err
	}
	if h.file != "" {
		maputil.Put(&s.files, h.file, h)
	}
	if h.logicalID != "" && h.creation == nil {
		maputil.Put(&s.byLogical, h.logicalID, h)
	}
	maputil.Put(&s.handles, h.id, h)
	s.wg.Add(1)
	go h.loop()
	return nil
}

// publishHandle promotes an unpublished draft handle into byLogical once its
// durable logical session and native reference are committed.
func (s *Server) publishHandle(h *handle, logicalID, instance string) {
	s.mu.Lock()
	h.logicalID = logicalID
	h.source, h.availability = instance, "available"
	if s.handles[h.id] == h {
		maputil.Put(&s.byLogical, logicalID, h)
	}
	h.creation = nil
	s.mu.Unlock()
}

// remove unregisters h from every lookup index and the live projection only if
// the entry still points to h, so a retiring stale handle never evicts a newer one.
func (s *Server) remove(h *handle) {
	s.mu.Lock()
	defer s.mu.Unlock()
	current := s.handles[h.id] == h
	if current {
		delete(s.handles, h.id)
	}
	if s.byLogical[h.logicalID] == h {
		delete(s.byLogical, h.logicalID)
	}
	if s.files[h.file] == h {
		delete(s.files, h.file)
	}
	if !current {
		return
	}
	n := len(s.live)
	s.live = slices.DeleteFunc(s.live, func(i proto.SessionInfo) bool { return i.Session == h.id })
	if n != len(s.live) {
		s.broadcastLiveLocked()
	}
}

// Copy membership under mu. Posting to a handle must wait until after unlock.
func (s *Server) handlesLocked() []*handle {
	hs := make([]*handle, 0, len(s.handles))
	for _, h := range s.handles {
		hs = append(hs, h)
	}
	return hs
}

func (s *Server) lookupHandle(id string) *handle {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.handles[id]
}

func (s *Server) handleLogicalID(sessionID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h := s.handles[sessionID]; h != nil {
		return h.logicalID
	}
	return ""
}

// logicalHandle returns the published handle for id, excluding unpublished drafts.
func (s *Server) logicalHandle(id string) *handle {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.byLogical[id]
}

// recoveryHandleLocked resolves id across published handles first, then scans
// active handles so unpublished drafts stay discoverable to recovery without
// entering the public byLogical index. Caller holds s.mu.
func (s *Server) recoveryHandleLocked(id string) *handle {
	if h := s.byLogical[id]; h != nil {
		return h
	}
	// Every entry in byLogical is a distinct handle in handles. When no handle
	// is unpublished (no pending draft), handles cannot hold another entry for id.
	if len(s.handles) <= len(s.byLogical) {
		return nil
	}
	for _, h := range s.handles {
		if h.logicalID == id {
			return h
		}
	}
	return nil
}

func (s *Server) recoveryHandle(id string) *handle {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.recoveryHandleLocked(id)
}

// openTargetHandleLocked resolves any existing handle owning id (including a
// draft mid-publication before attachCreation) or, failing that, a handle still
// bound to file. Caller holds s.mu.
func (s *Server) openTargetHandleLocked(id, file string) *handle {
	if h := s.recoveryHandleLocked(id); h != nil || file == "" {
		return h
	}
	return s.files[file]
}

func (s *Server) openTargetHandle(id, file string) *handle {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.openTargetHandleLocked(id, file)
}

// fileFirstHandle checks the primary file index before durable/draft handle
// lookup so a delete addressed by file path detects an existing handle holding
// an older session at the same path after an external file replacement.
func (s *Server) fileFirstHandle(file, logicalID string) (*handle, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.files[file]
	if h == nil {
		h = s.recoveryHandleLocked(logicalID)
	}
	if h == nil {
		return nil, ""
	}
	return h, h.logicalID
}

func (s *Server) hasFileHandle(file string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.files[file] != nil
}

func (s *Server) hasConflictingFileHandle(file, logicalID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	alias := s.files[file]
	return alias != nil && alias != s.byLogical[logicalID]
}

func (s *Server) isCurrentHandle(h *handle, logicalID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.handles[h.id] == h && s.recoveryHandleLocked(logicalID) == h
}

func (s *Server) reserveLogicalOpen(ctx context.Context, id string) (func(), error) {
	for {
		s.mu.Lock()
		wait := s.opening[id]
		if wait == nil {
			wait = make(chan struct{})
			maputil.Put(&s.opening, id, wait)
			s.mu.Unlock()
			return func() { s.mu.Lock(); delete(s.opening, id); close(wait); s.mu.Unlock() }, nil
		}
		s.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}
