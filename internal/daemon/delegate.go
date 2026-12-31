package daemon

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/maputil"
	"github.com/yaocccc/mogu/internal/proto"
)

type localReply struct {
	value any
	err   error
}

func (s *Server) localPeer(ctx context.Context, parent string) *peer {
	return &peer{s: s, ctx: ctx, delegateParent: parent, local: make(chan localReply, 1)}
}

func (p *peer) awaitLocal() (any, error) {
	select {
	case r := <-p.local:
		return r.value, r.err
	case <-p.ctx.Done():
		return nil, p.ctx.Err()
	case <-p.s.ctx.Done():
		return nil, p.s.ctx.Err()
	}
}

// Freeze membership for deletion, but allow concurrent child launches. Neither
// side may wait for the other: the parent writer may be awaiting this tool.
func (s *Server) reserveDelegation(parent string, deleting bool) func() {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := s.delegating[parent]
	if n < 0 || deleting && n != 0 {
		return nil
	}
	if deleting {
		n = -1
	} else {
		n++
	}
	maputil.Put(&s.delegating, parent, n)
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.delegating[parent] > 1 {
			s.delegating[parent]--
		} else {
			delete(s.delegating, parent)
		}
	}
}

var errAgentWorktreeKept = errors.New("Git worktree and branch were created and kept for manual cleanup")

func (s *Server) createSubagent(ctx context.Context, parent string, profiles delegateProfiles, in createAgent) (result any, resultErr error) {
	started := time.Now().UnixNano()
	profile, ok := profiles[in.Profile]
	title, err := sessionName(in.Title)
	if !ok || err != nil || strings.TrimSpace(in.Prompt) == "" {
		return nil, errInvalidAgentArguments
	}
	release := s.reserveDelegation(parent, false)
	if release == nil {
		return nil, logicalUnavailable("writer_busy")
	}
	defer release()
	owner, err := s.index.GetSession(ctx, parent)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err != nil || owner.DelegatedBy != "" || owner.Native.Availability == "deleted" {
		return nil, catalog.ErrOwnership
	}
	cwd, err := s.existingDirectory(owner.CWD)
	if err != nil {
		return nil, err
	}
	v := proto.SessionNewParams{Cwd: cwd, ProjectCwd: owner.ProjectCWD, Thinking: profile.Thinking}
	if in.Worktree {
		if err := s.preflightAgentWorktree(ctx, cwd, v.ProjectCwd, profile); err != nil {
			return nil, err
		}
		if v.ProjectCwd == "" {
			v.ProjectCwd = cwd
		}
		w, err := s.agentWorktree(cwd)
		if err != nil {
			return nil, err
		}
		v.Cwd = w.Cwd
		defer func() {
			if resultErr != nil {
				resultErr = errors.Join(resultErr, errAgentWorktreeKept)
				return
			}
			// A rejected first prompt can leave an empty draft that disappears
			// on shutdown. Request-backed writers can reject after we reply.
			op, ok := result.(agentReceipt)
			if !ok {
				return
			}
			notice := errAgentWorktreeKept.Error()
			switch {
			case op.State == "send_attempting":
				notice = "Git worktree and branch created; delivery pending; wait for the result; do not resend"
			case op.State == "unknown":
				notice += "; check delivery status; do not resend"
			case op.State != "failed" && !op.NotDelivered:
				return
			}
			op.WorktreeNotice = notice
			result = op
		}()
	}
	if v.ProjectCwd != "" && v.ProjectCwd != v.Cwd {
		if err := s.checkSessionWorktree(ctx, v.ProjectCwd, v.Cwd); err != nil {
			return nil, err
		}
	}
	r, err := s.delegateRoute(ctx, v.Cwd, profile)
	if err != nil {
		return nil, err
	}
	v.RouteID = r.RouteID
	p := s.localPeer(ctx, parent)
	opened, err := s.createRoute(p, v, r, title)
	if err != nil {
		return nil, err
	}
	h := s.lookupHandle(opened.Session.Session)
	if h == nil {
		return nil, logicalUnavailable("session_closed")
	}
	return p.submitAgent(h, in.Prompt, v.RouteID, v.Thinking, started, 0)
}

