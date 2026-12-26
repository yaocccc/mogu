package tui

import (
	"strconv"
	"strings"

	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

// Keep protocol placeholders unmodified in the snapshot (patches address
// those items by ID), and show a small, actionable notice in the transcript.
func (m *Model) historyDisplayItems(t *tab) []view.Item {
	m.rememberHistoryTail(t)
	items := t.items()
	for i, e := range t.echoes {
		if !e.accepted {
			items[len(t.snapshot.Items)+i].Role = render.SendingRole
		}
	}
	base := t.snapshot.ItemBase
	retry := base > 0 && t.historyFailed[historyTarget{index: -base}]
	t.hasHistoryMarkers = false
	var out []view.Item
	if retry {
		out = make([]view.Item, 1, len(items)+1)
		out[0] = view.Item{Role: "historyMarker", Text: m.tr("Scroll up to retry earlier messages", "向上滚动以重试加载更早的消息")}
	}
	start := 0
	replace := func(i int, item view.Item) {
		if out == nil {
			out = make([]view.Item, 0, len(items))
		}
		out = append(out, items[start:i]...)
		out = append(out, item)
		start = i + 1
	}
	for i := range items {
		src := &items[i]
		if !src.ToolSummary && src.DeferredBytes == 0 {
			continue
		}
		target := historyTarget{base + i, src.ID}
		it := *src
		if it.ToolSummary {
			it.ID = summaryID(it.ID, target.index)
			if t.toolExpanded(it.ID) {
				if t.historyFailed[target] {
					it.Text = m.tr("Load failed · reopen to retry", "加载失败 · 重新展开以重试")
				} else if d := t.deferred; d != nil && d.summary && d.historyTarget == target {
					it.Text = m.tr("Loading…", "加载中…")
				}
			}
			if it.ID == src.ID && it.Text == src.Text && it.DeferredBytes == 0 && it.Role == src.Role {
				continue
			}
		}
		if deferredCard(src) {
			// This revision already contains the complete card. Keep the wire
			// placeholder intact and out of the viewport-driven chunk reader.
			if it.ID != "" {
				continue
			}
			it.ID = markerID(target.index)
		} else if it.DeferredBytes > 0 {
			t.hasHistoryMarkers = true
			if last := t.historyTail; last != nil && last.historyTarget == target {
				replace(i, last.item)
				continue
			}
			text := m.tr("Loading…", "加载中…")
			if t.historyFailed[target] {
				text = m.tr("Load failed · reopen the session to retry", "加载失败 · 重新打开会话以重试")
			}
			if it.Text != "" && !it.ToolSummary {
				switch {
				case it.Role == "user":
					text += " " + render.OneLine(it.Text)
				case it.Role == "assistant" || render.IsTool(it.Role):
					// Keep the suffix separate so the renderer can clip from the left.
					text += "\n" + render.OneLine(it.Text)
				}
			}
			it = view.Item{ID: markerID(target.index), Role: "historyMarker", MessageIndex: it.MessageIndex, Text: text}
		}
		replace(i, it)
	}
	if out != nil {
		return append(out, items[start:]...)
	}
	return items
}

func markerID(index int) string { return "mogu:deferred:" + strconv.Itoa(index) }

func (t *tab) indexHistoryMarkers() {
	t.historyMarkers = t.historyMarkers[:0]
	if !t.hasHistoryMarkers {
		return
	}
	for _, b := range t.doc.Blocks {
		if b.Role != "historyMarker" {
			continue
		}
		n, err := strconv.Atoi(strings.TrimPrefix(b.ID, "mogu:deferred:"))
		i := n - t.snapshot.ItemBase
		if err == nil && i >= 0 && i < len(t.snapshot.Items) && t.snapshot.Items[i].DeferredBytes > 0 {
			t.historyMarkers = append(t.historyMarkers, historyMarker{t.historyItem(i), b.Start})
		}
	}
	if last := t.historyTail; last != nil && !last.expires.IsZero() {
		t.indexRefreshingTail(last)
	}
}

// Move explicit choices, including false overrides, but never manufacture a
// choice from a native default. Existing choices on the surviving header win.
func (t *tab) renameBlock(from, to string) {
	if from == to || to == "" {
		return
	}
	t.rename(from, to)
	if open, ok := t.folds[from]; ok {
		// A patch that changes fold keys is not a plain streaming update.
		t.dirty = true
		if _, exists := t.folds[to]; !exists {
			t.folds[to] = open
		}
		delete(t.folds, from)
	}
}

func (t *tab) renameGroup(from, to string) {
	for _, prefix := range []string{"tool-group:", "tool-earlier:"} {
		t.renameBlock(prefix+from, prefix+to)
	}
}

// A replacement patch or refreshed window can resolve the same clipped
// identities as a detail reply, including a folded group's hidden children.
func (t *tab) resolveMarker(key string) {
	id := strings.TrimPrefix(strings.TrimPrefix(key, "tool-group:"), "tool-earlier:")
	raw, ok := strings.CutPrefix(id, "mogu:deferred:")
	if !ok {
		return
	}
	index, err := strconv.Atoi(raw)
	i := index - t.snapshot.ItemBase
	if err != nil || i < 0 || i >= len(t.snapshot.Items) {
		return
	}
	it := &t.snapshot.Items[i]
	if it.ID == "" || it.DeferredBytes > 0 && !deferredCard(it) {
		return
	}
	t.renameBlock(id, it.ID)
	t.renameGroup(id, it.ID)
}

func (t *tab) reconcileBlocks(items []view.Item) {
	if a := t.anchor; a != nil {
		t.resolveMarker(a.id)
		t.resolveMarker(a.parent)
	}
	for id := range t.folds {
		t.resolveMarker(id)
	}
	t.joinGroups(items)
}

// Reconcile joins caused by visibility changes, replacement or a prepend.
func (t *tab) joinGroups(items []view.Item) {
	if len(t.folds) == 0 && t.anchor == nil {
		return
	}
	first := ""
	for i := range items {
		it := &items[i]
		if it.DeferredBytes > 0 && !deferredCard(it) {
			first = ""
			continue
		}
		if render.HiddenItem(it, t.thinking) {
			continue
		}
		id := it.ID
		if (it.ToolSummary || deferredCard(it)) && id == "" {
			id = markerID(t.snapshot.ItemBase + i)
		}
		if !render.IsTool(it.Role) {
			first = ""
		} else if first == "" {
			first = id
		} else {
			t.renameGroup(id, first)
		}
		if a := t.anchor; a != nil && first != "" && a.id == id {
			a.parent = "tool-group:" + first
		}
	}
}
