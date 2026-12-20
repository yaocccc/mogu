package daemon

import (
	"encoding/json"

	"github.com/yaocccc/mogu/internal/daemon/toolview"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

func toolViewNotFound() error { return problem(proto.CodeNotFound, "tool view not found") }

// A named view is a read on an existing subscription. Bypass command routing,
// draft probing and the writer idle clock, just as for fs.preview.
func (s *Server) sessionToolView(p *peer, f proto.Frame) error {
	var v proto.ToolViewParams
	if len(f.Params) > 32<<10 || decode(f.Params, &v) != nil || v.Session == "" || v.BindingEpoch == nil || v.Item == "" || v.Target == "" {
		return problem(proto.CodeBadRequest, "invalid tool view parameters")
	}
	h := s.lookupHandle(v.Session)
	if h == nil || !h.deliver(p, f.ID, len(f.Params), toolViewNotFound(), func() {
		result, err := h.readToolView(p, v)
		p.reply(f.ID, result, err)
	}) {
		return toolViewNotFound()
	}
	return nil
}

// Actor only. Re-resolve from the full native snapshot, never the reader's
// window, a chunk cache, a tool call ID, or a client-provided row position.
func (h *handle) readToolView(p *peer, v proto.ToolViewParams) (json.RawMessage, error) {
	w, r := h.subs[p], h.display.registry
	if w == nil || !w.toolDisplay || r == nil || r != h.s.plugins.toolViews() || !h.pluginReadable(p.ctx, p, *v.BindingEpoch) {
		return nil, toolViewNotFound()
	}
	var parent *view.Item
	for i := range h.snapshot.Items {
		item := &h.snapshot.Items[i]
		if item.ID == v.Item {
			if parent != nil || item.ToolName == "" || item.Role != "tool" && item.Role != "toolResult" {
				return nil, toolViewNotFound()
			}
			parent = item
		}
	}
	if parent == nil {
		return nil, toolViewNotFound()
	}
	driver := h.itemDriver()
	// Don't charge an unavailable recording against the inspector budget.
	// The separate recording RPC still checks the live grant.
	scope := h.toolScope()
	scope.SkipRecording = parent.ToolID == "" || !h.childReports.current(h) || len(h.childReports.grants[parent.ToolID]) == 0 ||
		h.subsessionAccess(p, proto.WorkerTranscriptParams{BindingEpoch: v.BindingEpoch}) != nil
	open, transcript, err := r.Named(driver, *parent, scope, v.Target)
	// A reload can swap the registry before this actor receives its wakeup,
	// including while we were checking access or evaluating the card.
	if r != h.s.plugins.toolViews() || err == toolview.ErrTarget {
		return nil, toolViewNotFound()
	}
	if err == toolview.ErrBudget {
		return nil, &proto.Error{Code: proto.CodeUnavailable, Reason: "budget_exceeded", Message: "tool view evaluation budget exceeded"}
	}
	if err != nil {
		return nil, problem(proto.CodeInternal, "cannot evaluate tool view")
	}
	if transcript != nil {
		// A declared child alone is not a recording grant.
		match, denied := h.subsessionTask(proto.WorkerTranscriptParams{ToolID: parent.ToolID, Task: &transcript.Task})
		if denied != nil || match.parent.name != parent.ToolName {
			transcript = nil
		}
	}
	data := marshal(proto.ToolViewResult{Open: *open, Transcript: transcript})
	if data == nil || len(data) > 64<<10 {
		return nil, &proto.Error{Code: proto.CodeUnavailable, Reason: "too_large", Message: "tool view too large"}
	}
	return data, nil
}
