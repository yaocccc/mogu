//go:build unix

package agy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/require"
)

type testPeer struct {
	root string
	cfg  Config
	c    *Client
}

func newSandboxPeer(t *testing.T) *testPeer {
	t.Helper()
	root, err := os.MkdirTemp("/tmp", "mogu-e2e.")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	for _, dir := range []string{"home", "proj", "mogu", "pi", "codex"} {
		require.NoError(t, os.MkdirAll(filepath.Join(root, dir), 0700))
	}
	_, file, _, _ := runtime.Caller(0)
	bin := filepath.Join(filepath.Dir(file), "testdata", "fake_agy_acp.py")
	if _, err := os.Stat(bin); err != nil {
		t.Fatalf("missing fake ACP binary %s: %v", bin, err)
	}
	return &testPeer{
		root: root,
		cfg: Config{
			Bin:  bin,
			Dir:  filepath.Join(root, "proj"),
			Home: filepath.Join(root, "home"),
			Args: []string{"--disable-telemetry"},
			Env: []string{
				"PATH=/usr/bin:/bin",
				"HOME=" + filepath.Join(root, "home"),
				"MOGU_STATE_DIR=" + filepath.Join(root, "mogu"),
				"PI_CODING_AGENT_DIR=" + filepath.Join(root, "pi"),
				"CODEX_HOME=" + filepath.Join(root, "codex"),
				"GEMINI_API_KEY=offline-placeholder-not-a-credential",
			},
		},
	}
}

func (p *testPeer) writeConfig(t *testing.T, raw string) {
	t.Helper()
	cliDir := filepath.Join(p.cfg.Home, ".gemini", "antigravity-cli")
	require.NoError(t, os.MkdirAll(cliDir, 0700))
	dst := filepath.Join(cliDir, "fixture.json")
	require.NoError(t, os.WriteFile(dst+".tmp", []byte(raw), 0600))
	require.NoError(t, os.Rename(dst+".tmp", dst))
}

func (p *testPeer) journalEntries(t *testing.T) []map[string]any {
	t.Helper()
	path := filepath.Join(p.cfg.Home, ".gemini", "antigravity-cli", "fixture-counts.jsonl")
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	require.NoError(t, err)
	var out []map[string]any
	for line := range strings.SplitSeq(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		var row map[string]any
		require.NoError(t, json.Unmarshal([]byte(line), &row))
		out = append(out, row)
	}
	return out
}

func (p *testPeer) countMethod(t *testing.T, method string) int {
	t.Helper()
	n := 0
	for _, row := range p.journalEntries(t) {
		if row["method"] == method {
			n++
		}
	}
	return n
}

func (p *testPeer) open(t *testing.T) {
	t.Helper()
	c, err := Start(t.Context(), p.cfg)
	require.NoError(t, err)
	p.c = c
	t.Cleanup(func() {
		if err := c.Close(); err != nil {
			t.Error(err)
		}
	})
}

func (p *testPeer) waitEvent(t *testing.T, method string) Event {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		select {
		case ev, ok := <-p.c.Events():
			require.That(t, ok, "event stream closed unexpectedly", p.c.Err())
			if ev.Method == method {
				return ev
			}
		case <-ctx.Done():
			t.Fatalf("timed out waiting for %s", method)
		}
	}
}

func TestInitializeNegotiationAndAuthErrors(t *testing.T) {
	// Missing binary must fail immediately without falling back to system PATH.
	bad := newSandboxPeer(t)
	bad.cfg.Bin = filepath.Join(bad.root, "nonexistent-agy")
	c, err := Start(t.Context(), bad.cfg)
	require.That(t, c == nil && err != nil, "missing binary succeeded")

	// Version mismatch fails closed and cleans up the child process.
	ver := newSandboxPeer(t)
	ver.writeConfig(t, `{"protocolVersion":99}`)
	c, err = Start(t.Context(), ver.cfg)
	require.That(t, c == nil && errors.Is(err, ErrVersion), "accepted wrong protocol version", err)

	// Verified E0 handshake capabilities and unauthenticated -32000 error.
	p := newSandboxPeer(t)
	p.writeConfig(t, `{"requireAuth":true}`)
	p.open(t)
	caps := p.c.Capabilities()
	require.That(t, caps.LoadSession && caps.PromptImage && caps.MCPHTTP && caps.SessionList && caps.SessionResume && caps.SessionClose && !caps.SessionOptions && !caps.SessionDelete && !caps.SessionTitle, caps)
	require.That(t, p.c.Info().Version == "1.6.2", p.c.Info())
	// terminal-login must not be offered when clientCapabilities omits auth.terminal.
	for _, m := range p.c.AuthMethods() {
		require.That(t, m.ID != "terminal-login", "unexpected terminal-login auth method")
	}

	var rerr *RemoteError
	_, err = p.c.Call(t.Context(), "session/list", map[string]any{}, nil)
	require.That(t, errors.As(err, &rerr) && rerr.AuthRequired && rerr.Code == -32000, err)

	_, err = p.c.Call(t.Context(), "authenticate", map[string]string{"methodId": "gemini-api-key"}, nil)
	require.NoError(t, err)
	var listRes struct {
		Sessions []any `json:"sessions"`
	}
	_, err = p.c.Call(t.Context(), "session/list", map[string]any{}, &listRes)
	require.That(t, err == nil && len(listRes.Sessions) == 0, err, listRes)
}

