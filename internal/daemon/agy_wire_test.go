package daemon_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func fakeAgyScript(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	require.That(t, ok, "caller path")
	p := filepath.Join(filepath.Dir(file), "..", "..", "tests", "fake_agy_acp.py")
	_, err := os.Stat(p)
	require.NoError(t, err)
	return p
}

func startAgyFixture(t *testing.T, stateDir, root, cwd string, extra ...daemon.BackendConfig) (fixture, func()) {
	t.Helper()
	backends := append([]daemon.BackendConfig{{
		ID:      "agy",
		Driver:  "agy",
		Name:    "Antigravity CLI",
		Enabled: true,
		Bin:     fakeAgyScript(t),
		Root:    root,
	}}, extra...)
	f, srv := fixture{}.listen(t, daemon.Config{
		Token:          "secret",
		StateDir:       stateDir,
		Cwd:            cwd,
		BackendConfigs: backends,
		NoPlanUsage:    true,
	})
	closed := false
	stop := func() {
		if !closed {
			closed = true
			_ = f.s.Close()
			srv.Close()
		}
	}
	t.Cleanup(stop)
	return f, stop
}

func waitOpState(t *testing.T, c *wire, opID string, want func(proto.OperationStatus) bool) proto.OperationStatus {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var last proto.OperationStatus
	for time.Now().Before(deadline) {
		last = callResult[proto.OperationStatus](c, proto.MethodOperationsGet, proto.OperationRef{OperationID: opID})
		if want(last) {
			return last
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("operation %s did not reach expected state; last=%+v", opID, last)
	return last
}

func findRoute(t *testing.T, routes []proto.ModelRoute, backendID, modelID string) proto.ModelRoute {
	t.Helper()
	for _, r := range routes {
		if r.BackendID == backendID && r.Model == modelID {
			return r
		}
	}
	t.Fatalf("route (%s, %s) not found in %+v", backendID, modelID, routes)
	return proto.ModelRoute{}
}

func TestAgyWireLifecycleStreamingToolsAndPermissions(t *testing.T) {
	base := t.TempDir()
	stateDir := filepath.Join(base, "state")
	root := filepath.Join(base, ".gemini", "antigravity-cli")
	cwd := filepath.Join(base, "work")
	require.NoError(t, os.MkdirAll(cwd, 0o700))

	f, _ := startAgyFixture(t, stateDir, root, cwd)
	c := f.connect(t)

	// 1. Cold models preview returns AGY models without creating native sessions.
	pv := callResult[proto.ModelsPreviewResult](c, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: cwd})
	neon := findRoute(t, pv.Routes, "agy", "gemini-4-neon")
	flash := findRoute(t, pv.Routes, "agy", "gemini-4-flash")
	require.That(t, slices.Equal(neon.Thinking, []string{"low", "medium", "high", "xhigh"}), neon)
	require.That(t, slices.Equal(flash.Thinking, []string{"low", "high"}), flash)
	require.That(t, neon.Images && flash.Images, neon, flash)
	_, statErr := os.Stat(filepath.Join(root, "conversations"))
	require.That(t, os.IsNotExist(statErr), "models.preview must stay cold")

	// 2. Create a new AGY session.
	opened := callResult[proto.SessionOpened](c, proto.MethodSessionNew, proto.SessionNewParams{
		Cwd:      cwd,
		RouteID:  neon.RouteID,
		Thinking: "high",
	})
	h := opened.Session.Session
	require.That(t, opened.Session.Phase == proto.PhaseLive && opened.Session.Source == "agy", opened.Session)
	c.snapshot(h)

	// 3. Streaming turn: thinking + text + usage + fallback title + SQLite settlement.
	op1 := callResult[proto.OperationStatus](c, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: h, OperationID: "agy-op-1", RouteID: neon.RouteID, Thinking: "high", Text: "stream",
	})
	require.That(t, op1.State == "send_attempting", op1)
	st1 := waitOpState(t, c, "agy-op-1", func(s proto.OperationStatus) bool { return s.State == "completed" })
	require.That(t, st1.State == "completed", st1)
	snap := c.until(h, 3*time.Second, func(s proto.Snapshot) bool {
		if s.Meta.Busy {
			return false
		}
		for _, it := range s.Items {
			if it.Role == "assistant" && it.Text == "hello world!" && it.Thinking == "thinking-step" {
				return true
			}
		}
		return false
	})
	require.That(t, snap.Meta.NativeName == "Streamed Title", snap.Meta)

	// 4. Tool call turn + SQLite tool item projection (must also preserve Turn 2 user message).
	callResult[proto.OperationStatus](c, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: h, OperationID: "agy-op-2", RouteID: neon.RouteID, Thinking: "high", Text: "tool:run_command",
	})
	waitOpState(t, c, "agy-op-2", func(s proto.OperationStatus) bool { return s.State == "completed" })
	c.until(h, 3*time.Second, func(s proto.Snapshot) bool {
		var sawUser, sawTool, sawReply bool
		for _, it := range s.Items {
			if it.Role == "user" && it.Text == "tool:run_command" {
				sawUser = true
			}
			if it.Role == "tool" && it.ToolName == "run_command" && it.HasResult && strings.Contains(it.Text, "tool-output-ok") {
				sawTool = true
			}
			if it.Role == "assistant" && it.Text == "done-tool:run_command" {
				sawReply = true
			}
		}
		return !s.Meta.Busy && sawUser && sawTool && sawReply
	})

	// 5. Switch model + thinking level to gemini-4-flash / low (must also preserve Turn 3 user message).
	callResult[proto.OperationStatus](c, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: h, OperationID: "agy-op-3", RouteID: flash.RouteID, Thinking: "low", Text: "switched",
	})
	waitOpState(t, c, "agy-op-3", func(s proto.OperationStatus) bool { return s.State == "completed" })
	c.until(h, 3*time.Second, func(s proto.Snapshot) bool {
		var sawUser, sawReply bool
		for _, it := range s.Items {
			if it.Role == "user" && it.Text == "switched" {
				sawUser = true
			}
			if it.Role == "assistant" && it.Text == "reply:gemini-4-flash:low:switched" {
				sawReply = true
			}
		}
		return !s.Meta.Busy && sawUser && sawReply
	})

	// A sanitized prompt in native history must still cover its own preview.
	callResult[proto.OperationStatus](c, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: h, OperationID: "agy-normalized", RouteID: flash.RouteID, Thinking: "low", Text: "line\r\nbreak",
	})
	waitOpState(t, c, "agy-normalized", func(s proto.OperationStatus) bool { return s.State == "completed" })
	c.until(h, 3*time.Second, func(s proto.Snapshot) bool {
		var prompts, answers int
		for _, it := range s.Items {
			if it.Text == "line\nbreak" {
				prompts++
			}
			if it.Text == "reply:gemini-4-flash:low:line\nbreak" {
				answers++
			}
		}
		return !s.Meta.Busy && prompts == 1 && answers == 1
	})

	// 6. Safe one-time permission approval (allow_always stripped, offers TrustSession, manual by default).
	callResult[proto.OperationStatus](c, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: h, OperationID: "agy-op-4", RouteID: flash.RouteID, Thinking: "low", Text: "perm:run_command",
	})
	dlg := c.singleRouteDialog(h, 3*time.Second)
	require.That(t, dlg.Method == "select" && dlg.TrustSession, dlg)
	require.That(t, slices.Equal(dlg.Options, []string{"Allow once", "Reject once"}), dlg.Options)
	choice := "Allow once"
	epoch := dlg.BindingEpoch
	c.call(proto.MethodSessionDialog, proto.DialogResponse{
		Session: h, Dialog: dlg.ID, BindingEpoch: &epoch, Value: &choice,
	}, nil)
	waitOpState(t, c, "agy-op-4", func(s proto.OperationStatus) bool { return s.State == "completed" })
	c.until(h, 3*time.Second, func(s proto.Snapshot) bool {
		for _, it := range s.Items {
			if it.Role == "assistant" && it.Text == "perm-result:selected:opt-allow-once" {
				return !s.Meta.Busy
			}
		}
		return false
	})

	// 7. Image attachments (text+image and image-only) stream live and persist in SQLite + sidecars,
	// while invalid image headers and unsupported v1 capabilities are rejected explicitly.
	const wirePNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="
	wantImg := []view.Image{{MimeType: "image/png", Data: wirePNG}}
	callResult[proto.OperationStatus](c, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: h, OperationID: "agy-op-img-1", RouteID: flash.RouteID, Thinking: "low",
		Text: "describe screenshot", Images: wantImg,
	})
	waitOpState(t, c, "agy-op-img-1", func(s proto.OperationStatus) bool { return s.State == "completed" })
	c.until(h, 3*time.Second, func(s proto.Snapshot) bool {
		var sawUserImg, sawImgReply bool
		for _, it := range s.Items {
			if it.Role == "user" && it.Text == "describe screenshot" && slices.Equal(it.Images, wantImg) {
				sawUserImg = true
			}
			if it.Role == "assistant" && it.Text == "reply:gemini-4-flash:low:describe screenshot:images=1" {
				sawImgReply = true
			}
		}
		return !s.Meta.Busy && sawUserImg && sawImgReply
	})

	// Image-only turn (empty text) must also settle and reconcile live preview without dropping the user message.
	callResult[proto.OperationStatus](c, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: h, OperationID: "agy-op-img-only", RouteID: flash.RouteID, Thinking: "low",
		Images: wantImg,
	})
	waitOpState(t, c, "agy-op-img-only", func(s proto.OperationStatus) bool { return s.State == "completed" })
	c.until(h, 3*time.Second, func(s proto.Snapshot) bool {
		var imgOnlyUsers, imgOnlyReplies int
		for _, it := range s.Items {
			if it.Role == "user" && it.Text == "" && slices.Equal(it.Images, wantImg) {
				imgOnlyUsers++
			}
			if it.Role == "assistant" && it.Text == "reply:gemini-4-flash:low::images=1" {
				imgOnlyReplies++
			}
		}
		return !s.Meta.Busy && imgOnlyUsers == 1 && imgOnlyReplies == 1
	})

	// Magic-mismatched or SVG image payloads settle as not_accepted without wedging subsequent turns.
	for _, bad := range []struct {
		op  string
		img view.Image
	}{
		{"agy-bad-img-magic", view.Image{MimeType: "image/png", Data: "AQID"}},
		{"agy-bad-img-svg", view.Image{MimeType: "image/svg+xml", Data: "PHN2Zy8+"}},
	} {
		callResult[proto.OperationStatus](c, proto.MethodSessionSubmit, proto.SubmitParams{
			Session: h, OperationID: bad.op, RouteID: flash.RouteID, Thinking: "low", Text: "nope",
			Images: []view.Image{bad.img},
		})
		stBadImg := waitOpState(t, c, bad.op, func(s proto.OperationStatus) bool { return s.State == "failed" })
		require.That(t, stBadImg.Reason == "not_accepted", stBadImg)
	}

	// Cold reopen after closing active writer preserves persisted user images.
	c.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: h}, nil)
	c.until(h, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Phase == proto.PhaseCold })
	reopened := callResult[proto.SessionOpened](c, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: opened.Session.LogicalID})
	h = reopened.Session.Session
	coldSnap := c.snapshot(h)
	var coldImgUsers int
	for _, it := range coldSnap.Items {
		if it.Role == "user" && slices.Equal(it.Images, wantImg) {
			coldImgUsers++
		}
	}
	require.That(t, coldImgUsers == 2, coldSnap.Items)

	errCompact := c.wait(c.send(proto.MethodSessionCompact, proto.CompactParams{Session: h}), nil)
	require.That(t, errCompact != nil, "compact must be rejected")
}

