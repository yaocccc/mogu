//go:build linux

package daemon_test

import (
	"bytes"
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
	waitFor(t, 5*time.Second, "Codex discovery complete", func() bool {
		dirs := callResult[proto.DirsResult](w, proto.MethodSessionsDirs, nil)
		return len(dirs.Discovery) == 1 && dirs.Discovery[0].Complete
	})
	rows := callResult[proto.SessionsListResult](w, proto.MethodSessionsList, proto.SessionsListParams{Cwd: cfg.Cwd, Limit: 1})
	require.That(t, len(rows.Sessions) == 1 && rows.Next != "", rows)
	for range 2 {
		r := rows.Sessions[0]
		require.That(t, r.FirstMessage == "Sample "+r.NativeID && r.Session == "", r)
		w.call(proto.MethodSessionsList, proto.SessionsListParams{Cwd: cfg.Cwd, Limit: 1}, &rows)
	}
	calls, e := os.ReadFile(filepath.Join(home, "calls"))
	require.Thatf(t, e == nil && strings.Count(string(calls), "thread/read") == 1, "unnecessary metadata reads: %s %v", calls, e)
	id := rows.Sessions[0].LogicalID
	w.call(proto.MethodSessionsRename, proto.SessionsRenameParams{LogicalID: id, Name: "Logical title"}, nil)
	rows = callResult[proto.SessionsListResult](w, proto.MethodSessionsList, proto.SessionsListParams{Cwd: cfg.Cwd})
	require.That(t, slices.ContainsFunc(rows.Sessions, func(row proto.SessionSummary) bool {
		return row.LogicalID == id && row.IndexName == "Logical title" && row.Title == "Logical title" && row.FirstMessage == "Sample "+row.NativeID
	}), rows)
	noDiscoveryWriter(t, home)
}

func writeColdPiTitle(t *testing.T, f fixture, id, prompt, name string) {
	t.Helper()
	dir := filepath.Join(f.agent, "sessions", "cold")
	require.NoError(t, os.MkdirAll(dir, 0700))
	body := fmt.Sprintf(`{"type":"session","version":3,"id":%q,"cwd":%q}`+"\n", id, f.root) +
		fmt.Sprintf(`{"type":"message","id":"msg","parentId":null,"message":{"role":"user","content":%q}}`+"\n", prompt)
	if name != "" {
		body += fmt.Sprintf(`{"type":"session_info","id":"title","parentId":"msg","name":%q}`+"\n", name)
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, id+".jsonl"), []byte(body), 0600))
}

func TestIndexedTitlesColdPiSearch(t *testing.T) {
	f := setup(t, 0)
	w := f.connect(t)
	writeColdPiTitle(t, f, "cold", "cold Pi preview", "")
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

func TestHistorySearchIndependentOfDisplayTitle(t *testing.T) {
	f := setup(t, 0)
	w := f.connect(t)
	first := strings.Repeat("字", 110) + " searchable"
	writeColdPiTitle(t, f, "preview", first, "")
	q := proto.SessionsListParams{Cwd: f.root, Query: "searchable", Refresh: true}
	search := func() proto.SessionsListResult {
		return callResult[proto.SessionsListResult](w, proto.MethodSessionsList, q)
	}
	var rows proto.SessionsListResult
	waitFor(t, 5*time.Second, "indexed message preview", func() bool {
		rows = search()
		q.Refresh = false
		return rows.Total == 1 && !rows.TitlesPending
	})
	row := rows.Sessions[0]
	want := strings.Repeat("字", 99) + "…"
	require.That(t, row.Title == want && row.FirstMessage == first, row)
	opened := callResult[proto.SessionOpened](w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: row.LogicalID})
	require.That(t, opened.Session.Title == want && opened.Session.IndexName == "" && opened.Session.NativeName == "", opened)
	rows = search()
	require.That(t, len(rows.Sessions) == 1 && rows.Sessions[0].Title == want && rows.Sessions[0].FirstMessage == first, rows)
	w.call(proto.MethodSessionsRename, proto.SessionsRenameParams{LogicalID: row.LogicalID, Name: "New session"}, nil)
	rows = search()
	require.That(t, len(rows.Sessions) == 1 && rows.Sessions[0].Title == "New session" && rows.Sessions[0].FirstMessage == first, rows)
}

