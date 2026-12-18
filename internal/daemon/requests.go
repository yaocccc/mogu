package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi"
	"github.com/yaocccc/mogu/internal/daemon/backend/pirpc"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/proto"
)

func (h *handle) request(p *peer, f sessionCall) {
	if e := h.stopFrameTarget(f); e != nil {
		p.reply(f.ID, nil, e)
		return
	}
	if h.routes.piClosing != nil && !readsHistory(f.Method) && f.Method != proto.MethodSessionUnsubscribe {
		p.reply(f.ID, nil, logicalUnavailable("binding_closing"))
		return
	}
	if c := h.creation; c != nil && f.Method != proto.MethodSessionClose && f.Method != proto.MethodSessionUnsubscribe {
		// Only the live writer that received the create receipt may act on a
		// not-yet-published file. Do not restart it after ambiguous failure.
		if h.phase != proto.PhaseLive || p != c.creator && f.Method != proto.MethodSessionSubscribe {
			p.reply(f.ID, nil, logicalUnavailable("identity_pending"))
			return
		}
		m, _, err := c.reader.CreatedMetadata(p.ctx, c.rel, h.state.ID, c.cwd, h.selected)
		if err != nil {
			p.reply(f.ID, nil, err)
			return
		}
		if p != c.creator && m.Key.ID != h.state.ID {
			p.reply(f.ID, nil, logicalUnavailable("identity_pending"))
			return
		}
	}
	h.touch()
	ref := func(e error) { p.reply(f.ID, nil, e) }
	switch f.Method {
	case proto.MethodSessionSubscribe:
		if p.ctx.Err() == nil {
			opts := f.ref
			if opts.MaxBytes < 0 {
				ref(problem(proto.CodeBadRequest, "invalid subscription budget"))
				return
			}
			// A subscribe can race ahead of a pending plugin-change wakeup.
			if len(h.subs) > 0 && (h.extensions.config != h.s.plugins.backend.Load() || h.extensions.display.registry != h.s.plugins.toolViews()) {
				h.publish()
			}
			if opts.MaxBytes == 0 && h.segmented() && !h.fullTimelineFits() {
				ref(logicalUnavailable("history_too_large"))
				return
			}
			first := len(h.subs) == 0 // publishing may have detached an oversized reader
			if first {
				h.extensions.display = toolProjection{registry: h.s.plugins.toolViews()}
			}
			snap := h.snapshot
			snap.Meta = h.subscriptionMeta(p)
			var w *transcriptWindow
			if opts.MaxBytes > 0 {
				w = h.subscribeWindow(&snap, opts)
			} else if opts.ToolDisplay {
				w = &transcriptWindow{toolDisplay: true}
				snap.Items = h.projectFull(0, snap.Items)
				if h.segmented() && !h.displayTimelineFits() {
					ref(logicalUnavailable("history_too_large"))
					return
				}
			}
			h.subs[p] = w
			h.syncExtensions()
			// Mirror last-detach cleanup: no previous readers need a patch.
			// Project from full history even if this reader requested a window.
			if first {
				if views := h.extensionViews(); len(views) > 0 {
					h.snapshot.Meta.Extensions = views
					h.snapshot.Revision++
					// A metadata-only revision leaves both item sizes unchanged.
					h.advanceItemSizes(proto.Patch{Revision: h.snapshot.Revision}, len(h.snapshot.Items), h.snapshot.Items)
					snap.Meta.Extensions, snap.Revision = views, h.snapshot.Revision
				}
			}
			p.reply(f.ID, snap, nil)
			h.requestGit()
		}
		return
	case proto.MethodSessionHistory, proto.MethodSessionItemChunk:
		h.historyRequest(p, f.Frame)
		return
	case proto.MethodSessionUnsubscribe:
		was := h.removeSubscriber(p)
		ref(nil)
		if was && len(h.subs) == 0 {
			h.lastLeft()
		}
		return
	case proto.MethodSessionClose:
		v, ok := requestParams[proto.SessionCloseParams](p, f.Frame)
		if !ok {
			return
		}
		if h.usesController() {
			if h.routes.writer != nil || h.routes.hasWork() {
				ref(logicalUnavailable("negotiation_required"))
				return
			}
			// No writer to close. A saved native history need not have a Pi
			// file; leave its read-only view alive for the other subscribers.
			if len(h.subs) == 0 {
				h.retire("closed")
			}
			ref(nil)
			return
		}
		// Stops Pi for every client. A saved session stays a read-only view
		// for its subscribers; an unsaved one is gone (session.closed).
		if v.Force && h.client != nil {
			if err := h.interruptRouteOperations(); err != nil {
				ref(routeError(err))
				return
			}
			h.forceClosePi(ref)
			return
		}
		h.mayClose(v.Force, func(err error) {
			if err != nil {
				ref(err)
				return
			}
			h.stop(func(err error) {
				if err == nil {
					h.released("closed")
				}
				ref(err)
			})
		})
		return
	case proto.MethodFSFiles:
		h.s.searchFiles(p, f.Frame, h.state.Cwd)
		return
	case proto.MethodSessionDialog:
		v, ok := requestParams[proto.DialogResponse](p, f.Frame)
		if !ok {
			return
		}
		if v.TrustDirectory && !validTrustReply(f.Params) {
			p.reply(f.ID, nil, problem(proto.CodeBadRequest, "invalid directory trust response"))
			return
		}
		h.answer(p, f.ID, v)
		return
	}
	var cmd pirpc.Command
	var verifySetter func(piObservation) bool
	refresh := false
	var convert func(json.RawMessage) (any, error)
	switch f.Method {
	case proto.MethodSessionPrompt:
		v, ok := requestParams[proto.PromptParams](p, f.Frame)
		if !ok {
			return
		}
		if strings.TrimSpace(v.Text) == "" && len(v.Images) == 0 || v.Behavior != "" && v.Behavior != proto.BehaviorSteer && v.Behavior != proto.BehaviorFollowUp {
			ref(problem(proto.CodeBadRequest, "invalid prompt or streaming behavior"))
			return
		}
		cmd = pirpc.Prompt(v)
	case proto.MethodSessionAbort:
		if h.client == nil {
			ref(nil)
			return
		}
		cmd = pirpc.Abort()
	case proto.MethodSessionDequeue:
		// A native queue belongs to the live writer. Never start one to clear it.
		if h.client == nil || h.phase != proto.PhaseLive {
			p.reply(f.ID, proto.DequeueResult{}, nil)
			return
		}
		cmd = pirpc.Dequeue()
		refresh = true
	case proto.MethodSessionCompact:
		v, ok := requestParams[proto.CompactParams](p, f.Frame)
		if !ok {
			return
		}
		cmd = pirpc.Compact(v.Instructions)
		refresh = true
	case proto.MethodSessionModels:
		cmd = pirpc.Models()
		convert = func(raw json.RawMessage) (any, error) {
			var v proto.ModelsResult
			err := json.Unmarshal(raw, &v)
			v.Current = h.state.Model
			// The enabled subset is what pi-goui's model list shows by default.
			if patterns := pi.EnabledModels(h.s.cfg.AgentDir, h.state.Cwd); len(patterns) > 0 {
				v.Scoped = pi.ConfiguredModels(v.Models, patterns)
			}
			return v, err
		}
	case proto.MethodSessionSetModel:
		v, ok := requestParams[proto.SetModelParams](p, f.Frame)
		if !ok {
			return
		}
		if v.Provider == "" || v.ID == "" {
			ref(problem(proto.CodeBadRequest, "model provider and id required"))
			return
		}
		cmd = pirpc.SetModel(v.Provider, v.ID)
		verifySetter = func(s piObservation) bool { return s.provider == v.Provider && s.model == v.ID }
		refresh = true
	case proto.MethodSessionThinkingLevels:
		cmd = pirpc.ThinkingLevels()
		convert = func(raw json.RawMessage) (any, error) {
			var v proto.ThinkingLevelsResult
			err := json.Unmarshal(raw, &v)
			v.Current = h.state.Thinking
			return v, err
		}
	case proto.MethodSessionSetThinking:
		v, ok := requestParams[proto.SetThinkingParams](p, f.Frame)
		if !ok {
			return
		}
		if v.Level == "" {
			ref(problem(proto.CodeBadRequest, "thinking level required"))
			return
		}
		cmd = pirpc.SetThinking(v.Level)
		verifySetter = func(s piObservation) bool { return s.thinking == v.Level }
		refresh = true
	case proto.MethodSessionCommands:
		cmd = pirpc.Commands()
		convert = piResult[proto.CommandsResult]
	}
	h.ensureLive(func(err error) {
		if err != nil {
			ref(err)
			return
		}
		// A prompt never runs at a stale Codex mode; later commands keep
		// their order behind it.
		h.fastReady(cmd.IsPrompt(), func(err error) {
			if err != nil {
				ref(err)
				return
			}
			if (!p.routes.Load() || cmd.IsPrompt() || verifySetter != nil) && h.legacyRestricted() {
				ref(logicalUnavailable("logical_session_required"))
				return
			}
			if verifySetter != nil && h.logicalID != "" && h.creation == nil {
				h.legacySetter(p, f.Frame, cmd, verifySetter)
				return
			}
			if f.Method == proto.MethodSessionDequeue {
				if h.routes.awaitingReceipt() {
					ref(problem(proto.CodeBusy, "Pi input acknowledgement pending"))
					return
				}
				convert = h.piDequeueResult()
			}
			h.command(p, f.ID, cmd, refresh, convert)
		})
	})
}
func piResult[T any](raw json.RawMessage) (any, error) {
	var v T
	err := json.Unmarshal(raw, &v)
	return v, err
}

