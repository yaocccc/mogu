//go:build unix

package rpc

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestInjectionEvidence(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"unsupported", "opaque", "readable", "lostAck"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			p := sandbox(t)
			p.config(t, `{"injection":"`+mode+`"}`)
			p.open(t)
			id := p.call(t, "thread/start", nil)["thread"].(map[string]any)["id"]
			args := map[string]any{"threadId": id, "items": []map[string]any{{"type": "message", "role": "user", "content": []map[string]string{{"type": "input_text", "text": "test context"}}}}}
			var ack map[string]any
			w, e := p.c.Call(t.Context(), "thread/inject_items", args, &ack)
			require.That(t, w, "not written", e)
			switch mode {
			case "unsupported":
				var remote *RemoteError
				require.That(t, errors.As(e, &remote) && remote.Code == -32601, e)
			case "lostAck":
				require.That(t, errors.Is(e, ErrUnknown), e)
				p.open(t)
			default:
				require.Thatf(t, e == nil && ack != nil && len(ack) == 0, "ACK claimed an item: %#v %v", ack, e)
			}
			turns := p.call(t, "thread/read", map[string]any{"threadId": id, "includeTurns": true})["thread"].(map[string]any)["turns"].([]any)
			if mode == "readable" {
				require.That(t, len(turns) == 1, "no readback")
				it := turns[0].(map[string]any)["items"].([]any)[0].(map[string]any)
				require.That(t, it["id"] != "" && it["content"].([]any)[0].(map[string]any)["text"] == "test context", "wrong readback")
			} else if len(turns) != 0 {
				t.Fatal("invented UI readback")
			}
			b, e := os.ReadFile(filepath.Join(p.cfg.Home, "fixture-counts.jsonl"))
			n := 1
			if mode == "unsupported" {
				n = 0
			}
			require.That(t, e == nil && strings.Count(string(b), `"inject"`) == n, "effect count", e)
		})
	}
}

func TestThreadPagesAndFilters(t *testing.T) {
	t.Parallel()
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
		require.That(t, len(rows) == 1, len(rows))
		row := rows[0].(map[string]any)
		id := row["id"].(string)
		require.That(t, ids[id] && len(row["turns"].([]any)) == 0, "duplicate or non-metadata row")
		delete(ids, id)
		require.That(t, (res["nextCursor"] == nil) == (i == 1), "invalid page boundary")
		args["cursor"] = res["nextCursor"]
	}
	args["archived"] = true
	rows := p.call(t, "thread/list", args)["data"].([]any)
	require.That(t, len(rows) == 1 && ids[rows[0].(map[string]any)["id"].(string)], "missing archive")
}