func TestJSONRPCEnvelopeAndDuplicateKeys(t *testing.T) {
	p := newSandboxPeer(t)
	p.writeConfig(t, `{"missingJsonrpc":true}`)
	c, err := Start(t.Context(), p.cfg)
	require.That(t, c == nil && errors.Is(err, ErrProtocol), "accepted frame missing jsonrpc 2.0", err)

	p2 := newSandboxPeer(t)
	p2.open(t)
	w, err := p2.c.Call(t.Context(), "fixture/duplicateKeys", nil, nil)
	require.That(t, w && errors.Is(err, ErrProtocol), "accepted duplicate JSON keys", w, err)
}

func TestMalformedDuplicateWrongIDOversizeAndFlood(t *testing.T) {
	for _, tc := range []struct {
		name   string
		method string
		params any
		want   error
	}{
		{name: "malformed", method: "fixture/malformed", want: ErrProtocol},
		{name: "wrongId", method: "fixture/wrongId", want: ErrProtocol},
		{name: "oversize", method: "fixture/oversize", want: ErrProtocol},
		{name: "eventFlood", method: "fixture/flood", params: map[string]int{"count": 5000}, want: ErrLimit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newSandboxPeer(t)
			p.open(t)
			w, err := p.c.Call(t.Context(), tc.method, tc.params, nil)
			require.That(t, w && errors.Is(err, tc.want) && errors.Is(err, ErrUnknown), w, err)
			_, err2 := p.c.Call(t.Context(), "session/list", nil, nil)
			require.That(t, errors.Is(err2, tc.want), err2)
		})
	}

	// Duplicate response for the same request ID: first reply is consumed at
	// most once, and the second frame immediately terminates the stream with ErrProtocol.
	p := newSandboxPeer(t)
	p.open(t)
	var first struct {
		Seq int `json:"seq"`
	}
	w, err := p.c.Call(t.Context(), "fixture/duplicateResponse", nil, &first)
	require.That(t, w && (err == nil && first.Seq == 1 || errors.Is(err, ErrProtocol)), w, err, first)
	deadline := time.Now().Add(2 * time.Second)
	for p.c.Err() == nil && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	require.That(t, errors.Is(p.c.Err(), ErrProtocol), "duplicate response did not fail stream", p.c.Err())

	// Outbound oversize request is rejected before writing a single byte.
	pBig := newSandboxPeer(t)
	pBig.open(t)
	w, err = pBig.c.Call(t.Context(), "fixture/hold", strings.Repeat("x", maxFrame), nil)
	require.That(t, !w && errors.Is(err, ErrLimit), w, err)
}

func TestStderrFloodDoesNotBlockOrLeak(t *testing.T) {
	p := newSandboxPeer(t)
	p.open(t)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var res struct {
		Drained int `json:"drained"`
	}
	w, err := p.c.Call(ctx, "fixture/stderrFlood", map[string]int{"bytes": 2 << 20}, &res)
	require.That(t, w && err == nil && res.Drained == 2<<20 && p.c.SawStderr(), "stderr flood blocked or failed", w, err, res)

	var rerr *RemoteError
	_, err = p.c.Call(t.Context(), "fixture/remoteError", map[string]int{"code": -32603}, nil)
	require.That(t, errors.As(err, &rerr) && rerr.Code == -32603 && !strings.Contains(err.Error(), "sensitive") && !strings.Contains(err.Error(), "token"), err)
}