// preflightAgentWorktree rejects deterministic creation failures before
// creating persistent Git state. The caller still runs the final checks
// against the new checkout because model availability, worktree membership,
// and writer readiness can change or differ in the created directory.
func (s *Server) preflightAgentWorktree(ctx context.Context, cwd, projectCwd string, profile DelegateProfile) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.ctx.Err(); err != nil {
		return err
	}
	r, err := s.delegateRoute(ctx, cwd, profile)
	if err != nil {
		return err
	}
	if _, err := s.prepareCreateRoute(r.BackendID); err != nil {
		return err
	}
	if projectCwd != "" && projectCwd != cwd {
		if err := s.checkSessionWorktree(ctx, projectCwd, cwd); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.ctx.Err()
}

func (s *Server) agentWorktree(cwd string) (proto.Worktree, error) {
	select {
	case s.treeWrite <- struct{}{}:
		defer func() { <-s.treeWrite }()
	default:
		return proto.Worktree{}, logicalUnavailable("worktree_busy")
	}
	ctx, cancel := context.WithTimeout(s.ctx, time.Minute)
	defer cancel()
	// Keep this path component short enough for native approval prompts.
	return createWorktree(ctx, s.cfg.StateDir, proto.WorktreeCreateParams{Cwd: cwd, Name: "agent-" + strings.ToLower(rand.Text()[:12])})
}

// Only deliver can return this exact error, before the actor ran the call.
var errAgentNotTaken = logicalUnavailable("session_closed")

func (p *peer) sendAgentMessage(id, text string, delegatedAt, wakeAfter int64) (any, error) {
	if h := p.s.recoveryHandle(id); h != nil {
		result, err := p.submitAgent(h, text, "", "", delegatedAt, wakeAfter)
		if wakeAfter == 0 || err != errAgentNotTaken {
			return result, err
		}
		// The parent retired between lookup and admission. Resolve it as
		// cold once; a lost receipt or any other error never takes this path.
	}
	if err := p.s.openLogical(p, 1, id); err != nil {
		return nil, err
	}
	if _, err := p.awaitLocal(); err != nil {
		return nil, err
	}
	h := p.s.logicalHandle(id)
	if h == nil {
		return nil, logicalUnavailable("session_closed")
	}
	return p.submitAgent(h, text, "", "", delegatedAt, wakeAfter)
}

func (s *Server) messageChild(ctx context.Context, parent string, in agentMessage) (any, error) {
	started := time.Now().UnixNano()
	if strings.TrimSpace(in.Message) == "" {
		return nil, errInvalidAgentArguments
	}
	child, err := s.directChild(ctx, parent, in.To)
	if err != nil {
		return nil, err
	}
	if child.Hidden {
		return nil, logicalUnavailable("subagent_archived")
	}
	return s.localPeer(ctx, parent).sendAgentMessage(child.ID, in.Message, started, 0)
}

// Only the parent's MCP receipt exposes the selected intent. A steer has its
// own delivery ID, never a new dispatch credential.
type agentReceipt struct {
	proto.OperationStatus
	Action         string `json:"action"`
	WorktreeNotice string `json:"worktreeNotice,omitempty"`
}

func receiptOf(op catalog.Operation) agentReceipt {
	action := "dispatch"
	if op.Intent == "steer" {
		action = "steer"
	}
	return agentReceipt{OperationStatus: statusOf(op), Action: action}
}

// Native acceptance is independent of the ledger reply: the parent turn
// may already have failed by the time its ACK reaches the actor.
type acceptedReport struct{ proto.OperationStatus }

func (s *Server) messageParent(ctx context.Context, child, parent, message string) (any, error) {
	sender := s.recoveryHandle(child)
	if sender == nil {
		return nil, errStaleOperation
	}
	if strings.TrimSpace(message) == "" {
		return nil, errInvalidAgentArguments
	}
	if sender.delegatedBy != parent {
		return nil, catalog.ErrOwnership
	}
	var title string
	var notice *turnNotice
	since, ok := askActor(ctx, sender, func() int64 {
		title, notice = sender.snapshot.Meta.Title, sender.routes.notice
		return sender.routes.delegateOrigin
	})
	if !ok || since == 0 {
		return nil, errStaleOperation
	}
	text := fmt.Sprintf("[Subagent %s · %s]\n%s", child, title, message)
	p := s.localPeer(ctx, parent)
	p.explicitReport = true
	result, err := p.sendAgentMessage(parent, text, 0, since)
	if report, accepted := result.(acceptedReport); accepted {
		result = report.OperationStatus
		digest := reportDigest(message)
		sender.post(func() {
			// The parent may have been busy past the end of this dispatch.
			if notice != nil && sender.routes.notice == notice {
				notice.lastReport = &digest
			}
		})
	}
	return result, err
}