func TestAgyWireOverlapTool(t *testing.T) {
	base := t.TempDir()
	state, root, cwd := filepath.Join(base, "state"), filepath.Join(base, ".gemini", "antigravity-cli"), filepath.Join(base, "work")
	require.NoError(t, os.MkdirAll(cwd, 0o700))
	f, stop := startAgyFixture(t, state, root, cwd)
	c := f.connect(t)
	pv := callResult[proto.ModelsPreviewResult](c, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: cwd})
	route := findRoute(t, pv.Routes, "agy", "gemini-4-neon").RouteID
	opened := callResult[proto.SessionOpened](c, proto.MethodSessionNew, proto.SessionNewParams{Cwd: cwd, RouteID: route, Thinking: "high"})
	h := opened.Session.Session
	c.snapshot(h)

	gate := filepath.Join(base, "gate")
	first, second := "overlap:tool", "overlap:finish:"+gate
	submit := func(id, text string) {
		callResult[proto.OperationStatus](c, proto.MethodSessionSubmit, proto.SubmitParams{
			Session: h, OperationID: id, RouteID: route, Thinking: "high", Text: text,
		})
	}
	submit("tool-a", first)
	c.until(h, 3*time.Second, func(s proto.Snapshot) bool {
		return s.Meta.Busy && len(s.Items) == 2 && s.Items[1].ToolID == "X" && s.Items[1].Running && !s.Items[1].HasResult
	})
	submit("tool-b", second)
	completed := func(it view.Item) bool {
		return it.Role == "tool" && it.HasResult && strings.Contains(it.Text, "tool-output-ok")
	}
	check := func(stage string, s proto.Snapshot, size int) {
		items := s.Items
		var args map[string]string
		if len(items) != size || items[0].Role != "user" || items[0].Text != first ||
			!completed(items[1]) || items[1].Running || items[1].Error || items[1].ToolID != "X" || items[1].ToolName != "run_command" ||
			json.Unmarshal(items[1].Arguments, &args) != nil || args["command"] != "echo ok" ||
			items[2].Role != "user" || items[2].Text != second ||
			(size == 4 && (items[3].Role != "assistant" || items[3].Text != "done-tool:X")) {
			t.Errorf("%s: want user A, completed tool X, user B and any final reply; got %+v", stage, items)
		}
	}
	live := c.until(h, 3*time.Second, func(s proto.Snapshot) bool {
		return s.Meta.Busy && slices.ContainsFunc(s.Items, completed)
	})
	check("live", live, 3)
	require.NoError(t, os.WriteFile(gate, nil, 0o600))
	stable := c.until(h, 5*time.Second, func(s proto.Snapshot) bool {
		return !s.Meta.Busy && slices.ContainsFunc(s.Items, completed)
	})
	check("stable", stable, 4)
	_ = c.c.CloseNow()
	stop()

	cold, _ := startAgyFixture(t, state, root, cwd)
	cc := cold.connect(t)
	reopened := callResult[proto.SessionOpened](cc, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: opened.Session.LogicalID})
	require.That(t, reopened.Session.Phase == proto.PhaseCold, reopened.Session)
	check("cold", cc.snapshot(reopened.Session.Session), 4)
}

func newAgyDelegate(t *testing.T, cwd string) delegateControl {
	t.Helper()
	e := edgeBackendFixture(t, func(cfg *daemon.Config) {
		cfg.BackendConfigs = append(cfg.BackendConfigs, daemon.BackendConfig{
			ID: "agy", Driver: "agy", Enabled: true, Bin: fakeAgyScript(t), Root: filepath.Join(t.TempDir(), ".gemini", "antigravity-cli"),
		})
		cfg.Delegates = map[string]daemon.DelegateProfile{
			"stream": {Backend: "agy", Model: "gemini-4-neon", Description: "Stream a reply"},
		}
	})
	if cwd == "" {
		cwd = e.root
	}
	parent := callResult[proto.SessionOpened](e.w, proto.MethodSessionNew, proto.SessionNewParams{Cwd: cwd, RouteID: e.pi}).Session
	e.submit(parent.Session, e.pi, "initial", "/fixture-hold", "accepted")
	pid, _ := e.piCalls(t)
	return delegateControl{e, parent.Session, piMCP(t, e.fixture, pid).connect(t)}
}

func TestAgyDelegateInterruptDuringUserRequest(t *testing.T) {
	control := newAgyDelegate(t, "")
	e := control.edgeFixture
	op := control.dispatch(t, "create_subagent", map[string]string{
		"profile": "stream", "title": "Worker", "prompt": "hold:" + filepath.Join(e.root, "worker"),
	})
	child := callResult[proto.SessionOpened](e.w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: op.LogicalID})
	gate := filepath.Join(e.root, "user")
	e.submit(child.Session.Session, op.RouteID, "user", "hold:"+gate, "send_attempting")

	// AGY cancels the whole session, even when only one prompt is targeted.
	target := map[string]string{"logicalId": op.LogicalID, "operationId": op.OperationID}
	res := control.tool(t, "interrupt_subagent", target, true)
	require.That(t, strings.Contains(stringify(res.Content), "writer_busy"), res.Content)
	writeJSON(t, gate, true)
	e.await(t, "user", "completed")
	control.tool(t, "interrupt_subagent", target, false)
	stopped := e.await(t, op.OperationID, "failed")
	require.That(t, stopped.Reason == "interrupted", stopped)

	// The user's concurrent request was stored as a steer, but ran independently.
	// Even after both settle the earlier dispatch cannot authorize archiving it.
	check := func() {
		t.Helper()
		res := control.tool(t, "archive_subagent", target, true)
		require.That(t, strings.Contains(stringify(res.Content), "stale_operation"), res.Content)
	}
	check()
	require.That(t, !e.w.snapshot(child.Session.Session).Meta.Hidden)
	parent := e.awaitPublished(t, control.parent).LogicalID
	e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: control.parent}, nil)
	e.await(t, "initial", "failed")
	control.restartParent(t, parent)
	check()
}

