package catalog

import (
	"errors"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestMissingPiDeletion(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := testStore(t, "")
	k := driver.NativeKey{Kind: "pi", Namespace: "/sessions", ID: "a", Discriminator: "1.2:project/a.jsonl"}
	row := observe(t, s, "pi", driver.Metadata{Key: k, CWD: "/project"})
	m := NativeRef{Instance: "pi", Key: k, Availability: "available"}
	scan, err := s.beginRootScan(ctx, driver.Instance{ID: m.Instance, Kind: k.Kind}, k.Namespace, "root")
	require.NoError(t, err)
	require.NoError(t, s.FinishScan(ctx, scan, true))
	id, err := s.MissingFileOwner(ctx, "pi", k.Kind, k.Namespace, "project/a.jsonl")
	require.That(t, err == nil && id == row.ID, id, err)
	require.That(t, s.RecordMissingDeletion(ctx, row, m, "other_root", true) != nil, "accepted another root")
	_, err = s.MissingFileOwner(ctx, "other", k.Kind, k.Namespace, "project/a.jsonl")
	require.That(t, err != nil, "resolved a different instance")

	op := Operation{ID: "op", LogicalID: id, Route: "pi", Intent: "next"}
	stageTestTurn(t, s, op, "request", "receipt")
	require.That(t, s.RecordMissingDeletion(ctx, row, m, "root", true) != nil, "deleted a pending turn")
	advanceTestOperation(t, s, op.ID, "accepted", "completed", "")
	_, err = s.NoteMissing(ctx, scan, k, driver.ErrNotFound)
	require.NoError(t, err)
	require.That(t, s.CheckNativeMutation(ctx, id, k) != nil, "missing member allowed ordinary mutation")
	require.NoError(t, s.RecordMissingDeletion(ctx, row, m, "root", true))
	require.That(t, len(listing(t, s, "", false))+len(listing(t, s, "", true)) == 0 && s.Hide(ctx, id, false) != nil, "restorable tombstone")
	got, err := s.Resolve(ctx, k)
	require.That(t, err == nil && got.ID == id && got.Hidden, got, err)
	saved, err := s.Operation(ctx, op.ID)
	require.That(t, err == nil && saved.Receipt == "receipt", saved, err)
}

func TestMissingPiDeleteRechecksOwner(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := testStore(t, "")
	k := driver.NativeKey{Kind: "pi", Namespace: "/sessions", ID: "a", Discriminator: "1.2:a.jsonl"}
	row := observe(t, s, "pi", driver.Metadata{Key: k})
	m := NativeRef{Instance: "pi", Key: k, Availability: "available"}
	pi := driver.Instance{ID: "pi", Kind: k.Kind}
	_, err := s.beginRootScan(ctx, pi, k.Namespace, "root")
	require.NoError(t, err)
	require.NoError(t, s.Hide(ctx, row.ID, true))
	require.That(t, s.RecordMissingDeletion(ctx, row, m, "root", true) != nil, "deleted an archived file alias")
	require.NoError(t, s.Hide(ctx, row.ID, false))
	row.Hidden = true
	require.That(t, s.RecordMissingDeletion(ctx, row, m, "root", false) != nil, "deleted a restored session")
	row.Hidden = false
	k.Discriminator = "1.3:a.jsonl"
	other := observe(t, s, "pi", driver.Metadata{Key: k})
	require.That(t, s.RecordMissingDeletion(ctx, row, m, "root", true) != nil, "accepted ambiguous path")
	require.NoError(t, s.RecordMissingDeletion(ctx, row, m, "root", false))
	left := listing(t, s, "", false)
	require.That(t, len(left) == 1 && left[0].ID == other.ID, "logical delete affected another owner")
	m.Key = k
	_, err = s.beginRootScan(ctx, pi, k.Namespace, "replaced")
	require.That(t, errors.Is(err, driver.ErrHistory) && s.RecordMissingDeletion(ctx, other, m, "root", false) != nil, "ignored storage_changed")
}
