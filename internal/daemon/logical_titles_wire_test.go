//go:build linux

package daemon_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestLogicalListCodexPagePreview(t *testing.T) {
	cfg := newDiscoveryConfig(t)
	// Only thread/read has the preview. A body read or a full-page sweep is a regression.
	peer := strings.Replace(discoveryPagePeer, "result=dict(thread=t)", "assert not p.get('includeTurns')\n        t['preview']='\\x1b[31mSample\\x1b[0m\\n'+t['id']\n        result=dict(thread=t)", 1)
	discoveryFile(t, filepath.Join(cfg.Cwd, "peer"), peer)
	home := addDiscoveryHome(t, &cfg, "codex", discoveryPages{{{"one", cfg.Cwd}, {"two", cfg.Cwd}}, {}})
	f, _ := recoveryDaemon(t, cfg)
	w := recoveryPeer(t, f)
	var rows proto.SessionsListResult
	waitFor(t, 5*time.Second, "Codex discovery complete", func() bool {
		dirs := callResult[proto.DirsResult](w, proto.MethodSessionsDirs, nil)
		return len(dirs.Discovery) == 1 && dirs.Discovery[0].Complete
	})
	w.call(proto.MethodSessionsList, proto.SessionsListParams{Cwd: cfg.Cwd, Limit: 1}, &rows)
	require.That(t, len(rows.Sessions) == 1 && rows.Next != "", rows)
	for i := 0; i < 2; i++ {
		r := rows.Sessions[0]
		require.That(t, r.FirstMessage == "Sample "+r.NativeID && r.Session == "", r)
		w.call(proto.MethodSessionsList, proto.SessionsListParams{Cwd: cfg.Cwd, Limit: 1}, &rows)
	}
	calls, e := os.ReadFile(filepath.Join(home, "calls"))
	require.Thatf(t, e == nil && strings.Count(string(calls), "thread/read") == 1, "unnecessary metadata reads: %s %v", calls, e)
	id := rows.Sessions[0].LogicalID
	w.call(proto.MethodSessionsRename, proto.SessionsRenameParams{LogicalID: id, Name: "Logical title"}, nil)
	rows = proto.SessionsListResult{}
	w.call(proto.MethodSessionsList, proto.SessionsListParams{Cwd: cfg.Cwd}, &rows)
	for _, row := range rows.Sessions {
		if row.LogicalID == id && row.Name == "Logical title" && row.FirstMessage == "" {
			noDiscoveryWriter(t, home)
			return
		}
	}
	t.Fatal(rows)
}

func TestIndexedTitlesColdPiSearch(t *testing.T) {
	f := setup(t, 0)
	w := f.connect(t)
	enableLogical(w)
	dir := filepath.Join(f.agent, "sessions", "cold")
	require.NoError(t, os.MkdirAll(dir, 0700))
	body := fmt.Sprintf(`{"type":"session","version":3,"id":"cold","cwd":%q}`+"\n", f.root) +
		`{"type":"message","id":"msg","parentId":null,"message":{"role":"user","content":"cold Pi preview"}}` + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "cold.jsonl"), []byte(body), 0600))
	q := proto.SessionsListParams{Indexed: true, Cwd: f.root, Query: "PI PREVIEW", Refresh: true}
	var pending bool
	waitFor(t, 5*time.Second, "cold Pi title searchable", func() bool {
		rows := callResult[proto.SessionsListResult](w, proto.MethodSessionsList, q)
		q.Refresh = false
		pending = pending || rows.TitlesPending
		return !rows.TitlesPending && rows.Total == 1 && rows.Sessions[0].FirstMessage == "cold Pi preview" && rows.Sessions[0].Session == ""
	})
	require.That(t, pending, "cold search did not report missing title")
	_, err := os.Stat(filepath.Join(f.root, "wire.jsonl"))
	require.That(t, os.IsNotExist(err), "title lookup launched Pi", err)
}

func TestLogicalListColdPiTitles(t *testing.T) {
	f := setup(t, 0)
	legacy, logical := f.connect(t), f.connect(t)
	enableLogical(logical)
	dir := filepath.Join(f.agent, "sessions", "cold")
	require.NoError(t, os.MkdirAll(dir, 0700))
	for _, id := range []string{"named", "unnamed"} {
		body := fmt.Sprintf(`{"type":"session","version":3,"id":%q,"cwd":%q}`+"\n", id, f.root) + `{"type":"message","id":"msg","parentId":null,"message":{"role":"user","content":"initial prompt"}}` + "\n"
		if id == "named" {
			body += `{"type":"session_info","id":"title","parentId":"msg","name":"Cold title"}` + "\n"
		}
		require.NoError(t, os.WriteFile(filepath.Join(dir, id+".jsonl"), []byte(body), 0600))
	}
	q := proto.SessionsListParams{Cwd: f.root}
	want := callResult[proto.SessionsListResult](legacy, proto.MethodSessionsList, q)
	require.That(t, len(want.Sessions) == 2, want)
	list := func() proto.SessionsListResult {
		return callResult[proto.SessionsListResult](logical, proto.MethodSessionsList, q)
	}
	q.Refresh = true
	got := list()
	q.Refresh = false
	waitFor(t, 5*time.Second, "both Pi sessions", func() bool {
		if len(got.Sessions) != 2 {
			got = list()
		}
		return len(got.Sessions) == 2
	})
	var named string
	for range 2 {
		require.That(t, len(got.Sessions) == 2, got)
		for _, old := range want.Sessions {
			i := slices.IndexFunc(got.Sessions, func(row proto.SessionSummary) bool { return old.NativeID == row.NativeID })
			require.That(t, i >= 0, old, got)
			row := got.Sessions[i]
			require.That(t, row.Name == old.Name && row.FirstMessage == old.FirstMessage && row.FirstMessage == "initial prompt" && row.Session == "", row, old)
			if row.NativeID == "named" {
				require.That(t, row.Name == "Cold title", row)
				named = row.LogicalID
			}
		}
		got = list()
	}
	logical.call(proto.MethodSessionsRename, proto.SessionsRenameParams{LogicalID: named, Name: "New title"}, nil)
	got = list()
	for _, row := range got.Sessions {
		if row.LogicalID == named && row.Name == "New title" {
			return
		}
	}
	t.Fatal(got)
}
