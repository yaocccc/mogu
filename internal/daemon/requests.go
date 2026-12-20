package daemon

import (
	"bytes"
	"encoding/json"

	"github.com/yaocccc/mogu/internal/proto"
)

func (h *handle) request(p *peer, f sessionCall) {
	if c := h.creation; c != nil && f.Method != proto.MethodSessionUnsubscribe {
		// Only the live writer that received the create receipt may act on a
		// not-yet-published file. Do not restart it after ambiguous failure.
		if h.phase != proto.PhaseLive || p != c.creator && f.Method != proto.MethodSessionSubscribe {
			p.reply(f.ID, nil, logicalUnavailable("identity_pending"))
			return
		}
		m, err := h.draftMetadata(p.ctx)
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
			// A subscribe can race ahead of a pending tool view wakeup.
			if len(h.subs) > 0 && h.display.registry != h.s.plugins.toolViews() {
				h.publish()
			}
			if len(h.subs) == 0 {
				h.display = toolProjection{registry: h.s.plugins.toolViews()}
			}
			snap := h.snapshot
			snap.Meta = h.subscriptionMeta(p)
			h.subs[p] = h.subscribeWindow(&snap, opts)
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
		if v.TrustDirectory {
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
	p.reply(id, nil, problem(proto.CodeNotFound, "dialog no longer pending"))
}
