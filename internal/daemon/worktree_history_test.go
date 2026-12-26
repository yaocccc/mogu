package daemon

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestWorktreeForkAfterDiscovery(t *testing.T) {
	t.Parallel()
	s, _ := indexedTitleServer(t)
	ctx := t.Context()
	cwd, project := t.TempDir(), t.TempDir()
	key := driver.NativeKey{Kind: "fake", Namespace: "test", ID: "parent"}
	intent := catalog.Intent{OperationID: "create", Instance: "main", Kind: key.Kind, Namespace: key.Namespace, CWD: cwd, ProjectCWD: project}
	_, err := s.index.BeginCreate(ctx, intent)
	require.NoError(t, err)
	parent, err := s.index.CommitCreate(ctx, intent.OperationID, intent.Instance, driver.Metadata{Key: key, CWD: cwd})
	require.NoError(t, err)
	src, err := s.index.NativeRef(ctx, parent.ID)
	require.NoError(t, err)

	// Discovery can publish both the child and its native ancestry before
	// the verified fork returns. Neither alone establishes project ownership.
	meta := driver.Metadata{Key: driver.NativeKey{Kind: key.Kind, Namespace: key.Namespace, ID: "child"}, CWD: cwd}
	_, _, err = s.index.Observe(ctx, src.Instance, meta)
	require.NoError(t, err)
	_, err = s.index.NoteParent(ctx, meta.Key, key)
	require.NoError(t, err)
	child, err := s.index.Resolve(ctx, meta.Key)
	require.NoError(t, err)
	require.That(t, child.ParentID == parent.ID && child.ProjectCWD == "", child)

	s.cfg.ColdGrace = DefaultColdGrace
	s.opening = make(map[string]chan struct{})
	s.handles, s.byLogical = make(map[string]*handle), make(map[string]*handle)
	h := newHandle(s, "", cwd)
	h.logicalID, h.parentID = child.ID, child.ParentID
	require.NoError(t, s.startHandle(h))
	fork, ok := s.recordFork(ctx, parent.ID, src, cwd, driver.ForkResult{Metadata: meta, Turn: 1})
	require.That(t, ok && fork.LogicalID == child.ID, fork)
	row, err := s.index.Get(ctx, child.ID)
	require.NoError(t, err)
	require.That(t, row.ProjectCWD == project, row)
	info, ok := askActor(ctx, h, func() proto.SessionInfo { return h.snapshot.Meta.SessionInfo })
	require.That(t, ok && info.ProjectCwd == project && info.ParentLogicalID == parent.ID, info)
}

