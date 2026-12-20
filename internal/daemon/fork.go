package daemon

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/pirpc"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
)

// On Pi, session.fork copies one turn's history into a new session file, as
// pi-goui's "fork from this turn" (core/ui/fork.go) does. The source session
// and its Pi are never touched: no fork/switch_session/new_session is sent,
// nothing is started, and the source file is only read. A running session
// gives its authoritative branch through get_entries; a cold one is read
// from the selected file. The copied prefix is checked against the
// history the request was made on (ForkCheckpoint), not the revision, so
// later streaming does not stop forking an earlier turn.

var forkTimeout = 30 * time.Second

func forkProblem(reason, msg string) *proto.Error {
	return &proto.Error{Code: proto.CodeUnavailable, Message: msg, Reason: reason}
}

// forkRequest is what the actor captured when the request arrived.
type forkRequest struct {
	p                 *peer
	id                uint64
	selected          string
	file, source, cwd string
	name              string
	rev               uint64
	target            *proto.ActionTarget
	history           session.ForkCheckpoint
	client            *rpc.Client // nil: read the selected file
	entries           json.RawMessage
	plan              *session.ForkPlan
	review            session.ForkPreview
	err               error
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
	if h.usesController() {
		if err := h.forkRoute(p, id, v); err != nil {
			p.reply(id, nil, err)
		}
		return
	}
	selected, _, _ := strings.Cut(v.Entry, "/")
	switch {
	case h.phase == proto.PhaseStarting:
		// Fork from the branch Pi reports once it runs (or the file if it
		// fails to start).
		h.startWaiters = append(h.startWaiters, func(error) { h.fork(p, id, v) })
		return
	case h.state.File == "" || h.state.ID == "" || !h.saved():
		p.reply(id, nil, problem(proto.CodeBadRequest, "the session has no saved history yet"))
		return
	case h.client != nil && h.phase != proto.PhaseLive:
		p.reply(id, nil, forkProblem(proto.ForkFailed, "the session's Pi is not ready"))
		return
	}
	// Scan from the tip once. A running turn only fences the newest
	// user message. The entry ID before "/" can be a native ID or alias.
	known, last := false, true
	for _, it := range slices.Backward(h.state.Items) {
		if it.Role != "user" {
			continue
		}
		if id, _, _ := strings.Cut(it.ID, "/"); id == selected {
			known = true
			break
		}
		last = false
	}
	if !known {
		p.reply(id, nil, forkProblem(proto.ForkNoTurn, "the entry is not a user message of this session"))
		return
	}
	if h.runActive() && last {
		p.reply(id, nil, forkProblem(proto.ForkBusyTurn, "that turn is still running"))
		return
	}
	r := &forkRequest{p: p, id: id, selected: selected, file: h.file, source: h.state.ID, cwd: h.state.Cwd,
		name: session.DisplayName(h.state), rev: h.rev, history: h.state.ForkCheckpoint(), target: v.Target}
	if h.client != nil {
		r.client = h.client
		h.inflight++ // busy, and never reclaimed, while Pi is asked
	}
	selectedFile := h.selected
	h.goWithTimeout(h.s.ctx, forkTimeout, func(ctx context.Context) {
		if r.client != nil {
			r.entries, r.err = pirpc.Entries(ctx, r.client)
		} else {
			r.entries, r.err = session.ReadForkSource(r.file, r.source, selectedFile)
		}
		r.prepare()
		if !h.post(func() {
			if r.client != nil {
				h.inflight--
			}
			h.forkPrepared(r)
		}) {
			p.reply(id, nil, problem(proto.CodeNotFound, "session closed"))
		}
	})
}

