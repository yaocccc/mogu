package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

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
		var remote *rpc.RemoteError
		if errors.As(e, &remote) && remote.Code == -32602 {
			present := false
			for _, archive := range []bool{false, true} {
				ok, check := listed(ctx, c, id, cwd, archive)
				if check != nil || ok {
					present = true
					break
				}
			}
			if !present {
				return nil, h.Thread, driver.ErrNotFound
			}
		}
		return nil, h.Thread, e
	}
	if native.DecodeUnique(ctx, r, &h) != nil {
		return nil, h.Thread, rpc.ErrProtocol
	}
	return r, h.Thread, h.Thread.check(id, cwd)
}

// Native pagination has no snapshot token. Compare two complete passes as
// well as the owning thread's identity; never splice together a moving tail.
func hydrate(ctx context.Context, c *rpc.Client, k driver.NativeKey) ([]json.RawMessage, error) {
	out := []json.RawMessage{}
	total := 0
	e := pages(ctx, c, "thread/turns/list", map[string]any{"threadId": k.ID, "itemsView": "full", "limit": 100, "sortDirection": "asc"}, func(j json.RawMessage) error {
		var t struct{ ID, ItemsView string }
		if json.Unmarshal(j, &t) != nil || !valid(t.ID) {
			return driver.ErrHistory
		}
		if t.ItemsView != "full" && t.ItemsView != "" {
			items := []json.RawMessage{}
			e := pages(ctx, c, "thread/items/list", map[string]any{"threadId": k.ID, "turnId": t.ID, "sortDirection": "asc", "limit": 100}, func(item json.RawMessage) error {
				total += len(item)
				if total > 64<<20 {
					return rpc.ErrLimit
				}
				var entry struct {
					TurnID string
					Item   json.RawMessage
				}
				if json.Unmarshal(item, &entry) != nil || entry.TurnID != t.ID || len(entry.Item) == 0 {
					return driver.ErrHistory
				}
				items = append(items, entry.Item)
				return nil
			})
			if e != nil {
				return e
			}
			var obj map[string]json.RawMessage
			if json.Unmarshal(j, &obj) != nil {
				return driver.ErrHistory
			}
			obj["items"], _ = json.Marshal(items)
			obj["itemsView"] = json.RawMessage(`"full"`)
			j, _ = json.Marshal(obj)
		}
		total += len(j)
		if total > 64<<20 {
			return rpc.ErrLimit
		}
		out = append(out, j)
		return nil
	})
	return out, e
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
	a, e := hydrate(ctx, c, k)
	if e != nil {
		return s, e
	}
	z, e := hydrate(ctx, c, k)
	if e != nil {
		return s, e
	}
	ab, _ := json.Marshal(a)
	zb, _ := json.Marshal(z)
	if !bytes.Equal(ab, zb) {
		return s, driver.ErrHistory
	}
	end, hh, e := readThread(ctx, c, k.ID, h.Cwd, false)
	if e != nil {
		return s, e
	}
	var base, last struct{ Thread map[string]json.RawMessage }
	if json.Unmarshal(raw, &base) != nil || json.Unmarshal(end, &last) != nil {
		return s, driver.ErrHistory
	}
	for _, key := range []string{"id", "cwd", "sessionId", "parentThreadId", "forkedFromId", "historyMode", "updatedAt", "status", "turns"} {
		if !bytes.Equal(base.Thread[key], last.Thread[key]) {
			return s, driver.ErrHistory
		}
	}
	last.Thread["turns"] = ab
	end, _ = json.Marshal(last)
	hh.Turns = a
	s.header = hh
	s.projection, e = native.DecodeHydrated(ctx, d.scope, k, hh.Cwd, end)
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
		} else if p.Through == "" {
			s.header.displaySettings(&out[i])
		}
	}
	return out, nil
}
func (d *Driver) ReadSpans(ctx context.Context, k driver.NativeKey, spans []driver.Span) ([]driver.History, error) {
	r, e := d.ReadProjectedSpans(ctx, k, spans, session.TimelinePreparation())
	if e != nil {
		return nil, e
	}
	out := make([]driver.History, len(r))
	for i, p := range r {
		if p.Err != nil {
			return nil, p.Err
		}
		out[i] = p.History
	}
	return out, nil
}
func (d *Driver) ReadHistory(ctx context.Context, k driver.NativeKey, p driver.Span) (driver.History, error) {
	out, e := d.ReadSpans(ctx, k, []driver.Span{p})
	if e != nil {
		return driver.History{}, e
	}
	return out[0], nil
}

var _ driver.SpanReader = (*Driver)(nil)