func TestWorktreeHistory(t *testing.T) {
	t.Parallel()
	s, _ := indexedTitleServer(t)
	ctx := t.Context()
	const tree = "/work'tree_%"
	const project = "/project"
	activity := time.Now().Add(time.Hour).UnixMilli() // ahead of creation timestamps
	for i, item := range []struct{ id, cwd, owner string }{
		{"hit-old", project, ""}, {"hit-middle", tree, project}, {"other", project, project}, {"hit-new", tree, project},
		{"hit-child", "/project/child", ""}, {"hit-unknown", "", ""}, {"hit-hidden", tree, project}, {"native", tree, ""},
	} {
		key := driver.NativeKey{Kind: "fake", Namespace: "test", ID: item.id}
		meta := driver.Metadata{Key: key, CWD: item.cwd}
		if item.owner != "" {
			intent := catalog.Intent{OperationID: item.id, Instance: "main", Kind: key.Kind, Namespace: key.Namespace, CWD: item.cwd, ProjectCWD: item.owner}
			_, err := s.index.BeginClientCreate(ctx, intent, []byte(item.id))
			require.NoError(t, err)
			_, err = s.index.CommitCreate(ctx, item.id, "main", meta)
			require.NoError(t, err)
		}
		// Native rediscovery must neither assign a project nor erase one.
		row, _, err := s.index.Observe(ctx, "main", meta)
		require.NoError(t, err)
		require.That(t, row.ProjectCWD == item.owner, item.id, row)
		require.NoError(t, s.index.Rename(ctx, row.ID, item.id))
		changed, err := s.index.NoteActivity(ctx, key, activity+int64(i))
		require.That(t, err == nil && changed, err)
		if item.id == "hit-hidden" {
			require.NoError(t, s.index.Hide(ctx, row.ID, true))
		}
	}
	list := func(v proto.SessionsListParams, total int, ids ...string) string {
		t.Helper()
		r, err := s.logicalList(ctx, v)
		require.NoError(t, err)
		require.That(t, r.Total == total && len(r.Sessions) == len(ids), r)
		for i, id := range ids {
			require.That(t, r.Sessions[i].NativeID == id, r)
		}
		return r.Next
	}
	list(proto.SessionsListParams{}, 7, "native", "hit-unknown", "hit-child", "hit-new", "other", "hit-middle", "hit-old")
	list(proto.SessionsListParams{Cwd: project}, 2, "other", "hit-old")
	list(proto.SessionsListParams{Cwd: tree}, 3, "native", "hit-new", "hit-middle")
	list(proto.SessionsListParams{ProjectCwd: tree}, 3, "native", "hit-new", "hit-middle")
	list(proto.SessionsListParams{ProjectCwd: project, Hidden: true}, 1, "hit-hidden")
	list(proto.SessionsListParams{ProjectCwd: "/missing"}, 0)
	list(proto.SessionsListParams{ProjectCwd: project, Source: "main"}, 4, "hit-new", "other", "hit-middle", "hit-old")

	for _, query := range []string{"", "/project"} {
		v := proto.SessionsListParams{Cwd: project + "/.", Query: query, Limit: 1}
		v.Cursor = list(v, 2, "other")
		require.That(t, v.Cursor != "", "missing continuation", query)
		v.Cwd = project
		require.That(t, list(v, 2, "hit-old") == "", "unexpected third page", query)
		// Identical results must not make exact and project cursors interchangeable.
		v.Cwd, v.ProjectCwd = "", project
		_, err := s.logicalList(ctx, v)
		var e *proto.Error
		require.That(t, errors.As(err, &e) && e.Reason == "list_changed", query, err)
	}

	for _, query := range []string{"", "HIT-"} {
		v := proto.SessionsListParams{ProjectCwd: project, Query: query, Limit: 2}
		want := []string{"hit-new", "other", "hit-middle", "hit-old"}
		if query != "" {
			want = []string{"hit-new", "hit-middle", "hit-old"}
		}
		v.Cursor = list(v, len(want), want[:2]...)
		require.That(t, v.Cursor != "", "missing continuation", query)
		for _, other := range []proto.SessionsListParams{{}, {ProjectCwd: tree}, {Cwd: project}} {
			other.Cursor, other.Limit, other.Query = v.Cursor, v.Limit, query
			_, err := s.logicalList(ctx, other)
			var e *proto.Error
			require.That(t, errors.As(err, &e) && e.Reason == "list_changed", query, other, err)
		}
		v.ProjectCwd += "/."
		require.That(t, list(v, len(want), want[2:]...) == "", "unexpected third page")
	}
}

func TestWorktreeHistoryParams(t *testing.T) {
	t.Parallel()
	s, _ := indexedTitleServer(t)
	p := &peer{ctx: t.Context()}
	for _, raw := range []string{
		`{"projectCwd":"relative"}`,
		`{"projectCwd":"/bad\u0000dir"}`,
		`{"projectCwd":"/project","cwd":"/project"}`,
		`{"projectCwd":"/project","logicalIds":["id"]}`,
		`{"projectCwd":"/project","logicalIds":[]}`,
		`{"projectCwd":["/tree"]}`,
		`{"projectCwd":"/project","cursor":"bad"}`,
	} {
		_, err := s.sessions(p, proto.Frame{Method: proto.MethodSessionsList, Params: json.RawMessage(raw)})
		var e *proto.Error
		require.That(t, errors.As(err, &e) && e.Code == proto.CodeBadRequest, raw, err)
	}
}
