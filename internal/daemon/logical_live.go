package daemon

import "github.com/yaocccc/mogu/internal/proto"

// Caller holds mu.
func (s *Server) liveForLocked(p *peer) proto.SessionsLive {
	rows := make([]proto.SessionInfo, 0, len(s.live))
	for _, v := range s.live {
		if h := s.handles[v.Session]; h != nil && h.metaVisibility(p) == readOnlyDraft {
			v.ReadOnly = true
		}
		rows = append(rows, v)
	}
	return proto.SessionsLive{Sessions: rows}
}

func (s *Server) broadcastLiveLocked() {
	// Only draft creators see a different live list. Share the encoded
	// read-only version among the remaining peers.
	common := event(proto.EventSessionsLive, s.liveForLocked(nil))
	for p := range s.peers {
		msg := common
		for _, v := range s.live {
			if h := s.handles[v.Session]; h != nil && h.creation != nil && h.creation.creator == p {
				msg = event(proto.EventSessionsLive, s.liveForLocked(p))
				break
			}
		}
		p.send(msg)
	}
}

// Attach authenticated discovery evidence to the existing live actor.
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
			if h.usesController() || !h.matchesPiFile(m.Key) || (h.logicalID != "" && h.logicalID != v.ID) {
				return
			}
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
			s.mu.Unlock()
			h.parentID, h.source, h.availability = v.ParentID, source, availability
			h.publish()
		})
	}
}