func TestReverseRequestIDSpaceSeparationAndCancel(t *testing.T) {
	p := newSandboxPeer(t)
	p.open(t)

	// Outbound call id=2 receives an inbound reverse request ALSO carrying id=2.
	// The two ID spaces must not collide: the unsupported reverse request gets
	// rejected with -32601 while outbound id=2 receives its correlated result.
	done := make(chan error, 1)
	var outRes struct {
		ReverseRejected bool `json:"reverseRejected"`
		ReverseCode     int  `json:"reverseCode"`
	}
	go func() {
		_, err := p.c.Call(t.Context(), "fixture/reverseCollision", map[string]string{"reverseMethod": "fs/read_text_file"}, &outRes)
		done <- err
	}()
	ev := p.waitEvent(t, "fs/read_text_file")
	require.That(t, ev.Request != nil && ev.Request.Pending(), "expected pending reverse request")
	handled, err := RejectUnsupported(t.Context(), ev)
	require.That(t, handled && err == nil && !ev.Request.Pending(), handled, err)
	// Second reply attempt on the same reverse request must return ErrStale.
	require.That(t, errors.Is(ev.Request.Reject(t.Context(), -32601), ErrStale), "duplicate reverse reply allowed")
	require.NoError(t, <-done)
	require.That(t, outRes.ReverseRejected && outRes.ReverseCode == -32601, outRes)

	// Unadvertised elicitation/create must receive -32602 Invalid params per ACP v1.
	done2 := make(chan error, 1)
	var elicRes struct {
		ReverseRejected bool `json:"reverseRejected"`
		ReverseCode     int  `json:"reverseCode"`
	}
	go func() {
		_, err := p.c.Call(t.Context(), "fixture/reverseCollision", map[string]string{"reverseMethod": "elicitation/create"}, &elicRes)
		done2 <- err
	}()
	ev2 := p.waitEvent(t, "elicitation/create")
	handled, err = RejectUnsupported(t.Context(), ev2)
	require.That(t, handled && err == nil, handled, err)
	require.NoError(t, <-done2)
	require.That(t, elicRes.ReverseRejected && elicRes.ReverseCode == -32602, elicRes)
}

func TestCancelRequestNotificationInvalidatesPendingReverseRequest(t *testing.T) {
	p := newSandboxPeer(t)
	p.writeConfig(t, `{"reverseRequests":[{"id":"rev-pend-77","method":"terminal/create","params":{"command":"ls"},"cancelBeforeReply":true,"cancelAfterMs":20}]}`)
	p.open(t)

	var newRes struct {
		SessionID string `json:"sessionId"`
	}
	_, err := p.c.Call(t.Context(), "session/new", map[string]any{"cwd": p.cfg.Dir, "mcpServers": []any{}}, &newRes)
	require.NoError(t, err)

	promptDone := make(chan error, 1)
	go func() {
		var promptRes struct {
			StopReason string `json:"stopReason"`
		}
		_, callErr := p.c.CallStreamWritten(t.Context(), "session/prompt", map[string]any{
			"sessionId": newRes.SessionID,
			"prompt":    []map[string]string{{"type": "text", "text": "await pending cancel"}},
		}, &promptRes, nil)
		if callErr == nil && promptRes.StopReason != "end_turn" {
			callErr = fmt.Errorf("unexpected stopReason %q", promptRes.StopReason)
		}
		promptDone <- callErr
	}()

	// Receive reverse request and hold it unanswered until the fixture emits $/cancel_request.
	ev := p.waitEvent(t, "terminal/create")
	require.That(t, ev.Request != nil && ev.Request.MatchesID(json.RawMessage(`"rev-pend-77"`)) && ev.Request.Pending(), "reverse request not tracked")

	cancelEv := p.waitEvent(t, "$/cancel_request")
	require.That(t, strings.Contains(string(cancelEv.Params), `"rev-pend-77"`), string(cancelEv.Params))
	require.That(t, !ev.Request.Pending(), "$/cancel_request did not revoke pending request")

	// Late replies for the cancelled ID must fail locally with ErrStale without writing to wire.
	require.That(t, errors.Is(ev.Request.Reply(t.Context(), map[string]any{}), ErrStale), "replied to cancelled reverse request")
	require.That(t, errors.Is(ev.Request.Reject(t.Context(), -32601), ErrStale), "rejected cancelled reverse request")
	require.NoError(t, <-promptDone)

	// Subsequent RPCs must continue unimpeded, with zero unexpected wire replies recorded.
	var listRes struct {
		Sessions []any `json:"sessions"`
	}
	_, err = p.c.Call(t.Context(), "session/list", map[string]any{}, &listRes)
	require.That(t, err == nil && len(listRes.Sessions) == 1, err, listRes)
	require.That(t, p.countMethod(t, "reverse_cancelled") == 1 && p.countMethod(t, "unexpected_reverse_response") == 0, p.journalEntries(t))
}

