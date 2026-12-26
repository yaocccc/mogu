package tui

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestSubmittedAttachmentConfirmedByChunk(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	images := []view.Image{imgA}
	images[0].Data = strings.Repeat("AAAA", 18000)
	item := view.Item{ID: "posted", Role: "user", Text: "look", Images: images}
	data := raw(item)
	tb.sending, tb.echo = true, &echo{text: "look", draft: "look", images: images}
	tb.snapshot.Items = []view.Item{{ID: item.ID, Role: item.Role, DeferredBytes: len(data)}}
	tb.deferred = &deferredIntent{historyTarget: tb.historyItem(0), revision: tb.snapshot.Revision, pending: true, manual: true, data: data[:32768]}
	r := request{method: proto.MethodSessionItemChunk, session: tb.session, version: tb.historyVersion}
	m.historyReply(r, tb, raw(proto.SessionItemChunk{Revision: tb.snapshot.Revision, Data: data[32768:], Next: len(data), Done: true}))
	require.That(t, tb.echo == nil)
	tb.setDraft("new edits")
	m.sendFailed(request{method: proto.MethodSessionSubmit, draft: "look", op: "already-delivered"}, tb,
		&proto.Error{Code: proto.CodeBadRequest, Message: "late reply"}, false)
	require.That(t, tb.editor.Value() == "new edits" && len(tb.images) == 0 && len(tb.uncertain) == 0)
}

func TestPrependToolFolds(t *testing.T) {
	t.Parallel()
	for _, open := range []bool{true, false} {
		tb := newTab()
		tb.session, tb.ready = "h", true
		tb.snapshot = proto.Snapshot{Revision: 7, ItemBase: 2, Items: readSummaries("old", 6)}
		tb.folds = map[string]bool{"tool-group:old-01": open, "tool-earlier:old-01": !open, "old-01": true}
		tb.deferred = &deferredIntent{historyTarget: historyTarget{index: -2}, revision: 7, pending: true}
		m := &Model{daemonScope: daemonScope{cur: tb}}
		page := proto.SessionHistoryPage{Revision: 7, Items: append(readSummaries("new", 1), view.Item{ID: "hidden", Role: "thinking"})}
		m.historyReply(request{method: proto.MethodSessionHistory, session: tb.session}, tb, raw(page))
		group, ok := tb.folds["tool-group:new-01"]
		earlier, found := tb.folds["tool-earlier:new-01"]
		require.That(t, ok && found && group == open && earlier != open && tb.folds["old-01"] && len(tb.folds) == 3, tb.folds)
	}
}

func TestOlderHistoryPrefetchAndAnchor(t *testing.T) {
	t.Parallel()
	tb := newTab()
	tb.session, tb.ready, tb.follow = "h", true, false
	tb.snapshot = proto.Snapshot{Revision: 7, ItemBase: 256, Items: []view.Item{{ID: "anchor", Role: "user", Text: strings.Repeat("line\n", 50)}}}
	m := &Model{daemonScope: daemonScope{cur: tb}, width: 80, height: 24}
	m.lay.bodyHeight = 12
	draw := func() {
		m.transcript(tb, 80, m.lay.bodyHeight)
	}
	draw()
	tb.offset = 25
	if _, ok := m.nearHistory(tb); ok {
		t.Fatal("read more than two screens ahead")
	}
	tb.offset = 23
	if target, ok := m.nearHistory(tb); !ok || target.index != -256 {
		t.Fatal("missing prefetch within two screens")
	}
	before := tb.doc.Blocks[0].Start - tb.offset
	tb.deferred = &deferredIntent{historyTarget: historyTarget{index: -256}, revision: 7, pending: true}
	page := proto.SessionHistoryPage{Revision: 7}
	for i := range 256 {
		page.Items = append(page.Items, view.Item{ID: fmt.Sprint(i), Role: "user", Text: "older"})
	}
	m.historyReply(request{method: proto.MethodSessionHistory, session: tb.session}, tb, raw(page))
	draw()
	require.That(t, tb.snapshot.ItemBase == 0 && len(tb.snapshot.Items) == 257 && tb.doc.Blocks[256].Start-tb.offset == before, "large prepend moved the reading anchor")
}