func TestAgyWireOverlapAbortCrashAndColdReopen(t *testing.T) {
	base := t.TempDir()
	stateDir := filepath.Join(base, "state")
	root := filepath.Join(base, ".gemini", "antigravity-cli")
	cwd := filepath.Join(base, "work")
	require.NoError(t, os.MkdirAll(cwd, 0o700))

	promptTrace := filepath.Join(base, "prompt-trace.jsonl")
	t.Setenv("FAKE_AGY_TRACE_FILE", promptTrace)
	f1, stop1 := startAgyFixture(t, stateDir, root, cwd)
	c1 := f1.connect(t)

	pv := callResult[proto.ModelsPreviewResult](c1, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: cwd})
	neon := findRoute(t, pv.Routes, "agy", "gemini-4-neon")

	opened := callResult[proto.SessionOpened](c1, proto.MethodSessionNew, proto.SessionNewParams{
		Cwd: cwd, RouteID: neon.RouteID, Thinking: "high",
	})
	h := opened.Session.Session
	logicalID := opened.Session.LogicalID
	c1.snapshot(h)

	// 1. The second prompt releases the first RPC, but its own verdict stays gated.
	first := proto.SubmitParams{Session: h, OperationID: "q-op-1", RouteID: neon.RouteID, Thinking: "high", Text: "overlap:start"}
	gate := filepath.Join(base, "gate")
	second := proto.SubmitParams{Session: h, OperationID: "q-op-2", RouteID: neon.RouteID, Thinking: "high", Text: "usage-hold:" + gate}
	op1 := callResult[proto.OperationStatus](c1, proto.MethodSessionSubmit, first)
	require.That(t, op1.State == "send_attempting", op1)
	live := c1.until(h, 3*time.Second, func(s proto.Snapshot) bool {
		return len(s.Items) == 2 && s.Items[1].Text == "awaiting another prompt"
	})
	require.That(t, live.Meta.Busy && live.Meta.Working.Active && live.Items[0].Role == "user" &&
		live.Items[0].Text == first.Text && live.Items[0].OperationID == first.OperationID && live.Items[1].Role == "assistant", live)
	mismatch := second
	mismatch.OperationID, mismatch.Thinking = "wrong-thinking", "low"
	errMismatch := c1.wait(c1.send(proto.MethodSessionSubmit, mismatch), nil)
	require.That(t, errMismatch != nil && errMismatch.Code == proto.CodeUnavailable && errMismatch.Reason == "active_route_mismatch", errMismatch)
	c1.fails(proto.CodeNotFound, proto.MethodOperationsGet, proto.OperationRef{OperationID: mismatch.OperationID})

	checkPrompts := func(cancels int, want ...string) {
		t.Helper()
		raw, err := os.ReadFile(promptTrace)
		require.NoError(t, err)
		var got []string
		var sid string
		var stops int
		for _, line := range bytes.Split(bytes.TrimSpace(raw), []byte("\n")) {
			var entry struct {
				Event  string
				Params struct {
					SessionID string
					Prompt    []struct{ Type, Text string }
				}
			}
			require.NoError(t, json.Unmarshal(line, &entry))
			if entry.Event == "session/cancel" {
				require.That(t, sid != "" && entry.Params.SessionID == sid, entry)
				stops++
			}
			if entry.Event == "session/prompt" {
				if sid == "" {
					sid = entry.Params.SessionID
				}
				require.That(t, sid != "" && entry.Params.SessionID == sid, entry)
				blocks := entry.Params.Prompt
				require.That(t, len(blocks) == 1 && blocks[0].Type == "text", blocks)
				got = append(got, blocks[0].Text)
			}
		}
		require.That(t, slices.Equal(got, want) && stops == cancels, got, want, stops, cancels)
	}
	checkPrompts(0, first.Text)
	op2 := callResult[proto.OperationStatus](c1, proto.MethodSessionSubmit, second)
	require.That(t, op2.State == "send_attempting", op2)
	done := waitOpState(t, c1, first.OperationID, func(s proto.OperationStatus) bool { return s.State == "completed" })
	require.That(t, done.Seq > op1.Seq, done)
	held := c1.until(h, 3*time.Second, func(s proto.Snapshot) bool {
		return s.Meta.Working.Input == 30 && s.Meta.Working.Output == 10 &&
			len(s.Items) >= 2 && s.Items[len(s.Items)-1].Text == "waiting..."
	})
	require.That(t, held.Meta.Busy && held.Meta.Working.Active && held.Meta.Working.Started.Equal(live.Meta.Working.Started) &&
		held.Items[len(held.Items)-2].Text == second.Text && held.Items[len(held.Items)-2].OperationID == second.OperationID &&
		slices.Equal(held.Meta.PendingOperations, []proto.OperationStatus{op2}), held)
	epoch := held.Meta.BindingEpoch
	stale := c1.wait(c1.send(proto.MethodSessionAbort, proto.SessionRef{Session: h, BindingEpoch: &epoch, Operation: first.OperationID}), nil)
	require.That(t, stale != nil && stale.Reason == "stale_operation", stale)
	require.That(t, callResult[proto.OperationStatus](c1, proto.MethodSessionSubmit, first) == done)
	require.That(t, callResult[proto.OperationStatus](c1, proto.MethodSessionSubmit, second) == op2)
	checkPrompts(0, first.Text, second.Text)
	require.NoError(t, os.WriteFile(gate, []byte("go"), 0o600))
	done2 := waitOpState(t, c1, second.OperationID, func(s proto.OperationStatus) bool { return s.State == "completed" })
	require.That(t, done2.Seq > op2.Seq && callResult[proto.OperationStatus](c1, proto.MethodSessionSubmit, second) == done2, done2)
	final := c1.until(h, 3*time.Second, func(s proto.Snapshot) bool {
		return !s.Meta.Busy && len(s.Items) == 4 && s.Meta.MessageCount == 4 && s.Items[3].Text == "released:gemini-4-neon:high"
	})
	require.That(t, final.Items[0].Text == first.Text && final.Items[1].Text == "awaiting another prompt" &&
		final.Items[2].Role == "user" && final.Items[2].Text == second.Text && final.Items[3].Role == "assistant", final.Items)
	require.That(t, !final.Meta.Working.Active && final.Meta.Working.Input == 30 && final.Meta.Working.Output == 10 &&
		len(final.Meta.PendingOperations) == 0, final.Meta)

	// 2. A rejected injection must leave the active request live and stoppable.
	// Use a distinct prompt so the latest native preview differs from the title.
	active := first
	active.OperationID, active.Text = "q-op-abort", "hold:"+filepath.Join(base, "abort-gate")
	start := callResult[proto.OperationStatus](c1, proto.MethodSessionSubmit, active)
	require.That(t, start.State == "send_attempting", start)
	c1.until(h, 3*time.Second, func(s proto.Snapshot) bool {
		n := len(s.Items)
		return n >= 2 && s.Items[n-2].Text == active.Text && s.Items[n-1].Text == "waiting..."
	})
	rejected := second
	rejected.OperationID, rejected.Text = "rejected", "reject-pre"
	attempt := callResult[proto.OperationStatus](c1, proto.MethodSessionSubmit, rejected)
	require.That(t, attempt.State == "send_attempting", attempt)
	failed := waitOpState(t, c1, rejected.OperationID, func(s proto.OperationStatus) bool { return s.State == "failed" })
	require.That(t, failed.NotDelivered && failed.Reason == "not_accepted" && failed.Seq > attempt.Seq, failed)
	require.That(t, callResult[proto.OperationStatus](c1, proto.MethodSessionSubmit, rejected) == failed)
	snapBusy := c1.snapshot(h)
	require.That(t, snapBusy.Meta.Busy && snapBusy.Meta.Working.Active &&
		slices.Equal(snapBusy.Meta.PendingOperations, []proto.OperationStatus{start}), snapBusy.Meta)
	c1.call(proto.MethodSessionAbort, proto.SessionRef{Session: h, BindingEpoch: &epoch, Operation: active.OperationID}, nil)
	stAbort := waitOpState(t, c1, active.OperationID, func(s proto.OperationStatus) bool { return s.State == "failed" })
	require.That(t, stAbort.Reason == "interrupted" && stAbort.Seq > start.Seq, stAbort)
	c1.until(h, 3*time.Second, func(s proto.Snapshot) bool {
		return !s.Meta.Busy && !s.Meta.Working.Active && len(s.Meta.PendingOperations) == 0
	})
	checkPrompts(1, first.Text, second.Text, active.Text, rejected.Text)

	// 3. Shutdown Server #1 and start Server #2 -> cold discovery, cold history read, then live resume!
	_ = c1.c.CloseNow()
	stop1()

	trace := filepath.Join(base, "cold-trace")
	t.Setenv("FAKE_AGY_TRACE_FILE", trace)
	f2, _ := startAgyFixture(t, stateDir, root, cwd)
	c2 := f2.connect(t)

	// The native preview now describes a later turn. Both idle lists must
	// show the same first input as the opened session without starting a writer.
	query := proto.SessionsListParams{Indexed: true, LogicalIDs: []string{logicalID}}
	page := callResult[proto.SessionsListResult](c2, proto.MethodSessionsList, query)
	require.That(t, page.TitlesPending, page)
	for page.TitlesPending {
		for !hasEvent(c2.events, proto.EventSessionsChanged) {
			c2.read()
		}
		c2.events = nil
		page = callResult[proto.SessionsListResult](c2, proto.MethodSessionsList, query)
	}
	require.That(t, len(page.Sessions) == 1 && page.Sessions[0].Session == "" && page.Sessions[0].NativeName == "" && page.Sessions[0].FirstMessage == first.Text, page)
	_, err := os.Stat(trace)
	require.That(t, os.IsNotExist(err), "title hydration launched a writer", err)

	list := callResult[proto.SessionsListResult](c2, proto.MethodSessionsList, proto.SessionsListParams{})
	var found bool
	for _, s := range list.Sessions {
		if s.LogicalID == logicalID {
			found = true
			require.That(t, s.Source == "agy" && s.Session == "" && s.NativeName == "" && s.FirstMessage == page.Sessions[0].FirstMessage, s)
		}
	}
	require.That(t, found, list.Sessions)

	reopened := callResult[proto.SessionOpened](c2, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: logicalID})
	require.That(t, reopened.Session.Phase == proto.PhaseCold, reopened.Session)
	h2 := reopened.Session.Session
	snapCold := c2.snapshot(h2)
	require.That(t, snapCold.Meta.Title == page.Sessions[0].FirstMessage, snapCold.Meta.Title, page.Sessions[0])
	var hasPrior bool
	for _, it := range snapCold.Items {
		if it.Role == "assistant" && it.Text == "released:gemini-4-neon:high" {
			hasPrior = true
		}
	}
	require.That(t, hasPrior, snapCold.Items)

	// Submit on cold reopened session -> resumes exact native session and appends new turn.
	pv2 := callResult[proto.ModelsPreviewResult](c2, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: cwd})
	neon2 := findRoute(t, pv2.Routes, "agy", "gemini-4-neon")
	callResult[proto.OperationStatus](c2, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: h2, OperationID: "q-op-resumed", RouteID: neon2.RouteID, Thinking: "high", Text: "after-reopen",
	})
	waitOpState(t, c2, "q-op-resumed", func(s proto.OperationStatus) bool { return s.State == "completed" })
	c2.until(h2, 3*time.Second, func(s proto.Snapshot) bool {
		for _, it := range s.Items {
			if it.Role == "assistant" && it.Text == "reply:gemini-4-neon:high:after-reopen" {
				return !s.Meta.Busy
			}
		}
		return false
	})

	// 4. Mid-turn crash -> operation becomes unknown (never auto-resent).
	callResult[proto.OperationStatus](c2, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: h2, OperationID: "q-op-crash", RouteID: neon2.RouteID, Thinking: "high", Text: "crash",
	})
	stCrash := waitOpState(t, c2, "q-op-crash", func(s proto.OperationStatus) bool { return s.State == "unknown" })
	require.That(t, stCrash.State == "unknown", stCrash)
}

