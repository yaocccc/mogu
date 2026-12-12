package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/pirpc"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

func (h *handle) request(p *peer, f proto.Frame) {
	if e := h.stopFrameTarget(f); e != nil {
		p.reply(f.ID, nil, e)
		return
	}
	if h.routes.piClosing != nil && f.Method != proto.MethodSessionSubscribe && f.Method != proto.MethodSessionHistory && f.Method != proto.MethodSessionItemChunk && f.Method != proto.MethodSessionUnsubscribe {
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
			var opts proto.SessionRef
			if err := decode(f.Params, &opts); err != nil || opts.MaxBytes < 0 {
				ref(problem(proto.CodeBadRequest, "invalid subscription budget"))
				return
			}
			snap := h.snapshot
			if !p.nativeDialogsEnabled() {
				snap.Meta = h.withoutRouteDialogs(snap.Meta)
			}
			var w *transcriptWindow
			if opts.MaxBytes == 0 && h.segmented() && !h.fullTimelineFits() {
				ref(logicalUnavailable("history_too_large"))
				return
			}
			if opts.MaxBytes > 0 {
				w = h.subscribeWindow(&snap, opts.MaxBytes, opts.LazyToolDetails)
			}
			h.subs[p] = w
			p.reply(f.ID, snap, nil)
			if !h.usesController() {
				h.probeOwner()
			}
			h.requestGit()
		}
		return
	case proto.MethodSessionHistory, proto.MethodSessionItemChunk:
		h.historyRequest(p, f)
		return
	case proto.MethodSessionUnsubscribe:
		_, was := h.subs[p]
		delete(h.subs, p)
		ref(nil)
		if was && len(h.subs) == 0 {
			h.lastLeft()
		}
		return
	case proto.MethodSessionClose:
		var v proto.SessionCloseParams
		if err := decode(f.Params, &v); err != nil {
			ref(err)
			return
		}
		if h.usesController() {
			if h.routes.writer != nil || h.routes.sending != nil || len(h.routes.turns)+len(h.routes.queue) > 0 {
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
			if err == nil {
				err = h.stop()
			}
			if err == nil {
				h.released("closed")
			}
			ref(err)
		})
		return
	case proto.MethodFSFiles:
		var v proto.FSFilesParams
		if err := decode(f.Params, &v); err != nil {
			ref(err)
			return
		}
		out, err := filesIn(h.state.Cwd, v)
		p.reply(f.ID, out, err)
		return
	case proto.MethodSessionDialog:
		var v proto.DialogResponse
		if err := decode(f.Params, &v); err != nil {
			ref(err)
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
		var v proto.PromptParams
		if err := decode(f.Params, &v); err != nil {
			ref(err)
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
		cmd = pirpc.Dequeue()
		convert = func(raw json.RawMessage) (any, error) {
			var v proto.DequeueResult
			err := json.Unmarshal(raw, &v)
			return v, err
		}
		refresh = true
	case proto.MethodSessionCompact:
		var v proto.CompactParams
		if err := decode(f.Params, &v); err != nil {
			ref(err)
			return
		}
		cmd = pirpc.Compact(v.Instructions)
		refresh = true
	case proto.MethodSessionModels:
		cmd = pirpc.Models()
		convert = func(raw json.RawMessage) (any, error) {
			var v proto.ModelsResult
			err := json.Unmarshal(raw, &v)
			v.Current = view.ModelInfo(h.state.Model)
			// The enabled subset is what pi-goui's model list shows by default.
			if patterns := enabledModels(h.s.cfg.AgentDir, h.state.Cwd); len(patterns) > 0 {
				v.Scoped = configuredModels(v.Models, patterns)
			}
			return v, err
		}
	case proto.MethodSessionSetModel:
		var v proto.SetModelParams
		if err := decode(f.Params, &v); err != nil {
			ref(err)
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
		var v proto.SetThinkingParams
		if err := decode(f.Params, &v); err != nil {
			ref(err)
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
		convert = func(raw json.RawMessage) (any, error) {
			var v proto.CommandsResult
			err := json.Unmarshal(raw, &v)
			return v, err
		}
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
				h.legacySetter(p, f, cmd, verifySetter)
				return
			}
			h.command(p, f.ID, cmd, refresh, convert)
		})
	})
}
func callErr(err error) error {
	if err == nil {
		return nil
	}
	var rejected *rpc.ResponseError
	if errors.As(err, &rejected) {
		return err
	}
	return problem(proto.CodeUnknown, "Pi command outcome unknown; not retried: "+err.Error())
}
func (h *handle) command(p *peer, id uint64, cmd pirpc.Command, refresh bool, convert func(json.RawMessage) (any, error)) {
	if h.inflight >= 33 || h.inflight >= 32 && !cmd.IsAbort() {
		p.reply(id, nil, problem(proto.CodeBusy, "too many pending Pi requests"))
		return
	}
	c := h.client
	prev, written := h.lastWrite, make(chan struct{})
	h.lastWrite = written
	settled := h.settled
	h.inflight++
	h.touch()
	h.ops.Go(func() {
		ctx, cancel := context.WithTimeout(h.s.ctx, 2*time.Minute)
		defer cancel()
		if prev != nil {
			<-prev
		} // prompt then abort must reach Pi in that order
		raw, err := cmd.Write(ctx, c, written)
		err = callErr(err)
		if !h.post(func() {
			h.inflight--
			h.touch()
			if c != h.client || h.phase != proto.PhaseLive {
				p.reply(id, nil, problem(proto.CodeUnknown, "Pi instance stopped; command not retried"))
				return
			}
			if s := h.routes.piSettlement; s != nil && s.waitingLocal && h.inflight == 0 {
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
			done := func() {
				var out any
				if convert != nil {
					out, err = convert(raw)
				}
				if cmd.IsRename() {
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
		}) {
			p.reply(id, nil, problem(proto.CodeUnknown, "session closed before acknowledgement"))
		}
	})
}

// answer is first-come-first-served: the dialog leaves Meta.Dialogs before the
// response is written, so a concurrent answer gets not_found.
func (h *handle) answer(p *peer, id uint64, v proto.DialogResponse) {
	if i := h.asyncIndex(v.Dialog); i >= 0 {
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
	c := h.client
	prev, written := h.lastWrite, make(chan struct{})
	h.lastWrite = written
	h.inflight++
	h.ops.Go(func() {
		ctx, cancel := context.WithTimeout(h.s.ctx, 5*time.Second)
		defer cancel()
		if prev != nil {
			<-prev
		}
		err := callErr(reply.Send(ctx, c))
		close(written)
		if !h.post(func() { h.inflight--; p.reply(id, nil, err) }) {
			p.reply(id, nil, err)
		}
	})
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
			seq := h.refreshSeq + 1
			h.requestRefresh(func() {
				if h.client == nil || h.phase != proto.PhaseLive || h.routes.lastVerified < seq {
					then(problem(proto.CodeUnknown, "Pi stopped while applying settings"))
					return
				}
				then(nil)
			})
			return
		}
		h.call(cmds[i], func(_ json.RawMessage, err error) {
			if err != nil {
				then(err)
				return
			}
			next(i + 1)
		}, lost)
	}
	next(0)
}

// call sends one command in the handle's write order without blocking the
// actor and runs then on the actor with its result. A command whose Pi
// instance went away is reported as unknown; lost runs if the actor is gone.
func (h *handle) call(cmd pirpc.Command, then func(json.RawMessage, error), lost func()) {
	c := h.client
	prev, written := h.lastWrite, make(chan struct{})
	h.lastWrite = written
	h.inflight++
	h.ops.Go(func() {
		ctx, cancel := context.WithTimeout(h.s.ctx, 30*time.Second)
		defer cancel()
		if prev != nil {
			<-prev
		}
		raw, err := cmd.Write(ctx, c, written)
		err = callErr(err)
		if !h.post(func() {
			h.inflight--
			h.touch()
			if c != h.client || h.phase != proto.PhaseLive {
				then(nil, problem(proto.CodeUnknown, "Pi instance stopped; command not retried"))
				return
			}
			then(raw, err)
		}) {
			lost()
		}
	})
}
