//go:build unix

package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/require"
)

type peer struct {
	cfg Config
	c   *Client
}

func sandbox(t *testing.T) *peer {
	t.Helper()
	root, err := os.MkdirTemp("/tmp", "mogu-e2e.")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(root) })
	for _, dir := range []string{"home", "codex", "proj"} {
		require.NoError(t, os.Mkdir(filepath.Join(root, dir), 0700))
	}
	_, file, _, _ := runtime.Caller(0)
	return &peer{cfg: Config{Bin: filepath.Join(filepath.Dir(file), "../../../../../tests/fake_codex_app_server.py"), Dir: filepath.Join(root, "proj"), Home: filepath.Join(root, "codex"), Env: []string{"PATH=/usr/bin:/bin", "MOGU_E2E=" + root, "HOME=" + filepath.Join(root, "home")}}}
}
func (p *peer) open(t *testing.T) {
	t.Helper()
	c, e := Start(t.Context(), p.cfg)
	require.NoError(t, e)
	p.c = c
	t.Cleanup(func() {
		if e := c.Close(); e != nil {
			t.Error(e)
		}
	})
}
func (p *peer) config(t *testing.T, data string) {
	t.Helper()
	// Each peer has one config writer. Publish only complete JSON to its live reader.
	path := filepath.Join(p.cfg.Home, "fixture.json")
	require.NoError(t, os.WriteFile(path+".new", []byte(data), 0600))
	require.NoError(t, os.Rename(path+".new", path))
}
func TestFixtureConfigReaderKeepsPublishedVersion(t *testing.T) {
	t.Parallel()
	p := sandbox(t)
	p.config(t, `{"pageSize":1}`)
	old, err := os.Open(filepath.Join(p.cfg.Home, "fixture.json"))
	require.NoError(t, err)
	defer old.Close()
	p.config(t, `{"pageSize":2}`)
	b, err := io.ReadAll(old)
	require.Thatf(t, err == nil && string(b) == `{"pageSize":1}`, "published version changed under reader: %q, %v", b, err)
}

func TestFixtureNotificationFailureIsSilent(t *testing.T) {
	t.Parallel()
	p := sandbox(t)
	p.config(t, `{`)
	cmd := exec.CommandContext(t.Context(), p.cfg.Bin, "app-server")
	cmd.Env = append(p.cfg.Env, "CODEX_HOME="+p.cfg.Home)
	cmd.Dir = p.cfg.Dir
	cmd.Stdin = strings.NewReader("{\"method\":\"initialized\"}\n{\"method\":\"model/list\",\"id\":7}\n")
	out, err := cmd.Output()
	require.NoError(t, err)
	var reply struct {
		ID    int
		Error *struct{ Code int }
	}
	// Unmarshal rejects extra frames. Only the request can receive an error.
	err = json.Unmarshal(out, &reply)
	require.Thatf(t, err == nil && reply.ID == 7 && reply.Error != nil && reply.Error.Code == -32602, "unexpected replies: %s", out)
}

func (p *peer) call(t *testing.T, m string, params any) map[string]any {
	t.Helper()
	var res map[string]any
	written, e := p.c.Call(t.Context(), m, params, &res)
	require.Thatf(t, written && e == nil, "%s: written=%v err=%v", m, written, e)
	return res
}
func (p *peer) event(t *testing.T, method string) Event {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		select {
		case ev, ok := <-p.c.Events():
			require.That(t, ok, p.c.Err())
			if ev.Method == method {
				return ev
			}
		case <-ctx.Done():
			t.Fatalf("missing %s", method)
		}
	}
}

