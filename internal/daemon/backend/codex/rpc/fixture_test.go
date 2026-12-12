//go:build unix

package rpc

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInjectionEvidence(t *testing.T) {
	for _, mode := range []string{"unsupported", "opaque", "readable", "lostAck"} {
		t.Run(mode, func(t *testing.T) {
			p := sandbox(t)
			p.config(t, `{"injection":"`+mode+`"}`)
			p.open(t)
			id := p.call(t, "thread/start", nil)["thread"].(map[string]any)["id"]
			args := map[string]any{"threadId": id, "items": []map[string]any{{"type": "message", "role": "user", "content": []map[string]string{{"type": "input_text", "text": "test context"}}}}}
			var ack map[string]any
			w, e := p.c.Call(t.Context(), "thread/inject_items", args, &ack)
			if !w {
				t.Fatal("not written", e)
			}
			switch mode {
			case "unsupported":
				var remote *RemoteError
				if !errors.As(e, &remote) || remote.Code != -32601 {
					t.Fatal(e)
				}
			case "lostAck":
				if !errors.Is(e, ErrUnknown) {
					t.Fatal(e)
				}
				p.open(t)
			default:
				if e != nil || ack == nil || len(ack) != 0 {
					t.Fatalf("ACK claimed an item: %#v %v", ack, e)
				}
			}
			turns := p.call(t, "thread/read", map[string]any{"threadId": id, "includeTurns": true})["thread"].(map[string]any)["turns"].([]any)
			if mode == "readable" {
				if len(turns) != 1 {
					t.Fatal("no readback")
				}
				it := turns[0].(map[string]any)["items"].([]any)[0].(map[string]any)
				if it["id"] == "" || it["content"].([]any)[0].(map[string]any)["text"] != "test context" {
					t.Fatal("wrong readback")
				}
			} else if len(turns) != 0 {
				t.Fatal("invented UI readback")
			}
			b, e := os.ReadFile(filepath.Join(p.cfg.Home, "fixture-counts.jsonl"))
			n := 1
			if mode == "unsupported" {
				n = 0
			}
			if e != nil || strings.Count(string(b), `"inject"`) != n {
				t.Fatal("effect count", e)
			}
		})
	}
}

func TestThreadPagesAndFilters(t *testing.T) {
	p := sandbox(t)
	p.open(t)
	ids := map[string]bool{}
	for _, conf := range []string{`{"pageSize":1}`, `{"source":"cli","pageSize":1}`, `{"archived":true,"pageSize":1}`} {
		p.config(t, conf)
		ids[p.call(t, "thread/start", nil)["thread"].(map[string]any)["id"].(string)] = true
	}
	args := map[string]any{"cwd": p.cfg.Dir, "sourceKinds": []string{"cli", "appServer"}}
	for i := range 2 {
		res := p.call(t, "thread/list", args)
		rows := res["data"].([]any)
		if len(rows) != 1 {
			t.Fatal(len(rows))
		}
		row := rows[0].(map[string]any)
		id := row["id"].(string)
		if !ids[id] || len(row["turns"].([]any)) != 0 {
			t.Fatal("duplicate or non-metadata row")
		}
		delete(ids, id)
		if (res["nextCursor"] == nil) != (i == 1) {
			t.Fatal("invalid page boundary")
		}
		args["cursor"] = res["nextCursor"]
	}
	args["archived"] = true
	rows := p.call(t, "thread/list", args)["data"].([]any)
	if len(rows) != 1 || !ids[rows[0].(map[string]any)["id"].(string)] {
		t.Fatal("missing archive")
	}
}