func (p *peer) submitAgent(h *handle, text, route, thinking string, delegatedAt, wakeAfter int64) (any, error) {
	v := &proto.SubmitParams{OperationID: rand.Text(), RouteID: route, Thinking: thinking, Text: text}
	f := sessionCall{Frame: proto.Frame{ID: 2, Method: proto.MethodSessionSubmit}, submit: v, delegatedAt: delegatedAt, wakeAfter: wakeAfter}
	for {
		result, err := p.callAgent(h, f)
		ready, wait := result.(chan struct{})
		if !wait {
			return result, err
		}
		select {
		case <-ready:
			v.RouteID, v.Thinking = "", ""
		case <-h.done:
			return nil, logicalUnavailable("session_closed")
		case <-p.ctx.Done():
			return nil, p.ctx.Err()
		}
	}
}

func (h *handle) inputBusy() bool {
	r := &h.routes
	// An ambiguous Stop reply can overtake the interrupted turn's end.
	// Neither user input nor a report may steer that turn in the gap.
	if r.stopOperation != "" && r.stopOperation == r.runningInput() {
		return true
	}
	return r.control.phase != controlIdle || r.sending != nil || r.stopping || r.settle != nil || r.opening != "" || r.live.compacting() || h.dialogOrRunActive()
}

func (h *handle) wakeBlocked() bool {
	r := &h.routes
	// Serialize separate result-triggered turns through settlement. Otherwise
	// a quick first result can finish before the second native steer arrives.
	active := r.runningInput()
	// A lost receipt forbids steering, not the next turn's idle check.
	return r.wakeLookup || h.inputBusy() || r.closing() || r.hasDebt() || r.mutating() || len(r.requests) > 1 ||
		r.inFlight() && (active == "" || active == r.wakeOperation || r.verifyIdle)
}

func (s *Server) directChild(ctx context.Context, parent, id string) (catalog.Logical, error) {
	if strings.TrimSpace(id) == "" {
		return catalog.Logical{}, errInvalidAgentArguments
	}
	child, err := s.index.Get(ctx, id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return catalog.Logical{}, err
	}
	if err != nil || child.DelegatedBy != parent || parent == "" {
		return catalog.Logical{}, catalog.ErrOwnership
	}
	return child, nil
}

// Serialize with cold opens and visibility edits. A warm child can also
// receive input directly, so check activity and commit inside its actor.
func (s *Server) archiveSubagent(ctx context.Context, parent string, in agentDispatch) (any, error) {
	if strings.TrimSpace(in.OperationID) == "" {
		return nil, errInvalidAgentArguments
	}
	child, err := s.directChild(ctx, parent, in.LogicalID)
	if err != nil {
		return nil, err
	}
	release, err := s.reserveLogicalOpen(ctx, child.ID)
	if err != nil {
		return nil, err
	}
	defer release()
	archive := func() error {
		return s.index.ArchiveSubagent(ctx, parent, child.ID, in.OperationID)
	}
	if h := s.recoveryHandle(child.ID); h != nil {
		var ok bool
		err, ok = askActor(s.ctx, h, func() error {
			if h.logicalID != child.ID || h.delegatedBy != parent || h.creation != nil ||
				h.phase == proto.PhaseStarting || h.phase == proto.PhaseStopping ||
				h.mutationBlocked() || h.routes.live.compacting() || h.routes.settle != nil || h.routes.hasUnknown() {
				return driver.ErrBusy
			}
			if err := archive(); err != nil {
				return err
			}
			h.setHidden(true)
			h.publish()
			return nil
		})
		if !ok {
			return nil, logicalUnavailable("session_closed")
		}
	} else {
		err = archive()
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errStaleOperation
	}
	if err != nil {
		return nil, err
	}
	s.changed()
	return in, nil
}