// prepare runs off the actor: resolve the selection, build the plan and
// verify its content against the request's history (pi-goui prepare).
func (r *forkRequest) prepare() {
	if r.err != nil {
		r.err = forkProblem(proto.ForkFailed, "reading the session failed: "+r.err.Error())
		return
	}
	selected, err := r.history.ResolveUserID(r.selected, r.entries)
	if err == nil {
		r.plan, err = session.PrepareFork(selected, r.entries)
	}
	r.entries = nil // the plan owns the prefix
	if err != nil {
		if strings.Contains(err.Error(), "no longer on the active branch") {
			r.err = forkProblem(proto.ForkChanged, "the conversation changed; choose the turn again")
		} else {
			r.err = forkProblem(proto.ForkFailed, "reading the session failed: "+err.Error())
		}
		return
	}
	r.review = r.plan.Review()
	if r.review.NextUserID == "" {
		return // the last turn: the actor checks it is not running
	}
	if !r.review.ReplyCompleted {
		r.err = forkProblem(proto.ForkIncompleteReply, "the turn's reply did not finish")
		return
	}
	if !r.history.Matches(r.review) {
		r.err = forkProblem(proto.ForkChanged, "the conversation changed; choose the turn again")
	}
}

// forkPrepared runs on the actor with the prepared plan.
func (h *handle) forkPrepared(r *forkRequest) {
	if r.err != nil {
		r.p.reply(r.id, nil, r.err)
		return
	}
	if h.retired || h.file != r.file || h.state.ID != r.source || h.client != r.client || h.routes.piClosing != nil ||
		h.checkActionTarget(r.target) != nil || !h.ownerCapabilities().Fork {
		r.p.reply(r.id, nil, forkProblem(proto.ForkChanged, "the session changed; choose the turn again"))
		return
	}
	if r.review.NextUserID == "" {
		// The whole conversation: only while no run can extend it.
		if h.runActive() || h.rev != r.rev {
			r.p.reply(r.id, nil, forkProblem(proto.ForkBusyTurn, "that turn is still running"))
			return
		}
		h.persistFork(r, nil)
		return
	}
	// Later streaming changes the revision without touching this turn.
	current := h.state.ForkCheckpoint()
	if current.SamePrefix(r.history, r.review) {
		h.persistFork(r, nil)
		return
	}
	h.persistFork(r, &current) // revalidate its content off the actor
}

func (h *handle) persistFork(r *forkRequest, recheck *session.ForkCheckpoint) {
	root, logicalID := h.s.cfg.AgentDir, h.logicalID
	h.ops.Go(func() {
		if recheck != nil && !recheck.Matches(r.review) {
			r.p.reply(r.id, nil, forkProblem(proto.ForkChanged, "the conversation changed; choose the turn again"))
			return
		}
		ctx := h.s.ctx
		row, source, err := h.s.fileMember(ctx, r.file, false)
		if err != nil || row.ID != logicalID || row.Hidden || source.Key.ID != r.source || h.s.index.CheckTail(ctx, logicalID) != nil {
			r.p.reply(r.id, nil, forkProblem(proto.ForkChanged, "the source history changed"))
			return
		}
		f, err := r.plan.PersistNumbered(root, r.file, r.source, r.cwd, r.name)
		if err != nil {
			r.p.reply(r.id, nil, forkProblem(proto.ForkFailed, "writing the fork failed: "+err.Error()))
			return
		}
		// The child may be opened directly from the reply before the next
		// discovery pass. Publish its authenticated parent before replying.
		child, member, err := h.s.fileMember(ctx, f.Path, true)
		verified := err == nil && child.ID != "" && child.ID != logicalID && member.Instance == source.Instance && member.Key.ID == f.ID
		if verified {
			_, err = h.s.index.NoteParent(ctx, member.Key, source.Key)
		}
		h.s.changed()
		if !verified || err != nil {
			r.p.reply(r.id, nil, forkProblem("delivery_unknown", "the fork may have been created; check history before trying again"))
			return
		}
		r.p.reply(r.id, proto.SessionForked{File: f.Path, NativeID: f.ID, Name: f.Name, Cwd: f.Cwd, ParentFile: f.Origin.ParentSession, Turn: r.review.Turn}, nil)
	})
}