func TestAgyWireEOFAndBrokenDBDoNotCorruptSettledOutcome(t *testing.T) {
	base := t.TempDir()
	stateDir := filepath.Join(base, "state")
	root := filepath.Join(base, ".gemini", "antigravity-cli")
	cwd := filepath.Join(base, "work")
	require.NoError(t, os.MkdirAll(cwd, 0o700))

	f, _ := startAgyFixture(t, stateDir, root, cwd)
	c := f.connect(t)
	pv := callResult[proto.ModelsPreviewResult](c, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: cwd})
	neon := findRoute(t, pv.Routes, "agy", "gemini-4-neon")

	// 1. Subprocess exits immediately after sending end_turn: EOF must NOT
	// overwrite the settled completed outcome with unknown/writer_closed.
	opened1 := callResult[proto.SessionOpened](c, proto.MethodSessionNew, proto.SessionNewParams{
		Cwd: cwd, RouteID: neon.RouteID, Thinking: "high",
	})
	h1 := opened1.Session.Session
	c.snapshot(h1)
	callResult[proto.OperationStatus](c, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: h1, OperationID: "op-eof-after-reply", RouteID: neon.RouteID, Thinking: "high", Text: "exit-after-reply",
	})
	st1 := waitOpState(t, c, "op-eof-after-reply", func(s proto.OperationStatus) bool {
		return s.State == "completed" || s.State == "unknown" || s.State == "failed"
	})
	require.That(t, st1.State == "completed", st1)

	// 2. Native SQLite DB corrupted right before end_turn: settlement must still
	// succeed independently of history refresh.
	opened2 := callResult[proto.SessionOpened](c, proto.MethodSessionNew, proto.SessionNewParams{
		Cwd: cwd, RouteID: neon.RouteID, Thinking: "high",
	})
	h2 := opened2.Session.Session
	c.snapshot(h2)
	callResult[proto.OperationStatus](c, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: h2, OperationID: "op-broken-db", RouteID: neon.RouteID, Thinking: "high", Text: "corrupt-db-after-reply",
	})
	st2 := waitOpState(t, c, "op-broken-db", func(s proto.OperationStatus) bool {
		return s.State == "completed" || s.State == "unknown" || s.State == "failed"
	})
	require.That(t, st2.State == "completed", st2)
}

func TestAgyWireMultiBackendIsolationAndDoctor(t *testing.T) {
	base := t.TempDir()
	stateDir := filepath.Join(base, "state")
	agyRoot := filepath.Join(base, ".gemini", "antigravity-cli")
	piRoot := filepath.Join(base, "pi-agent")
	cwd := filepath.Join(base, "work")
	for _, p := range []string{cwd, piRoot} {
		require.NoError(t, os.MkdirAll(p, 0o700))
	}
	writeTransferModels(t, piRoot, 65536)

	piBin := fixtureScript(t, "testdata/handoff_pi.py")
	f, _ := startAgyFixture(t, stateDir, agyRoot, cwd, daemon.BackendConfig{
		ID:      "pi",
		Driver:  "pi",
		Name:    "Pi",
		Enabled: true,
		Bin:     piBin,
		Root:    piRoot,
	})
	c := f.connect(t)

	pv := callResult[proto.ModelsPreviewResult](c, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: cwd})
	agyRoute := findRoute(t, pv.Routes, "agy", "gemini-4-neon")
	var piRoute proto.ModelRoute
	for _, r := range pv.Routes {
		if r.BackendID == "pi" {
			piRoute = r
			break
		}
	}
	require.That(t, piRoute.RouteID != "", pv.Routes)

	opened := callResult[proto.SessionOpened](c, proto.MethodSessionNew, proto.SessionNewParams{
		Cwd: cwd, RouteID: agyRoute.RouteID, Thinking: "high",
	})
	h := opened.Session.Session
	c.snapshot(h)
	callResult[proto.OperationStatus](c, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: h, OperationID: "iso-op-1", RouteID: agyRoute.RouteID, Thinking: "high", Text: "hello-iso",
		Images: []view.Image{{MimeType: "image/png", Data: "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="}},
	})
	waitOpState(t, c, "iso-op-1", func(s proto.OperationStatus) bool { return s.State == "completed" })

	// Cross-backend submit to AGY session using Pi route must be rejected with handoff_required.
	errCross := c.wait(c.send(proto.MethodSessionSubmit, proto.SubmitParams{
		Session: h, OperationID: "iso-cross", RouteID: piRoute.RouteID, Text: "cross",
	}), nil)
	require.That(t, errCross != nil && strings.Contains(errCross.Error(), proto.HandoffRequired), errCross)

	// Read-only handoff from AGY to Pi prepares sanitized Markdown draft without mutating source or copying image bytes.
	handoff := callResult[proto.SessionHandoffResult](c, proto.MethodSessionHandoff, proto.SessionHandoffParams{
		Session: h, TargetBackend: "pi",
	})
	require.That(t, strings.Contains(handoff.Text, "hello-iso") &&
		strings.Contains(handoff.Text, "reply:gemini-4-neon:high:hello-iso:images=1") &&
		!strings.Contains(handoff.Text, "iVBORw0KGgo"), handoff.Text)

	// CheckBackends reports healthy CLI root and rejects Desktop store root.
	desktopRoot := filepath.Join(base, ".gemini", "antigravity")
	checks, err := daemon.CheckBackends(daemon.FileConfig{
		Backends: []daemon.BackendConfig{
			{ID: "agy", Driver: "agy", Enabled: true, Bin: fakeAgyScript(t), Root: agyRoot},
			{ID: "agy-desk", Driver: "agy", Enabled: true, Bin: fakeAgyScript(t), Root: desktopRoot},
		},
	})
	require.NoError(t, err)
	require.That(t, len(checks) == 2, checks)
	require.That(t, checks[0].ID == "agy" && checks[0].Available, checks[0])
	require.That(t, checks[1].ID == "agy-desk" && !checks[1].Available && strings.Contains(checks[1].Reason, "desktop"), checks[1])
}

