package daemon

import (
	"strings"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
)

var forkTimeout = 30 * time.Second

func forkProblem(reason, msg string) *proto.Error {
	return &proto.Error{Code: proto.CodeUnavailable, Message: msg, Reason: reason}
}

func (s *Server) forkSession(p *peer, f proto.Frame) {
	v, ok := requestParams[proto.SessionForkParams](p, f)
	if !ok {
		return
	}
	if v.Session == "" || v.Entry == "" || strings.HasPrefix(v.Entry, "/") {
		p.reply(f.ID, nil, problem(proto.CodeBadRequest, "session and entry are required"))
		return
	}
	h := s.lookupHandle(v.Session)
	if h != nil {
		if err := s.handleAccess(p, h, f.Method); err != nil {
			p.reply(f.ID, nil, err)
			return
		}
	}
	gone := problem(proto.CodeNotFound, "unknown session")
	if h == nil || !h.deliver(p, f.ID, len(f.Params), gone, func() { h.fork(p, f.ID, v) }) {
		p.reply(f.ID, nil, gone)
	}
}

func (h *handle) fork(p *peer, id uint64, v proto.SessionForkParams) {
	if err := h.checkActionTarget(v.Target); err != nil {
		p.reply(id, nil, err)
		return
	}
	if !h.ownerCapabilities().Fork {
		p.reply(id, nil, logicalUnavailable("unsupported_fork"))
		return
	}
	if err := h.forkRoute(p, id, v); err != nil {
		p.reply(id, nil, err)
	}
}
