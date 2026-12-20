package session

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestNestedForkCheckpoint(t *testing.T) {
	const child = `{"type":"message","id":"r","parentId":"a","parentToolCallId":"p","message":{"role":"toolResult","toolCallId":"tool","details":{"value":1}}}`
	const snapshot = `{"entries":[
{"type":"message","id":"a","message":{"role":"user","content":"A"}},
` + child + `,
{"type":"message","id":"reply","parentId":"r","message":{"role":"assistant","content":"answer","stopReason":"stop"}},
{"type":"message","id":"b","parentId":"reply","message":{"role":"user","content":"B"}}],"leafId":"b"}`
	var state State
	require.NoError(t, state.LoadEntries([]byte(snapshot)))
	checkpoint := state.ForkCheckpoint()
	plan, err := PrepareFork("a", []byte(snapshot))
	require.NoError(t, err)
	review := plan.Review()
	if !review.ReplyCompleted || review.NextUserID != "b" || !checkpoint.Matches(review) {
		t.Error("identical nested prefix did not match")
	}
	require.That(t, len(plan.preview.Prefix) == 3 && string(plan.preview.Prefix[1]) == child && checkpoint.SamePrefix(checkpoint, review), "lost native child prefix")
	require.That(t, len(state.Items) == 3 && state.Items[1].MessageIndex == 3 && state.Items[2].MessageIndex == 4, "lost native ordinals")
	inner := strings.Replace(snapshot, `"parentToolCallId":"p","message":{`, `"message":{"parentToolCallId":"p",`, 1)
	equivalent, err := PreviewFork("a", []byte(inner))
	require.NoError(t, err)
	require.That(t, checkpoint.Matches(equivalent), "equivalent message ownership did not match")
	other, err := PreviewFork("a", []byte(strings.Replace(inner, `"value":1`, `"value":2`, 1)))
	require.NoError(t, err)
	require.That(t, !checkpoint.Matches(other), "changed child matched original checkpoint")
}

func TestNestedForkTurnEvidence(t *testing.T) {
	user := map[string]any{"role": "user", "parentToolCallId": "p"}
	stop := map[string]any{"role": "assistant", "parentToolCallId": "p", "content": "child", "stopReason": "stop"}
	reply := map[string]any{"role": "assistant", "content": "parent", "stopReason": "stop"}
	call := map[string]any{"role": "assistant", "content": []map[string]any{{"type": "toolCall", "id": "tool"}}, "stopReason": "toolUse"}
	result := map[string]any{"role": "toolResult", "toolCallId": "tool", "parentToolCallId": "p"}
	raw := forkStatusSnapshot(t, user, reply, stop)
	p, err := PreviewFork("a", raw)
	require.NoError(t, err)
	if p.NextUserID != "e" || p.ExcludedTurns != 1 || !p.ReplyCompleted || p.Reply != "parent" {
		t.Error("child changed parent boundary or reply")
	}
	if _, err := PreviewFork("b", raw); err == nil {
		t.Error("child selectable as parent user")
	}
	for _, branch := range []json.RawMessage{forkStatusSnapshot(t, stop), forkStatusSnapshot(t, call, result, reply)} {
		p, err := PreviewFork("a", branch)
		require.NoError(t, err)
		if p.ReplyCompleted {
			t.Errorf("child completed parent turn: %s", branch)
		}
	}
}

