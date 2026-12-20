package session

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/extensions/sessionview"
	"github.com/yaocccc/mogu/internal/require"
)

func TestSnapshotCacheReusesParsingButRefreshesStateAndStats(t *testing.T) {
	var s State
	projection := &ownerProjection{State: &sessionview.State{}}
	s.SetExtensionProjection(projection)
	identity := json.RawMessage(`{"sessionId":"one","sessionFile":"one.jsonl","thinkingLevel":"low"}`)
	p, err := s.SnapshotPreparation().Prepare(identity, json.RawMessage(preparedHistory), json.RawMessage(`{"tokens":{"input":3}}`))
	require.NoError(t, err)
	require.That(t, s.entriesCache == nil, "unapplied preparation published a cache")
	s.ApplySnapshot(p)
	cache, oldProjection := s.entriesCache, s.records[1].projection
	projection.forbid = true
	p, err = s.SnapshotPreparation().Prepare(json.RawMessage(`{"sessionId":"one","sessionFile":"one.jsonl","thinkingLevel":"high","isStreaming":true}`), json.RawMessage(preparedHistory), json.RawMessage(`{"tokens":{"input":9},"cost":0.5}`))
	require.NoError(t, err)
	require.That(t, p.state.entriesCache == cache && p.state.records[1].projection == oldProjection, "unchanged history was reparsed or reprojected")
	require.That(t, s.Thinking == "low" && s.Stats.Input == 3, "Prepare mutated its owner")
	projection.forbid = false
	s.ApplySnapshot(p)
	require.Thatf(t, s.Thinking == "high" && s.Stats.Input == 9 && s.Busy && s.Stats.Cost == .5 && projection.calls == 2, "cache hid fresh metadata/extension replay: %+v, calls=%d", s, projection.calls)
	for _, e := range cache.path {
		require.That(t, len(e.Message) == 0, "cache retained duplicate message envelope bytes")
	}
}

func TestSnapshotCacheChangesInvalidateAndErrorsAreAtomic(t *testing.T) {
	var s State
	require.NoError(t, s.LoadState(json.RawMessage(`{"sessionId":"one","sessionFile":"one.jsonl"}`)))
	require.NoError(t, s.LoadEntries(json.RawMessage(preparedHistory)))
	original := s.entriesCache
	for _, absent := range []json.RawMessage{nil, {}} {
		require.NoError(t, s.LoadEntries(absent))
		require.That(t, s.entriesCache == original && len(s.Items) == 2, "absent history cleared snapshot")
	}
	for name, raw := range map[string]string{
		"invalid-json":    `{"entries":[`,
		"duplicate-id":    strings.Replace(preparedHistory, `"id":"a"`, `"id":"u"`, 1),
		"missing-parent":  strings.Replace(preparedHistory, `"parentId":"u"`, `"parentId":"missing"`, 1),
		"cycle":           strings.Replace(preparedHistory, `"parentId":null`, `"parentId":"a"`, 1),
		"invalid-message": strings.Replace(preparedHistory, `"content":"question"`, `"content":"question","isError":"invalid"`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			p, err := s.SnapshotPreparation().Prepare(nil, json.RawMessage(raw), nil)
			require.That(t, err != nil && p == nil, "bad changed history reused successful cache")
			require.That(t, s.entriesCache == original && len(s.Items) == 2 && s.Items[1].Text == "answer", "failed history changed owner/cache")
		})
	}
	changed := json.RawMessage(strings.Replace(preparedHistory, "answer", "changed", 1))
	require.NoError(t, s.LoadEntries(changed))
	require.That(t, s.entriesCache != original && s.Items[1].Text == "changed", "same entry id with changed content reused cache")
	newCache := s.entriesCache
	require.NoError(t, s.LoadEntries(json.RawMessage(strings.Replace(string(changed), `"leafId":"a"`, `"leafId":"u"`, 1))))
	require.That(t, s.entriesCache != newCache && len(s.Items) == 1, "leaf navigation reused old branch")
	require.NoError(t, s.LoadEntries(json.RawMessage(`{"entries":[],"leafId":null}`)))
	require.That(t, len(s.records) == 0 && len(s.Items) == 0, "empty snapshot did not replace cache/history")
}