func TestLogicalListColdPiTitles(t *testing.T) {
	f := setup(t, 0)
	peer, logical := f.connectLogicalPair(t)
	writeColdPiTitle(t, f, "named", "initial prompt", "Cold title")
	writeColdPiTitle(t, f, "unnamed", "initial prompt", "")
	q := proto.SessionsListParams{Cwd: f.root}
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
	want := callResult[proto.SessionsListResult](peer, proto.MethodSessionsList, q)
	require.That(t, len(want.Sessions) == 2, want)
	var named string
	for range 2 {
		require.That(t, len(got.Sessions) == 2, got)
		for _, other := range want.Sessions {
			i := slices.IndexFunc(got.Sessions, func(row proto.SessionSummary) bool { return other.NativeID == row.NativeID })
			require.That(t, i >= 0, other, got)
			row := got.Sessions[i]
			require.That(t, row.LogicalID != "" && row.LogicalID == other.LogicalID && row.NativeName == other.NativeName && row.FirstMessage == other.FirstMessage && row.FirstMessage == "initial prompt" && row.Session == "", row, other)
			if row.NativeID == "named" {
				require.That(t, row.NativeName == "Cold title" && row.Title == "Cold title", row)
				named = row.LogicalID
			}
		}
		got = list()
	}
	peer.call(proto.MethodSessionsRename, proto.SessionsRenameParams{LogicalID: named, Name: "New title"}, nil)
	got = list()
	for _, row := range got.Sessions {
		if row.LogicalID == named && row.IndexName == "New title" && row.NativeName == "Cold title" && row.Title == "New title" {
			opened := callResult[proto.SessionOpened](logical, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: named})
			info := opened.Session
			require.That(t, info.NativeName == row.NativeName && info.IndexName == row.IndexName && info.Title == row.Title, info, row)
			return
		}
	}
	t.Fatal(got)
}

func TestMultiBackendColdPiRenameWire(t *testing.T) {
	cfg := recoveryPiConfig(t)
	root, agent := cfg.Cwd, cfg.BackendConfigs[0].Root
	file := filepath.Join(agent, "sessions", "proj", "original.jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0700))
	raw := []byte(fmt.Sprintf("{\"type\":\"session\",\"version\":3,\"id\":\"native\",\"cwd\":%q}\n", root))
	raw = append(raw, []byte(`{"type":"message","id":"u1","parentId":null,"message":{"role":"user","content":"seed"}}`+"\n")...)
	require.NoError(t, os.WriteFile(file, raw, 0600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "wire.jsonl"), nil, 0600))
	f, stop := recoveryDaemon(t, cfg)
	w := recoveryPeer(t, f)
	list := func(id string) proto.SessionSummary {
		t.Helper()
		until := time.Now().Add(4 * time.Second)
		for time.Now().Before(until) {
			r := callResult[proto.SessionsListResult](w, proto.MethodSessionsList, proto.SessionsListParams{Cwd: root})
			for _, s := range r.Sessions {
				if s.File == file && (id == "" || s.LogicalID == id) {
					return s
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("missing indexed fixture")
		return proto.SessionSummary{}
	}
	id := list("").LogicalID
	const name = "Renamed fork"
	w.call(proto.MethodSessionsRename, proto.SessionsRenameParams{LogicalID: id, Name: " Renamed\nfork "}, nil)
	for i := range 2 {
		if i != 0 {
			stop()
			f, stop = recoveryDaemon(t, cfg)
			w = recoveryPeer(t, f)
		}
		got := list(id)
		require.Thatf(t, got.IndexName == name && got.Session == "", "list before opening: %+v", got)
		opened := callResult[proto.SessionOpened](w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: id})
		require.That(t, opened.Session.IndexName == name && opened.Session.Phase == proto.PhaseCold && opened.Session.NativeID == "native", opened)
	}
	stop()
	f, _ = recoveryDaemon(t, cfg)
	w = recoveryPeer(t, f)
	require.That(t, list(id).IndexName == name, "name changed on discovery")
	// No actor retains an open-file identity after restart.
	// The replacement has the same path, CWD, native header ID and bytes.
	// It is not the selected native resource, even before discovery runs.
	before, err := os.ReadFile(file)
	require.Thatf(t, err == nil && !bytes.Contains(before, []byte(name)), "alias changed native name: %q, %v", before, err)
	require.NoError(t, os.Rename(file, file+".away"))
	require.NoError(t, os.WriteFile(file, before, 0600))
	w.call(proto.MethodSessionsRename, proto.SessionsRenameParams{LogicalID: id, Name: "local only"}, nil)
	after, err := os.ReadFile(file)
	require.That(t, err == nil && bytes.Equal(after, before) && list(id).IndexName == "local only" && starts(t, root) == 0,
		"alias changed history or started a writer", err)
}