func (s *Server) interruptSubagent(ctx context.Context, parent string, in agentDispatch) (any, error) {
	if strings.TrimSpace(in.OperationID) == "" {
		return nil, errInvalidAgentArguments
	}
	child, err := s.directChild(ctx, parent, in.LogicalID)
	if err != nil {
		return nil, err
	}
	op, err := s.index.LastDelegation(ctx, child.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err != nil || op.ID != in.OperationID || terminalOperation(op.State) {
		return nil, errStaleOperation
	}
	h := s.recoveryHandle(child.ID)
	if h == nil {
		return nil, errStaleOperation
	}
	f := sessionCall{Frame: proto.Frame{ID: 2, Method: proto.MethodSessionAbort}, ref: proto.SessionRef{Operation: op.ID}}
	if _, err := s.localPeer(ctx, parent).callAgent(h, f); err != nil {
		return nil, err
	}
	return in, nil
}

func (s *Server) confirmedAgentSettings(ctx context.Context, id string, key driver.NativeKey) (string, string, error) {
	route, thinking, err := s.index.AppliedSettings(ctx, id, key)
	if errors.Is(err, sql.ErrNoRows) {
		return s.index.LastSubmitSettings(ctx, id)
	}
	return route, thinking, err
}

func (h *handle) agentSettings(ctx context.Context) (string, string, error) {
	// Only a steer is bound to the active turn. A later prompt can be
	// rejected after the writer has already confirmed a new selection.
	if h.routes.runningInput() != "" {
		return h.routes.active, h.routes.activeThinking, nil
	}
	route, thinking, err := h.s.confirmedAgentSettings(ctx, h.logicalID, h.nativeRef.Key)
	if !errors.Is(err, sql.ErrNoRows) || h.delegatedBy == "" {
		return route, thinking, err
	}
	// An unconfirmed dispatch supplies only the selection, never admission.
	op, err := h.s.index.LastDelegation(ctx, h.logicalID)
	return op.Route, op.Thinking, err
}

// Route selection and abort admission run on the recipient's actor. Never
// resubmit on a lost receipt, nor reapply the original profile on reuse.
func (p *peer) callAgent(h *handle, f sessionCall) (any, error) {
	f.gone = logicalUnavailable("session_closed")
	if !h.deliver(p, f.Frame, errAgentNotTaken, func() {
		if err := p.ctx.Err(); err != nil {
			p.reply(f.ID, nil, err)
			return
		}
		// An archive may have won after messageChild checked the index.
		if f.delegatedAt != 0 && h.hidden {
			p.reply(f.ID, nil, logicalUnavailable("subagent_archived"))
			return
		}
		// A blocked wake (notably before the parent's first ACK) has no
		// settings to resolve yet. Normal admission will park it for retry.
		if v := f.submit; v != nil && v.RouteID == "" && (f.wakeAfter == 0 || !h.wakeBlocked()) {
			var err error
			v.RouteID, v.Thinking, err = h.agentSettings(p.ctx)
			if err != nil {
				p.reply(f.ID, nil, err)
				return
			}
		}
		h.routeRequest(p, f)
	}) {
		return nil, errAgentNotTaken
	}
	return p.awaitLocal()
}

func delegateText(text string) string {
	return strings.TrimSpace(noticeText("assistant", text))
}

func delegateReport(text string) string {
	const limit = 8192
	const marker = " [truncated]"
	if len(text) <= limit {
		return text
	}
	return previewPrefix(text, limit-len("…")-len(marker)) + marker
}

// Only the live primary dispatch reaches this settlement boundary. A steer
// shares that execution. Neither the steer nor a history read reports again.
func (h *handle) reportDelegation(n *turnNotice, state, report string) {
	s, child, parent := h.s, h.logicalID, h.delegatedBy
	if state == "completed" {
		text := delegateText(n.output)
		if summary, _ := delegateSummary(text); summary != "" {
			_ = s.index.SetResultDigest(s.ctx, n.op, s.index.Digest([]byte(summary)))
		}
		if n.lastReport != nil && *n.lastReport == n.outputDigest {
			return
		}
		report = delegateReport(text)
	}
	message := fmt.Sprintf("[Subagent %s · operation %s · %s]\n%s", child, n.op, state, report)
	since := n.delegatedAt
	s.wg.Go(func() {
		// The actor captured its immutable owner, not a caller-supplied target.
		_, _ = s.localPeer(s.ctx, parent).sendAgentMessage(parent, message, 0, since)
	})
}

// Only parents receive wakes. Interrupts from a parent always target a child.
// A successful stop fences in-flight callbacks even after writer reclamation.
func (h *handle) stopDelegateWakes() {
	if h.delegatedBy != "" {
		return
	}
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	maputil.Put(&h.s.delegateStops, h.logicalID, time.Now().UnixNano())
}

func (h *handle) wakeStopped(since int64) bool {
	if since == 0 {
		return false
	}
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	return h.s.delegateStops[h.logicalID] >= since
}
