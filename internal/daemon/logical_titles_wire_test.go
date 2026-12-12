//go:build linux

package daemon_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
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
		var dirs proto.DirsResult
		w.call(proto.MethodSessionsDirs, nil, &dirs)
		return len(dirs.Discovery) == 1 && dirs.Discovery[0].Complete
	})
	w.call(proto.MethodSessionsList, proto.SessionsListParams{Cwd: cfg.Cwd, Limit: 1}, &rows)
	if len(rows.Sessions) != 1 || rows.Next == "" {
		t.Fatal(rows)
	}
	for i := 0; i < 2; i++ {
		r := rows.Sessions[0]
		if r.FirstMessage != "Sample "+r.NativeID || r.Session != "" {
			t.Fatal(r)
		}
		w.call(proto.MethodSessionsList, proto.SessionsListParams{Cwd: cfg.Cwd, Limit: 1}, &rows)
	}
	calls, e := os.ReadFile(filepath.Join(home, "calls"))
	if e != nil || strings.Count(string(calls), "thread/read") != 1 {
		t.Fatalf("unnecessary metadata reads: %s %v", calls, e)
	}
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

func TestLogicalListColdPiTitles(t *testing.T) {
	f := setup(t, 0)
	legacy, logical := f.connect(t), f.connect(t)
	enableLogical(logical)
	dir := filepath.Join(f.agent, "sessions", "cold")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"named", "unnamed"} {
		body := fmt.Sprintf(`{"type":"session","version":3,"id":%q,"cwd":%q}`+"\n", id, f.root) + `{"type":"message","id":"msg","parentId":null,"message":{"role":"user","content":"initial prompt"}}` + "\n"
		if id == "named" {
			body += `{"type":"session_info","id":"title","parentId":"msg","name":"Cold title"}` + "\n"
		}
		if err := os.WriteFile(filepath.Join(dir, id+".jsonl"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var want, got proto.SessionsListResult
	q := proto.SessionsListParams{Cwd: f.root}
	legacy.call(proto.MethodSessionsList, q, &want)
	if len(want.Sessions) != 2 {
		t.Fatal(want)
	}
	q.Refresh = true
	logical.call(proto.MethodSessionsList, q, &got)
	q.Refresh = false
	end := time.Now().Add(5 * time.Second)
	for len(got.Sessions) != 2 && time.Now().Before(end) {
		time.Sleep(20 * time.Millisecond)
		logical.call(proto.MethodSessionsList, q, &got)
	}
	if len(got.Sessions) != 2 {
		t.Fatal(got)
	}
	var named string
	for i := 0; i < 2; i++ {
		for _, row := range got.Sessions {
			matched := false
			for _, old := range want.Sessions {
				if old.NativeID == row.NativeID {
					matched = true
					if row.Name != old.Name || row.FirstMessage != old.FirstMessage || row.FirstMessage != "initial prompt" || row.Session != "" {
						t.Fatal(row, old)
					}
				}
			}
			if !matched {
				t.Fatal(row)
			}
			if row.NativeID == "named" {
				if row.Name != "Cold title" {
					t.Fatal(row)
				}
				named = row.LogicalID
			}
		}
		logical.call(proto.MethodSessionsList, q, &got)
	}
	logical.call(proto.MethodSessionsRename, proto.SessionsRenameParams{LogicalID: named, Name: "New title"}, nil)
	logical.call(proto.MethodSessionsList, q, &got)
	for _, row := range got.Sessions {
		if row.LogicalID == named && row.Name == "New title" {
			return
		}
	}
	t.Fatal(got)
}
