package daemon

import (
	"strings"

	"github.com/yaocccc/mogu/internal/proto"
)

// Caller holds mu. Do not share legacy live broadcasts with a negotiated peer:
// an old client treats every advertised file/handle as a writable Pi session.
func (s *Server) liveForLocked(logical bool) proto.SessionsLive {
	rows := make([]proto.SessionInfo, 0, len(s.live))
	for _, v := range s.live {
		if !logical {
			if v.File == "" || s.legacyBlocked[v.Session] {
				continue
			}
			v.Hidden = false
			v.LogicalID, v.ParentLogicalID, v.Source, v.Availability = "", "", "", ""
		}
		rows = append(rows, v)
	}
	return proto.SessionsLive{Sessions: rows}
}
func (s *Server) broadcastLiveLocked() {
	var msgs [2]outgoing
	for p := range s.peers {
		n := 0
		if p.logical.Load() {
			n = 1
		}
		if msgs[n].data == nil {
			msgs[n] = event(proto.EventSessionsLive, s.liveForLocked(n == 1))
		}
		p.send(msgs[n])
	}
}

// Legacy session.new allocates a runtime handle before the conversation is
// saved. Once discovery authenticates it, attach its durable identity to the
// existing actor, rather than constructing a second writer-capable handle.
func (s *Server) reconcileLive() {
	s.mu.Lock()
	hs := make([]*handle, 0, len(s.live))
	for _, i := range s.live {
		if h := s.handles[i.Session]; h != nil && h.file != "" && !h.usesController() {
			hs = append(hs, h)
		}
	}
	s.mu.Unlock()
	for _, h := range hs {
		v, m, err := s.fileMember(s.ctx, h.file, false)
		if err != nil {
			continue
		}
		ms, err := s.index.Members(s.ctx, v.ID)
		if err != nil {
			continue
		}
		source, availability := s.describe(ms)
		h.post(func() {
			tag, _, _ := strings.Cut(m.Key.Discriminator, ":")
			if h.usesController() || h.state.ID != m.Key.ID || h.selected == nil || legacyInode(h.selected) != tag || (h.logicalID != "" && h.logicalID != v.ID) {
				return
			}
			blocked := !s.legacyVisible(v, ms)
			s.mu.Lock()
			if s.handles[h.id] != h {
				s.mu.Unlock()
				return
			}
			if other := s.byLogical[v.ID]; other != nil && other != h {
				s.mu.Unlock()
				return
			}
			h.logicalID = v.ID
			s.byLogical[v.ID] = h
			changed := s.legacyBlocked[h.id] != blocked
			s.legacyBlocked[h.id] = blocked
			s.mu.Unlock()
			h.parentID, h.source, h.availability = v.ParentID, source, availability
			// A temporary settings fence doesn't end subscriptions to the same
			// Pi generation. A real selection still detaches them in routeRequest.
			if blocked && len(h.dialogs) == 0 && !(h.routes.legacySetting && len(ms) == 1 && !v.Hidden && v.SelectionVersion == h.routes.version) {
				for p := range h.subs {
					if !p.logical.Load() {
						p.send(event(proto.EventSessionClosed, proto.SessionClosed{Session: h.id, Reason: "logical_session_required"}))
						delete(h.subs, p)
					}
				}
			}
			h.publish()
			if changed {
				s.mu.Lock()
				s.broadcastLiveLocked()
				s.mu.Unlock()
			}
		})
	}
}