func TestAgyDirectoryTrustWire(t *testing.T) {
	base := t.TempDir()
	stateDir := filepath.Join(base, "state")
	root := filepath.Join(base, ".gemini", "antigravity-cli")
	cwd := filepath.Join(base, "work")
	child := filepath.Join(cwd, "child")
	traceFile := filepath.Join(base, "agy-trust-trace.jsonl")
	for _, p := range []string{stateDir, cwd, child} {
		require.NoError(t, os.MkdirAll(p, 0o700))
	}
	t.Setenv("FAKE_AGY_TRACE_FILE", traceFile)
	cfgPath := filepath.Join(stateDir, proto.DaemonConfigFile)

	f1, stop1 := startAgyFixture(t, stateDir, root, cwd)
	t.Cleanup(func() {
		if !t.Failed() {
			return
		}
		// A writer_unavailable receipt does not say how far resume got.
		// Report only fixture milestones, never request bodies or paths.
		raw, _ := os.ReadFile(traceFile)
		var events []string
		for line := range bytes.Lines(raw) {
			var row struct{ Event string }
			if json.Unmarshal(line, &row) == nil {
				switch row.Event {
				case "start", "initialize", "session/new", "session/resume", "session/prompt":
					events = append(events, row.Event)
				}
			}
		}
		t.Log("ACP lifecycle:", events)
	})
	c := f1.connect(t)

	pv := callResult[proto.ModelsPreviewResult](c, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: cwd})
	neon := findRoute(t, pv.Routes, "agy", "gemini-4-neon")
	flash := findRoute(t, pv.Routes, "agy", "gemini-4-flash")
	opened := callResult[proto.SessionOpened](c, proto.MethodSessionNew, proto.SessionNewParams{
		Cwd: cwd, RouteID: neon.RouteID, Thinking: "high",
	})
	h := opened.Session.Session
	logicalID := opened.Session.LogicalID
	c.snapshot(h)

	submit := func(w *wire, sess, op, route, thinking, text string) {
		t.Helper()
		callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, proto.SubmitParams{
			Session: sess, OperationID: op, RouteID: route, Thinking: thinking, Text: text,
		})
	}
	waitDone := func(w *wire, op string) {
		t.Helper()
		waitOpState(t, w, op, func(s proto.OperationStatus) bool { return s.State == "completed" })
	}
	waitAssistantCount := func(w *wire, sess, text string, want int) {
		t.Helper()
		w.until(sess, 5*time.Second, func(s proto.Snapshot) bool {
			if s.Meta.Busy {
				return false
			}
			n := 0
			for _, it := range s.Items {
				if it.Role == "assistant" && it.Text == text {
					n++
				}
			}
			return n == want
		})
	}
	waitAssistant := func(w *wire, sess, text string) {
		t.Helper()
		waitAssistantCount(w, sess, text, 1)
	}

	// 1. Default manual approval: selecting "Allow once" does NOT grant session trust,
	// so the second permission in the same turn still prompts manually.
	submit(c, h, "trust-op-manual", neon.RouteID, "high", "perm-seq:2")
	d1 := c.singleRouteDialog(h, 3*time.Second)
	require.That(t, d1.Method == "select" && d1.TrustSession, d1)
	require.That(t, slices.Equal(d1.Options, []string{"Allow once", "Reject once"}), d1.Options)

	// Invalid / forged trust responses must be rejected without consuming d1.
	allowOnce := "Allow once"
	wrongEpoch := d1.BindingEpoch + 1
	c.fails(proto.CodeUnavailable, proto.MethodSessionDialog, proto.DialogResponse{
		Session: h, Dialog: d1.ID, BindingEpoch: &wrongEpoch, TrustSession: true,
	})
	for _, bad := range []proto.DialogResponse{
		{Value: &allowOnce, TrustSession: true},
		{Cancelled: true, TrustSession: true},
	} {
		bad.Session, bad.Dialog, bad.BindingEpoch = h, d1.ID, &d1.BindingEpoch
		c.fails(proto.CodeBadRequest, proto.MethodSessionDialog, bad)
	}
	c.call(proto.MethodSessionDialog, proto.DialogResponse{
		Session: h, Dialog: d1.ID, BindingEpoch: &d1.BindingEpoch, Value: &allowOnce,
	}, nil)

	// Second permission still prompts manually; now explicitly grant in-memory session trust.
	d2 := c.until(h, 3*time.Second, func(s proto.Snapshot) bool {
		return len(s.Meta.Dialogs) == 1 && s.Meta.Dialogs[0].ID != d1.ID
	}).Meta.Dialogs[0]
	require.That(t, d2.Method == "select" && d2.TrustSession, d2)
	c.call(proto.MethodSessionDialog, proto.DialogResponse{
		Session: h, Dialog: d2.ID, BindingEpoch: &d2.BindingEpoch, TrustSession: true,
	}, nil)
	waitDone(c, "trust-op-manual")
	waitAssistant(c, h, "perm-seq-result:selected:opt-allow-once,selected:opt-allow-once")

	// Session trust is strictly in-memory and must NOT persist to mogud.json.
	savedCfg, err := daemon.LoadConfig(stateDir)
	require.NoError(t, err)
	require.That(t, !savedCfg.TrustAll && len(savedCfg.TrustedDirectories) == 0 && len(savedCfg.BackendTrust) == 0, savedCfg)

	// 2. Subsequent multi-permission turn auto-approves strictly with opt-allow-once,
	//    and survives closing the writer and resuming this logical session in the same daemon.
	submit(c, h, "trust-op-auto-seq", neon.RouteID, "high", "perm-seq:3")
	waitDone(c, "trust-op-auto-seq")
	waitAssistant(c, h, "perm-seq-result:selected:opt-allow-once,selected:opt-allow-once,selected:opt-allow-once")

	c.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: h}, nil)
	submit(c, h, "trust-op-after-close", neon.RouteID, "high", "perm:run_command")
	waitDone(c, "trust-op-after-close")
	waitAssistantCount(c, h, "perm-result:selected:opt-allow-once", 1)

	// 3. Ambiguous multi-allow_once permission stays manual even when the session is trusted.
	submit(c, h, "trust-op-multi", neon.RouteID, "high", "perm-multi-allow")
	dm := c.singleRouteDialog(h, 3*time.Second)
	require.That(t, dm.Method == "select" && !dm.TrustSession, dm)
	c.fails(proto.CodeBadRequest, proto.MethodSessionDialog, proto.DialogResponse{
		Session: h, Dialog: dm.ID, BindingEpoch: &dm.BindingEpoch, TrustSession: true,
	})
	pickSandbox := "Allow once (sandbox)"
	c.call(proto.MethodSessionDialog, proto.DialogResponse{
		Session: h, Dialog: dm.ID, BindingEpoch: &dm.BindingEpoch, Value: &pickSandbox,
	}, nil)
	waitDone(c, "trust-op-multi")
	waitAssistant(c, h, "perm-result:selected:opt-allow-sandbox")

	// 4. Lifecycle gates under active trust:
	// 4a. Scene A (non-blocking large permission during set_config_option) must be
	// cancelled rather than misattributed to the upcoming session/prompt.
	writeJSON(t, cfgPath, map[string]any{
		"backendTrust": map[string]any{"agy": map[string]any{"trustedDirectories": []string{cwd}}},
	})
	t.Setenv("FAKE_AGY_PERM_DURING_SET_CONFIG", "nonblocking")
	preOpened := callResult[proto.SessionOpened](c, proto.MethodSessionNew, proto.SessionNewParams{
		Cwd: cwd, RouteID: neon.RouteID, Thinking: "high",
	})
	hPre := preOpened.Session.Session
	c.snapshot(hPre)
	submit(c, hPre, "trust-op-pre-prompt", flash.RouteID, "low", "after-model-switch")
	waitDone(c, "trust-op-pre-prompt")
	waitAssistant(c, hPre, "reply:gemini-4-flash:low:after-model-switch")
	c.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: hPre}, nil)
	t.Setenv("FAKE_AGY_PERM_DURING_SET_CONFIG", "")

	// 4b. Permission arriving after session.abort (session/cancel sent) must be cancelled.
	submit(c, h, "trust-op-post-cancel", flash.RouteID, "low", "perm-after-cancel:now")
	busySnap := c.until(h, 3*time.Second, func(s proto.Snapshot) bool {
		if !s.Meta.Busy {
			return false
		}
		for _, it := range s.Items {
			if it.Role == "assistant" && strings.Contains(it.Text, "armed") {
				return true
			}
		}
		return false
	})
	abortEpoch := busySnap.Meta.BindingEpoch
	c.call(proto.MethodSessionAbort, proto.SessionRef{Session: h, BindingEpoch: &abortEpoch}, nil)
	stAbort := waitOpState(t, c, "trust-op-post-cancel", func(s proto.OperationStatus) bool { return s.State == "failed" })
	require.That(t, stAbort.Reason == "interrupted", stAbort)

	// 5. Parallel pending permissions on a fresh untrusted session: revoking directory
	//    config restores manual approval, and granting TrustSession auto-approves the second.
	writeJSON(t, cfgPath, map[string]any{
		"backendTrust": map[string]any{"agy": map[string]any{"trustedDirectories": []string{}}},
	})
	siblingOpened := callResult[proto.SessionOpened](c, proto.MethodSessionNew, proto.SessionNewParams{
		Cwd: cwd, RouteID: neon.RouteID, Thinking: "high",
	})
	hSibling := siblingOpened.Session.Session
	c.snapshot(hSibling)
	submit(c, hSibling, "trust-op-parallel", neon.RouteID, "high", "perm-parallel:2")
	pair := c.until(hSibling, 3*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 2 }).Meta.Dialogs
	require.That(t, pair[0].TrustSession && pair[1].TrustSession, pair)
	c.call(proto.MethodSessionDialog, proto.DialogResponse{
		Session: hSibling, Dialog: pair[0].ID, BindingEpoch: &pair[0].BindingEpoch, TrustSession: true,
	}, nil)
	waitDone(c, "trust-op-parallel")
	waitAssistant(c, hSibling, "perm-parallel-result:selected:opt-allow-once,selected:opt-allow-once")

	// 6. Restarting the daemon resets in-memory session trust; mogud.json directory config survives restart
	//    on exact cwd while child directory stays manual.
	writeJSON(t, cfgPath, map[string]any{
		"backendTrust": map[string]any{"agy": map[string]any{"trustedDirectories": []string{cwd}}},
	})
	_ = c.c.CloseNow()
	stop1()

	f2, _ := startAgyFixture(t, stateDir, root, cwd)
	c2 := f2.connect(t)
	pv2 := callResult[proto.ModelsPreviewResult](c2, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: cwd})
	neon2 := findRoute(t, pv2.Routes, "agy", "gemini-4-neon")

	reopened := callResult[proto.SessionOpened](c2, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: logicalID})
	h2 := reopened.Session.Session
	c2.snapshot(h2)
	submit(c2, h2, "trust-op-restarted", neon2.RouteID, "high", "perm:run_command")
	waitDone(c2, "trust-op-restarted")
	waitAssistantCount(c2, h2, "perm-result:selected:opt-allow-once", 2)

	pvChild := callResult[proto.ModelsPreviewResult](c2, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: child})
	neonChild := findRoute(t, pvChild.Routes, "agy", "gemini-4-neon")
	childOpened := callResult[proto.SessionOpened](c2, proto.MethodSessionNew, proto.SessionNewParams{
		Cwd: child, RouteID: neonChild.RouteID, Thinking: "high",
	})
	hChild := childOpened.Session.Session
	c2.snapshot(hChild)
	submit(c2, hChild, "trust-op-child-manual", neonChild.RouteID, "high", "perm:run_command")
	dChild := c2.singleRouteDialog(hChild, 3*time.Second)
	require.That(t, dChild.TrustSession, dChild)
	c2.call(proto.MethodSessionDialog, proto.DialogResponse{
		Session: hChild, Dialog: dChild.ID, BindingEpoch: &dChild.BindingEpoch, Value: &allowOnce,
	}, nil)
	waitDone(c2, "trust-op-child-manual")
	waitAssistantCount(c2, hChild, "perm-result:selected:opt-allow-once", 1)

	// Without the saved rule, even the previously trusted session must prompt.
	writeJSON(t, cfgPath, map[string]any{})
	submit(c2, h2, "trust-op-restart-manual", neon2.RouteID, "high", "perm:run_command")
	dRestart := c2.singleRouteDialog(h2, 3*time.Second)
	require.That(t, dRestart.TrustSession, dRestart)
	c2.call(proto.MethodSessionDialog, proto.DialogResponse{
		Session: h2, Dialog: dRestart.ID, BindingEpoch: &dRestart.BindingEpoch, Value: &allowOnce,
	}, nil)
	waitDone(c2, "trust-op-restart-manual")
	waitAssistantCount(c2, h2, "perm-result:selected:opt-allow-once", 3)

	// 7. Scoped backendTrust.agy.trustAll auto-approves on child dir even when
	// trustedDirectories is empty, asserting exact opt-allow-once on the wire.
	writeJSON(t, cfgPath, map[string]any{
		"backendTrust": map[string]any{"agy": map[string]any{"trustAll": true, "trustedDirectories": []string{}}},
	})
	submit(c2, hChild, "trust-op-global", neonChild.RouteID, "high", "perm:run_command")
	waitDone(c2, "trust-op-global")
	waitAssistantCount(c2, hChild, "perm-result:selected:opt-allow-once", 2)

	// Under backend trustAll: multi-allow_once stays manual; malformed/always-only cancel;
	// malformed elicitation is rejected (-32602).
	submit(c2, hChild, "trust-op-global-multi", neonChild.RouteID, "high", "perm-multi-allow")
	dmGlobal := c2.singleRouteDialog(hChild, 3*time.Second)
	require.That(t, dmGlobal.Method == "select" && !dmGlobal.TrustSession, dmGlobal)
	c2.fails(proto.CodeBadRequest, proto.MethodSessionDialog, proto.DialogResponse{
		Session: hChild, Dialog: dmGlobal.ID, BindingEpoch: &dmGlobal.BindingEpoch, TrustSession: true,
	})
	pickHost := "Allow once (host)"
	c2.call(proto.MethodSessionDialog, proto.DialogResponse{
		Session: hChild, Dialog: dmGlobal.ID, BindingEpoch: &dmGlobal.BindingEpoch, Value: &pickHost,
	}, nil)
	waitDone(c2, "trust-op-global-multi")
	waitAssistant(c2, hChild, "perm-result:selected:opt-allow-host")

	for _, tc := range []struct{ op, prompt string }{
		{"trust-op-global-always", "perm-always-only"},
		{"trust-op-global-dup", "perm-dup-opt-id"},
		{"trust-op-global-nosid", "perm-missing-session"},
	} {
		submit(c2, hChild, tc.op, neonChild.RouteID, "high", tc.prompt)
		waitDone(c2, tc.op)
	}
	waitAssistantCount(c2, hChild, "perm-result:cancelled:", 3)

	submit(c2, hChild, "trust-op-global-elicit", neonChild.RouteID, "high", "reverse-elicitation")
	waitDone(c2, "trust-op-global-elicit")
	waitAssistant(c2, hChild, "elicitation-rejected:-32602")

	// 8. Top-level global trustAll: true has highest precedence and overrides backendTrust.agy.trustAll: false.
	writeJSON(t, cfgPath, map[string]any{
		"trustAll":     true,
		"backendTrust": map[string]any{"agy": map[string]any{"trustAll": false, "trustedDirectories": []string{}}},
	})
	submit(c2, hChild, "trust-op-top-global", neonChild.RouteID, "high", "perm:run_command")
	waitDone(c2, "trust-op-top-global")
	waitAssistantCount(c2, hChild, "perm-result:selected:opt-allow-once", 3)

	// Disabling both global and backend trustAll restores manual approval immediately.
	writeJSON(t, cfgPath, map[string]any{
		"trustAll":     false,
		"backendTrust": map[string]any{"agy": map[string]any{"trustAll": false, "trustedDirectories": []string{}}},
	})
	submit(c2, hChild, "trust-op-global-revoked", neonChild.RouteID, "high", "perm:run_command")
	dRevoked := c2.singleRouteDialog(hChild, 3*time.Second)
	require.That(t, dRevoked.TrustSession, dRevoked)
	c2.call(proto.MethodSessionDialog, proto.DialogResponse{
		Session: hChild, Dialog: dRevoked.ID, BindingEpoch: &dRevoked.BindingEpoch, Cancelled: true,
	}, nil)
	waitDone(c2, "trust-op-global-revoked")

	// Verify raw wire trace: zero duplicate replies, zero allow_always/shared optionIds,
	// and exact cancelled replies for pre-prompt (Scene A) and post-cancel.
	traceRaw, err := os.ReadFile(traceFile)
	require.NoError(t, err)
	permReplies := map[string][]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(traceRaw)), "\n") {
		if line == "" {
			continue
		}
		var rec map[string]any
		require.NoError(t, json.Unmarshal([]byte(line), &rec))
		if rec["event"] != "rev_reply" {
			continue
		}
		require.That(t, rec["duplicate"] == false, "duplicate raw wire reply", rec)
		if rec["method"] != "session/request_permission" {
			continue
		}
		id, _ := rec["toolCallId"].(string)
		outcome, _ := rec["outcome"].(string)
		optID, _ := rec["optionId"].(string)
		require.That(t, optID != "opt-allow-always" && optID != "opt-shared", "forbidden native option sent", rec)
		permReplies[id] = append(permReplies[id], outcome+":"+optID)
	}
	require.That(t, slices.Equal(permReplies["perm-pre-prompt"], []string{"cancelled:"}), permReplies["perm-pre-prompt"])
	require.That(t, slices.Equal(permReplies["perm-post-cancel"], []string{"cancelled:"}), permReplies["perm-post-cancel"])
}

