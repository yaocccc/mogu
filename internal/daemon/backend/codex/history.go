package codex

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"reflect"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex/native"
	"github.com/yaocccc/mogu/internal/daemon/backend/codex/rpc"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

type snapshot struct {
	header     thread
	projection *native.Thread
}

func readThread(ctx context.Context, c *rpc.Client, id, cwd string, turns bool) (json.RawMessage, thread, error) {
	var r json.RawMessage
	var h struct{ Thread thread }
	if _, e := c.Call(ctx, "thread/read", map[string]any{"threadId": id, "includeTurns": turns}, &r); e != nil {
		if remote, ok := errors.AsType[*rpc.RemoteError](e); ok && remote.Code == -32602 {
			for _, archive := range []bool{false, true} {
				if found, check := listed(ctx, c, id, cwd, archive); check != nil || found {
					return nil, h.Thread, e
				}
			}
			return nil, h.Thread, driver.ErrNotFound
		}
		return nil, h.Thread, e
	}
	if native.DecodeUnique(ctx, r, &h) != nil {
		return nil, h.Thread, rpc.ErrProtocol
	}
	return r, h.Thread, h.Thread.check(id, cwd)
}

const maxHistory = 64 << 20

type paginatedHistory struct {
	turns []native.Turn
	sizes []turnBytes
	bytes int
}

// borrowItems records the wire size of a turn's items array without copying
// its bytes; the caller unmarshals raw only when materializing full turns.
type borrowItems struct {
	raw []byte
}

func (b *borrowItems) UnmarshalJSON(raw []byte) error {
	b.raw = raw
	return nil
}

// Native pagination has no snapshot token. Compare the ordered turn and
// item records, including unknown fields, independently of page breaks.
// Only the first pass materializes the history.
func hydrate(ctx context.Context, c *rpc.Client, k driver.NativeKey, out *paginatedHistory) ([sha256.Size]byte, error) {
	h := sha256.New()
	var compact bytes.Buffer
	record := func(kind byte, raw json.RawMessage, transferred *int) error {
		*transferred += len(raw)
		if *transferred > maxHistory {
			return rpc.ErrLimit
		}
		compact.Reset()
		compact.WriteByte(kind)
		if json.Compact(&compact, raw) != nil {
			return driver.ErrHistory
		}
		h.Write(compact.Bytes())
		return nil
	}
	var wireTurns, wireItems int
	err := verifiedPages(ctx, c, "thread/turns/list", map[string]any{"threadId": k.ID, "itemsView": "full", "limit": 100, "sortDirection": "asc"}, func(raw json.RawMessage) error {
		if err := record('T', raw, &wireTurns); err != nil {
			return err
		}
		var head struct {
			ID, Status string
			ItemsView  json.RawMessage
			Items      borrowItems
			Error      *struct{ Message string }
		}
		if json.Unmarshal(raw, &head) != nil || !valid(head.ID) {
			return driver.ErrHistory
		}
		var itemsView string
		if len(head.ItemsView) > 0 && json.Unmarshal(head.ItemsView, &itemsView) != nil {
			return driver.ErrHistory
		}
		var turn native.Turn
		if out != nil {
			turn = native.Turn{ID: head.ID, Status: head.Status, ItemsView: head.ItemsView, Error: head.Error}
			if itemsView == "" || itemsView == "full" {
				if len(head.Items.raw) > 0 && json.Unmarshal(head.Items.raw, &turn.Items) != nil {
					return driver.ErrHistory
				}
			}
		}
		size := len(raw)
		if itemsView != "" && itemsView != "full" {
			// Replace the summary array in the byte budget as well as in
			// the projection. The two transfers have separate upper bounds.
			size += len("full") - len(itemsView) + len("[]") - len(head.Items.raw)
			if len(head.Items.raw) == 0 {
				size += len(`,"items":`)
			}
			turn.Items = []json.RawMessage{}
			turn.ItemsView = json.RawMessage(`"full"`)
			err := verifiedPages(ctx, c, "thread/items/list", map[string]any{"threadId": k.ID, "turnId": head.ID, "sortDirection": "asc", "limit": 100}, func(item json.RawMessage) error {
				if err := record('I', item, &wireItems); err != nil {
					return err
				}
				if out == nil {
					return nil
				}
				var entry struct {
					TurnID string
					Item   json.RawMessage
				}
				if json.Unmarshal(item, &entry) != nil || entry.TurnID != head.ID || len(entry.Item) == 0 {
					return driver.ErrHistory
				}
				if len(turn.Items) > 0 {
					size++
				}
				size += len(entry.Item)
				turn.Items = append(turn.Items, entry.Item)
				return nil
			})
			if err != nil {
				return err
			}
		}
		if out != nil {
			out.bytes += size
			if out.bytes > maxHistory {
				return rpc.ErrLimit
			}
			out.turns = append(out.turns, turn)
			out.sizes = append(out.sizes, turnBytes(size))
		}
		return nil
	})
	var sum [sha256.Size]byte
	h.Sum(sum[:0])
	return sum, err
}

