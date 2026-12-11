package tui

import (
	"encoding/json"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

func TestHistoryWindowPageAndAnchor(t *testing.T) {
	m, d := modelFixture(t)
	item := view.Item{ID: "last", Role: "user", Text: "latest message"}
	d.on(proto.MethodSessionSubscribe, func(f proto.Frame) (any, *proto.Error) {
		p, _ := decode[proto.SessionRef](f.Params)
		if p.MaxBytes != historyBytes {
			return nil, &proto.Error{Message: "expected bounded subscription"}
		}
		s := snapshot(p.Session)
		s.ItemBase, s.Items = 1, []view.Item{item}
		return s, nil
	})
	tb := focusLive(t, m, d, "a")
	d.on(proto.MethodSessionHistory, func(f proto.Frame) (any, *proto.Error) {
		p, _ := decode[proto.SessionHistoryParams](f.Params)
		return proto.SessionHistoryPage{Revision: p.Revision, ItemBase: 0, Items: []view.Item{{ID: "old", Role: "user", Text: strings.Repeat("older text\n", 80)}}}, nil
	})
	_ = screen(m)
	if tb.doc.LineCount() >= m.lay.bodyHeight {
		t.Fatal("fixture must start shorter than a screen")
	}
	row := func() int {
		for _, b := range tb.doc.Blocks {
			if b.ID == item.ID {
				return b.Start - tb.offset
			}
		}
		t.Fatal("missing item")
		return -1
	}
	before := row()
	cmd := m.update(key(tea.KeyPgUp))
	if cmd == nil {
		t.Fatal("upward gesture in short transcript did not fetch")
	}
	if dup := m.scrollTranscript(-1); dup != nil || tb.follow {
		t.Fatal("duplicate page request")
	}
	drain(t, m, cmd)
	var p proto.SessionHistoryParams
	expect(t, d, proto.MethodSessionHistory, &p)
	if p.Before != 1 || p.MaxBytes != historyBytes || p.Revision != tb.snapshot.Revision || p.Session != "a" || tb.snapshot.ItemBase != 0 || len(tb.snapshot.Items) != 2 {
		t.Fatalf("bad page: %+v", p)
	}
	_ = screen(m)
	if got := row(); got != before {
		t.Fatalf("reading anchor moved: row %d -> %d", before, got)
	}
	drain(t, m, event(m, proto.EventSessionPatch, proto.Patch{Session: "a", Revision: tb.snapshot.Revision + 1, Deltas: []proto.ItemDelta{{ID: item.ID, Index: 1, Text: "!"}}}))
	if tb.snapshot.Items[1].Text != "latest message!" {
		t.Fatal("live delta after prepend was not applied")
	}
	if m.previousHistory(tb) != nil {
		t.Fatal("fetched beyond first page")
	}
}

func TestHistoryWindowChunksOnlyOnRequest(t *testing.T) {
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	full := view.Item{ID: "big", Role: "user", Text: strings.Repeat("猫", 25000)}
	data, _ := json.Marshal(full)
	tb.snapshot.ItemBase = 8
	tb.snapshot.Items = []view.Item{{ID: full.ID, Role: full.Role, DeferredBytes: len(data)}}
	tb.dirty = true
	mustContain(t, m, "/load-item 9")
	noRequest(t, d)
	d.on(proto.MethodSessionItemChunk, func(f proto.Frame) (any, *proto.Error) {
		p, _ := decode[proto.SessionItemChunkParams](f.Params)
		end := min(len(data), p.Offset+32000)
		return proto.SessionItemChunk{Revision: p.Revision, Data: data[p.Offset:end], Next: end, Done: end == len(data)}, nil
	})
	tb.editor.SetValue("/load-item 9")
	drain(t, m, m.send(false))
	for off := 0; off < len(data); off += 32000 {
		var p proto.SessionItemChunkParams
		expect(t, d, proto.MethodSessionItemChunk, &p)
		if p.Index != 8 || p.Offset != off || p.Revision != tb.snapshot.Revision {
			t.Fatalf("bad chunk cursor %+v", p)
		}
	}
	if got := tb.snapshot.Items[0]; got.Text != full.Text || got.DeferredBytes != 0 {
		t.Fatal("item was not reassembled")
	}
	noRequest(t, d)
}

func TestHistoryWindowIgnoresStaleOrInvalidPage(t *testing.T) {
	for _, cause := range []string{"new revision", "tab switch", "resubscribe", "invalid range", "conflict", "disconnect"} {
		t.Run(cause, func(t *testing.T) {
			m, d := modelFixture(t)
			tb := focusLive(t, m, d, "a")
			tb.snapshot.ItemBase = 5
			tb.snapshot.Items = []view.Item{{ID: "old", Role: "user", Text: "preserve"}}
			if m.previousHistory(tb) == nil {
				t.Fatal("page not started")
			}
			r := request{method: proto.MethodSessionHistory, tab: tb.id, session: tb.session, version: tb.historyVersion}
			page := proto.SessionHistoryPage{Revision: tb.snapshot.Revision, ItemBase: 4, Items: []view.Item{{ID: "bad"}}}
			switch cause {
			case "new revision":
				drain(t, m, event(m, proto.EventSessionPatch, proto.Patch{Session: tb.session, Revision: tb.snapshot.Revision + 1}))
			case "tab switch":
				m.activate(m.addTab("/other"))
				m.activate(tb)
			case "resubscribe":
				m.subscribe(tb)
			case "invalid range":
				page.ItemBase = 2
			case "conflict":
				m.failed(r, tb, &proto.Error{Code: "conflict", Message: "stale"})
			case "disconnect":
				m.dropConnection()
			}
			if cmd := m.historyReply(r, tb, raw(page)); cmd != nil {
				t.Fatal("unexpected follow-up")
			}
			if tb.snapshot.ItemBase != 5 || len(tb.snapshot.Items) != 1 || tb.snapshot.Items[0].Text != "preserve" || tb.historyRead != nil {
				t.Fatal("stale/invalid page changed the transcript or prevented retry")
			}
		})
	}
}