func TestHistoryWindowPageAndAnchor(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	item := view.Item{ID: "last", Role: "user", Text: "latest message"}
	d.on(proto.MethodSessionSubscribe, func(f proto.Frame) (any, *proto.Error) {
		p, _ := decode[proto.SessionRef](f.Params)
		if p.MaxBytes != historyBytes || !p.LazyToolDetails {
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
	require.That(t, tb.doc.LineCount() < m.lay.bodyHeight, "fixture must start shorter than a screen")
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
	m.update(key(tea.KeyPgUp))
	cmd := m.pollDeferred(time.Now().Add(deferredQuiet))
	require.That(t, cmd != nil, "upward gesture in short transcript did not fetch")
	dup := m.scrollTranscript(-1)
	require.That(t, dup == nil && !(tb.follow), "duplicate page request")
	drain(t, m, cmd)
	var p proto.SessionHistoryParams
	expect(t, d, proto.MethodSessionHistory, &p)
	require.Thatf(t, p.Before == 1 && p.MaxBytes == olderPageBytes && p.Revision == tb.snapshot.Revision && p.Session == "a" && tb.snapshot.ItemBase == 0 && len(tb.snapshot.Items) == 2, "bad page: %+v", p)
	_ = screen(m)
	got := row()
	require.Thatf(t, got == before, "reading anchor moved: row %d -> %d", before, got)
	drain(t, m, event(m, proto.EventSessionPatch, proto.Patch{Session: "a", Revision: tb.snapshot.Revision + 1, Deltas: []proto.ItemDelta{{ID: item.ID, Index: 1, Text: "!"}}}))
	require.That(t, tb.snapshot.Items[1].Text == "latest message!", "live delta after prepend was not applied")
	require.That(t, m.previousHistory(tb) == nil, "fetched beyond first page")
}

func TestHistoryDeferredPreview(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	tb.snapshot.Items = []view.Item{
		{ID: "hidden", Role: "thinking", DeferredBytes: 90000, Text: "secret"},
		{ID: "reply", Role: "assistant", DeferredBytes: 90000, Text: strings.Repeat("猫", 100) + "\x1b[2Jlatest"},
	}
	tb.dirty = true
	mustContain(t, m, "latest", "加载中…")
	mustNotContain(t, m, "secret")
	require.That(t, !strings.Contains(m.historyDisplayItems(tb)[1].Text, "\x1b"))
}

func TestHistoryWindowReopenRetriesFailedItem(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	full := view.Item{ID: "big", Role: "user", Text: strings.Repeat("猫", 25000)}
	data, _ := json.Marshal(full)
	d.on(proto.MethodSessionSubscribe, func(f proto.Frame) (any, *proto.Error) {
		p, _ := decode[proto.SessionRef](f.Params)
		s := snapshot(p.Session)
		s.ItemBase = 8
		s.Items = []view.Item{{ID: full.ID, Role: full.Role, Text: "猫猫猫", DeferredBytes: len(data)}, {ID: "tail", Role: "assistant", Text: "later"}}
		return s, nil
	})
	tb := focusLive(t, m, d, "a")
	tb.dirty = true
	mustContain(t, m, "加载中…", "猫猫猫")
	mustNotContain(t, m, "重新打开会话以重试")
	d.on(proto.MethodSessionItemChunk, func(proto.Frame) (any, *proto.Error) {
		return nil, &proto.Error{Code: proto.CodeUnavailable, Message: "unavailable"}
	})
	now := time.Now()
	m.pollDeferred(now)
	drain(t, m, m.pollDeferred(now.Add(deferredQuiet)))
	expect(t, d, proto.MethodSessionItemChunk, nil)
	mustContain(t, m, "加载失败 · 重新打开会话以重试", "猫猫猫")
	require.That(t, strings.Count(screen(m), "重新打开会话以重试") == 1, "duplicate hint")
	// A failed item is not retried automatically, even after a quiet period.
	require.That(t, m.pollDeferred(now.Add(time.Hour)) == nil, "failed item retried without reopening")
	noQueuedRequest(t, d)
	d.on(proto.MethodSessionItemChunk, func(f proto.Frame) (any, *proto.Error) {
		p, _ := decode[proto.SessionItemChunkParams](f.Params)
		end := min(len(data), p.Offset+32000)
		return proto.SessionItemChunk{Revision: p.Revision, Data: data[p.Offset:end], Next: end, Done: end == len(data)}, nil
	})
	// Reopening (resubscribing) clears the failure; the idle loader retries.
	drain(t, m, m.subscribe(tb))
	expect(t, d, proto.MethodSessionSubscribe, nil)
	mustNotContain(t, m, "重新打开会话以重试")
	now = time.Now()
	m.pollDeferred(now)
	drain(t, m, m.pollDeferred(now.Add(deferredQuiet)))
	for off := 0; off < len(data); off += 32000 {
		var p proto.SessionItemChunkParams
		expect(t, d, proto.MethodSessionItemChunk, &p)
		require.Thatf(t, p.Index == 8 && p.Offset == off && p.Revision == tb.snapshot.Revision, "bad chunk cursor %+v", p)
	}
	got := tb.snapshot.Items[0]
	require.That(t, got.Text == full.Text && got.DeferredBytes == 0, "item was not reassembled")
	noQueuedRequest(t, d)
}

func TestHistoryWindowRestartsDeferredAtQuietRevision(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"auto tail", "manual older"} {
		t.Run(mode, func(t *testing.T) {
			m, d := modelFixture(t)
			tb := focusLive(t, m, d, "a")
			full := view.Item{ID: "big", Role: "assistant", Text: strings.Repeat("new", 35000)}
			fresh, _ := json.Marshal(full)
			old, _ := json.Marshal(view.Item{ID: full.ID, Role: full.Role, Text: strings.Repeat("old", 35000)})
			rev := tb.snapshot.Revision
			tb.snapshot.ItemBase = 207
			tb.snapshot.Items = []view.Item{{ID: full.ID, Role: full.Role, DeferredBytes: len(fresh)}}
			d.on(proto.MethodSessionItemChunk, func(f proto.Frame) (any, *proto.Error) {
				p, _ := decode[proto.SessionItemChunkParams](f.Params)
				data := fresh
				if p.Revision == rev {
					data = old
				}
				end := min(p.Offset+32768, len(data))
				return proto.SessionItemChunk{Revision: p.Revision, Data: data[p.Offset:end], Next: end, Done: end == len(data)}, nil
			})
			var first tea.Cmd
			now := time.Now()
			if mode == "auto tail" {
				tb.dirty = true
				_ = screen(m)
				require.That(t, m.pollDeferred(now) == nil, "started before quiet period")
				first = m.pollDeferred(now.Add(deferredQuiet))
			} else {
				tb.snapshot.Items = append(tb.snapshot.Items, view.Item{ID: "later", Role: "user"})
				first = m.readHistoryItem(tb, 0)
			}
			require.That(t, first != nil && first() == nil, "first chunk not requested")
			var p proto.SessionItemChunkParams
			expect(t, d, proto.MethodSessionItemChunk, &p)
			next := m.receive(<-m.conn.Events())
			require.That(t, p.Offset == 0 && len(tb.deferred.data) == 32768 && next != nil, "first chunk not buffered")
			drain(t, m, event(m, proto.EventSessionPatch, proto.Patch{Session: "a", Revision: rev + 1}))
			drain(t, m, next) // old revision response must not launch another chunk
			expect(t, d, proto.MethodSessionItemChunk, &p)
			require.Thatf(t, p.Revision == rev && p.Offset == 32768, "old request %+v", p)
			now = time.Now()
			_ = screen(m)
			require.That(t, m.pollDeferred(now) == nil, "retried immediately")
			// Another patch just before the quiet timer expires postpones the retry.
			drain(t, m, event(m, proto.EventSessionPatch, proto.Patch{Session: "a", Revision: rev + 2}))
			_ = screen(m)
			now = now.Add(deferredQuiet)
			require.That(t, m.pollDeferred(now) == nil, "retried during stream")
			drain(t, m, m.pollDeferred(now.Add(deferredQuiet)))
			for off := 0; off < len(fresh); off += 32768 {
				expect(t, d, proto.MethodSessionItemChunk, &p)
				require.Thatf(t, p.Offset == off && p.Index == 207 && p.Revision == rev+2, "bad retry %+v", p)
			}
			require.That(t, tb.snapshot.Items[0].Text == full.Text, "mixed or incomplete content")
			end := tb.snapshot.ItemBase + len(tb.snapshot.Items)
			drain(t, m, event(m, proto.EventSessionPatch, proto.Patch{Session: "a", Revision: rev + 3, Items: &proto.ItemsPatch{Start: end, Items: []view.Item{{ID: "next", Role: "user"}}}}))
			require.That(t, tb.snapshot.Items[end-207].ID == "next", "subsequent item lost")
		})
	}
}

func TestHistoryWindowCancellation(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"switch", "close", "disconnect", "resubscribe", "replacement"} {
		t.Run(mode, func(t *testing.T) {
			m, d := modelFixture(t)
			tb := focusLive(t, m, d, "a")
			tb.snapshot.Items = []view.Item{{ID: "big", Role: "assistant", DeferredBytes: 90000}}
			now := time.Now()
			tb.dirty = true
			_ = screen(m)
			m.pollDeferred(now)
			switch mode {
			case "switch":
				m.newDraft()
			case "close":
				m.closeTab(tb)
			case "disconnect":
				m.disconnected()
			case "resubscribe":
				m.subscribe(tb)
			case "replacement":
				tb.snapshot.Items[0] = view.Item{ID: "other", Role: "user"}
				tb.dirty = true
				_ = screen(m)
			}
			require.That(t, m.pollDeferred(now.Add(time.Hour)) == nil && tb.deferred == nil, "stale or out-of-scope download")
		})
	}
}

// A non-tail marker above the reading line grows in place. A second (over
// 4 MiB) marker is eligible too, but only after the reader approaches it.
func TestHistoryWindowViewportPriorityAndAnchor(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	full := view.Item{ID: "near", Role: "user", Text: strings.Repeat("expanded line\n", 150)}
	data, _ := json.Marshal(full)
	tb.snapshot.Items = []view.Item{{ID: "large", Role: "user", DeferredBytes: 5 << 20}, {ID: "near", Role: "user", DeferredBytes: len(data)}}
	for i := 0; i < 80; i++ {
		tb.snapshot.Items = append(tb.snapshot.Items, view.Item{ID: fmt.Sprint(i), Role: "user", Text: "reading line"})
	}
	tb.dirty, tb.follow = true, true
	_ = screen(m)
	now := time.Now()
	require.That(t, m.pollDeferred(now) == nil && tb.deferred == nil, "far off-screen marker scheduled")
	row := func(id string) int {
		for _, b := range tb.doc.Blocks {
			if b.ID == id {
				return b.Start
			}
		}
		t.Fatalf("missing %q", id)
		return -1
	}
	tb.follow, tb.offset = false, row("0")
	_ = screen(m)
	d.on(proto.MethodSessionItemChunk, func(f proto.Frame) (any, *proto.Error) {
		p, _ := decode[proto.SessionItemChunkParams](f.Params)
		return proto.SessionItemChunk{Revision: p.Revision, Data: data, Next: len(data), Done: true}, nil
	})
	m.pollDeferred(now)
	cmd := m.pollDeferred(now.Add(deferredQuiet))
	require.That(t, cmd != nil && tb.deferred.index == 1, "nearest marker not requested")
	require.That(t, m.pollDeferred(now.Add(time.Hour)) == nil, "overlapping reads")
	drain(t, m, cmd)
	_ = screen(m)
	require.That(t, tb.snapshot.Items[1].Text == full.Text && row("0") == tb.offset, "substitution moved the reading line")
	m.scroll(-tb.offset)
	m.pollDeferred(now)
	cmd = m.pollDeferred(now.Add(deferredQuiet))
	require.That(t, cmd != nil && tb.deferred.index == 0, "large non-tail marker excluded")
}

func TestHistoryWindowScrollAwayStopsChunks(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	tb.snapshot.Items = []view.Item{{ID: "large", Role: "user", DeferredBytes: 5 << 20}, {ID: "last", Role: "user", Text: strings.Repeat("more\n", 100)}}
	tb.dirty, tb.follow = true, false
	tb.offset = 0
	_ = screen(m)
	now := time.Now()
	m.pollDeferred(now)
	cmd := m.pollDeferred(now.Add(deferredQuiet))
	require.That(t, cmd != nil, "missing automatic read")
	d.on(proto.MethodSessionItemChunk, func(f proto.Frame) (any, *proto.Error) {
		p, _ := decode[proto.SessionItemChunkParams](f.Params)
		return proto.SessionItemChunk{Revision: p.Revision, Data: []byte("{"), Next: 1}, nil
	})
	tb.follow = true
	_ = screen(m)
	drain(t, m, cmd)
	expect(t, d, proto.MethodSessionItemChunk, nil)
	require.That(t, tb.deferred == nil, "off-screen download continued")
	noQueuedRequest(t, d)
}

func TestHistoryWindowAutoPageNearTop(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	tb.snapshot.ItemBase = 9
	tb.snapshot.Items = []view.Item{{ID: "read", Role: "user", Text: strings.Repeat("history line\n", 100)}}
	tb.dirty, tb.follow = true, false
	tb.offset = 5
	_ = screen(m)
	require.That(t, tb.offset != 0, "fixture at absolute top")
	now := time.Now()
	m.pollDeferred(now)
	cmd := m.pollDeferred(now.Add(deferredQuiet))
	require.That(t, cmd != nil && tb.deferred.index == -9 && !tb.follow, "no automatic page approaching top")
}

func TestHistoryWindowCapsInterruptedAttempts(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	tb.snapshot.Items = []view.Item{{ID: "big", Role: "assistant", DeferredBytes: 100000}}
	now := time.Now()
	tb.dirty = true
	_ = screen(m)
	// Production Update arms the idle UI clock for the first automatic read.
	m.Update(tickMsg{})
	require.That(t, tb.deferred != nil && m.ticking, "idle download not scheduled")
	for i := 0; i < maxDeferredAttempts; i++ {
		now = now.Add(time.Second)
		if m.pollDeferred(now) == nil {
			t.Fatalf("attempt %d not started", i+1)
		}
		drain(t, m, event(m, proto.EventSessionPatch, proto.Patch{Session: "a", Revision: tb.snapshot.Revision + 1}))
		_ = screen(m)
		require.That(t, m.pollDeferred(now) == nil, "no quiet period")
	}
	require.That(t, m.pollDeferred(now.Add(time.Hour)) == nil, "automatic retry cap ignored")
	mustContain(t, m, "重新打开会话以重试")
}

func TestHistoryWindowIgnoresStaleOrInvalidPage(t *testing.T) {
	t.Parallel()
	for _, cause := range []string{"new revision", "tab switch", "resubscribe", "invalid range", "conflict", "disconnect"} {
		t.Run(cause, func(t *testing.T) {
			m, d := modelFixture(t)
			tb := focusLive(t, m, d, "a")
			tb.snapshot.ItemBase = 5
			tb.snapshot.Items = []view.Item{{ID: "old", Role: "user", Text: "preserve"}}
			require.That(t, m.previousHistory(tb) != nil, "page not started")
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
			cmd := m.historyReply(r, tb, raw(page))
			require.That(t, cmd == nil, "unexpected follow-up")
			require.That(t, tb.snapshot.ItemBase == 5 && len(tb.snapshot.Items) == 1 && tb.snapshot.Items[0].Text == "preserve" && !(tb.deferred != nil && tb.deferred.pending), "stale/invalid page changed the transcript or prevented retry")
		})
	}
}
