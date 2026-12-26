package session

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestForkPlanOwnsPrefixAndRevalidatesSource(t *testing.T) {
	t.Parallel()
	path, snapshot := forkSource(t)
	var pretty bytes.Buffer
	require.NoError(t, json.Indent(&pretty, snapshot, "", "  "))
	plan, err := PrepareFork("selected", pretty.Bytes())
	require.NoError(t, err)
	clear(pretty.Bytes()) // RPC buffer may be reused before the write.
	review := plan.Review()
	require.That(t, review.Prefix == nil, "review exposed writable records")
	review.Prefix = []json.RawMessage{json.RawMessage(`{"id":"injected"}`)}
	review.Turn = 99
	review.LeafID = "injected"
	root := filepath.Dir(path)
	if _, err = plan.PersistNumbered(t.Context(), root, path, "changed", "/tmp", "name"); err == nil {
		t.Fatal("stale identity accepted")
	}
	if _, err = (&ForkPlan{}).PersistNumbered(t.Context(), root, path, "original", "/tmp", "name"); err == nil {
		t.Fatal("unvalidated plan accepted")
	}
	branch, err := plan.PersistNumbered(t.Context(), root, path, "original", "/tmp", "name")
	require.NoError(t, err)
	require.Thatf(t, branch.Origin.Fork.Turn == 2 && branch.Origin.Fork.CutoffEntryID == "error", "review mutated plan: %+v", branch.Origin.Fork)
	var onDisk struct{ Entries []json.RawMessage }
	require.NoError(t, json.Unmarshal(forkEntries(t, branch), &onDisk))
	want, err := PreviewFork("selected", snapshot)
	require.Thatf(t, err == nil && len(onDisk.Entries) == len(want.Prefix)+1, "JSONL reload disagrees with fork snapshot: %v", err)
	for i, raw := range want.Prefix {
		require.That(t, string(raw) == string(onDisk.Entries[i]), "JSONL reload differs at", i)
	}
}
