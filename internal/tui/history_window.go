package tui

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

const historyBytes = 64 << 10
const olderHintID = "mogu:older-history"

func windowSubscription(session string) proto.SessionRef {
	return proto.SessionRef{Session: session, MaxBytes: historyBytes}
}

// Only one history read is active in the focused tab. A page and every chunk
// belong to the original revision; no cursor survives a resubscribe.
type historyRead struct {
	revision      uint64
	before, index int
	data          []byte
}

func (m *Model) scrollTranscript(delta int) tea.Cmd {
	m.scroll(delta)
	t := m.current()
	if delta < 0 && t.offset == 0 {
		return m.previousHistory(t)
	}
	return nil
}

func (m *Model) previousHistory(t *tab) tea.Cmd {
	if t != m.cur || !t.ready || t.snapshot.ItemBase <= 0 || m.conn == nil || m.showDashboard(t) {
		return nil
	}
	t.follow = false // a window shorter than one screen still has a top
	if t.historyRead != nil {
		return nil
	}
	t.historyVersion++
	h := &historyRead{revision: t.snapshot.Revision, before: t.snapshot.ItemBase}
	t.historyRead = h
	return m.call(request{method: proto.MethodSessionHistory, session: t.session, tab: t.id, version: t.historyVersion}, proto.SessionHistoryParams{Session: t.session, Revision: h.revision, Before: h.before, MaxBytes: historyBytes})
}

func (m *Model) loadHistoryItem(arg string) tea.Cmd {
	t := m.current()
	n, err := strconv.Atoi(strings.TrimSpace(arg))
	base := t.snapshot.ItemBase
	if err != nil || n <= base || n-base > len(t.snapshot.Items) || t.snapshot.Items[n-1-base].DeferredBytes == 0 {
		m.warn(m.tr("Use /load-item with the number on a large item's placeholder", "请使用 /load-item 加大条目占位提示上的编号"))
		return nil
	}
	if !t.ready || m.conn == nil || t.historyRead != nil {
		return nil
	}
	t.historyVersion++
	t.historyRead = &historyRead{revision: t.snapshot.Revision, index: n - 1}
	return m.nextHistoryChunk(t)
}

func (m *Model) nextHistoryChunk(t *tab) tea.Cmd {
	h := t.historyRead
	return m.call(request{method: proto.MethodSessionItemChunk, session: t.session, tab: t.id, version: t.historyVersion}, proto.SessionItemChunkParams{Session: t.session, Index: h.index, Revision: h.revision, Offset: len(h.data)})
}

func (m *Model) historyOwner(r request, t *tab) bool {
	return t != nil && t == m.cur && t.ready && t.session == r.session && t.historyRead != nil && t.historyVersion == r.version && t.historyRead.revision == t.snapshot.Revision
}

func (m *Model) historyReply(r request, t *tab, raw json.RawMessage) tea.Cmd {
	if !m.historyOwner(r, t) {
		return nil
	}
	h := t.historyRead
	if r.method == proto.MethodSessionHistory {
		p, err := decode[proto.SessionHistoryPage](raw)
		if err == nil && p.Revision == h.revision && h.before == t.snapshot.ItemBase && p.ItemBase >= 0 && p.ItemBase < h.before && len(p.Items) == h.before-p.ItemBase {
			t.captureHistoryAnchor()
			for i := range p.Items {
				p.Items[i].Freeze()
				t.countHistoricalEcho(p.Items[i])
			}
			t.snapshot.ItemBase = p.ItemBase
			t.snapshot.Items = append(p.Items, t.snapshot.Items...)
			t.historyRead, t.dirty = nil, true
			return nil
		}
	} else {
		p, err := decode[proto.SessionItemChunk](raw)
		i := h.index - t.snapshot.ItemBase
		if err == nil && p.Revision == h.revision && i >= 0 && i < len(t.snapshot.Items) {
			placeholder := t.snapshot.Items[i]
			if len(p.Data) > 0 && p.Next == len(h.data)+len(p.Data) && p.Next <= placeholder.DeferredBytes && p.Done == (p.Next == placeholder.DeferredBytes) {
				h.data = append(h.data, p.Data...)
				if !p.Done {
					return m.nextHistoryChunk(t)
				}
				item, err := decode[view.Item](h.data)
				// An unusually large ID can itself be omitted from the marker.
				if err == nil && (placeholder.ID == "" || item.ID == placeholder.ID) && item.DeferredBytes == 0 {
					item.Freeze()
					t.captureHistoryAnchor()
					t.snapshot.Items[i] = item
					t.countHistoricalEcho(item)
					t.historyRead, t.dirty = nil, true
					return nil
				}
			}
		}
	}
	t.historyRead = nil
	m.warn(m.tr("Invalid history reply; existing messages kept", "历史响应无效；已保留当前消息"))
	return nil
}

// Revealing an older user message is not acknowledgement of a local prompt.
func (t *tab) countHistoricalEcho(it view.Item) {
	if t.echo != nil && it.Role == "user" && strings.TrimSpace(it.Text) == t.echo.text {
		t.echo.base++
	}
}

// Keep protocol placeholders unmodified in the snapshot (patches address
// those items by ID), and show a small, actionable notice in the transcript.
func (m *Model) historyDisplayItems(t *tab) []view.Item {
	items := t.items()
	var out []view.Item
	if t.snapshot.ItemBase > 0 {
		out = make([]view.Item, 1, len(items)+1)
		out[0] = view.Item{ID: olderHintID, Role: "history", Text: m.tr("Scroll up for earlier messages", "向上滚动以加载更早的消息")}
	}
	for i, it := range items {
		if it.DeferredBytes > 0 {
			if out == nil {
				out = append(make([]view.Item, 0, len(items)), items[:i]...)
			}
			it = view.Item{ID: it.ID, Role: "history", MessageIndex: it.MessageIndex, Text: fmt.Sprintf(m.tr("Large item (%d bytes). Load with /load-item %d", "大条目（%d 字节），使用 /load-item %d 加载"), it.DeferredBytes, t.snapshot.ItemBase+i+1)}
		}
		if out != nil {
			out = append(out, it)
		}
	}
	if out == nil {
		return items
	}
	return out
}

type historyAnchor struct {
	id         string
	row, lines int
}

func (t *tab) captureHistoryAnchor() {
	if t.follow || t.historyAnchor != nil {
		return
	}
	a := &historyAnchor{lines: t.doc.LineCount()}
	for _, b := range t.doc.Blocks {
		if b.ID != "" && b.ID != olderHintID && b.End > t.offset {
			a.id, a.row = b.ID, t.offset-b.Start
			break
		}
	}
	t.historyAnchor = a
}

func (t *tab) restoreHistoryAnchor(height int) {
	a := t.historyAnchor
	t.historyAnchor = nil
	if a == nil || t.follow {
		return
	}
	offset := t.offset + t.doc.LineCount() - a.lines
	for _, b := range t.doc.Blocks {
		if a.id != "" && b.ID == a.id {
			offset = b.Start + a.row
			break
		}
	}
	t.offset = max(0, offset)
	// A short first window may have blank rows below its last item. Keep
	// those rows while reading, rather than moving the anchor down-screen.
	t.historyPadding = max(0, t.offset-max(0, t.doc.LineCount()-height))
}
