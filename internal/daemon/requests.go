package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

func (h *handle) request(p *peer, f proto.Frame) {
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
			var w *transcriptWindow
			if opts.MaxBytes > 0 {
				w = &transcriptWindow{budget: pageBudget(opts.MaxBytes)}
				page := h.historyPage(len(snap.Items), w.budget)
				snap.ItemBase, snap.Items = page.ItemBase, page.Items
			}
			h.subs[p] = w
			p.reply(f.ID, snap, nil)
			h.probeOwner()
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
		// Stops Pi for every client. A saved session stays a read-only view
		// for its subscribers; an unsaved one is gone (session.closed).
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
	cmd := map[string]any{}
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
		cmd["type"], cmd["message"] = "prompt", v.Text
		if len(v.Images) > 0 {
			images := make([]map[string]string, 0, len(v.Images))
			for _, i := range v.Images {
				images = append(images, map[string]string{"type": "image", "data": i.Data, "mimeType": i.MimeType})
			}
			cmd["images"] = images
		}
		if v.Behavior == "" {
			v.Behavior = proto.BehaviorSteer
		}
		cmd["streamingBehavior"] = v.Behavior
	case proto.MethodSessionAbort:
		if h.client == nil {
			ref(nil)
			return
		}
		cmd["type"] = "abort"
	case proto.MethodSessionDequeue:
		cmd["type"] = "clear_queue"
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
		cmd["type"] = "compact"
		if v.Instructions != "" {
			cmd["customInstructions"] = v.Instructions
		}
		refresh = true
	case proto.MethodSessionModels:
		cmd["type"] = "get_available_models"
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
		cmd["type"], cmd["provider"], cmd["modelId"] = "set_model", v.Provider, v.ID
		refresh = true
	case proto.MethodSessionThinkingLevels:
		cmd["type"] = "get_available_thinking_levels"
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
		cmd["type"], cmd["level"] = "set_thinking_level", v.Level
		refresh = true
	case proto.MethodSessionCommands:
		cmd["type"] = "get_commands"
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
		h.fastReady(cmd["type"] == "prompt", func(err error) {
			if err != nil {
				ref(err)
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
func (h *handle) command(p *peer, id uint64, cmd map[string]any, refresh bool, convert func(json.RawMessage) (any, error)) {
	if h.inflight >= 33 || h.inflight >= 32 && cmd["type"] != "abort" {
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
		raw, err := c.CallWritten(ctx, cmd, written)
		err = callErr(err)
		if !h.post(func() {
			h.inflight--
			h.touch()
			if c != h.client || h.phase != proto.PhaseLive {
				p.reply(id, nil, problem(proto.CodeUnknown, "Pi instance stopped; command not retried"))
				return
			}
			if err != nil {
				p.reply(id, nil, err)
				return
			}
			var out any
			if convert != nil {
				out, err = convert(raw)
			}
			if cmd["type"] == "prompt" {
				var ack struct{ Disposition string }
				if json.Unmarshal(raw, &ack) == nil && ack.Disposition == "started" && h.settled == settled {
					h.pendingRun = true
				}
				h.modified = time.Now().UnixMilli()
			}
			done := func() {
				if cmd["type"] == "set_session_name" {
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
	i := slices.IndexFunc(h.dialogs, func(d proto.Dialog) bool { return d.ID == v.Dialog })
	if h.client == nil || i < 0 {
		p.reply(id, nil, problem(proto.CodeNotFound, "dialog no longer pending"))
		return
	}
	d := h.dialogs[i]
	if d.TimeoutMS > 0 && time.Now().UnixMilli()-d.Created >= int64(d.TimeoutMS) {
		h.dialogs = slices.Delete(h.dialogs, i, i+1)
		h.publish()
		p.reply(id, nil, problem(proto.CodeNotFound, "dialog expired"))
		return
	}
	cmd := map[string]any{"type": "extension_ui_response", "id": d.ID}
	switch {
	case v.Cancelled && v.Value == nil && v.Confirmed == nil:
		cmd["cancelled"] = true
	case !v.Cancelled && d.Method == "confirm" && v.Confirmed != nil && v.Value == nil:
		cmd["confirmed"] = *v.Confirmed
	case !v.Cancelled && d.Method != "confirm" && v.Value != nil && v.Confirmed == nil:
		if d.Method == "select" && !slices.Contains(d.Options, *v.Value) {
			p.reply(id, nil, problem(proto.CodeBadRequest, "invalid selection"))
			return
		}
		cmd["value"] = *v.Value
	default:
		p.reply(id, nil, problem(proto.CodeBadRequest, "invalid dialog response"))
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
		err := callErr(c.Send(ctx, cmd))
		close(written)
		if !h.post(func() { h.inflight--; p.reply(id, nil, err) }) {
			p.reply(id, nil, err)
		}
	})
}

// draftSettings turns the settings a client chose for a draft into the Pi
// commands applied before session.new returns.
func draftSettings(v proto.SessionNewParams) ([]map[string]any, error) {
	if (v.Provider == "") != (v.ModelID == "") {
		return nil, problem(proto.CodeBadRequest, "model provider and id must be given together")
	}
	var cmds []map[string]any
	if v.Provider != "" {
		cmds = append(cmds, map[string]any{"type": "set_model", "provider": v.Provider, "modelId": v.ModelID})
	}
	if v.Thinking != "" {
		cmds = append(cmds, map[string]any{"type": "set_thinking_level", "level": v.Thinking})
	}
	return cmds, nil
}

// applySettings sends cmds one after another, then waits for the refreshed
// state to be published, so the caller's reply and later snapshots show the
// result. then gets the first error; lost runs instead if the handle is gone.
func (h *handle) applySettings(cmds []map[string]any, then func(error), lost func()) {
	if len(cmds) == 0 {
		then(nil)
		return
	}
	var next func(i int)
	next = func(i int) {
		if i == len(cmds) {
			h.requestRefresh(func() {
				if h.client == nil || h.phase != proto.PhaseLive {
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
func (h *handle) call(cmd map[string]any, then func(json.RawMessage, error), lost func()) {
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
		raw, err := c.CallWritten(ctx, cmd, written)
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