func TestCorrelationAndLateResponse(t *testing.T) {
	t.Parallel()
	p := sandbox(t)
	p.open(t)
	replies := make(chan error, 12)
	for i := range 12 {
		done := make(chan struct{})
		go func() {
			var r struct{ Value struct{ N int } }
			_, e := p.c.CallWritten(t.Context(), "fixture/hold", map[string]int{"n": i}, &r, done)
			if e == nil && r.Value.N != i {
				e = fmt.Errorf("reply %d != %d", r.Value.N, i)
			}
			replies <- e
		}()
		<-done
	}
	ctx, cancel := context.WithCancel(t.Context())
	written := make(chan struct{})
	go func() { _, e := p.c.CallWritten(ctx, "fixture/hold", 13, nil, written); replies <- e }()
	<-written
	cancel()
	e := <-replies
	require.That(t, errors.Is(e, ErrUnknown) && errors.Is(e, context.Canceled), e)
	p.call(t, "fixture/release", nil)
	for range 12 {
		require.NoError(t, <-replies)
	}
	w, e := p.c.Call(ctx, "fixture/hold", nil, nil)
	require.That(t, !w && errors.Is(e, context.Canceled) && !errors.Is(e, ErrUnknown), w, e)
}

func TestBurstReplyBeforeEventDrain(t *testing.T) {
	t.Parallel()
	p := sandbox(t)
	p.open(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	// The actor may be waiting for the reply behind these notifications.
	const count = 2200
	_, err := p.c.Call(ctx, "fixture/flood", map[string]int{"count": count}, nil)
	require.NoError(t, err)
	for i := range count {
		ev := p.event(t, "fixture/event")
		var params struct{ Index int }
		require.NoError(t, json.Unmarshal(ev.Params, &params))
		require.That(t, params.Index == i, "event out of order", i, params.Index)
	}
}

func TestProtocolLimitsAndPrivacy(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		method string
		want   error
	}{{"fixture/bad", ErrProtocol}, {"fixture/wrongId", ErrProtocol}, {"fixture/flood", ErrLimit}, {"fixture/oversize", ErrProtocol}} {
		t.Run(tc.method, func(t *testing.T) {
			t.Parallel()
			p := sandbox(t)
			p.open(t)
			w, e := p.c.Call(t.Context(), tc.method, nil, nil)
			require.That(t, w && errors.Is(e, tc.want) && errors.Is(e, ErrUnknown), w, e)
			_, e = p.c.Call(t.Context(), "model/list", nil, nil)
			require.That(t, errors.Is(e, tc.want), e)
		})
	}
	p := sandbox(t)
	p.config(t, `{"wrongHome":true}`)
	c, e := Start(t.Context(), p.cfg)
	require.That(t, c == nil && errors.Is(e, ErrProtocol), e)
	p.config(t, `{}`)
	p.open(t)
	var remote *RemoteError
	w, e := p.c.Call(t.Context(), "fixture/remoteError", nil, nil)
	require.That(t, w && errors.As(e, &remote) && remote.Code == -32601 && !strings.Contains(e.Error(), "sensitive"), w, e)
	w, e = p.c.Call(t.Context(), "fixture/hold", strings.Repeat("a", maxFrame), nil)
	require.That(t, !w && errors.Is(e, ErrLimit), w, e)
}

func TestNaturalExitDrainsReplyAndNotifications(t *testing.T) {
	t.Parallel()
	p := sandbox(t)
	p.open(t)
	checkExitTail(t, p.c)
}

func checkExitTail(t *testing.T, c *Client) {
	t.Helper()
	var reply struct{ Value string }
	written, err := c.Call(t.Context(), "fixture/final", nil, &reply)
	if !written || err != nil || reply.Value != "last" {
		t.Errorf("lost final receipt: %v %v %q", written, err, reply.Value)
	}
	// A consumer can be busy waiting for the reply until after native exit.
	select {
	case <-c.conn.Reaped():
	case <-time.After(4 * time.Second):
		t.Fatal("pending events delayed process cleanup")
	}
	timer := time.After(2 * time.Second)
	for n := 0; ; n++ {
		select {
		case e, ok := <-c.Events():
			if !ok {
				require.That(t, n == 33 && c.Received() == 33 && errors.Is(c.Err(), ErrClosed), "lost native tail", n, c.Received(), c.Err())
				return
			}
			if n == 32 {
				require.That(t, e.Method == "turn/completed" && strings.Contains(string(e.Params), "last"), "lost terminal event", e)
				continue
			}
			var event struct{ Index int }
			require.That(t, e.Method == "fixture/event" && json.Unmarshal(e.Params, &event) == nil && event.Index == n, "event out of order", n, e)
		case <-timer:
			t.Fatal("event stream did not close")
		}
	}
}