func forkSource(t *testing.T) (string, json.RawMessage) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "source.jsonl")
	lines := []string{
		`{"type":"session","version":3,"id":"original","cwd":"/tmp"}`,
		`{"type":"model_change","id":"m","parentId":null,"provider":"test","modelId":"test-model"}`,
		`{"type":"thinking_level_change","id":"th","parentId":"m","thinkingLevel":"high"}`,
		`{"type":"session_info","id":"n","parentId":"th","name":"Original"}`,
		`{"type":"message","id":"u1","parentId":"n","message":{"role":"user","content":"first"}}`,
		`{"type":"message","id":"a1","parentId":"u1","message":{"role":"assistant","content":[{"type":"text","text":"valid earlier error"}],"stopReason":"error"}}`,
		`{"type":"label","id":"label","parentId":"a1","targetId":"a1","label":"keep"}`,
		`{"type":"custom","id":"custom","parentId":"label","customType":"fixture","data":{"keep":true}}`,
		`{"type":"compaction","id":"compact","parentId":"custom","summary":"summary","firstKeptEntryId":"u1","tokensBefore":100}`,
		`{"type":"message","id":"selected","parentId":"compact","message":{"role":"user","content":[{"type":"text","text":"edit me"},{"type":"image","data":"ignored"}]}}`,
		`{"type":"message","id":"error","parentId":"selected","message":{"role":"assistant","content":[{"type":"text","text":"This operation was aborted"}],"stopReason":"error"}}`,
		`{"type":"message","id":"other","parentId":"u1","message":{"role":"user","content":"other branch"}}`,
	}
	require.NoError(t, os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0600))
	entries := make([]json.RawMessage, 0, len(lines)-1)
	for _, line := range lines[1:] {
		entries = append(entries, json.RawMessage(line))
	}
	// The RPC's selected leaf, deliberately not the physical last file entry.
	snapshot, _ := json.Marshal(map[string]any{"entries": entries, "leafId": "error"})
	return path, snapshot
}

func createTestFork(source, sourceID, cwd, name, selected string, snapshot json.RawMessage) (Fork, error) {
	p, err := PrepareFork(selected, snapshot)
	if err != nil {
		return Fork{}, err
	}
	return p.create(source, sourceID, cwd, name)
}

func createNumberedTestFork(root, source, sourceID, cwd, name, selected string, snapshot json.RawMessage) (Fork, error) {
	p, err := PrepareFork(selected, snapshot)
	if err != nil {
		return Fork{}, err
	}
	return p.PersistNumbered(root, source, sourceID, cwd, name)
}

// forkEntries reloads the persisted fork as get_entries-compatible JSON.
func forkEntries(t *testing.T, fork Fork) json.RawMessage {
	t.Helper()
	raw, err := readEntriesFile(fork.Path)
	require.NoError(t, err)
	return raw
}

func TestForkPreviewMatchesPersistedPrefix(t *testing.T) {
	path, snapshot := forkSource(t)
	for _, selected := range []string{"u1", "selected"} {
		preview, err := PreviewFork(selected, snapshot)
		require.NoError(t, err)
		require.Thatf(t, preview.Turn >= 1 && len(preview.Prefix) != 0 && preview.Reply != "", "incomplete preview: %+v", preview)
		require.Thatf(t, !(selected == "u1" && (preview.Turn != 1 || preview.ExcludedTurns != 1 || preview.NextUserID != "selected" || preview.LeafID != "compact")), "wrong boundary: %+v", preview)
		require.Thatf(t, !(selected == "selected" && (preview.Turn != 2 || preview.ExcludedTurns != 0 || preview.NextUserID != "" || preview.LeafID != "error" || preview.Text != "edit me [image1]")), "wrong last round: %+v", preview)
		fork, err := createTestFork(path, "original", "/tmp", "preview test", selected, snapshot)
		require.NoError(t, err)
		var data struct{ Entries []json.RawMessage }
		require.NoError(t, json.Unmarshal(forkEntries(t, fork), &data))
		require.That(t, len(data.Entries) == len(preview.Prefix)+1, "preview and persistence disagree")
		for i, raw := range preview.Prefix {
			require.That(t, string(raw) == string(data.Entries[i]), "preview and persistence differ at", i)
		}
	}
}

func TestForkPreviewToolsAndInvalidBranches(t *testing.T) {
	snapshot := json.RawMessage(`{"entries":[{"id":"u","type":"message","parentId":null,"timestamp":"2026-01-01T00:00:00Z","message":{"role":"user","content":"question"}},{"id":"call","type":"message","parentId":"u","message":{"role":"assistant","content":[{"type":"toolCall","id":"t","name":"read","arguments":{}}]}},{"id":"result","type":"message","parentId":"call","message":{"role":"toolResult","toolCallId":"t","content":"result"}},{"id":"reply","type":"message","parentId":"result","message":{"role":"assistant","content":"answer"}},{"id":"next","type":"message","parentId":"reply","message":{"role":"user","content":"later"}}],"leafId":"next"}`)
	p, err := PreviewFork("u", snapshot)
	require.Thatf(t, err == nil && len(p.Prefix) == 4 && p.LeafID == "reply" && p.Reply == "answer" && p.Timestamp == "2026-01-01T00:00:00Z", "tool round preview: %+v %v", p, err)
	for _, raw := range []string{
		`{"entries":[],"leafId":null}`,
		`{"entries":[{"id":"u","type":"message","parentId":"missing","message":{"role":"user"}}],"leafId":"u"}`,
		`{"entries":[{"id":"u","type":"message","parentId":"u","message":{"role":"user"}}],"leafId":"u"}`,
		`{"entries":[{"id":"u","type":"message","message":{"role":"user"}},{"id":"u","type":"message","message":{"role":"user"}}],"leafId":"u"}`,
	} {
		if _, err := PreviewFork("u", json.RawMessage(raw)); err == nil {
			t.Fatal("accepted invalid branch", raw)
		}
	}
}

