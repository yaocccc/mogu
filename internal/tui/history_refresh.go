package tui

import (
	"time"

	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

// Keep at most the last rendered running tool across a window reset. It is
// presentation only: chunk assembly and inspectors still read the snapshot.
type historyTail struct {
	historyTarget
	generation, epoch uint64
	session, logical  string
	item              view.Item
	expires           time.Time
}

func (m *Model) checkHistoryTail(t *tab, now time.Time) {
	last := t.historyTail
	if last == nil {
		return
	}
	i := len(t.snapshot.Items) - 1
	if i < 0 || t != m.cur || m.conn == nil || last.generation != m.generation || last.epoch != t.epoch ||
		last.session != t.session || last.logical != t.logicalID || last.historyTarget != t.historyItem(i) ||
		t.historyFailed[last.historyTarget] || !last.expires.IsZero() && !now.Before(last.expires) {
		t.historyTail, t.dirty = nil, true
		return
	}
	it := &t.snapshot.Items[i]
	if !it.Running || it.Error || it.ToolSummary || deferredCard(it) || it.Role != last.item.Role || it.Source != last.item.Source ||
		it.SegmentID != last.item.SegmentID || it.HistoryGap != "" || it.ToolID != "" && it.ToolID != last.item.ToolID ||
		it.ToolName != "" && it.ToolName != last.item.ToolName {
		t.historyTail, t.dirty = nil, true
	} else if it.DeferredBytes > 0 && last.expires.IsZero() {
		// Continuous patches can postpone a quiet read indefinitely.
		last.expires = now.Add(15 * time.Second)
	}
}

func (m *Model) rememberHistoryTail(t *tab) {
	m.checkHistoryTail(t, time.Now())
	i := len(t.snapshot.Items) - 1
	if i < 0 || t != m.cur || m.conn == nil || !t.ready || t.session == "" {
		return
	}
	it := &t.snapshot.Items[i]
	if it.DeferredBytes == 0 && it.Running && !it.Error && !it.ToolSummary && it.HistoryGap == "" && it.ID != "" && render.IsTool(it.Role) {
		t.historyTail = &historyTail{historyTarget: t.historyItem(i), generation: m.generation, session: t.session,
			logical: t.logicalID, epoch: t.epoch, item: *it}
	}
}

// The refresh has no visible marker. Anchor the normal viewport-driven reader
// to the last tool's bottom (or its folded group), keeping markers ordered.
// The rendered blocks belong to this document, not the cache. Disable actions
// tied to stale details but keep the fold keys and rows intact.
func (t *tab) indexRefreshingTail(last *historyTail) {
	for i := len(t.doc.Blocks) - 1; i >= 0; i-- {
		b := &t.doc.Blocks[i]
		if b.InspectorParent == last.id {
			b.InspectorParent, b.InspectorTask = "", ""
		}
		if b.ID == last.id && render.IsTool(b.Role) {
			b.Role = "history"
		} else if b.Role != "toolGroup" {
			continue
		}
		t.historyMarkers = append(t.historyMarkers, historyMarker{last.historyTarget, b.End - 1})
		return
	}
}