func TestSnapshotCacheExplicitLeaf(t *testing.T) {
	const entries = `{"entries":[{"type":"message","id":"u","message":{"role":"user","content":"question"}}]`
	var s State
	for _, tc := range []struct{ suffix, display, selected string }{
		{`,"leafId":"u"}`, "u", "u"},
		{`}`, "u", ""},
		{`,"leafId":null}`, "", ""},
		{`,"leafId":""}`, "", ""},
		{`,"leafId":null,"leafId":"u"}`, "u", ""},
		{`,"leafId":"u","moguIncomplete":true}`, "u", ""},
		{`,"leafId":"u"}`, "u", "u"},
	} {
		p, err := s.SnapshotPreparation().Prepare(nil, json.RawMessage(entries+tc.suffix), nil)
		require.NoError(t, err)
		s.ApplySnapshot(p)
		require.That(t, s.Leaf() == tc.display && s.ExplicitLeaf() == tc.selected, tc.suffix, s.Leaf(), s.ExplicitLeaf())
	}
}

func TestSnapshotCacheScopedToSessionIdentity(t *testing.T) {
	var s State
	for _, identity := range []string{
		`{"sessionId":"one","sessionFile":"one.jsonl"}`,
		`{"sessionId":"two","sessionFile":"one.jsonl"}`,
		`{"sessionId":"two","sessionFile":"two.jsonl"}`,
	} {
		previous := s.entriesCache
		p, err := s.SnapshotPreparation().Prepare(json.RawMessage(identity), json.RawMessage(preparedHistory), nil)
		require.NoError(t, err)
		s.ApplySnapshot(p)
		require.That(t, s.entriesCache != previous && s.entriesCache.id == s.ID && s.entriesCache.file == s.File, "cache crossed file/session identity")
	}
}

func TestSnapshotCacheStillReconcilesLiveToolsAndAliases(t *testing.T) {
	raw := json.RawMessage(`{"entries":[{"type":"message","id":"u","parentId":null,"message":{"role":"user","content":"question"}},{"type":"message","id":"r","parentId":"u","message":{"role":"toolResult","toolCallId":"tool","toolName":"read","content":"result"}}]}`)
	var cached State
	require.NoError(t, cached.LoadEntries(raw))
	cache := cached.entriesCache
	cached.Apply(json.RawMessage(`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"live after snapshot"}],"timestamp":42}}`))
	cached.tools["tool"] = toolState{Item: Item{ToolID: "tool", Role: "tool", Details: json.RawMessage(`{"latest":true}`)}}
	uncached := detachedState(cached)
	uncached.entriesCache = nil
	want, err := uncached.SnapshotPreparation().Prepare(nil, raw, nil)
	require.NoError(t, err)
	got, err := cached.SnapshotPreparation().Prepare(nil, raw, nil)
	require.NoError(t, err)
	require.That(t, got.state.entriesCache == cache, "did not exercise cache hit")
	require.That(t, reflect.DeepEqual(got.state.Items, want.state.Items) && reflect.DeepEqual(got.state.aliases, want.state.aliases) && reflect.DeepEqual(got.state.live, want.state.live), "cache skipped live/tool/alias reconciliation")
	require.That(t, len(got.state.live) == 1 && len(got.state.records[1].msg.Details) != 0 && len(cache.messages["r"].message.Details) == 0, "fallback details were lost or contaminated immutable parsed cache")
}

