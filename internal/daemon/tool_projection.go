package daemon

import (
	"strings"

	"github.com/yaocccc/mogu/internal/daemon/toolview"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

// Coalesce reloads without waiting on actors. Each handle compares its pinned
// registry against the latest one when publishing.
func (s *Server) wakeToolProjections() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, h := range s.handles {
		select {
		case h.toolViewWake <- struct{}{}:
		default:
		}
	}
}

func (h *handle) refreshToolProjection() bool {
	if len(h.subs) == 0 || h.s == nil {
		return false
	}
	r := h.s.plugins.toolViews()
	if r == h.displayViews {
		return false
	}
	h.displayViews = r
	for _, w := range h.subs {
		if w.toolDisplay && len(h.snapshot.Items) != 0 {
			return true
		}
	}
	return false
}

func (h *handle) itemDriver() string {
	// A draft can have a writer before publication of its native member.
	// A selected route is only a future destination, never the item's owner.
	kind := h.nativeRef.Key.Kind
	if w := h.routes.writer; w != nil {
		active := w.Source().Key.Kind
		if kind != "" && kind != active {
			return ""
		}
		return active
	}
	return kind
}

func (h *handle) toolScope() toolview.Scope {
	return toolview.Scope{Session: h.id}
}

func (h *handle) toolDisplay(item view.Item) *view.ToolDisplay {
	r := h.displayViews
	if r == nil || item.ToolName == "" {
		return nil
	}
	// All presentations, including lazy cards, use the complete native item.
	return r.DisplayFor(h.itemDriver(), item, h.toolScope())
}

func toolDisplayBytes(d *view.ToolDisplay) int {
	if d == nil {
		return 0
	}
	return len(`,"display":`) + len(marshal(d))
}

// Output blocks may depend on text even if all other native fields are
// unchanged. Keep append-only deltas only when the projected item agrees.
func (h *handle) displayPatchCached(p proto.Patch, refresh bool, displays map[int]*view.ToolDisplay) proto.Patch {
	if refresh {
		p.Deltas = nil
		p.Items = &proto.ItemsPatch{Items: h.snapshot.Items}
		return p
	}
	if h.displayViews == nil {
		return p
	}
	for i, d := range p.Deltas {
		item := h.snapshot.Items[d.Index]
		if d.Text == "" || item.ToolName == "" {
			continue
		}
		prev := item
		prev.Text = strings.TrimSuffix(item.Text, d.Text)
		nextDisp := h.cachedToolDisplay(d.Index, item, displays)
		if !sameToolDisplay(h.toolDisplay(prev), nextDisp) {
			p.Deltas = p.Deltas[:i]
			p.Items = &proto.ItemsPatch{Start: d.Index, Items: h.snapshot.Items[d.Index:]}
			break
		}
	}
	return p
}
