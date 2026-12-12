package session

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestForkPlanOwnsPrefixAndRevalidatesSource(t *testing.T) {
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
	if _, err = plan.PersistNumbered(root, path, "changed", "/tmp", "name"); err == nil {
		t.Fatal("stale identity accepted")
	}
	if _, err = (&ForkPlan{}).PersistNumbered(root, path, "original", "/tmp", "name"); err == nil {
		t.Fatal("unvalidated plan accepted")
	}
	branch, err := plan.createNumbered(root, path, "original", "/tmp", "name", true)
	require.NoError(t, err)
	if branch.Origin.Fork.Turn != 2 || branch.Origin.Fork.CutoffEntryID != "error" {
		t.Fatalf("review mutated plan: %+v", branch.Origin.Fork)
	}
	raw, err := ReadFile(branch.Path)
	require.NoError(t, err)
	var onDisk, inMemory any
	if err = json.Unmarshal(raw, &onDisk); err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(branch.Entries, &inMemory); err != nil {
		t.Fatal(err)
	}
	require.That(t, reflect.DeepEqual(onDisk, inMemory), "JSONL reload disagrees with fork snapshot")
}
