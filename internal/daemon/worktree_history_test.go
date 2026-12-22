package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestWorktreeHistory(t *testing.T) {
	s, _ := indexedTitleServer(t)
	ctx := t.Context()
	const tree = "/work'tree_%"
	for i, item := range []struct{ id, cwd string }{
		{"hit-old", "/project"}, {"hit-middle", tree}, {"other", "/project"}, {"hit-new", tree},
		{"hit-child", "/project/child"}, {"hit-unknown", ""}, {"hit-hidden", tree},
	} {
		key := driver.NativeKey{Kind: "fake", Namespace: "test", ID: item.id}
		row, _, err := s.index.Observe(ctx, "main", driver.Metadata{Key: key, CWD: item.cwd})
		require.NoError(t, err)
		require.NoError(t, s.index.Rename(ctx, row.ID, item.id))
		_, err = s.index.NoteActivity(ctx, key, int64(i+1))
		require.NoError(t, err)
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
	list(proto.SessionsListParams{}, 6, "hit-unknown", "hit-child", "hit-new", "other", "hit-middle", "hit-old")
	list(proto.SessionsListParams{Cwd: "/project"}, 2, "other", "hit-old")
	list(proto.SessionsListParams{Cwd: "/project", AdditionalCwds: []string{tree}, Hidden: true}, 1, "hit-hidden")
	list(proto.SessionsListParams{Cwd: "/missing", AdditionalCwds: []string{"/empty"}}, 0)
	list(proto.SessionsListParams{Cwd: "/project", AdditionalCwds: []string{tree}, Source: "main"}, 4, "hit-new", "other", "hit-middle", "hit-old")

	for _, query := range []string{"", "/project"} {
		v := proto.SessionsListParams{Cwd: "/project/.", Query: query, Limit: 1}
		v.Cursor = list(v, 2, "other")
		require.That(t, v.Cursor != "", "missing continuation", query)
		v.AdditionalCwds = []string{"/project"}
		require.That(t, list(v, 2, "hit-old") == "", "unexpected third page", query)
	}

	for _, query := range []string{"", "HIT-"} {
		v := proto.SessionsListParams{Cwd: "/project", AdditionalCwds: []string{tree, "/empty"}, Query: query, Limit: 2}
		want := []string{"hit-new", "other", "hit-middle", "hit-old"}
		if query != "" {
			want = []string{"hit-new", "hit-middle", "hit-old"}
		}
		v.Cursor = list(v, len(want), want[:2]...)
		require.That(t, v.Cursor != "", "missing continuation", query)
		// Even a directory with no matches is part of the cursor scope.
		for _, dirs := range [][]string{nil, {tree, "/different"}} {
			v.AdditionalCwds = dirs
			_, err := s.logicalList(ctx, v)
			var e *proto.Error
			require.That(t, errors.As(err, &e) && e.Reason == "list_changed", query, dirs, err)
		}
		v.AdditionalCwds = []string{"/empty", tree + "/.", tree, "/project"}
		require.That(t, list(v, len(want), want[2:]...) == "", "unexpected third page")
	}
}

func TestWorktreeHistoryParams(t *testing.T) {
	s, _ := indexedTitleServer(t)
	p := &peer{ctx: t.Context()}
	call := func(raw string) (any, error) {
		return s.sessions(p, proto.Frame{Method: proto.MethodSessionsList, Params: json.RawMessage(raw)})
	}
	for _, raw := range []string{
		`{"additionalCwds":["/tree"]}`,
		`{"cwd":"/project","additionalCwds":["/tree",""]}`,
		`{"cwd":"/project","additionalCwds":["relative"]}`,
		`{"cwd":"relative","additionalCwds":["/tree"]}`,
		`{"cwd":"/project","additionalCwds":["/bad\u0000dir"]}`,
		`{"cwd":"/project","additionalCwds":["/tree"],"logicalIds":["id"]}`,
		`{"cwd":"/project","additionalCwds":"/tree"}`,
	} {
		_, err := call(raw)
		var e *proto.Error
		require.That(t, errors.As(err, &e) && e.Code == proto.CodeBadRequest, raw, err)
	}
	key := driver.NativeKey{Kind: "fake", Namespace: "test", ID: "last"}
	_, _, err := s.index.Observe(p.ctx, "main", driver.Metadata{Key: key, CWD: "/tree255"})
	require.NoError(t, err)
	v := proto.SessionsListParams{Indexed: true, Cwd: "/project"}
	for i := range 256 {
		v.AdditionalCwds = append(v.AdditionalCwds, fmt.Sprintf("/tree%d", i))
	}
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	result, err := call(string(raw))
	require.NoError(t, err)
	require.That(t, result.(proto.SessionsListResult).Total == 1, result)
	v.AdditionalCwds = append(v.AdditionalCwds, "/tree255")
	_, err = s.logicalList(p.ctx, v)
	var e *proto.Error
	require.That(t, errors.As(err, &e) && e.Code == proto.CodeBadRequest, err)
}