func TestSnapshotCacheConcurrentPreparationAndOwnerUpdates(t *testing.T) {
	var s State
	require.NoError(t, s.LoadEntries(json.RawMessage(preparedHistory)))
	preparation := s.SnapshotPreparation()
	cache := s.entriesCache
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 20 {
				p, err := preparation.Prepare(nil, json.RawMessage(preparedHistory), nil)
				if err != nil || p.state.entriesCache != cache || len(p.state.Items) != 2 {
					t.Errorf("unstable cached preparation: %v", err)
					return
				}
			}
		})
	}
	for i := 0; i < 20; i++ {
		s.Apply(json.RawMessage(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"later"}}`))
		changed := json.RawMessage(strings.Replace(preparedHistory, "answer", fmt.Sprintf("answer-%d", i), 1))
		require.NoError(t, s.LoadEntries(changed))
	}
	wg.Wait()
}

func BenchmarkSnapshotPreparationCache(b *testing.B) {
	entries := make([]map[string]any, 300)
	for i := range entries {
		var parent any
		if i > 0 {
			parent = fmt.Sprint(i - 1)
		}
		entries[i] = map[string]any{"type": "message", "id": fmt.Sprint(i), "parentId": parent, "message": map[string]any{"role": "assistant", "content": []map[string]string{{"type": "text", "text": strings.Repeat("history content ", 2048)}}, "stopReason": "stop"}}
	}
	raw, err := json.Marshal(map[string]any{"entries": entries})
	require.NoError(b, err)
	for _, cached := range []bool{false, true} {
		b.Run(fmt.Sprintf("cached=%t", cached), func(b *testing.B) {
			var state State
			require.NoError(b, state.LoadEntries(raw))
			if !cached {
				state.entriesCache = nil
			}
			preparation := state.SnapshotPreparation()
			b.ReportAllocs()
			b.SetBytes(int64(len(raw)))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := preparation.Prepare(nil, raw, nil); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestSnapshotRejectsMissingOrNullEntries(t *testing.T) {
	var s State
	require.NoError(t, s.LoadState(json.RawMessage(`{"sessionId":"one","sessionFile":"one.jsonl"}`)))
	require.NoError(t, s.LoadEntries(json.RawMessage(preparedHistory)))
	original := s.entriesCache
	for name, raw := range map[string]string{
		"missing":      `{}`,
		"missing-leaf": `{"leafId":null}`,
		"null-entries": `{"entries":null,"leafId":null}`,
		"null":         `null`,
	} {
		t.Run(name, func(t *testing.T) {
			if p, err := s.SnapshotPreparation().Prepare(nil, json.RawMessage(raw), nil); err == nil || p != nil {
				t.Fatal("response without an entries array prepared a snapshot")
			}
			if err := s.LoadEntries(json.RawMessage(raw)); err == nil {
				t.Fatal("response without an entries array was accepted as empty history")
			}
			require.That(t, s.entriesCache == original && len(s.Items) == 2 && s.Items[1].Text == "answer", "rejected response changed loaded history")
		})
	}
	// An explicit empty array remains an authoritative empty history.
	if err := s.LoadEntries(json.RawMessage(`{"entries":[]}`)); err != nil || len(s.Items) != 0 {
		t.Fatalf("explicit empty history: items=%d err=%v", len(s.Items), err)
	}
}

func TestSnapshotCacheReusesOnlyUnchangedMessages(t *testing.T) {
	var s State
	require.NoError(t, s.LoadEntries(json.RawMessage(preparedHistory)))
	old := s.entriesCache
	updated := strings.Replace(preparedHistory, "answer", "updated", 1)
	require.NoError(t, s.LoadEntries(json.RawMessage(updated)))
	current := s.entriesCache
	require.That(t, current != old && &old.messages["u"].message.Content[0] == &current.messages["u"].message.Content[0], "unchanged user message was copied during refresh")
	require.That(t, s.Items[1].Text == "updated" && old.messages["a"].projection.blocks[0].item.Text == "answer", "changed message reused stale content or mutated the previous snapshot")
}