func TestCreateForkPrefixAndIdentity(t *testing.T) {
	path, snapshot := forkSource(t)
	before, _ := os.ReadFile(path)
	fork, err := createTestFork(path, "original", "/tmp", "fork from Original", "selected", snapshot)
	require.NoError(t, err)
	require.Thatf(t, fork.ID != "original" && fork.Path != path && fork.Name == "fork from Original", "fork metadata: %+v", fork)
	after, _ := os.ReadFile(path)
	require.That(t, string(before) == string(after), "source changed")
	data, _ := os.ReadFile(fork.Path)
	require.That(t, strings.Contains(string(data), "This operation was aborted") && !(strings.Contains(string(data), "other branch")) && strings.Contains(string(data), "edit me"), "selected exchange missing or unrelated branch copied")
	for _, keep := range []string{"valid earlier error", "thinking_level_change", "test-model", "compaction", "firstKeptEntryId", `"customType":"fixture"`, `"type":"label"`} {
		require.Thatf(t, strings.Contains(string(data), keep), "lost prefix metadata %s", keep)
	}
	var header struct {
		Version                int
		ID, Cwd, ParentSession string
	}
	require.NoError(t, json.Unmarshal([]byte(strings.Split(string(data), "\n")[0]), &header))
	require.Thatf(t, header.ID == fork.ID && header.Version == 3 && header.ParentSession == path && header.Cwd == "/tmp", "header: %+v", header)
	if _, err := InspectMutationFile(fork.Path, fork.ID); err != nil {
		t.Fatal("invalid native file:", err)
	}
	raw, err := readEntriesFile(fork.Path)
	require.NoError(t, err)
	var state State
	require.NoError(t, state.LoadEntries(raw))
	require.That(t, len(state.Items) != 0 && strings.Contains(texts(&state), "aborted"), "bad projection")
	second, err := createTestFork(path, "original", "/tmp", "fork from Original", "selected", snapshot)
	require.That(t, err == nil && second.ID != fork.ID && second.Path != fork.Path, "fork not unique", err)
}

func TestCreateForkFirstMessageAndRejections(t *testing.T) {
	path, snapshot := forkSource(t)
	fork, err := createTestFork(path, "original", "/tmp", "fork from Original", "u1", snapshot)
	require.NoError(t, err)
	entries := string(forkEntries(t, fork))
	require.That(t, strings.Contains(entries, "first") && strings.Contains(entries, "valid earlier error") && !(strings.Contains(entries, "edit me")) && !(strings.Contains(entries, "This operation was aborted")), "first-message fork must include its reply but not the next exchange")
	for _, id := range []string{"missing", "other", "error"} {
		if _, err := createTestFork(path, "original", "/tmp", "fork from Original", id, snapshot); err == nil {
			t.Fatal("accepted invalid selection", id)
		}
	}
	if _, err := createTestFork(path, "replacement", "/tmp", "name", "u1", snapshot); err == nil {
		t.Fatal("accepted changed identity")
	}
	broken := json.RawMessage(`{"entries":[{"id":"u","type":"message","parentId":"u","message":{"role":"user","content":"x"}}],"leafId":"u"}`)
	if _, err := createTestFork(path, "original", "/tmp", "name", "u", broken); err == nil {
		t.Fatal("accepted cycle")
	}
	files, _ := filepath.Glob(filepath.Join(filepath.Dir(path), "*.jsonl"))
	require.Thatf(t, len(files) == 2, "rejected forks wrote files: %v", files)
}
