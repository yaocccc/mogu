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
)

type peer struct {
	cfg Config
	c   *Client
}

func sandbox(t *testing.T) *peer {
	t.Helper()
	root, err := os.MkdirTemp("/tmp", "mogu-e2e.")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	for _, dir := range []string{"home", "codex", "proj"} {
		if err = os.Mkdir(filepath.Join(root, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	_, file, _, _ := runtime.Caller(0)
	p := &peer{cfg: Config{Bin: filepath.Join(filepath.Dir(file), "../../../../../tests/fake_codex_app_server.py"), Dir: filepath.Join(root, "proj"), Home: filepath.Join(root, "codex"), Env: []string{"PATH=/usr/bin:/bin", "MOGU_E2E=" + root, "HOME=" + filepath.Join(root, "home")}}}
	return p
}
func (p *peer) open(t *testing.T) {
	t.Helper()
	c, e := Start(t.Context(), p.cfg)
	if e != nil {
		t.Fatal(e)
	}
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
	if e := os.WriteFile(path+".new", []byte(data), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.Rename(path+".new", path); e != nil {
		t.Fatal(e)
	}
}
func TestFixtureConfigReaderKeepsPublishedVersion(t *testing.T) {
	p := sandbox(t)
	p.config(t, `{"pageSize":1}`)
	old, err := os.Open(filepath.Join(p.cfg.Home, "fixture.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	p.config(t, `{"pageSize":2}`)
	b, err := io.ReadAll(old)
	if err != nil || string(b) != `{"pageSize":1}` {
		t.Fatalf("published version changed under reader: %q, %v", b, err)
	}
}

func TestFixtureNotificationFailureIsSilent(t *testing.T) {
	p := sandbox(t)
	p.config(t, `{`)
	cmd := exec.CommandContext(t.Context(), p.cfg.Bin, "app-server")
	cmd.Env = append(p.cfg.Env, "CODEX_HOME="+p.cfg.Home)
	cmd.Dir = p.cfg.Dir
	cmd.Stdin = strings.NewReader("{\"method\":\"initialized\"}\n{\"method\":\"model/list\",\"id\":7}\n")
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var reply struct {
		ID    int
		Error *struct{ Code int }
	}
	// Unmarshal rejects extra frames. Only the request can receive an error.
	if err := json.Unmarshal(out, &reply); err != nil || reply.ID != 7 || reply.Error == nil || reply.Error.Code != -32602 {
		t.Fatalf("unexpected replies: %s", out)
	}
}

func (p *peer) call(t *testing.T, m string, params any) map[string]any {
	t.Helper()
	var res map[string]any
	written, e := p.c.Call(t.Context(), m, params, &res)
	if !written || e != nil {
		t.Fatalf("%s: written=%v err=%v", m, written, e)
	}
	return res
}
func (p *peer) event(t *testing.T, method string) Event {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		select {
		case ev, ok := <-p.c.Events():
			if !ok {
				t.Fatal(p.c.Err())
			}
			if ev.Method == method {
				return ev
			}
		case <-ctx.Done():
			t.Fatalf("missing %s", method)
		}
	}
}

func TestCorrelationAndLateResponse(t *testing.T) {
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
	if e := <-replies; !errors.Is(e, ErrUnknown) || !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	p.call(t, "fixture/release", nil)
	for range 12 {
		if e := <-replies; e != nil {
			t.Fatal(e)
		}
	}
	if w, e := p.c.Call(ctx, "fixture/hold", nil, nil); w || !errors.Is(e, context.Canceled) || errors.Is(e, ErrUnknown) {
		t.Fatal(w, e)
	}
}

func TestProtocolLimitsAndPrivacy(t *testing.T) {
	for _, tc := range []struct {
		method string
		want   error
	}{{"fixture/bad", ErrProtocol}, {"fixture/wrongId", ErrProtocol}, {"fixture/flood", ErrLimit}, {"fixture/oversize", ErrProtocol}} {
		t.Run(tc.method, func(t *testing.T) {
			p := sandbox(t)
			p.open(t)
			w, e := p.c.Call(t.Context(), tc.method, nil, nil)
			if !w || !errors.Is(e, tc.want) || !errors.Is(e, ErrUnknown) {
				t.Fatal(w, e)
			}
			if _, e = p.c.Call(t.Context(), "model/list", nil, nil); !errors.Is(e, tc.want) {
				t.Fatal(e)
			}
		})
	}
	p := sandbox(t)
	p.config(t, `{"wrongHome":true}`)
	if c, e := Start(t.Context(), p.cfg); c != nil || !errors.Is(e, ErrProtocol) {
		t.Fatal(e)
	}
	p.config(t, `{}`)
	p.open(t)
	var remote *RemoteError
	w, e := p.c.Call(t.Context(), "fixture/remoteError", nil, nil)
	if !w || !errors.As(e, &remote) || remote.Code != -32601 || strings.Contains(e.Error(), "sensitive") {
		t.Fatal(w, e)
	}
	if w, e = p.c.Call(t.Context(), "fixture/hold", strings.Repeat("a", maxFrame), nil); w || !errors.Is(e, ErrLimit) {
		t.Fatal(w, e)
	}
}

func TestBlockedWrite(t *testing.T) {
	p := sandbox(t)
	p.open(t)
	p.call(t, "fixture/block", nil)
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	barrier := make(chan struct{})
	w, e := p.c.CallWritten(ctx, "fixture/hold", strings.Repeat("x", 4<<20), nil, barrier)
	select {
	case <-barrier:
	default:
		t.Fatal("unclosed barrier")
	}
	if w || !errors.Is(e, ErrUnknown) {
		t.Fatal(w, e)
	}
	if e = p.c.Close(); e != nil {
		t.Fatal(e)
	}
}

func TestBidirectionalTurnAndColdRead(t *testing.T) {
	p := sandbox(t)
	p.config(t, `{"requests":["command","file","input","permissions"],"pageSize":1}`)
	p.open(t)
	m := p.call(t, "model/list", nil)
	if len(m["data"].([]any)) != 1 || m["nextCursor"] == nil {
		t.Fatal("missing second page")
	}
	if m = p.call(t, "model/list", map[string]any{"cursor": m["nextCursor"]}); m["nextCursor"] != nil {
		t.Fatal("unexpected third model")
	}
	th := p.call(t, "thread/start", map[string]any{"cwd": p.cfg.Dir})["thread"].(map[string]any)["id"].(string)
	param := map[string]any{"threadId": th, "input": []map[string]string{{"type": "text", "text": "original"}}}
	turn := p.call(t, "turn/start", param)["turn"].(map[string]any)
	if len(turn["items"].([]any)) != 0 {
		t.Fatal("ACK must not identify the user item")
	}
	tid := turn["id"].(string)
	cmd := p.event(t, "item/commandExecution/requestApproval")
	if cmd.Request == nil {
		t.Fatal("missing native request")
	}
	param["expectedTurnId"] = tid
	param["input"] = []map[string]string{{"type": "text", "text": "steer"}}
	if p.call(t, "turn/steer", param)["turnId"] != tid {
		t.Fatal("steer changed turn")
	}
	if e := cmd.Request.Reply(t.Context(), map[string]string{"decision": "accept"}); e != nil {
		t.Fatal(e)
	}
	if e := cmd.Request.Reply(t.Context(), nil); !errors.Is(e, ErrStale) {
		t.Fatal(e)
	}
	p.event(t, "item/commandExecution/outputDelta")
	file := p.event(t, "item/fileChange/requestApproval")
	if e := file.Request.Reply(t.Context(), map[string]string{"decision": "accept"}); e != nil {
		t.Fatal(e)
	}
	q := p.event(t, "item/tool/requestUserInput")
	if e := q.Request.Reply(t.Context(), map[string]any{"answers": map[string]any{"choice": map[string]any{"answers": []string{"fixture"}}}}); e != nil {
		t.Fatal(e)
	}
	perm := p.event(t, "item/permissions/requestApproval")
	if e := perm.Request.Reply(t.Context(), map[string]any{"permissions": map[string]any{}}); e != nil {
		t.Fatal(e)
	}
	var term struct{ Turn struct{ Status string } }
	e := json.Unmarshal(p.event(t, "turn/completed").Params, &term)
	if e != nil || term.Turn.Status != "interrupted" {
		t.Fatal(term, e)
	}
	p.config(t, `{}`)
	p.call(t, "turn/start", param)
	p.event(t, "item/agentMessage/delta")
	p.event(t, "turn/completed")
	if e := p.c.Close(); e != nil {
		t.Fatal(e)
	}
	p.open(t)
	row := p.call(t, "thread/read", map[string]any{"threadId": th, "includeTurns": true})["thread"].(map[string]any)
	if row["cwd"] != p.cfg.Dir || len(row["turns"].([]any)) != 2 {
		t.Fatal("missing persisted turn")
	}
	p.call(t, "thread/resume", map[string]any{"threadId": th})
	p.config(t, `{"requests":["file"]}`)
	turn = p.call(t, "turn/start", param)["turn"].(map[string]any)
	file = p.event(t, "item/fileChange/requestApproval")
	p.call(t, "turn/interrupt", map[string]any{"threadId": th, "turnId": turn["id"]})
	p.event(t, "serverRequest/resolved")
	if e := file.Request.Reject(t.Context(), -32601); !errors.Is(e, ErrStale) {
		t.Fatal(e)
	}
}

func TestLostReceiptNoReplay(t *testing.T) {
	p := sandbox(t)
	p.open(t)
	th := p.call(t, "thread/start", nil)["thread"].(map[string]any)["id"]
	p.config(t, `{"lostTurnAck":true}`)
	w, e := p.c.Call(t.Context(), "turn/start", map[string]any{"threadId": th, "input": []map[string]string{{"type": "text", "text": "private prompt"}}}, nil)
	if !w || !errors.Is(e, ErrUnknown) {
		t.Fatal(w, e)
	}
	p.open(t)
	res := p.call(t, "thread/read", map[string]any{"threadId": th, "includeTurns": true})
	if len(res["thread"].(map[string]any)["turns"].([]any)) != 1 {
		t.Fatal("lost or repeated native write")
	}
	b, e := os.ReadFile(filepath.Join(p.cfg.Home, "fixture-counts.jsonl"))
	if e != nil || strings.Count(string(b), `"turn/start"`) != 1 || strings.Contains(string(b), "private prompt") {
		t.Fatal("independent journal mismatch", e)
	}
}