func callErr(err error) error {
	if err == nil {
		return nil
	}
	if _, ok := errors.AsType[*rpc.ResponseError](err); ok {
		return err
	}
	return problem(proto.CodeUnknown, "Pi command outcome unknown; not retried: "+err.Error())
}
func (h *handle) command(p *peer, id uint64, cmd pirpc.Command, refresh bool, convert func(json.RawMessage) (any, error)) {
	if h.inflight >= 33 || h.inflight >= 32 && !cmd.IsAbort() {
		p.reply(id, nil, problem(proto.CodeBusy, "too many pending Pi requests"))
		return
	}
	c, settled := h.client, h.settled
	var notice *turnNotice
	if cmd.IsPrompt() && h.routes.notice == nil && !h.dialogOrRunActive() {
		notice = h.newNotice(cmd.PromptText())
		h.routes.notice = notice
	}
	h.touch()
	h.call(cmd, 2*time.Minute, func(raw json.RawMessage, err error) {
		// A synchronous Pi may answer "handled" after emitting a complete run.
		// Without run evidence this is just an extension acknowledgement.
		if notice != nil && notice == h.routes.notice && (err != nil || pirpc.PromptHandled(raw) && h.settled == settled && !h.state.Busy) {
			h.routes.notice = nil
		}
		if s := h.routes.piSettlement; s != nil && s.waitingLocal && h.inflight == 0 && c == h.client && h.phase == proto.PhaseLive {
			defer h.checkPiSettlement()
		}
		if err != nil {
			p.reply(id, nil, err)
			return
		}
		if cmd.IsPrompt() {
			if pirpc.PromptStarted(raw) && h.settled == settled {
				h.pendingRun = true
			}
			h.modified = time.Now().UnixMilli()
		}
		// Settle a successful clear_queue before a refresh can certify idle.
		// Only rename verifies its result against the refreshed snapshot.
		var out any
		if convert != nil && !cmd.IsRename() {
			out, err = convert(raw)
		}
		done := func() {
			if cmd.IsRename() {
				out, err = convert(raw)
				h.s.changed()
			}
			h.publish()
			p.reply(id, out, err)
		}
		if refresh {
			// Acknowledge once the resulting state is published.
			h.requestRefresh(done)
			return
		}
		done()
	}, func() {
		p.reply(id, nil, problem(proto.CodeUnknown, "session closed before acknowledgement"))
	})
}

