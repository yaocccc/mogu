package session

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestForkProvenanceRoundTripAndNested(t *testing.T) {
	path, snapshot := forkSource(t)
	preview, err := PreviewFork("selected", snapshot)
	require.NoError(t, err)
	fork, err := createTestFork(path, "original", "/tmp", "branch", "selected", snapshot)
	require.NoError(t, err)
	h, err := ReadHeader(fork.Path, fork.ID)
	require.Thatf(t, err == nil && reflect.DeepEqual(h, fork.Origin), "header roundtrip: %+v %v", h, err)
	want := &ForkProvenance{Version: 1, SourceID: "original", UserEntryID: "selected", CutoffEntryID: preview.LeafID, Turn: preview.Turn}
	require.Thatf(t, h.ParentSession == path && reflect.DeepEqual(h.Fork, want), "provenance: %+v", h)
	entries := forkEntries(t, fork)
	require.That(t, !strings.Contains(string(entries), "moguFork"), "UI metadata leaked into model entries")
	nested, err := createTestFork(fork.Path, fork.ID, "/tmp", "nested", "selected", entries)
	require.NoError(t, err)
	nh, err := ReadHeader(nested.Path, nested.ID)
	require.Thatf(t, err == nil && nh.ParentSession == fork.Path && nh.Fork.SourceID == fork.ID, "not direct parent: %+v %v", nh, err)
	// Native append-only name changes retain UI metadata in the header.
	f, err := os.OpenFile(fork.Path, os.O_WRONLY|os.O_APPEND, 0)
	require.NoError(t, err)
	_, err = f.WriteString(`{"type":"session_info","id":"external","name":"renamed"}` + "\n")
	require.NoError(t, f.Close())
	require.NoError(t, err)
	renamed, err := ReadHeader(fork.Path, fork.ID)
	require.Thatf(t, err == nil && reflect.DeepEqual(renamed, h), "rename lost origin: %+v %v", renamed, err)
}

func TestOriginLegacyListAndSafety(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "sessions", "cwd")
	require.NoError(t, os.MkdirAll(dir, 0700))
	parent := filepath.Join(dir, "parent.jsonl")
	write := func(path string, h Header) {
		t.Helper()
		raw, _ := json.Marshal(h)
		require.NoError(t, os.WriteFile(path, append(raw, '\n'), 0600))
	}
	write(parent, Header{Type: "session", ID: "parent", Cwd: "/tmp"})
	child := filepath.Join(dir, "legacy.jsonl")
	write(child, Header{Type: "session", ID: "child", Cwd: "/tmp", ParentSession: parent})
	h, err := ReadHeader(child, "child")
	require.Thatf(t, err == nil && h.ParentSession == parent && h.Fork == nil, "legacy: %+v %v", h, err)
	list, err := List(root, "")
	require.Thatf(t, err == nil && len(list) == 2, "list: %v %v", list, err)
	found := false
	for _, s := range list {
		if s.ID == "child" {
			found = s.ParentSession == parent && s.Fork == nil
		}
	}
	require.That(t, found, "List lost legacy parent")
	if _, err = ReadHeader(child, "replacement"); err == nil {
		t.Fatal("ID mismatch accepted")
	}
	link := filepath.Join(dir, "link.jsonl")
	require.NoError(t, os.Symlink(child, link))
	if _, err = ReadHeader(link, "child"); err == nil {
		t.Fatal("symlink accepted")
	}
	if _, err = ReadHeader(filepath.Join(dir, "missing.jsonl"), ""); err == nil {
		t.Fatal("missing accepted")
	}
	write(child, Header{Type: "session", ID: "child", ParentSession: parent, Fork: &ForkProvenance{Version: 99, SourceID: "parent", UserEntryID: "u", CutoffEntryID: "a", Turn: 1}})
	h, err = ReadHeader(child, "child")
	require.That(t, err == nil && h.Fork == nil && h.ParentSession == parent, "unknown provenance should degrade to native parent", h, err)
}
