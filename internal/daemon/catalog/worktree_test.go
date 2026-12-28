package catalog

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestWorktreeDraftReferences(t *testing.T) {
	for _, discard := range []bool{false, true} {
		s := testStore(t, "")
		ctx := t.Context()
		i, _ := draftEvidence()
		i.CWD = t.TempDir()
		_, err := s.BeginCreate(ctx, i)
		require.NoError(t, err)
		require.That(t, !s.WorktreeExclusive(ctx, i.CWD, ""), "missed pending create")
		if discard {
			require.NoError(t, s.DiscardEmptyCreate(ctx, i.OperationID))
		} else {
			require.NoError(t, s.EndUnsentCreate(ctx, i.OperationID))
		}
		require.That(t, s.WorktreeExclusive(ctx, i.CWD, ""), "a receipt is not a live draft")
	}
}

func TestWorktreeExclusiveToChild(t *testing.T) {
	ctx := t.Context()
	s := testStore(t, "")
	root := t.TempDir()
	parent := observe(t, s, "a", native("one", "parent", t.TempDir()))
	i := Intent{OperationID: "create", Instance: "b", Kind: "test", Namespace: "two", CWD: root, DelegatedBy: parent.ID}
	draft, err := s.BeginCreate(ctx, i)
	require.NoError(t, err)
	require.That(t, !s.WorktreeExclusive(ctx, root, draft.ID), "excluded a draft")
	child, err := s.CommitCreate(ctx, i.OperationID, i.Instance, native("two", "child", root))
	require.NoError(t, err)
	require.That(t, !s.WorktreeExclusive(ctx, root, ""), "parent removal ignored a child")
	require.That(t, !s.WorktreeExclusive(ctx, root, parent.ID), "excluded the wrong child")
	require.That(t, s.WorktreeExclusive(ctx, root, child.ID), "sole child not selectable")
	i.OperationID = "sibling"
	_, err = s.BeginCreate(ctx, i)
	require.NoError(t, err)
	require.That(t, !s.WorktreeExclusive(ctx, root, child.ID), "excluded a sibling draft")
}

func TestWorktreeForkPublication(t *testing.T) {
	ctx := t.Context()
	s := testStore(t, "")
	root := t.TempDir()
	parent := observe(t, s, "a", native("one", "parent", root))
	_, err := s.BeginCreate(ctx, Intent{OperationID: "create", Instance: "b", Kind: "test", Namespace: "two", CWD: root, DelegatedBy: parent.ID})
	require.NoError(t, err)
	m := native("two", "child", root)
	child, err := s.CommitCreate(ctx, "create", "b", m)
	require.NoError(t, err)
	release, err := s.PinForkWorktree(ctx, child.ID, root)
	require.NoError(t, err)
	// The fork is durable but not yet indexed. Removing both sessions
	// must not authorize removing the checkout out from under it.
	require.NoError(t, s.RecordDeletion(ctx, child.ID, m.Key))
	require.NoError(t, s.RecordDeletion(ctx, parent.ID, native("one", "parent", root).Key))
	require.That(t, !s.WorktreeExclusive(ctx, root, ""), "missed pending fork")
	fork := observe(t, s, "b", native("two", "fork", root))
	release()
	require.That(t, !s.WorktreeExclusive(ctx, root, ""), "missed published fork")
	require.NoError(t, s.RecordDeletion(ctx, fork.ID, native("two", "fork", root).Key))
	require.That(t, s.WorktreeExclusive(ctx, root, ""), "fork pin leaked")
	_, err = s.PinForkWorktree(ctx, child.ID, root)
	require.That(t, err != nil, "pinned a deleted source")
}

func TestWorktreeReservation(t *testing.T) {
	s := testStore(t, "")
	ctx := t.Context()
	base := t.TempDir()
	root, alias := filepath.Join(base, "checkout"), filepath.Join(base, "alias")
	require.NoError(t, os.Mkdir(root, 0o700))
	require.NoError(t, os.Symlink(root, alias))
	other := root + "-other"
	prior := observe(t, s, "test", native("test", "prior", root))
	release := s.ReserveWorktree(ctx, root)
	require.That(t, release != nil)
	require.That(t, !s.WorktreeExclusive(ctx, root, ""), "missed previous writer")
	require.NoError(t, s.RecordDeletion(ctx, prior.ID, native("test", "prior", root).Key))
	require.That(t, s.WorktreeExclusive(ctx, root, ""), "tombstone kept checkout reserved")
	i := Intent{OperationID: "new", Instance: "test", Kind: "test", Namespace: "test", CWD: other, ProjectCWD: alias}
	_, err := s.BeginCreate(ctx, i)
	require.That(t, errors.Is(err, ErrConflict), err)
	i.CWD, i.ProjectCWD = filepath.Join(alias, "nested"), other
	_, err = s.BeginCreate(ctx, i)
	require.That(t, errors.Is(err, ErrConflict), err)
	// Raw traversal can resolve outside while the normalized catalog CWD
	// still names the checkout through an alias.
	require.NoError(t, os.Symlink(t.TempDir(), filepath.Join(root, "out")))
	_, _, err = s.Observe(ctx, "test", native("test", "clean", alias+"/out/.."))
	require.That(t, errors.Is(err, ErrConflict), err)
	// An unclean raw prefix may also be the only remaining reference.
	require.NoError(t, os.Mkdir(filepath.Join(root, "sub"), 0o700))
	nested := filepath.Join(base, "nested")
	require.NoError(t, os.Symlink(filepath.Join(root, "sub"), nested))
	_, _, err = s.Observe(ctx, "test", native("test", "raw", nested+"/../missing"))
	require.That(t, errors.Is(err, ErrConflict), err)
	m := native("test", "new", filepath.Join(alias, "nested"))
	_, _, err = s.Observe(ctx, "test", m)
	require.That(t, errors.Is(err, ErrConflict), err)
	observe(t, s, "test", native("test", "other", other))
	require.That(t, s.WorktreeExclusive(ctx, root, ""), "conflict published a session")
	release()
	observe(t, s, "test", m)
	require.That(t, !s.WorktreeExclusive(ctx, root, ""), "missed nested alias after release")
}