func TestAgyNativeElicitationWire(t *testing.T) {
	base := t.TempDir()
	stateDir := filepath.Join(base, "state")
	root := filepath.Join(base, ".gemini", "antigravity-cli")
	cwd := filepath.Join(base, "work")
	for _, p := range []string{stateDir, cwd} {
		require.NoError(t, os.MkdirAll(p, 0o700))
	}
	traceFile := filepath.Join(base, "agy-elicit-trace.jsonl")
	t.Setenv("FAKE_AGY_TRACE_FILE", traceFile)

	// Enable global + AGY trustAll + directory trust to prove ordinary questionnaires are NEVER auto-answered.
	writeJSON(t, filepath.Join(stateDir, proto.DaemonConfigFile), map[string]any{
		"trustAll":     true,
		"backendTrust": map[string]any{"agy": map[string]any{"trustAll": true, "trustedDirectories": []string{cwd}}},
	})

	f, stop := startAgyFixture(t, stateDir, root, cwd)
	defer stop()
	c1, c2 := f.connect(t), f.connect(t)

	pv := callResult[proto.ModelsPreviewResult](c1, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: cwd})
	neon := findRoute(t, pv.Routes, "agy", "gemini-4-neon")
	opened := callResult[proto.SessionOpened](c1, proto.MethodSessionNew, proto.SessionNewParams{
		Cwd: cwd, RouteID: neon.RouteID, Thinking: "high",
	})
	h := opened.Session.Session
	c1.snapshot(h)
	c2.snapshot(h)

	submit := func(op, text string) {
		t.Helper()
		callResult[proto.OperationStatus](c1, proto.MethodSessionSubmit, proto.SubmitParams{
			Session: h, OperationID: op, RouteID: neon.RouteID, Thinking: "high", Text: text,
		})
	}
	waitDone := func(op string) proto.OperationStatus {
		t.Helper()
		return waitOpState(t, c1, op, func(s proto.OperationStatus) bool {
			return s.State == "completed" || s.State == "interrupted" || s.State == "failed"
		})
	}
	waitReply := func(want string) {
		t.Helper()
		c1.until(h, 3*time.Second, func(s proto.Snapshot) bool {
			return !s.Meta.Busy && slices.ContainsFunc(s.Items, func(it view.Item) bool {
				return it.Role == "assistant" && it.Text == want
			})
		})
	}

	// 1. Single-question strict enum: NOT auto-approved under trustAll, multi-client first-answer-wins.
	submit("op-s1", "elicit:single-select")
	d1 := c1.singleRouteDialog(h, 3*time.Second)
	d2 := c2.singleRouteDialog(h, 3*time.Second)
	c2.fails(proto.CodeBusy, proto.MethodSessionSubmit, proto.SubmitParams{Session: h, OperationID: "during-question", RouteID: neon.RouteID, Thinking: "high", Text: "not an answer"})
	c2.fails(proto.CodeNotFound, proto.MethodOperationsGet, proto.OperationRef{OperationID: "during-question"})
	require.That(t, d1.ID == d2.ID && !d1.TrustSession && d1.Questionnaire != nil && len(d1.Questionnaire.Questions) == 1, d1)
	require.That(t, d1.Questionnaire.Questions[0].NoCustom && slices.Equal(d1.Questionnaire.Questions[0].OptionDescriptions, []string{"Relational SQL server", "Embedded file store"}), d1.Questionnaire.Questions[0])
	c1.fails(proto.CodeBadRequest, proto.MethodSessionDialog, proto.DialogResponse{
		Session: h, Dialog: d1.ID, BindingEpoch: &d1.BindingEpoch, TrustSession: true,
	})
	c1.fails(proto.CodeBadRequest, proto.MethodSessionDialog, proto.DialogResponse{
		Session: h, Dialog: d1.ID, BindingEpoch: &d1.BindingEpoch, Answer: &view.QuestionAnswer{Custom: []string{"mysql"}},
	})
	reply1 := proto.DialogResponse{
		Session: h, Dialog: d1.ID, BindingEpoch: &d1.BindingEpoch,
		Answer: &view.QuestionAnswer{Choices: []string{"PostgreSQL"}},
	}
	c1.call(proto.MethodSessionDialog, reply1, nil)
	c2.fails(proto.CodeNotFound, proto.MethodSessionDialog, reply1)
	require.That(t, waitDone("op-s1").State == "completed")
	waitReply(`elicitation-accepted:{"engine":"pg"}`)

	// 2. Single-question free-text validation re-prompts inline with Problem, then submits directly.
	submit("op-in", "elicit:single-input")
	din := c1.singleRouteDialog(h, 3*time.Second)
	c1.call(proto.MethodSessionDialog, proto.DialogResponse{
		Session: h, Dialog: din.ID, BindingEpoch: &din.BindingEpoch,
		Answer: &view.QuestionAnswer{Custom: []string{"ab"}},
	}, nil)
	dinRetry := c1.singleRouteDialog(h, 3*time.Second)
	require.That(t, dinRetry.ID != din.ID && dinRetry.Questionnaire != nil && dinRetry.Questionnaire.Active == 0 && strings.Contains(dinRetry.Questionnaire.Problem, "3"), dinRetry)
	c1.call(proto.MethodSessionDialog, proto.DialogResponse{
		Session: h, Dialog: dinRetry.ID, BindingEpoch: &dinRetry.BindingEpoch,
		Answer: &view.QuestionAnswer{Custom: []string{"mogu"}},
	}, nil)
	require.That(t, waitDone("op-in").State == "completed")
	waitReply(`elicitation-accepted:{"name":"mogu"}`)

	// 3. Multi-question: tab switch, edit, multi-select+custom, boolean default, optional skip, Review submit.
	submit("op-multi", "elicit:multi")
	dm0 := c1.singleRouteDialog(h, 3*time.Second)
	require.That(t, dm0.Questionnaire != nil && dm0.Questionnaire.Message == "Configure setup" && len(dm0.Questionnaire.Questions) == 4 && dm0.Questionnaire.Active == 0, dm0)
	c1.call(proto.MethodSessionDialog, proto.DialogResponse{
		Session: h, Dialog: dm0.ID, BindingEpoch: &dm0.BindingEpoch,
		Answer: &view.QuestionAnswer{Choices: []string{"Development"}},
	}, nil)
	dm1 := c2.singleRouteDialog(h, 3*time.Second)
	require.That(t, dm1.Questionnaire.Active == 1, dm1)
	c2.call(proto.MethodSessionDialog, proto.DialogResponse{
		Session: h, Dialog: dm1.ID, BindingEpoch: &dm1.BindingEpoch,
		Answer: &view.QuestionAnswer{Choices: []string{"Auth", "Cache"}, Custom: []string{"audit"}},
	}, nil)
	// Q3 ("strict") has default=true, so Advance moves directly to optional Q4 ("notes").
	dm3 := c1.singleRouteDialog(h, 3*time.Second)
	require.That(t, dm3.Questionnaire.Active == 3 && dm3.Questionnaire.Questions[3].Optional, dm3)
	// Jump to Q0 to edit mode from Development -> Production.
	c1.call(proto.MethodSessionDialog, proto.DialogResponse{
		Session: h, Dialog: dm3.ID, BindingEpoch: &dm3.BindingEpoch, Page: new(0),
	}, nil)
	dmEdit := c1.singleRouteDialog(h, 3*time.Second)
	require.That(t, dmEdit.Questionnaire.Active == 0, dmEdit)
	c1.call(proto.MethodSessionDialog, proto.DialogResponse{
		Session: h, Dialog: dmEdit.ID, BindingEpoch: &dmEdit.BindingEpoch,
		Answer: &view.QuestionAnswer{Choices: []string{"Production"}},
	}, nil)
	// Back to Q4 (optional) -> skip -> Review.
	dm3Again := c1.singleRouteDialog(h, 3*time.Second)
	require.That(t, dm3Again.Questionnaire.Active == 3, dm3Again)
	c1.call(proto.MethodSessionDialog, proto.DialogResponse{
		Session: h, Dialog: dm3Again.ID, BindingEpoch: &dm3Again.BindingEpoch,
		Answer: &view.QuestionAnswer{},
	}, nil)
	rev := reviewQuestion(t, c1, h, "Production", "Auth", "Cache", "audit", "Yes", "(skipped)")
	c1.call(proto.MethodSessionDialog, rev, nil)
	require.That(t, waitDone("op-multi").State == "completed")
	waitReply(`elicitation-accepted:{"features":["auth","cache","audit"],"mode":"prod","strict":true}`)

	// 4. User cancel sends action:decline; URL & password forms rejected with -32602.
	submit("op-dec", "elicit:single-select")
	dDec := c1.singleRouteDialog(h, 3*time.Second)
	c1.call(proto.MethodSessionDialog, proto.DialogResponse{
		Session: h, Dialog: dDec.ID, BindingEpoch: &dDec.BindingEpoch, Cancelled: true,
	}, nil)
	require.That(t, waitDone("op-dec").State == "completed")
	waitReply("elicitation-action:decline")

	submit("op-url", "elicit:url")
	require.That(t, waitDone("op-url").State == "completed")
	waitReply("elicitation-rejected:-32602")

	submit("op-pw", "elicit:unsupported")
	require.That(t, waitDone("op-pw").State == "completed")
	waitReply("elicitation-rejected:-32602")

	// 5. Abort sends action:cancel and clears dialog.
	submit("op-abort", "elicit:wait")
	dAb := c1.singleRouteDialog(h, 3*time.Second)
	c1.call(proto.MethodSessionAbort, proto.SessionRef{Session: h}, nil)
	c1.until(h, 3*time.Second, func(s proto.Snapshot) bool { return !s.Meta.Busy && len(s.Meta.Dialogs) == 0 })
	c1.fails(proto.CodeNotFound, proto.MethodSessionDialog, proto.DialogResponse{
		Session: h, Dialog: dAb.ID, BindingEpoch: &dAb.BindingEpoch, Cancelled: true,
	})
	stAbort := waitDone("op-abort")
	require.That(t, stAbort.State == "failed" && stAbort.Reason == "interrupted", stAbort)

	// 6. Close writer and reopen via session/resume -> elicitation still works and mcpServers remains empty.
	c1.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: h}, nil)
	c1.until(h, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Phase == proto.PhaseCold })
	submit("op-resume", "elicit:single-select")
	dRes := c1.singleRouteDialog(h, 3*time.Second)
	c1.call(proto.MethodSessionDialog, proto.DialogResponse{
		Session: h, Dialog: dRes.ID, BindingEpoch: &dRes.BindingEpoch,
		Answer: &view.QuestionAnswer{Choices: []string{"SQLite"}},
	}, nil)
	require.That(t, waitDone("op-resume").State == "completed")
	waitReply(`elicitation-accepted:{"engine":"sqlite"}`)

	// Verify raw ACP wire trace: initialize advertises form-only elicitation,
	// session/new & session/resume pass empty mcpServers, and zero duplicate replies.
	traceRaw, err := os.ReadFile(traceFile)
	require.NoError(t, err)
	var initCount, newCount, resumeCount, promptCount, declineCount, cancelCount int
	for _, line := range strings.Split(strings.TrimSpace(string(traceRaw)), "\n") {
		if line == "" {
			continue
		}
		var rec map[string]any
		require.NoError(t, json.Unmarshal([]byte(line), &rec))
		switch rec["event"] {
		case "initialize":
			initCount++
			caps := rec["params"].(map[string]any)["clientCapabilities"].(map[string]any)
			elicit := caps["elicitation"].(map[string]any)
			_, hasForm := elicit["form"]
			_, hasURL := elicit["url"]
			require.That(t, hasForm && !hasURL, "unexpected elicitation clientCapabilities", elicit)
		case "session/new":
			newCount++
			mcps, _ := rec["params"].(map[string]any)["mcpServers"].([]any)
			require.That(t, len(mcps) == 0, "AGY must keep mcpServers empty", rec)
		case "session/resume":
			resumeCount++
			mcps, _ := rec["params"].(map[string]any)["mcpServers"].([]any)
			require.That(t, len(mcps) == 0, "AGY resume must keep mcpServers empty", rec)
		case "session/prompt":
			promptCount++
		case "rev_reply":
			require.That(t, rec["duplicate"] == false, "duplicate wire reply", rec)
			if rec["method"] == "elicitation/create" {
				switch rec["action"] {
				case "decline":
					declineCount++
				case "cancel":
					cancelCount++
				}
			}
		}
	}
	require.That(t, initCount == 2 && newCount == 1 && resumeCount == 1 && promptCount == 8 && declineCount == 1 && cancelCount == 1, initCount, newCount, resumeCount, promptCount, declineCount, cancelCount)
}

