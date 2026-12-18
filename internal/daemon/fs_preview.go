package daemon

import (
	"context"
	"path/filepath"

	"github.com/yaocccc/mogu/internal/proto"
)

func previewNotFound() error { return problem(proto.CodeNotFound, "preview not found") }

// Go straight to the subscribed actor. In particular, never run a legacy
// command, probe a draft, start a writer or extend its idle timeout.
func (s *Server) previewFile(p *peer, f proto.Frame) error {
	if !previewSupported {
		return problem(proto.CodeUnknownMethod, "unknown method")
	}
	var v proto.FSPreviewParams
	if len(f.Params) > 32<<10 || decode(f.Params, &v) != nil || v.Session == "" || v.BindingEpoch == nil || v.Path == "" {
		return problem(proto.CodeBadRequest, "invalid preview parameters")
	}
	h := s.lookupHandle(v.Session)
	if h == nil || !h.deliver(p, f.ID, len(f.Params), previewNotFound(), func() { h.startPreview(p, f.ID, v) }) {
		return previewNotFound()
	}
	return nil
}

// Actor only, both at admission and immediately before enqueueing the reply.
// Use the history membership checks even for controller-backed cold views.
func (h *handle) canPreview(p *peer, cwd string, epoch uint64) bool {
	_, subscribed := h.subs[p]
	return subscribed && p.ctx.Err() == nil && !h.retired && !h.routes.bindingClosing() && !h.routes.transition.Load() &&
		h.routes.epoch == epoch && filepath.IsAbs(cwd) && h.state.Cwd == cwd && h.s.lookupHandle(h.id) == h &&
		h.s.handleAccess(p, h, proto.MethodFSPreview) == nil && p.ctx.Err() == nil
}

func (h *handle) startPreview(p *peer, id uint64, v proto.FSPreviewParams) {
	cwd, epoch := h.state.Cwd, *v.BindingEpoch
	deny := func() {
		if p.ctx.Err() == nil {
			p.reply(id, nil, previewNotFound())
		}
	}
	if !h.canPreview(p, cwd, epoch) {
		deny()
		return
	}
	select {
	case h.s.previewSlots <- struct{}{}:
	default:
		p.reply(id, nil, problem(proto.CodeBusy, "preview busy"))
		return
	}
	release := func() { <-h.s.previewSlots }
	h.ops.Go(func() {
		result, err := readFilePreview(h.s.cfg, cwd, v.Path)
		msg := replyMessage(id, result, err)
		if !h.post(func() {
			if !h.canPreview(p, cwd, epoch) {
				release()
				deny()
				return
			}
			// A slow peer must not fill its outbound queue with 11 MiB
			// frames. Cancellation also covers a dropped or unwritten reply.
			stop := context.AfterFunc(p.ctx, release)
			msg.after = func() {
				if stop() {
					release()
				}
			}
			p.send(msg)
		}) {
			release()
			deny()
		}
	})
}