func (d *Driver) load(ctx context.Context, c *rpc.Client, k driver.NativeKey, cwd string) (snapshot, error) {
	var s snapshot
	if e := d.scope.Check(k); e != nil {
		return s, e
	}
	raw, h, e := readThread(ctx, c, k.ID, cwd, false)
	if e != nil {
		return s, e
	}
	s.header = h
	if h.HistoryMode != "paginated" {
		full, header, e := readThread(ctx, c, k.ID, h.Cwd, true)
		if e != nil {
			return s, e
		}
		if header.SessionID != h.SessionID || header.HistoryMode != h.HistoryMode || header.ForkedFromID != h.ForkedFromID {
			return s, driver.ErrHistory
		}
		s.header = header
		s.projection, e = native.DecodeRead(ctx, d.scope, k, h.Cwd, full)
		return s, e
	}
	history := paginatedHistory{turns: []native.Turn{}}
	first, e := hydrate(ctx, c, k, &history)
	if e != nil {
		return s, e
	}
	second, e := hydrate(ctx, c, k, nil)
	if e != nil {
		return s, e
	}
	if first != second {
		return s, driver.ErrHistory
	}
	end, hh, e := readThread(ctx, c, k.ID, h.Cwd, false)
	if e != nil {
		return s, e
	}
	// Match readThread's field folding, but compare the original value bytes.
	var base, last struct {
		Thread struct {
			ID, Cwd, SessionID, ParentThreadID, ForkedFromID json.RawMessage
			HistoryMode, UpdatedAt, Status, Turns            json.RawMessage
		}
	}
	if json.Unmarshal(raw, &base) != nil || json.Unmarshal(end, &last) != nil || !reflect.DeepEqual(base, last) {
		return s, driver.ErrHistory
	}
	if len(end)+history.bytes+max(0, len(history.turns)-1) > maxHistory {
		return s, rpc.ErrLimit
	}
	hh.Turns = history.sizes
	s.header = hh
	s.projection, e = native.DecodeHydrated(ctx, d.scope, k, hh.Cwd, end, history.turns...)
	return s, e
}
func (d *Driver) read(ctx context.Context, k driver.NativeKey) (snapshot, error) {
	if e := d.scope.Check(k); e != nil {
		return snapshot{}, e
	}
	return meta(ctx, d, "", func(ctx context.Context, c *rpc.Client) (snapshot, error) { return d.load(ctx, c, k, "") })
}

// The thread header describes the current tip, never an older sealed range.
func (h thread) displaySettings(p *session.ProjectedSpan) {
	p.Name = driver.DisplayTitle(h.Name, "").Name
	if !valid(h.Model) {
		return
	}
	p.Model = session.ModelInfo{Provider: provider, ID: h.Model}
	if valid(h.ReasoningEffort) {
		p.Thinking = h.ReasoningEffort
	}
}

func (d *Driver) ReadProjectedSpans(ctx context.Context, k driver.NativeKey, spans []driver.Span, _ session.SnapshotPreparation) ([]session.ProjectedSpan, error) {
	s, e := d.read(ctx, k)
	if e != nil {
		return nil, e
	}
	out := make([]session.ProjectedSpan, len(spans))
	for i, p := range spans {
		out[i], e = s.projection.Project(p)
		if e != nil {
			out[i] = session.ProjectedSpan{Err: e}
		} else {
			out[i].History.CWD = s.header.Cwd
			if p.Through == "" {
				s.header.displaySettings(&out[i])
			}
		}
	}
	return out, nil
}
func (d *Driver) ReadSpans(ctx context.Context, k driver.NativeKey, spans []driver.Span) ([]driver.History, error) {
	return session.Histories(d.ReadProjectedSpans(ctx, k, spans, session.TimelinePreparation()))
}
func (d *Driver) ReadHistory(ctx context.Context, k driver.NativeKey, p driver.Span) (driver.History, error) {
	out, e := d.ReadSpans(ctx, k, []driver.Span{p})
	if e != nil {
		return driver.History{}, e
	}
	return out[0], nil
}

var _ driver.SpanReader = (*Driver)(nil)