func TestInterleavedCorrelationBackpressureAndNaturalExit(t *testing.T) {
	p := newSandboxPeer(t)
	p.open(t)

	// 1. Out-of-order / interleaved held requests and late response after caller cancel.
	errs := make(chan error, 8)
	for i := range 8 {
		barrier := make(chan struct{})
		go func() {
			var r struct {
				Value struct {
					N int `json:"n"`
				} `json:"value"`
			}
			_, e := p.c.CallWritten(t.Context(), "fixture/hold", map[string]int{"n": i}, &r, barrier)
			if e == nil && r.Value.N != i {
				e = fmt.Errorf("mismatched response %d != %d", r.Value.N, i)
			}
			errs <- e
		}()
		<-barrier
	}
	ctx, cancel := context.WithCancel(t.Context())
	written := make(chan struct{})
	timedOut := make(chan error, 1)
	go func() {
		_, e := p.c.CallWritten(ctx, "fixture/hold", map[string]int{"n": 99}, nil, written)
		timedOut <- e
	}()
	<-written
	cancel()
	e := <-timedOut
	require.That(t, errors.Is(e, ErrUnknown) && errors.Is(e, context.Canceled), e)

	_, err := p.c.Call(t.Context(), "fixture/release", nil, nil)
	require.NoError(t, err)
	for range 8 {
		require.NoError(t, <-errs)
	}

	// Pre-cancelled context before write reports written=false without ErrUnknown.
	w, err := p.c.Call(ctx, "fixture/hold", nil, nil)
	require.That(t, !w && errors.Is(err, context.Canceled) && !errors.Is(err, ErrUnknown), w, err)

	// 2. Natural exit drains queued events and final correlated reply cleanly.
	var final struct {
		Value string `json:"value"`
	}
	w, err = p.c.Call(t.Context(), "fixture/final", map[string]int{"events": 24}, &final)
	require.That(t, w && err == nil && final.Value == "last", w, err, final)
	count := 0
	for ev := range p.c.Events() {
		if ev.Method == "fixture/event" {
			count++
		}
	}
	require.That(t, count == 24 && errors.Is(p.c.Err(), ErrClosed), count, p.c.Err())

	// 3. Blocked stdin backpressure closes barrier and fails closed without hanging.
	pBlock := newSandboxPeer(t)
	pBlock.open(t)
	_, err = pBlock.c.Call(t.Context(), "fixture/blockStdin", nil, nil)
	require.NoError(t, err)
	shortCtx, shortCancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer shortCancel()
	barrier := make(chan struct{})
	w, err = pBlock.c.CallWritten(shortCtx, "fixture/hold", strings.Repeat("z", 4<<20), nil, barrier)
	select {
	case <-barrier:
	default:
		t.Fatal("write barrier remained open after blocked write")
	}
	require.That(t, !w && errors.Is(err, ErrUnknown), w, err)
	require.NoError(t, pBlock.c.Close())
}

func TestPartialWriteReportsUnknownAndClosesBarrier(t *testing.T) {
	p := newSandboxPeer(t)
	script := filepath.Join(p.root, "partial_acp.py")
	require.NoError(t, os.WriteFile(script, []byte(`#!/usr/bin/env python3
import json, os, sys, time
line = os.read(0, 4096).decode("utf-8").splitlines()[0]
req = json.loads(line)
resp = {"jsonrpc":"2.0","id":req["id"],"result":{"protocolVersion":1,"agentCapabilities":{},"agentInfo":{"name":"partial","version":"0"}}}
os.write(1, (json.dumps(resp) + "\n").encode("utf-8"))
# Read only a small prefix of the next large request, then close stdin to force a partial write (0 < n < len).
_ = os.read(0, 1024)
os.close(0)
time.sleep(0.5)
`), 0755))
	p.cfg.Bin = script
	p.open(t)

	barrier := make(chan struct{})
	st, err := p.c.CallStatusWritten(t.Context(), "session/prompt", map[string]string{
		"blob": strings.Repeat("p", 2<<20),
	}, nil, barrier)
	select {
	case <-barrier:
	default:
		t.Fatal("write barrier not closed on partial write")
	}
	require.That(t, st == WritePartial && errors.Is(err, ErrUnknown), "partial write must report WritePartial + ErrUnknown", st, err)

	// Subsequent pre-write failure on closed client must report WriteNone without ErrUnknown.
	stAfter, errAfter := p.c.CallStatusWritten(t.Context(), "session/list", nil, nil, nil)
	require.That(t, stAfter == WriteNone && errors.Is(errAfter, ErrClosed) && !errors.Is(errAfter, ErrUnknown), stAfter, errAfter)
}