// The struct decoder accepts duplicate and case-folded keys and treats
// explicit null as absent. Require one unambiguous, standalone grant.
func validTrustReply(raw json.RawMessage) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return false
	}
	want := map[string]bool{"session": true, "dialog": true, "bindingEpoch": true, "trustDirectory": true}
	for d.More() {
		tok, err := d.Token()
		key, ok := tok.(string)
		if err != nil || !ok || !want[key] {
			return false
		}
		delete(want, key)
		var value json.RawMessage
		if d.Decode(&value) != nil {
			return false
		}
	}
	return len(want) == 0
}

// answer is first-come-first-served: the dialog leaves Meta.Dialogs before the
// response is written, so a concurrent answer gets not_found.
func (h *handle) answer(p *peer, id uint64, v proto.DialogResponse) {
	if i := h.asyncIndex(v.Dialog); i >= 0 {
		if v.TrustSession || v.TrustDirectory {
			p.reply(id, nil, problem(proto.CodeBadRequest, "trust not offered"))
			return
		}
		h.answerAsync(p, id, v, i)
		return
	}
	if r := h.routes.dialogs[v.Dialog]; r != nil {
		h.answerRouteDialog(p, id, v, r)
		return
	}
	i := slices.IndexFunc(h.dialogs, func(d proto.Dialog) bool { return d.ID == v.Dialog })
	if h.client == nil || i < 0 {
		p.reply(id, nil, problem(proto.CodeNotFound, "dialog no longer pending"))
		return
	}
	if v.TrustSession || v.TrustDirectory {
		p.reply(id, nil, problem(proto.CodeBadRequest, "trust not offered"))
		return
	}
	d := h.dialogs[i]
	if v.BindingEpoch != nil && *v.BindingEpoch != d.BindingEpoch || d.BindingEpoch != 0 && p.routes.Load() && v.BindingEpoch == nil {
		p.reply(id, nil, logicalUnavailable("stale_binding"))
		return
	}
	if d.TimeoutMS > 0 && time.Now().UnixMilli()-d.Created >= int64(d.TimeoutMS) {
		h.dialogs = slices.Delete(h.dialogs, i, i+1)
		h.publish()
		p.reply(id, nil, problem(proto.CodeNotFound, "dialog expired"))
		return
	}
	reply, err := pirpc.Answer(d, v)
	if err != nil {
		p.reply(id, nil, problem(proto.CodeBadRequest, err.Error()))
		return
	}
	h.dialogs = slices.Delete(h.dialogs, i, i+1)
	h.publish()
	respond := func(err error) { p.reply(id, nil, callErr(err)) }
	h.writePi(5*time.Second, func(ctx context.Context, c *rpc.Client, written chan<- struct{}) (json.RawMessage, error) {
		defer close(written)
		return nil, reply.Send(ctx, c)
	}, func(_ json.RawMessage, err error) { respond(err) }, respond)
}

