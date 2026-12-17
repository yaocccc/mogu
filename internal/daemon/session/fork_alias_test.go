package session

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestForkResolveAliasIdentity(t *testing.T) {
	snapshot := json.RawMessage(`{"entries":[{"type":"message","id":"u1","parentId":null,"message":{"role":"user","content":"same","timestamp":1}},{"type":"message","id":"u2","parentId":"u1","message":{"role":"user","content":"same","timestamp":2}}],"leafId":"u2"}`)
	var s State
	s.Apply(json.RawMessage(`{"type":"message_end","message":{"role":"user","content":"same","timestamp":1}}`))
	s.Apply(json.RawMessage(`{"type":"message_end","message":{"role":"user","content":"same","timestamp":2}}`))
	selected := s.live[1].id
	checkpoint := s.ForkCheckpoint()
	for _, persisted := range []bool{false, true} {
		if persisted {
			require.NoError(t, s.LoadEntries(snapshot))
			checkpoint = s.ForkCheckpoint()
		}
		id, err := checkpoint.ResolveUserID(selected, snapshot)
		require.Thatf(t, err == nil && id == "u2", "persisted=%v: id=%q err=%v", persisted, id, err)
		// A sibling containing exactly the same text must not substitute for the
		// selected message. Persisted identity or exact timestamp prevents this.
		sibling := json.RawMessage(strings.NewReplacer(`"u2"`, `"other"`, `"timestamp":2`, `"timestamp":3`).Replace(string(snapshot)))
		id, err = checkpoint.ResolveUserID(selected, sibling)
		if err == nil {
			_, err = PreviewFork(id, sibling)
		}
		require.Thatf(t, err != nil, "persisted=%v: sibling selection accepted", persisted)
	}
}

func TestForkResolveIdenticalMessages(t *testing.T) {
	var s State
	s.Apply(json.RawMessage(`{"type":"message_end","message":{"role":"user","content":"same","timestamp":1}}`))
	selected := s.live[0].id
	snapshot := json.RawMessage(`{"entries":[{"type":"message","id":"u1","parentId":null,"message":{"role":"user","content":"same","timestamp":1}},{"type":"message","id":"u2","parentId":"u1","message":{"role":"user","content":"same","timestamp":1}}],"leafId":"u2"}`)
	require.NoError(t, s.LoadEntries(snapshot))
	second := s.records[1].id
	require.NoError(t, s.LoadEntries(snapshot))
	require.That(t, s.records[0].id == selected && s.records[1].id == second, "reloading identical messages changed display identities")
	if id, err := s.ForkCheckpoint().ResolveUserID(selected, snapshot); err != nil || id != "u1" {
		t.Fatalf("first identical message: id=%q err=%v", id, err)
	}
	if id, err := s.ForkCheckpoint().ResolveUserID(s.records[1].id, snapshot); err != nil || id != "u2" {
		t.Fatalf("second identical message: id=%q err=%v", id, err)
	}
}

func TestForkResolveLiveRejectsChangedPrefix(t *testing.T) {
	original := json.RawMessage(`{"entries":[{"type":"message","id":"root","parentId":null,"message":{"role":"user","content":"anchor"}}],"leafId":"root"}`)
	var s State
	require.NoError(t, s.LoadEntries(original))
	s.Apply(json.RawMessage(`{"type":"message_end","message":{"role":"user","content":"same","timestamp":2}}`))
	selected := s.live[0].id
	sibling := json.RawMessage(`{"entries":[{"type":"message","id":"other-root","parentId":null,"message":{"role":"user","content":"anchor"}},{"type":"message","id":"u2","parentId":"other-root","message":{"role":"user","content":"same","timestamp":2}}],"leafId":"u2"}`)
	if _, err := s.ForkCheckpoint().ResolveUserID(selected, sibling); err == nil {
		t.Fatal("identical content on another branch accepted")
	}
}

func TestBranchAliasesReserveNativeIDs(t *testing.T) {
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
	if len(s.Items) != 2 || s.Items[0].ID == s.Items[1].ID {
		t.Fatalf("reused display ID after returning to branch: %+v", s.Items)
	}
	for i, want := range []string{"first", "second"} {
		id, err := s.ForkCheckpoint().ResolveUserID(s.records[i].id, snapshot)
		require.That(t, err == nil && id == want, "incorrect fork target", i, id, err)
	}
}

func TestLiveIDsDoNotReuseNativeIDs(t *testing.T) {
	var s State
	require.NoError(t, s.LoadEntries(json.RawMessage(`{"entries":[{"type":"message","id":"live-1","message":{"role":"user","content":"original"}}]}`)))
	s.Apply(json.RawMessage(`{"type":"message_end","message":{"role":"user","content":"different"}}`))
	require.That(t, len(s.Items) == 2 && s.Items[0].ID != s.Items[1].ID, "live message collided with persisted ID")
}

func TestNativeIDArrivingDuringStream(t *testing.T) {
	var s State
	s.Apply(json.RawMessage(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"hel"}}`))
	require.NoError(t, s.LoadEntries(json.RawMessage(`{"entries":[{"type":"message","id":"live-1","message":{"role":"user","content":"earlier"}}]}`)))
	s.Apply(json.RawMessage(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"lo"}}`))
	require.That(t, len(s.Items) == 2 && s.Items[0].ID != s.Items[1].ID && s.Items[1].Text == "hello" && s.Items[1].Running, "duplicate ID or split stream")
}
