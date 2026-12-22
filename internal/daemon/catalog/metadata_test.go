package catalog

import (
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestMultiBackendPiMutationConfirmation(t *testing.T) {
	s := testStore(t, "")
	ctx := t.Context()
	a := native("root", "native", "/work")
	a.Key.Kind = "pi"
	row := observe(t, s, "pi", a)
	wrong := a.Key
	wrong.Discriminator = "another inode"
	require.That(t, s.RecordScopedNativeName(ctx, row.ID, wrong, "wrong") != nil && s.RecordNativeDeletion(ctx, row.ID, wrong) != nil, "other file confirmed a mutation")
	require.NoError(t, s.RecordScopedNativeName(ctx, row.ID, a.Key, "pure Pi"))
	other := observe(t, s, "other", native("root2", "other", "/work"))
	require.That(t, s.RecordScopedNativeName(ctx, other.ID, a.Key, "late") != nil && s.RecordNativeDeletion(ctx, other.ID, a.Key) != nil, "stale Pi confirmation changed a different session")
	got, err := s.Get(ctx, row.ID)
	require.That(t, err == nil && got.Name == "pure Pi" && !got.Hidden, got, err)
}

func TestNativeMutationRequiresKnownCWD(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "state")
	s := testStore(t, dir)
	empty := native("root", "native", "")
	empty.Key.Kind = "pi"
	row := observe(t, s, "pi", empty)
	require.That(t, row.RawCWD == "" && row.CWD == "", row)
	require.NoError(t, s.CheckNativeMutation(ctx, row.ID, empty.Key))

	// Earlier indexes stored both empty and discarded CWDs as empty text.
	// Neither reopening nor observing the current header proves the original.
	_, err := s.db.ExecContext(ctx, `UPDATE logical_sessions SET raw_cwd='' WHERE logical_id=?`, row.ID)
	require.NoError(t, err)
	require.NoError(t, s.Close())
	s = testStore(t, dir)
	require.That(t, observe(t, s, "pi", empty).ID == row.ID)
	require.That(t, s.CheckNativeMutation(ctx, row.ID, empty.Key) != nil, "accepted ambiguous legacy CWD")
}

func TestMultiBackendStoreVerifiedNotes(t *testing.T) {
	s := testStore(t, "")
	ctx := t.Context()
	a, b, c := native("n", "a", "/one"), native("n", "b", "/two"), native("n", "c", "/two")
	la, lb := observe(t, s, "inst", a), observe(t, s, "inst", b)
	_, e := s.NoteParent(ctx, b.Key, c.Key)
	require.That(t, e != nil, "absent parent accepted")
	ch, e := s.NoteParent(ctx, b.Key, a.Key)
	require.That(t, ch && e == nil, ch, e)
	ch, e = s.NoteParent(ctx, b.Key, a.Key)
	require.That(t, !ch && e == nil, ch, e)
	observe(t, s, "inst", c)
	_, e = s.NoteParent(ctx, b.Key, c.Key)
	require.That(t, e != nil, "overwrote parent")
	_, e = s.NoteParent(ctx, a.Key, b.Key)
	require.That(t, e != nil, "cycle accepted")
	ch, e = s.NoteActivity(ctx, b.Key, 900)
	require.That(t, ch && e == nil, ch, e)
	ch, e = s.NoteActivity(ctx, b.Key, 800)
	require.That(t, !ch && e == nil, ch, e)
	ls := listing(t, s, "", false)
	require.That(t, ls[0].ID == lb.ID && ls[0].ParentID == la.ID, ls)
}