// draftSettings turns the settings a client chose for a draft into the Pi
// commands applied before session.new returns.
func draftSettings(v proto.SessionNewParams) ([]pirpc.Command, error) {
	if (v.Provider == "") != (v.ModelID == "") {
		return nil, problem(proto.CodeBadRequest, "model provider and id must be given together")
	}
	var cmds []pirpc.Command
	if v.Provider != "" {
		cmds = append(cmds, pirpc.SetModel(v.Provider, v.ModelID))
	}
	if v.Thinking != "" {
		cmds = append(cmds, pirpc.SetThinking(v.Thinking))
	}
	return cmds, nil
}

// applySettings sends cmds one after another, then waits for the refreshed
// state to be published, so the caller's reply and later snapshots show the
// result. then gets the first error; lost runs instead if the handle is gone.
func (h *handle) applySettings(cmds []pirpc.Command, then func(error), lost func()) {
	if len(cmds) == 0 {
		then(nil)
		return
	}
	var next func(i int)
	next = func(i int) {
		if i == len(cmds) {
			h.confirmSettings(piRefreshAttempts, time.Now().Add(piRefreshRetryWindow), then)
			return
		}
		h.call(cmds[i], 30*time.Second, func(_ json.RawMessage, err error) {
			if err != nil {
				then(err)
				return
			}
			next(i + 1)
		}, lost)
	}
	next(0)
}

// A thinking_level_changed event can overtake the snapshot even after Pi
// acknowledged the setter. A fresh observation without a verified snapshot
// means the route read succeeded but lost that race. Retry only the read.
func (h *handle) confirmSettings(remaining int, deadline time.Time, then func(error)) {
	c, seq := h.client, h.refreshSeq+1
	h.requestRefresh(func() {
		observed := h.routes.piObservation.seq
		if h.routes.sending == nil && h.routes.selected == "" {
			// A legacy draft can ask for just one field. Even a partial
			// read may have been overtaken; startDraft checks the final one.
			observed = h.routes.piObservation.readSeq
		}
		switch {
		case c == nil || h.client != c || h.phase != proto.PhaseLive:
			then(problem(proto.CodeUnknown, "Pi stopped while applying settings"))
		case h.routes.lastVerified >= seq:
			then(nil)
		case observed >= seq && remaining > 1 && time.Now().Before(deadline):
			h.confirmSettings(remaining-1, deadline, then)
		default:
			then(problem(proto.CodeUnknown, "could not verify Pi settings"))
		}
	})
}

// call sends one command in the handle's write order without blocking the
// actor and runs then on the actor with its result. A command whose Pi
// instance went away is reported as unknown; lost runs if the actor is gone.
func (h *handle) call(cmd pirpc.Command, timeout time.Duration, then func(json.RawMessage, error), lost func()) {
	c := h.client
	h.writePi(timeout, cmd.Write, func(raw json.RawMessage, err error) {
		h.touch()
		if c != h.client || h.phase != proto.PhaseLive {
			then(nil, problem(proto.CodeUnknown, "Pi instance stopped; command not retried"))
			return
		}
		then(raw, callErr(err))
	}, func(error) { lost() })
}

// Serialize writes, not replies. A prompt must reach Pi before a later
// abort or dialog answer, even when the prompt is waiting for that answer.
// Only then runs on the actor. lost must not access its mutable state.
func (h *handle) writePi(timeout time.Duration,
	write func(context.Context, *rpc.Client, chan<- struct{}) (json.RawMessage, error),
	then func(json.RawMessage, error), lost func(error)) {
	c, prev, written := h.client, h.lastWrite, make(chan struct{})
	h.lastWrite = written
	h.inflight++
	h.goWithTimeout(h.s.ctx, timeout, func(ctx context.Context) {
		if prev != nil {
			<-prev
		}
		raw, err := write(ctx, c, written)
		if !h.post(func() {
			h.inflight--
			then(raw, err)
		}) && lost != nil {
			lost(err)
		}
	})
}
