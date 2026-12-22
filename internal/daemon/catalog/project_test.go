package catalog

import (
	"slices"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestProjectBinding(t *testing.T) {
	ctx := t.Context()
	s := testStore(t, "")

	// A creation intent binds its project; replay keeps the same row.
	i := Intent{OperationID: "op", Instance: "one", Kind: "test", Namespace: "pending", CWD: "/wt/feat", Project: "/proj/"}
	d, err := s.BeginCreate(ctx, i)
	require.That(t, err == nil && d.Dispatch && d.Project == "/proj" && d.CWD == "/wt/feat", d, err)
	replay, err := s.BeginCreate(ctx, i)
	require.That(t, err == nil && replay.ID == d.ID && !replay.Dispatch, replay, err)
	other := i
	other.Project = "/other"
	_, err = s.BeginCreate(ctx, other)
	require.That(t, err != nil, "a different project reused the creation")

	// A project lists sessions bound to it and sessions running in it.
	bound, inside, loose := native("n", "a", "/wt/feat"), native("n", "b", "/proj"), native("n", "c", "/wt/feat")
	a, b, c := observe(t, s, "one", bound), observe(t, s, "one", inside), observe(t, s, "one", loose)
	_, err = s.db.ExecContext(ctx, `UPDATE logical_sessions SET project_cwd='/proj' WHERE logical_id=?`, a.ID)
	require.NoError(t, err)
	ids := func(cwd string) []string {
		var out []string
		for _, l := range listing(t, s, cwd, false) {
			out = append(out, l.ID)
		}
		slices.Sort(out)
		return out
	}
	want := []string{a.ID, b.ID}
	slices.Sort(want)
	require.That(t, slices.Equal(ids("/proj"), want), ids("/proj"), want)
	require.That(t, len(ids("/wt/feat")) == 2 && slices.Contains(ids("/wt/feat"), c.ID))
	dirs, err := s.Dirs(ctx)
	require.That(t, err == nil && slices.Equal(dirs, []string{"/proj", "/wt/feat"}), dirs, err)

	// A fork stays in its parent's project.
	child := native("n", "child", "/wt/feat")
	observe(t, s, "one", child)
	changed, err := s.NoteParent(ctx, child.Key, bound.Key)
	require.That(t, changed && err == nil, changed, err)
	got, err := s.Resolve(ctx, child.Key)
	require.That(t, err == nil && got.Project == "/proj" && got.ParentID == a.ID, got, err)
}