func TestBlockedWrite(t *testing.T) {
	t.Parallel()
	p := sandbox(t)
	p.open(t)
	p.call(t, "fixture/block", nil)
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	barrier := make(chan struct{})
	w, e := p.c.CallWritten(ctx, "fixture/hold", strings.Repeat("x", 256<<10), nil, barrier)
	select {
	case <-barrier:
	default:
		t.Fatal("unclosed barrier")
	}
	require.That(t, !w && errors.Is(e, ErrUnknown), w, e)
	require.NoError(t, p.c.Close())
}

func TestQueuedDeltaFence(t *testing.T) {
	t.Parallel()
	p := sandbox(t)
	p.config(t, `{"requests":["command"],"burstOutput":true}`)
	p.open(t)
	th := p.call(t, "thread/start", map[string]any{"cwd": p.cfg.Dir})["thread"].(map[string]any)["id"]
	p.call(t, "turn/start", map[string]any{"threadId": th, "input": []map[string]string{{"type": "text", "text": "burst"}}})
	p.call(t, "model/list", nil) // response must pass the entire undrained burst
	var output strings.Builder
	var frames uint64
	for {
		select {
		case e, ok := <-p.c.Events():
			require.That(t, ok, "closed during burst")
			frames += e.FrameCount()
			if e.Request != nil {
				require.That(t, e.Method == "item/commandExecution/requestApproval" && output.String() == strings.Repeat("xy", 256), "approval crossed output")
				require.That(t, frames == p.c.Received() && frames >= 513 && !p.c.Drained(frames), "lost raw fence or pending request")
				return
			}
			if e.Method == "item/commandExecution/outputDelta" {
				var v struct{ Delta string }
				require.NoError(t, json.Unmarshal(e.Params, &v))
				output.WriteString(v.Delta)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("missing approval")
		}
	}
}

func TestDeltaMergeBoundaries(t *testing.T) {
	t.Parallel()
	const body = `{"threadId":"t","turnId":"u","itemId":"i","delta":"a"}`
	base := Event{Method: "item/agentMessage/delta", Params: json.RawMessage(body)}
	for _, change := range []string{`"threadId":"other"`, `"delta":null`, `"Delta":"duplicate"`, `"extra":true`} {
		next := base
		next.Params = json.RawMessage(body[:len(body)-1] + `,` + change + `}`)
		require.That(t, !mergeDelta(&base, next), "merged ambiguous params", change)
	}
	for _, next := range []Event{
		{Method: base.Method, Params: json.RawMessage(strings.Replace(body, `"t"`, `"other"`, 1))},
		{Method: base.Method, Params: json.RawMessage(strings.Replace(body, `"u"`, `"other"`, 1))},
		{Method: base.Method, Params: json.RawMessage(strings.Replace(body, `"i"`, `"other"`, 1))},
		{Method: "item/fileChange/outputDelta", Params: base.Params},
		{Method: base.Method, Params: base.Params, Request: &Request{}},
	} {
		require.That(t, !mergeDelta(&base, next), "merged across scope or request")
	}
}

func TestBidirectionalTurnAndColdRead(t *testing.T) {
	t.Parallel()
	p := sandbox(t)
	p.config(t, `{"requests":["command","file","input","permissions"],"pageSize":1}`)
	p.open(t)
	m := p.call(t, "model/list", nil)
	require.That(t, len(m["data"].([]any)) == 1 && m["nextCursor"] != nil, "missing second page")
	m = p.call(t, "model/list", map[string]any{"cursor": m["nextCursor"]})
	require.That(t, m["nextCursor"] == nil, "unexpected third model")
	th := p.call(t, "thread/start", map[string]any{"cwd": p.cfg.Dir})["thread"].(map[string]any)["id"].(string)
	param := map[string]any{"threadId": th, "input": []map[string]string{{"type": "text", "text": "original"}}}
	turn := p.call(t, "turn/start", param)["turn"].(map[string]any)
	require.That(t, len(turn["items"].([]any)) == 0, "ACK must not identify the user item")
	tid := turn["id"].(string)
	cmd := p.event(t, "item/commandExecution/requestApproval")
	require.That(t, cmd.Request != nil, "missing native request")
	param["expectedTurnId"] = tid
	param["input"] = []map[string]string{{"type": "text", "text": "steer"}}
	require.That(t, p.call(t, "turn/steer", param)["turnId"] == tid, "steer changed turn")
	require.NoError(t, cmd.Request.Reply(t.Context(), map[string]string{"decision": "accept"}))
	e := cmd.Request.Reply(t.Context(), nil)
	require.That(t, errors.Is(e, ErrStale), e)
	p.event(t, "item/commandExecution/outputDelta")
	file := p.event(t, "item/fileChange/requestApproval")
	require.NoError(t, file.Request.Reply(t.Context(), map[string]string{"decision": "accept"}))
	q := p.event(t, "item/tool/requestUserInput")
	require.NoError(t, q.Request.Reply(t.Context(), map[string]any{"answers": map[string]any{"choice": map[string]any{"answers": []string{"fixture"}}}}))
	perm := p.event(t, "item/permissions/requestApproval")
	require.NoError(t, perm.Request.Reply(t.Context(), map[string]any{"permissions": map[string]any{}}))
	var term struct{ Turn struct{ Status string } }
	e = json.Unmarshal(p.event(t, "turn/completed").Params, &term)
	require.That(t, e == nil && term.Turn.Status == "interrupted", term, e)
	p.config(t, `{}`)
	p.call(t, "turn/start", param)
	p.event(t, "item/agentMessage/delta")
	p.event(t, "turn/completed")
	require.NoError(t, p.c.Close())
	p.open(t)
	row := p.call(t, "thread/read", map[string]any{"threadId": th, "includeTurns": true})["thread"].(map[string]any)
	require.That(t, row["cwd"] == p.cfg.Dir && len(row["turns"].([]any)) == 2, "missing persisted turn")
	p.call(t, "thread/resume", map[string]any{"threadId": th})
	p.config(t, `{"requests":["file"]}`)
	turn = p.call(t, "turn/start", param)["turn"].(map[string]any)
	file = p.event(t, "item/fileChange/requestApproval")
	p.call(t, "turn/interrupt", map[string]any{"threadId": th, "turnId": turn["id"]})
	p.event(t, "serverRequest/resolved")
	e = file.Request.Reject(t.Context(), -32601)
	require.That(t, errors.Is(e, ErrStale), e)
}

func TestLostReceiptNoReplay(t *testing.T) {
	t.Parallel()
	p := sandbox(t)
	p.open(t)
	th := p.call(t, "thread/start", nil)["thread"].(map[string]any)["id"]
	p.config(t, `{"lostTurnAck":true}`)
	w, e := p.c.Call(t.Context(), "turn/start", map[string]any{"threadId": th, "input": []map[string]string{{"type": "text", "text": "private prompt"}}}, nil)
	require.That(t, w && errors.Is(e, ErrUnknown), w, e)
	p.open(t)
	res := p.call(t, "thread/read", map[string]any{"threadId": th, "includeTurns": true})
	require.That(t, len(res["thread"].(map[string]any)["turns"].([]any)) == 1, "lost or repeated native write")
	b, e := os.ReadFile(filepath.Join(p.cfg.Home, "fixture-counts.jsonl"))
	require.That(t, e == nil && strings.Count(string(b), `"turn/start"`) == 1 && !strings.Contains(string(b), "private prompt"), "independent journal mismatch", e)
}
