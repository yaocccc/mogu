package session

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestIdenticalMessagesKeepStableDisplayIDs(t *testing.T) {
	t.Parallel()
	var s State
	s.Apply(json.RawMessage(`{"type":"message_end","message":{"role":"user","content":"same","timestamp":1}}`))
	selected := s.live[0].id
	snapshot := json.RawMessage(`{"entries":[{"type":"message","id":"u1","parentId":null,"message":{"role":"user","content":"same","timestamp":1}},{"type":"message","id":"u2","parentId":"u1","message":{"role":"user","content":"same","timestamp":1}}],"leafId":"u2"}`)
	require.NoError(t, s.LoadEntries(snapshot))
	second := s.records[1].id
	require.NoError(t, s.LoadEntries(snapshot))
	require.That(t, s.records[0].id == selected && s.records[1].id == second, "reloading identical messages changed display identities")
	require.That(t, s.records[0].entryID == "u1" && s.records[1].entryID == "u2", "lost native entry identities")
}

func TestBranchAliasesReserveNativeIDs(t *testing.T) {
	t.Parallel()
	const branches = `{"entries":[
	{"type":"message","id":"first","message":{"role":"user","content":"same","timestamp":1}},
	{"type":"message","id":"second","parentId":"first","message":{"role":"user","content":"same","timestamp":1}},
	{"type":"message","id":"sibling","message":{"role":"user","content":"other"}}
	],"leafId":"second"}`
	var s State
	snapshot := json.RawMessage(branches)
	require.NoError(t, s.LoadEntries(snapshot))
	require.NoError(t, s.LoadEntries(json.RawMessage(strings.Replace(branches, `"leafId":"second"`, `"leafId":"sibling"`, 1))))
	require.NoError(t, s.LoadEntries(snapshot))
	require.Thatf(t, len(s.Items) == 2 && s.Items[0].ID != s.Items[1].ID, "reused display ID after returning to branch: %+v", s.Items)
	require.That(t, s.records[0].entryID == "first" && s.records[1].entryID == "second", "incorrect native entry targets")
}

func TestLiveIDsDoNotReuseNativeIDs(t *testing.T) {
	t.Parallel()
	var s State
	require.NoError(t, s.LoadEntries(json.RawMessage(`{"entries":[{"type":"message","id":"live-1","message":{"role":"user","content":"original"}}]}`)))
	s.Apply(json.RawMessage(`{"type":"message_end","message":{"role":"user","content":"different"}}`))
	require.That(t, len(s.Items) == 2 && s.Items[0].ID != s.Items[1].ID, "live message collided with persisted ID")
}

func TestNativeIDArrivingDuringStream(t *testing.T) {
	t.Parallel()
	var s State
	s.Apply(json.RawMessage(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"hel"}}`))
	require.NoError(t, s.LoadEntries(json.RawMessage(`{"entries":[{"type":"message","id":"live-1","message":{"role":"user","content":"earlier"}}]}`)))
	s.Apply(json.RawMessage(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"lo"}}`))
	require.That(t, len(s.Items) == 2 && s.Items[0].ID != s.Items[1].ID && s.Items[1].Text == "hello" && s.Items[1].Running, "duplicate ID or split stream")
}
