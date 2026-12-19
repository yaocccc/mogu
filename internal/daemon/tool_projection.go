package daemon

import (
	"reflect"
	"slices"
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

// Actor-owned, pinned until publication. The canonical snapshot, retained
// plugin snapshots and the raw item size cache never contain presentations.
type toolProjection struct {
	registry *toolview.Registry
}

func (h *handle) refreshToolProjection() bool {
	if len(h.subs) == 0 || h.s == nil {
		return false
	}
	r := h.s.plugins.toolViews()
	if r == h.display.registry {
		return false
	}
	h.display = toolProjection{registry: r}
	for _, w := range h.subs {
		if w != nil && w.toolDisplay && len(h.snapshot.Items) != 0 {
			return true
		}
	}
	return false
}

func (h *handle) itemDriver() string {
	if kind := h.coldMember.Key.Kind; kind != "" {
		return kind
	}
	return "pi" // native file-backed session
}

func (h *handle) toolScope() toolview.Scope {
	return toolview.Scope{Session: h.id}
}

func (h *handle) toolDisplay(item view.Item) *view.ToolDisplay {
	r := h.display.registry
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

func (h *handle) projectFull(items []view.Item) []view.Item {
	if h.display.registry == nil {
		return items
	}
	out := items
	cloned := false
	for i, item := range items {
		d := h.toolDisplay(item)
		if d != nil {
			if !cloned {
				out, cloned = slices.Clone(items), true
			}
			out[i].Display = d
		}
	}
	return out
}

// Output blocks may depend on text even if all other native fields are
// unchanged. Keep append-only deltas only when the projected item agrees.
func (h *handle) displayPatch(p proto.Patch, refresh bool) proto.Patch {
	if refresh {
		p.Deltas = nil
		p.Items = &proto.ItemsPatch{Items: h.snapshot.Items}
		return p
	}
	for i, d := range p.Deltas {
		item := h.snapshot.Items[d.Index]
		if d.Text == "" || item.ToolName == "" {
			continue
		}
		prev := item
		prev.Text = strings.TrimSuffix(item.Text, d.Text)
		if !reflect.DeepEqual(h.toolDisplay(prev), h.toolDisplay(item)) {
			p.Deltas = p.Deltas[:i]
			p.Items = &proto.ItemsPatch{Start: d.Index, Items: h.snapshot.Items[d.Index:]}
			break
		}
	}
	return p
}
