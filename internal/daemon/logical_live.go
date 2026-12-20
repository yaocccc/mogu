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