func TestAgyWireDeferredHistoricalImagesNoStarvation(t *testing.T) {
	base := t.TempDir()
	stateDir := filepath.Join(base, "state")
	root := filepath.Join(base, ".gemini", "antigravity-cli")
	cwd := filepath.Join(base, "work")
	require.NoError(t, os.MkdirAll(cwd, 0o700))

	// The 18 middle PNGs alone exceed the legacy 64 MiB cap. Both ends
	// cross the 256 KiB deferral threshold and require multiple wire chunks.
	const turns = 20
	imgBytes := 300 << 10
	if os.Getenv("MOGU_STRESS") == "1" {
		imgBytes = 4 << 20
	}
	seedScript := `
import json, os, sqlite3, sys, urllib.parse
root, cwd, turns, img_bytes = sys.argv[1], sys.argv[2], int(sys.argv[3]), int(sys.argv[4])
conv_id = "conv-wire-images"
os.makedirs(os.path.join(root, "conversations"), exist_ok=True)
up_dir = os.path.join(root, "brain", conv_id, ".user_uploaded")
os.makedirs(up_dir, exist_ok=True)
def varint(v):
    out = bytearray()
    while True:
        b = v & 0x7f
        v >>= 7
        if v: out.append(b | 0x80)
        else: out.append(b); return bytes(out)
def pb_bytes(n, d): return varint((n << 3) | 2) + varint(len(d)) + d
def pb_str(n, s): return pb_bytes(n, s.encode("utf-8"))
conn = sqlite3.connect(os.path.join(root, "conversations", conv_id + ".db"))
conn.executescript("""
    CREATE TABLE trajectory_meta (trajectory_id text PRIMARY KEY, cascade_id text, trajectory_type integer, source integer);
    CREATE TABLE trajectory_metadata_blob (id text PRIMARY KEY, data blob);
    CREATE TABLE steps (idx integer PRIMARY KEY, step_type integer, status integer, step_payload blob, error_details blob);
""")
conn.execute("INSERT INTO trajectory_meta VALUES ('t1', ?, 4, 17)", (conv_id,))
uri = "file://" + urllib.parse.quote(cwd)
conn.execute("INSERT INTO trajectory_metadata_blob VALUES ('main', ?)", (pb_bytes(1, pb_str(1, uri)),))
idx = 0
for turn in range(turns):
    size = img_bytes if turn in (0, turns-1) else 4 << 20
    raw = b"\x89PNG\r\n\x1a\n" + bytes([turn % 251]) * (size - 8)
    fpath = os.path.join(up_dir, f"img_{turn:02d}.png")
    with open(fpath, "wb") as f:
        f.write(raw)
    body = pb_str(2, f"turn-{turn}") + pb_bytes(9, pb_str(1, "image/png") + pb_str(5, fpath) + pb_str(25, fpath))
    conn.execute("INSERT INTO steps VALUES (?, 14, 3, ?, NULL)", (idx, pb_bytes(19, body)))
    idx += 1
    conn.execute("INSERT INTO steps VALUES (?, 15, 3, ?, NULL)", (idx, pb_bytes(20, pb_str(1, f"reply-{turn}"))))
    idx += 1
conn.commit()
conn.close()
sconn = sqlite3.connect(os.path.join(root, "conversation_summaries.db"))
sconn.executescript("""
    CREATE TABLE conversation_summaries (
        conversation_id text PRIMARY KEY, title text, preview text, step_count integer,
        last_modified_time integer, workspace_uris text, source text,
        parent_conversation_id text, not_fully_idle integer, app_data_dir text, raw_summary blob
    );
""")
sconn.execute("INSERT INTO conversation_summaries VALUES (?, 'Large Images', '', ?, 1700000000000, ?, '17', '', 0, 'antigravity-cli', NULL)", (conv_id, idx, json.dumps([uri])))
sconn.commit()
sconn.close()
`
	out, err := exec.Command("python3", "-c", seedScript, root, cwd, fmt.Sprint(turns), fmt.Sprint(imgBytes)).CombinedOutput()
	require.That(t, err == nil, err, string(out))

	f, _ := startAgyFixture(t, stateDir, root, cwd)
	c := f.connect(t)

	// Wait for discovery to list our seeded conversation.
	var logicalID string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		rows := callResult[proto.SessionsListResult](c, proto.MethodSessionsList, proto.SessionsListParams{Cwd: cwd})
		if len(rows.Sessions) == 1 && len(rows.Discovery) == 1 && rows.Discovery[0].Complete {
			logicalID = rows.Sessions[0].LogicalID
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	require.That(t, logicalID != "", "seeded conversation not discovered")

	opened := callResult[proto.SessionOpened](c, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: logicalID})
	sid := opened.Session.Session
	snap := callResult[proto.Snapshot](c, proto.MethodSessionSubscribe, proto.SessionRef{Session: sid, MaxBytes: 1 << 10})
	require.That(t, snap.Meta.Phase == proto.PhaseCold && len(snap.Items) > 0 && snap.ItemBase > 0, snap.Meta, snap.ItemBase)

	fetchDeferred := func(index int, stub view.Item) view.Item {
		t.Helper()
		require.That(t, stub.DeferredBytes > 0, "expected deferred stub", stub)
		var buf bytes.Buffer
		req := proto.SessionItemChunkParams{Session: sid, Index: index, Revision: snap.Revision}
		for {
			part := callResult[proto.SessionItemChunk](c, proto.MethodSessionItemChunk, req)
			require.That(t, part.Revision == snap.Revision && len(part.Data) > 0 && part.Next == buf.Len()+len(part.Data), part.Revision, part.Next)
			require.That(t, !part.Done || req.Offset > 0, "expected multiple chunks")
			buf.Write(part.Data)
			req.Offset = part.Next
			if part.Done {
				break
			}
		}
		require.That(t, buf.Len() == stub.DeferredBytes, "chunk total mismatch", buf.Len(), stub.DeferredBytes)
		var full view.Item
		require.NoError(t, json.Unmarshal(buf.Bytes(), &full))
		return full
	}

	// 1. Newest user image (turn 19, index 38) is deferred (not starved!) and hydrates cleanly.
	newestLocal := 38 - snap.ItemBase
	require.That(t, newestLocal >= 0 && newestLocal < len(snap.Items), snap.ItemBase, len(snap.Items))
	newestStub := snap.Items[newestLocal]
	require.That(t, newestStub.Role == "user" && newestStub.ID == "step-38", newestStub)
	newestFull := fetchDeferred(38, newestStub)
	require.That(t, newestFull.Text == "turn-19" && len(newestFull.Images) == 1 && newestFull.Images[0].MimeType == "image/png", newestFull.Text, len(newestFull.Images))
	decodedNewest, err := base64.StdEncoding.DecodeString(newestFull.Images[0].Data)
	require.NoError(t, err)
	require.That(t, len(decodedNewest) == imgBytes && decodedNewest[8] == 19, len(decodedNewest), decodedNewest[8])

	// 2. Scroll back to index 0 (turn 0) via session.history -> oldest image ALSO loads cleanly (no 64 MiB starvation!).
	before := snap.ItemBase
	var oldestStub view.Item
	for before > 0 {
		page := callResult[proto.SessionHistoryPage](c, proto.MethodSessionHistory, proto.SessionHistoryParams{
			Session: sid, Revision: snap.Revision, Before: before, MaxBytes: 64 << 10,
		})
		require.That(t, len(page.Items) > 0 && page.ItemBase < before, "history did not advance")
		oldestStub = page.Items[0]
		before = page.ItemBase
	}
	require.That(t, oldestStub.ID == "step-0" && oldestStub.DeferredBytes > 0, oldestStub)
	oldestFull := fetchDeferred(0, oldestStub)
	require.That(t, oldestFull.Text == "turn-0" && len(oldestFull.Images) == 1, oldestFull.Text, len(oldestFull.Images))
	decodedOldest, err := base64.StdEncoding.DecodeString(oldestFull.Images[0].Data)
	require.NoError(t, err)
	require.That(t, len(decodedOldest) == imgBytes && decodedOldest[8] == 0, len(decodedOldest), decodedOldest[8])

	// 3. Out-of-bounds offset fails fast with CodeBadRequest; mutating the sidecar file fails with CodeUnavailable.
	c.fails(proto.CodeBadRequest, proto.MethodSessionItemChunk, proto.SessionItemChunkParams{
		Session: sid, Revision: snap.Revision, Index: 0, Offset: oldestStub.DeferredBytes,
	})
	sidecar0 := filepath.Join(root, "brain", "conv-wire-images", ".user_uploaded", "img_00.png")
	require.NoError(t, os.WriteFile(sidecar0, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 1, 2, 3}, 0o600))
	c.fails(proto.CodeUnavailable, proto.MethodSessionItemChunk, proto.SessionItemChunkParams{
		Session: sid, Revision: snap.Revision, Index: 0, Offset: 0,
	})

	// 4. Live submit of a >256 KiB image reconciles cleanly without duplicate user items.
	pv := callResult[proto.ModelsPreviewResult](c, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: cwd})
	flash := findRoute(t, pv.Routes, "agy", "gemini-4-flash")
	bigLivePNG := make([]byte, 300<<10)
	copy(bigLivePNG, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	liveB64 := base64.StdEncoding.EncodeToString(bigLivePNG)
	callResult[proto.OperationStatus](c, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: sid, OperationID: "op-big-live-img", RouteID: flash.RouteID, Thinking: "low",
		Text: "large-live-shot", Images: []view.Image{{MimeType: "image/png", Data: liveB64}},
	})
	waitOpState(t, c, "op-big-live-img", func(s proto.OperationStatus) bool { return s.State == "completed" })
	settled := c.until(sid, 5*time.Second, func(s proto.Snapshot) bool {
		if s.Meta.Busy {
			return false
		}
		for _, it := range s.Items {
			if it.Role == "assistant" && it.Text == "reply:gemini-4-flash:low:large-live-shot:images=1" {
				return true
			}
		}
		return false
	})
	// Expect exactly 42 total messages (20 seeded turns + 1 live turn = 42 records; zero duplicate user item).
	require.That(t, settled.Meta.MessageCount == 42, settled.Meta.MessageCount)
}
