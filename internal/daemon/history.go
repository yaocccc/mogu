package daemon

import (
	"encoding/json"
	"slices"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

// The budget bounds the JSON items array, not session metadata or the envelope.
const (
	defaultHistoryBytes = 64 << 10
	maxHistoryBytes     = 256 << 10
	minHistoryBytes     = 1 << 10
	maxHistoryItems     = 100
	itemChunkBytes      = 32 << 10
)

// Owned by the handle goroutine. Keep at most one explicitly requested item
// encoding per window reader, released on completion, revision change or detach.
type transcriptWindow struct {
	budget     int
	chunkIndex int
	chunk      []byte
}

func pageBudget(n int) int {
	if n == 0 {
		return defaultHistoryBytes
	}
	return max(minHistoryBytes, min(n, maxHistoryBytes))
}

func (h *handle) itemSize(index int) int {
	if n, ok := h.itemSizes[index]; ok {
		return n
	}
	if h.itemSizes == nil {
		h.itemSizes = make(map[int]int)
	}
	n := len(marshal(h.snapshot.Items[index]))
	h.itemSizes[index] = n
	return n
}

// If an append delta grows a cached item, account for just the new JSON
// string content (and the formerly omitted field), not the full transcript.
func addedStringBytes(field, current, delta string) int {
	if delta == "" {
		return 0
	}
	growth := len(marshal(delta)) - 2
	if len(current) == len(delta) {
		growth += len(field) + len(`,"":""`)
	}
	return growth
}

func (h *handle) advanceItemSizes(p proto.Patch, oldLen int, next []view.Item) {
	if len(h.itemSizes) == 0 {
		return
	}
	if a := p.Items; a != nil {
		if oldLen-a.Start < len(h.itemSizes) {
			for i := a.Start; i < oldLen; i++ {
				delete(h.itemSizes, i)
			}
		} else {
			for i := range h.itemSizes {
				if i >= a.Start {
					delete(h.itemSizes, i)
				}
			}
		}
	}
	for _, d := range p.Deltas {
		if n, ok := h.itemSizes[d.Index]; ok {
			item := &next[d.Index]
			h.itemSizes[d.Index] = n + addedStringBytes("text", item.Text, d.Text) + addedStringBytes("thinking", item.Thinking, d.Thinking)
		}
	}
}

// Ordinarily preserve identity. The original item is addressable by absolute
// index and revision even if an unusually large ID or role itself cannot fit.
func deferredItem(item view.Item, n, budget int) view.Item {
	v := view.Item{DeferredBytes: n, ID: item.ID, Role: item.Role, MessageIndex: item.MessageIndex, Running: item.Running, HasResult: item.HasResult, Error: item.Error}
	if len(v.Role) > 64 {
		v.Role = ""
	}
	if len(v.ID) > budget || len(marshal(v))+2 > budget {
		v.ID = ""
	}
	return v
}

func (h *handle) historyPage(before, budget int) proto.SessionHistoryPage {
	page := proto.SessionHistoryPage{Revision: h.snapshot.Revision, ItemBase: before, Items: []view.Item{}}
	used := 2 // JSON []
	for page.ItemBase > 0 && len(page.Items) < maxHistoryItems {
		i := page.ItemBase - 1
		item := h.snapshot.Items[i]
		n := h.itemSize(i)
		if n+2 > budget {
			item = deferredItem(item, n, budget)
			n = len(marshal(item))
		}
		if len(page.Items) > 0 {
			used++
		} // comma
		if used+n > budget {
			break
		}
		page.Items = append(page.Items, item)
		page.ItemBase = i
		used += n
	}
	slices.Reverse(page.Items)
	return page
}

func (h *handle) historyRequest(p *peer, f proto.Frame) {
	w := h.subs[p]
	var result any
	var err error
	if w == nil {
		err = problem(proto.CodeBadRequest, "history requires a window subscription")
	} else if f.Method == proto.MethodSessionHistory {
		var opts proto.SessionHistoryParams
		if err = decode(f.Params, &opts); err == nil {
			switch {
			case opts.Revision != h.snapshot.Revision:
				err = problem(proto.CodeConflict, "transcript revision changed")
			case opts.Before < 0 || opts.Before > len(h.snapshot.Items) || opts.MaxBytes < 0:
				err = problem(proto.CodeBadRequest, "invalid history range or budget")
			default:
				budget := w.budget
				if opts.MaxBytes > 0 {
					budget = pageBudget(opts.MaxBytes)
				}
				result = h.historyPage(opts.Before, budget)
			}
		}
	} else {
		var opts proto.SessionItemChunkParams
		if err = decode(f.Params, &opts); err == nil {
			switch {
			case opts.Revision != h.snapshot.Revision:
				err = problem(proto.CodeConflict, "transcript revision changed")
			case opts.Index < 0 || opts.Index >= len(h.snapshot.Items) || opts.Offset < 0:
				err = problem(proto.CodeBadRequest, "invalid item index or offset")
			default:
				result, err = h.readItemChunk(w, opts)
			}
		}
	}
	p.reply(f.ID, result, err)
}

func (h *handle) readItemChunk(w *transcriptWindow, opts proto.SessionItemChunkParams) (proto.SessionItemChunk, error) {
	if w.chunk == nil || w.chunkIndex != opts.Index {
		var err error
		w.chunk, err = json.Marshal(h.snapshot.Items[opts.Index])
		if err != nil {
			return proto.SessionItemChunk{}, problem(proto.CodeInternal, "cannot encode transcript item")
		}
		w.chunkIndex = opts.Index
	}
	if opts.Offset >= len(w.chunk) {
		return proto.SessionItemChunk{}, problem(proto.CodeBadRequest, "invalid item offset")
	}
	next := opts.Offset + min(itemChunkBytes, len(w.chunk)-opts.Offset)
	v := proto.SessionItemChunk{Revision: h.snapshot.Revision, Data: w.chunk[opts.Offset:next], Next: next, Done: next == len(w.chunk)}
	if v.Done {
		w.chunk = nil
	}
	return v, nil
}

// Legacy peers get the original event. Encode it lazily: a large replacement
// should never need serializing in full just to send window subscribers a reset.
func (h *handle) emitPatch(p proto.Patch) {
	var full, reset outgoing
	for peer, w := range h.subs {
		if w != nil {
			w.chunk = nil
			if !h.patchFits(p, w.budget) {
				// Streaming a single oversized final item is common. Replace just
				// its marker, rather than resubscribing for every new token.
				if len(p.Deltas) == 1 && p.Items == nil && p.Deltas[0].Index == len(h.snapshot.Items)-1 {
					i := p.Deltas[0].Index
					if n := h.itemSize(i); n+2 > w.budget {
						q := p
						q.Deltas = nil
						q.Items = &proto.ItemsPatch{Start: i, Items: []view.Item{deferredItem(h.snapshot.Items[i], n, w.budget)}}
						peer.send(event(proto.EventSessionPatch, q))
						continue
					}
				}
				if reset.data == nil {
					reset = event(proto.EventSessionPatch, proto.Patch{WindowReset: true, Session: p.Session, Revision: p.Revision})
				}
				peer.send(reset)
				continue
			}
		}
		if full.data == nil {
			full = event(proto.EventSessionPatch, p)
		}
		peer.send(full)
	}
}

func (h *handle) patchFits(p proto.Patch, budget int) bool {
	used := 2
	if a := p.Items; a != nil {
		if len(a.Items) > maxHistoryItems {
			return false
		}
		for i := range a.Items {
			used += h.itemSize(a.Start + i)
			if i > 0 {
				used++
			}
			if used > budget {
				return false
			}
		}
	}
	for _, d := range p.Deltas {
		if h.itemSize(d.Index)+2 > budget || len(d.Text)+len(d.Thinking) > budget {
			return false
		}
		used += len(marshal(d)) + 1
		if used > budget {
			return false
		}
	}
	return true
}
