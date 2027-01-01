//go:build linux

package daemon_test

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

type delegateControl struct {
	edgeFixture
	parent string
	client *sdk.ClientSession
}

func newDelegateControl(t *testing.T, initRepo bool) delegateControl {
	t.Helper()
	return newDelegateParent(t, initRepo, "")
}

func newDelegateParent(t *testing.T, initRepo bool, project string) delegateControl {
	t.Helper()
	e := edgeBackendFixture(t, func(cfg *daemon.Config) {
		cfg.Delegates = map[string]daemon.DelegateProfile{
			"review":  {Backend: "cx", Model: "codex-fixture", Description: "Review changes"},
			"retry":   {Backend: "cx", Model: "codex-fixture-mini", Thinking: "high", Description: "Retry a task"},
			"worker":  {Backend: "pi", Model: "fixture-model", Description: "Run a task"},
			"missing": {Backend: "cx", Model: "not-a-model", Description: "Invalid route"},
		}
	})
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"requests": []string{"command"}})
	cwd := e.root
	if initRepo {
		cwd = filepath.Join(e.root, "repo")
		gitRun(t, e.root, "init", "-q", "-b", "main", cwd)
		gitRun(t, cwd, "commit", "--allow-empty", "-qm", "initial")
	}
	if project != "" {
		cwd = filepath.Join(e.root, "linked")
		gitRun(t, project, "worktree", "add", "-q", "--detach", cwd)
	}
	parent := callResult[proto.SessionOpened](e.w, proto.MethodSessionNew, proto.SessionNewParams{Cwd: cwd, ProjectCwd: project, RouteID: e.pi}).Session.Session
	e.submit(parent, e.pi, "initial", "/fixture-hold", "accepted")
	pid, _ := e.piCalls(t)
	client := piMCP(t, e.fixture, pid).connect(t)
	tools := delegateTools(t, client)
	require.That(t, tools["create_subagent"] != nil && tools["interrupt_subagent"] != nil, "missing parent controls")
	return delegateControl{e, parent, client}
}

func (e delegateControl) tool(t *testing.T, name string, args any, wantError bool) *sdk.CallToolResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	res, err := e.client.CallTool(ctx, &sdk.CallToolParams{Name: name, Arguments: args})
	require.NoError(t, err)
	require.That(t, res.IsError == wantError, name, stringify(res.Content))
	return res
}

// Hold each child on its own native approval until the test releases it.
func (e delegateControl) start(t *testing.T, name string) (proto.OperationStatus, string, proto.Dialog) {
	t.Helper()
	res := e.tool(t, "create_subagent", map[string]string{"profile": "review", "title": name, "prompt": name}, false)
	var op proto.OperationStatus
	require.NoError(t, json.Unmarshal([]byte(stringify(res.StructuredContent)), &op))
	require.That(t, op.State == "accepted" && op.OperationID != "" && op.LogicalID != "", op)
	h := callResult[proto.SessionOpened](e.w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: op.LogicalID}).Session.Session
	return op, h, e.w.singleRouteDialog(h, 3*time.Second)
}

func TestDelegateInitialApproval(t *testing.T) {
	e := newDelegateControl(t, false)
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"requests": []string{"command"}, "approvalBeforeAck": true})
	done := make(chan askResult, 1)
	go func() {
		res, err := e.client.CallTool(t.Context(), &sdk.CallToolParams{Name: "create_subagent", Arguments: map[string]string{"profile": "review", "title": "Reviewer", "prompt": "review"}})
		done <- askResult{res, err}
	}()
	waitFor(t, 3*time.Second, "initial dispatch", func() bool { return e.cxCount(t, "turn/start") == 1 })
	var list struct {
		Subagents []struct{ LogicalID, Model string }
	}
	res := e.tool(t, "list_subagents", map[string]string{}, false)
	require.NoError(t, json.Unmarshal([]byte(stringify(res.StructuredContent)), &list))
	require.That(t, len(list.Subagents) == 1, list)
	id := list.Subagents[0].LogicalID
	child := callResult[proto.SessionOpened](e.w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: id}).Session.Session
	dialog := e.w.singleRouteDialog(child, 3*time.Second)
	if list.Subagents[0].Model != "codex-fixture" {
		t.Errorf("pending subagent: %+v", list)
	}
	res = e.tool(t, "send_message", map[string]string{"to": id, "message": "more context"}, true)
	if !strings.Contains(stringify(res.Content), "writer_busy") {
		t.Errorf("pending send: %s", stringify(res.Content))
	}
	require.That(t, e.cxCount(t, "turn/start") == 1 && e.cxCount(t, "turn/steer") == 0, "unexpected delivery during approval")
	edgeAnswer(e.w, child, dialog)
	got := waitAsk(t, done)
	require.NoError(t, got.err)
	require.That(t, !got.result.IsError, got.result.Content)
}

func TestDelegateEarlyFailure(t *testing.T) {
	e := newDelegateControl(t, false)
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"startAckAfterEnd": "matching", "failTurn": true})
	res := e.tool(t, "create_subagent", map[string]string{"profile": "review", "title": "Failure", "prompt": "check"}, false)
	var op proto.OperationStatus
	require.NoError(t, json.Unmarshal([]byte(stringify(res.StructuredContent)), &op))
	e.await(t, op.OperationID, "failed")
	parent := e.awaitPublished(t, e.parent).LogicalID
	failed := callResult[proto.SessionsListResult](e.w, proto.MethodSessionsList, proto.SessionsListParams{DelegatedBy: parent})
	require.That(t, len(failed.Sessions) == 1 && failed.Sessions[0].LastDispatch == "failed", failed)
	waitFor(t, 5*time.Second, "child failure", func() bool { return commands(t, e.root, "prompt") >= 2 })
	e.settle(t)
	e.await(t, "initial", "completed")
	_, inputs := e.piCalls(t)
	require.That(t, len(inputs) == 2 && strings.Contains(inputs[1], op.OperationID) && strings.Contains(inputs[1], "turn_failed") && !strings.Contains(inputs[1], "SYNTHETIC_PRIVATE_DIAGNOSTIC"), "expected one sanitized failure report")
}

func (e *delegateControl) restartParent(t *testing.T, parent string) {
	t.Helper()
	e.stop()
	e.cfg.Delegates = nil // role and live model do not depend on retaining the preset
	restartEdge(t, &e.edgeFixture)
	e.parent = coldEdge(t, e.edgeFixture, parent).Session
	e.submit(e.parent, e.pi, "after-restart", "/controller-hold", "accepted")
	pid, _ := e.piCalls(t)
	e.client = piMCP(t, e.fixture, pid).connect(t)
}

func TestDelegateInterruptedRestart(t *testing.T) {
	e := newDelegateControl(t, false)
	parent := e.awaitPublished(t, e.parent).LogicalID
	first := e.dispatch(t, "create_subagent", map[string]string{"profile": "worker", "title": "Worker", "prompt": "/controller-hold"})
	e.tool(t, "interrupt_subagent", map[string]string{"logicalId": first.LogicalID, "operationId": first.OperationID}, false)
	op := e.await(t, first.OperationID, "failed")
	require.That(t, op.Reason == "interrupted" && op.NativeReceipt == "", op)
	waitFor(t, 5*time.Second, "interruption report", func() bool { return commands(t, e.root, "prompt") >= 3 })
	child := coldEdge(t, e.edgeFixture, op.LogicalID)
	e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: e.parent}, nil)
	e.await(t, "initial", "failed")

	e.restartParent(t, parent)
	q := proto.SessionsListParams{DelegatedBy: parent}
	page := callResult[proto.SessionsListResult](e.w, proto.MethodSessionsList, q)
	require.That(t, len(page.Sessions) == 1 && page.Sessions[0].LastDispatch == "interrupted", page)
	list := stringify(e.tool(t, "list_subagents", map[string]string{}, false).StructuredContent)
	require.That(t, strings.Contains(list, `"model":"fixture-model"`), list)
	next := e.dispatch(t, "send_message", map[string]string{"to": op.LogicalID, "message": "/fixture-hold"})
	require.That(t, next.LogicalID == op.LogicalID && next.OperationID != op.OperationID && next.RouteID == op.RouteID && next.State == "accepted", next)
	reopened := coldEdge(t, e.edgeFixture, op.LogicalID)
	require.That(t, child.NativeID != "" && reopened.NativeID == child.NativeID && reopened.DelegatedBy == parent, reopened)
	page = callResult[proto.SessionsListResult](e.w, proto.MethodSessionsList, q)
	require.That(t, len(page.Sessions) == 1 && page.Sessions[0].LogicalID == child.LogicalID && page.Sessions[0].LastDispatch == "", page)
	_, inputs := e.piCalls(t)
	require.That(t, len(inputs) == 5 && strings.Contains(inputs[2], op.OperationID), inputs)
	e.requirePiDelivery(t, []string{"/fixture-hold", "/controller-hold", inputs[2], "/controller-hold", "/fixture-hold"}, 2)
}

func TestDelegateWorktreeRestart(t *testing.T) {
	e := newDelegateControl(t, true)
	repo := filepath.Join(e.root, "repo")
	parent := e.w.snapshot(e.parent).Meta.LogicalID
	args := map[string]any{"profile": "missing", "title": "Isolated", "prompt": "work", "worktree": true}
	e.tool(t, "create_subagent", args, true)
	require.That(t, strings.Count(gitRun(t, repo, "worktree", "list", "--porcelain"), "worktree ") == 1 && !strings.Contains(gitRun(t, repo, "branch", "--list"), "agent-"), "invalid profile left an orphaned checkout")
	args["profile"] = "review"
	res := e.tool(t, "create_subagent", args, false)
	var op proto.OperationStatus
	require.NoError(t, json.Unmarshal([]byte(stringify(res.StructuredContent)), &op))
	child := coldEdge(t, e.edgeFixture, op.LogicalID)
	require.That(t, child.Cwd != repo && child.ProjectCwd == repo && child.DelegatedBy == parent, child.SessionInfo)
	edgeAnswer(e.w, child.Session, e.w.singleRouteDialog(child.Session, 3*time.Second))
	e.await(t, op.OperationID, "completed")
	waitFor(t, 5*time.Second, "worktree child completion", func() bool { return commands(t, e.root, "prompt") == 2 })
	// The user's route change must survive restart without becoming a new
	// dispatch or sending the direct answer to the parent.
	var mini string
	models := callResult[proto.ModelsResult](e.w, proto.MethodSessionModels, proto.SessionRef{Session: child.Session})
	for _, r := range models.Routes {
		if r.Model == "codex-fixture-mini" {
			mini = r.RouteID
		}
	}
	require.That(t, mini != "" && mini != op.RouteID, models.Routes)
	e.submit(child.Session, mini, "manual", "direct conversation", "accepted")
	edgeAnswer(e.w, child.Session, e.w.singleRouteDialog(child.Session, 3*time.Second))
	e.await(t, "manual", "completed")
	e.settle(t)
	e.await(t, "initial", "completed")
	e.restartParent(t, parent)
	tools := delegateTools(t, e.client)
	require.That(t, tools["create_subagent"] == nil && tools["send_message"] != nil)
	require.That(t, strings.Contains(tools["send_message"].Description, "write scope"), tools["send_message"].Description)
	require.That(t, tools["archive_subagent"] != nil && strings.Contains(tools["archive_subagent"].Description, "verify"), tools["archive_subagent"])
	list := stringify(e.tool(t, "list_subagents", map[string]string{}, false).StructuredContent)
	require.That(t, strings.Contains(list, op.LogicalID) && strings.Contains(list, op.OperationID) && strings.Contains(list, "fixture answer") && strings.Contains(list, child.Cwd), list)
	require.That(t, strings.Contains(list, `"model":"codex-fixture-mini"`), list)
	require.That(t, e.cxCount(t, "thread/resume") == 0, "cold listing opened a writer")
	res = e.tool(t, "send_message", map[string]string{"to": op.LogicalID, "message": "reuse"}, false)
	var next proto.OperationStatus
	require.NoError(t, json.Unmarshal([]byte(stringify(res.StructuredContent)), &next))
	require.That(t, next.LogicalID == op.LogicalID && next.State == "accepted" && next.OperationID != op.OperationID && next.RouteID == mini, next)
	reopened := coldEdge(t, e.edgeFixture, op.LogicalID)
	require.That(t, reopened.DelegatedBy == parent && reopened.Cwd == child.Cwd && e.cxCount(t, "create") == 1 && e.cxCount(t, "turn/start") == 3)
	require.That(t, e.cxCount(t, "thread/resume") == 1, "expected exactly one resume for explicit reuse")
	edgeAnswer(e.w, reopened.Session, e.w.singleRouteDialog(reopened.Session, 3*time.Second))
	e.await(t, next.OperationID, "completed")
	waitFor(t, 5*time.Second, "reused completion", func() bool { return commands(t, e.root, "prompt") == 4 })
}

func TestDelegateStopParent(t *testing.T) {
	testDelegateStop(t, "ack")
}

func TestDelegateStopMissingAck(t *testing.T) {
	t.Setenv("MOGU_TEST_ABORT_BARRIER", "1")
	testDelegateStop(t, "timeout")
}

func TestDelegateStopRejectedRetry(t *testing.T) {
	t.Setenv("MOGU_TEST_ABORT_BARRIER", "1")
	testDelegateStop(t, "retry")
}

func testDelegateStop(t *testing.T, mode string) {
	e := newDelegateControl(t, false)
	op, child, d := e.start(t, "late")
	if mode == "retry" {
		writeJSON(t, filepath.Join(e.root, "malformed-abort"), true)
	}
	abort := e.w.send(proto.MethodSessionAbort, proto.SessionRef{Session: e.parent, Operation: "initial"})
	err := e.w.wait(abort, nil)
	require.That(t, (err == nil) == (mode == "ack"), err)
	aborts := 1
	if mode != "ack" {
		require.That(t, e.op("initial").State == "accepted", "settled before idle proof")
		if mode == "retry" {
			waitFixtureMarker(t, 3*time.Second, "first stop awaiting idle proof", e.root, "abort-idle-probed")
			writeJSON(t, filepath.Join(e.root, "reject-abort"), true)
			retry := e.w.send(proto.MethodSessionAbort, proto.SessionRef{Session: e.parent})
			require.That(t, e.w.wait(retry, nil) != nil, "retry should be rejected")
			aborts++
		}
		writeJSON(t, filepath.Join(e.root, "allow-abort-idle"), true)
	}
	stopped := e.await(t, "initial", "failed")
	require.That(t, stopped.Reason == "interrupted" && commands(t, e.root, "abort") == aborts, stopped)
	require.That(t, e.op(op.OperationID).State == "accepted" && e.w.snapshot(child).Meta.Busy, "parent stop affected child")
	edgeAnswer(e.w, child, d)
	e.await(t, op.OperationID, "completed")

	// A fresh explicit turn must be possible, with no queued or injected result
	// from the stopped parent turn. A new delegation should still wake it.
	e.submit(e.parent, e.pi, "resume", "/controller-hold", "accepted")
	fresh, next, approve := e.start(t, "fresh")
	e.settle(t)
	e.await(t, "resume", "completed")
	edgeAnswer(e.w, next, approve)
	e.await(t, fresh.OperationID, "completed")
	waitFor(t, 5*time.Second, "new delegation result", func() bool {
		_, inputs := e.piCalls(t)
		return strings.Contains(inputs[len(inputs)-1], fresh.LogicalID)
	})
	e.w.until(e.parent, 3*time.Second, func(s proto.Snapshot) bool { return !s.Meta.Busy })
	_, inputs := e.piCalls(t)
	require.That(t, len(inputs) == 3 && inputs[0] == "/fixture-hold" && inputs[1] == "/controller-hold" && strings.Contains(inputs[2], fresh.LogicalID) && !strings.Contains(inputs[2], op.LogicalID), inputs)
	require.That(t, e.cxCount(t, "turn/interrupt") == 0 && e.cxCount(t, "command-accepted") == 2)
}

func TestDelegateSteerAfterStop(t *testing.T) {
	e := newDelegateControl(t, false)
	parent := e.piControlRef(t)
	first := e.dispatch(t, "create_subagent", map[string]string{"profile": "worker", "title": "Worker", "prompt": "/fixture-hold"})
	pid, _ := e.piCalls(t)
	child := e
	child.client = piMCP(t, e.fixture, pid).connect(t)

	abort := e.w.send(proto.MethodSessionAbort, proto.SessionRef{Session: e.parent, Operation: "initial"})
	require.That(t, e.w.wait(abort, nil) == nil)
	e.await(t, "initial", "failed")
	e.submit(e.parent, e.pi, "resume", "/controller-hold", "accepted")
	child.tool(t, "send_message", map[string]string{"message": "stale"}, true)
	steer := e.dispatch(t, "send_message", map[string]string{"to": first.LogicalID, "message": "status?"})
	report := child.dispatch(t, "send_message", map[string]string{"message": "working"})
	e.settle(t)
	e.await(t, first.OperationID, "completed")
	e.await(t, steer.OperationID, "completed")
	e.control(t, parent, `{"type":"agent_settled"}`)
	e.await(t, report.OperationID, "completed")

	// The old dispatch stays fenced. A new primary can still wake the parent.
	next := e.dispatch(t, "send_message", map[string]string{"to": first.LogicalID, "message": "/controller-hold"})
	e.settle(t)
	e.await(t, next.OperationID, "completed")
	waitFor(t, 5*time.Second, "new dispatch result", func() bool {
		_, inputs := e.piCalls(t)
		return strings.Contains(inputs[len(inputs)-1], next.OperationID)
	})
	_, inputs := e.piCalls(t)
	e.requirePiDelivery(t, []string{"/fixture-hold", "/fixture-hold", "/controller-hold", "status?", fmt.Sprintf("[Subagent %s · Worker]\nworking", first.LogicalID), "/controller-hold", inputs[len(inputs)-1]}, 3, 4)
}

func TestDelegateRejectedStop(t *testing.T) {
	e := newDelegateControl(t, false)
	op, child, d := e.start(t, "late")
	writeJSON(t, filepath.Join(e.root, "reject-abort"), true)
	err := e.w.wait(e.w.send(proto.MethodSessionAbort, proto.SessionRef{Session: e.parent, Operation: "initial"}), nil)
	require.That(t, err != nil && commands(t, e.root, "abort") == 1 && e.op("initial").State == "accepted", err)
	e.settle(t)
	e.await(t, "initial", "completed")

	edgeAnswer(e.w, child, d)
	e.await(t, op.OperationID, "completed")
	awaitQuietReplies(t, e.w, e.parent, 1)
	_, inputs := e.piCalls(t)
	require.That(t, len(inputs) == 2 && strings.Contains(inputs[1], op.OperationID) && strings.Contains(inputs[1], "fixture answer"), inputs)
	// A byte-identical public submission must survive a fresh projection.
	e.submitCompleted(t, e.parent, e.pi, "copy-report", inputs[1])
	e.requirePiDelivery(t, []string{"/fixture-hold", inputs[1], inputs[1]})
	e.stop()
	restartEdge(t, &e.edgeFixture)
	cold := coldEdge(t, e.edgeFixture, op.LogicalID) // original task stays visible in the child
	require.That(t, slices.Equal(journeyUsers(e.w.snapshot(cold.Session)), []string{"late"}))
	parent := coldEdge(t, e.edgeFixture, e.op("initial").LogicalID)
	users := journeyUsers(e.w.snapshot(parent.Session))
	require.That(t, slices.Equal(users, []string{"/fixture-hold", inputs[1]}), users)
}

func (e delegateControl) dispatch(t *testing.T, name string, args any) proto.OperationStatus {
	t.Helper()
	res := e.tool(t, name, args, false)
	var op proto.OperationStatus
	require.NoError(t, json.Unmarshal([]byte(stringify(res.StructuredContent)), &op))
	return op
}

func TestDelegatePiRejectedModelSwitch(t *testing.T) {
	e := newDelegateControl(t, false)
	first := e.dispatch(t, "create_subagent", map[string]string{"profile": "worker", "title": "Worker", "prompt": "first"})
	e.await(t, first.OperationID, "completed")
	waitFor(t, 5*time.Second, "first report", func() bool { return commands(t, e.root, "prompt") >= 3 })
	child := coldEdge(t, e.edgeFixture, first.LogicalID)
	in := e.w.secondPiInput(child.SessionInfo, "/reject-prompt")
	rejected := callResult[proto.OperationStatus](e.w, proto.MethodSessionSubmit, in)
	require.That(t, rejected.State == "failed" && rejected.NotDelivered && in.RouteID != first.RouteID, rejected)
	switched := e.w.snapshot(child.Session).Meta
	require.That(t, switched.Model.ID == "fixture-second" && switched.Thinking == in.Thinking, switched)

	next := e.dispatch(t, "send_message", map[string]string{"to": first.LogicalID, "message": "/fixture-hold"})
	require.That(t, next.State == "accepted" && next.RouteID == in.RouteID && next.Thinking == in.Thinking, next)
	_, inputs := e.piCalls(t)
	require.That(t, len(inputs) == 5 && strings.Contains(inputs[2], first.OperationID), inputs)
	e.requirePiDelivery(t, []string{"/fixture-hold", "first", inputs[2], "/reject-prompt", "/fixture-hold"}, 2)
	switches := wireCommands(t, e.root, "set_model")
	// One initialization per writer, then the user's switch. No switch back.
	require.That(t, len(switches) == 3 && switches[0]["modelId"] == "fixture-model" &&
		switches[1]["modelId"] == "fixture-model" && switches[2]["modelId"] == "fixture-second", switches)
}

func TestDelegateCodexRejectedRetry(t *testing.T) {
	for _, mode := range []string{"live", "restart", "user-interrupted-restart"} {
		t.Run(mode, func(t *testing.T) {
			e := newDelegateControl(t, false)
			parent := e.awaitPublished(t, e.parent).LogicalID
			cfg := filepath.Join(e.cxHome, "fixture.json")
			writeJSON(t, cfg, map[string]any{"unavailable": []string{"turn/start"}, "expectStart": "first"})
			first := e.dispatch(t, "create_subagent", map[string]string{"profile": "retry", "title": "Review", "prompt": "first"})
			require.That(t, first.State == "failed" && first.NotDelivered && first.NativeReceipt == "" && first.RouteID != "" && first.Thinking == "high", first)
			checkStarts := func(attempts int, model, effort string) {
				t.Helper()
				require.That(t, e.cxCount(t, "create") == 1 && e.cxCount(t, "turn/start") == attempts-1 && e.cxCount(t, "turn/steer") == 0)
				var thread string
				var starts []map[string]any
				for _, row := range edgeRows(t, filepath.Join(e.cxHome, "fixture-counts.jsonl")) {
					switch row["action"] {
					case "create":
						thread = row["thread"].(string)
					case "startAttempt":
						require.That(t, thread != "" && row["thread"] == thread && row["matches"] == true, row)
						starts = append(starts, row)
					}
				}
				require.That(t, len(starts) == attempts, starts)
				last := starts[len(starts)-1]
				require.That(t, last["model"] == model && last["effort"] == effort, last)
			}
			checkStarts(1, "codex-fixture-mini", "high")

			want, model, attempts := first, "codex-fixture-mini", 1
			if mode == "user-interrupted-restart" {
				writeJSON(t, cfg, map[string]any{"holdTurn": true, "expectStart": "direct"})
				child := coldEdge(t, e.edgeFixture, first.LogicalID)
				want = callResult[proto.OperationStatus](e.w, proto.MethodSessionSubmit, proto.SubmitParams{
					Session: child.Session, OperationID: "manual", RouteID: e.cx, Thinking: "low", Text: "direct",
				})
				require.That(t, want.State == "accepted" && want.RouteID != first.RouteID && want.Thinking == "low", want)
				e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: child.Session}, nil)
				stopped := e.await(t, "manual", "failed")
				require.That(t, stopped.Reason == "interrupted" && !stopped.NotDelivered, stopped)
				model, attempts = "codex-fixture", 2
				checkStarts(attempts, model, want.Thinking)
			}
			writeJSON(t, cfg, map[string]any{"holdTurn": true, "expectStart": "replacement"})
			if mode != "live" {
				e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: e.parent}, nil)
				e.await(t, "initial", "failed")
				e.restartParent(t, parent)
			}
			require.That(t, e.op(first.OperationID) == first && e.cxCount(t, "startAttempt") == attempts, first)
			next := e.dispatch(t, "send_message", map[string]string{"to": first.LogicalID, "message": "replacement"})
			require.That(t, next.State == "accepted" && next.OperationID != first.OperationID && next.LogicalID == first.LogicalID &&
				next.RouteID == want.RouteID && next.Thinking == want.Thinking && next.NativeReceipt != "", next)
			require.That(t, e.op(first.OperationID) == first && e.op(next.OperationID) == next)
			checkStarts(attempts+1, model, want.Thinking)
		})
	}
}

func TestDelegateCodexUnknownReuse(t *testing.T) {
	for _, state := range []string{"unknown", "acknowledged"} {
		t.Run(state, func(t *testing.T) {
			e := newDelegateControl(t, false)
			parent := e.awaitPublished(t, e.parent).LogicalID
			cfg := filepath.Join(e.cxHome, "fixture.json")
			writeJSON(t, cfg, map[string]any{"lostTurnAck": true, "processLocalRun": true, "expectStart": "first"})
			first := e.dispatch(t, "create_subagent", map[string]string{"profile": "retry", "title": "Review", "prompt": "first"})
			require.That(t, first.State == "unknown" && !first.NotDelivered && first.NativeReceipt == "" && first.RouteID != "" && first.Thinking == "high", first)
			e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: e.parent}, nil)
			e.await(t, "initial", "failed")
			writeJSON(t, cfg, map[string]any{"holdTurn": true, "expectStart": "fresh"})
			e.restartParent(t, parent)
			if state == "acknowledged" {
				ack := callResult[proto.OperationStatus](e.w, proto.MethodOperationsAcknowledge, proto.OperationRef{OperationID: first.OperationID})
				first.State, first.Seq = state, 7
				require.That(t, ack == first, ack, first)
			}

			e.tool(t, "archive_subagent", map[string]string{"logicalId": first.LogicalID, "operationId": first.OperationID}, true)
			list := stringify(e.tool(t, "list_subagents", map[string]string{}, false).StructuredContent)
			if !strings.Contains(list, `"model":"codex-fixture-mini"`) {
				t.Errorf("missing initial model: %s", list)
			}
			next := e.dispatch(t, "send_message", map[string]string{"to": first.LogicalID, "message": "fresh"})
			require.That(t, next.State == "accepted" && next.OperationID != first.OperationID && next.LogicalID == first.LogicalID &&
				next.RouteID == first.RouteID && next.Thinking == first.Thinking, next)
			require.That(t, e.op(first.OperationID) == first && e.cxCount(t, "turn/start") == 2 && e.cxCount(t, "startAttempt") == 2 && e.cxCount(t, "turn/steer") == 0)
			for _, row := range edgeRows(t, filepath.Join(e.cxHome, "fixture-counts.jsonl")) {
				if row["action"] == "startAttempt" {
					require.That(t, row["matches"] == true && row["model"] == "codex-fixture-mini" && row["effort"] == "high", row)
				}
			}
		})
	}
}

func TestDelegatePrivateDraft(t *testing.T) {
	for _, action := range []string{"steer", "interrupt", "rejected"} {
		t.Run(action, func(t *testing.T) {
			// Keep the selected leaf on settings, even after a user entry is written.
			t.Setenv("MOGU_TEST_DRAFT_LEAF", "settings")
			e := newDelegateControl(t, false)
			prompt := "/controller-hold"
			if action == "rejected" {
				prompt = "/reject-prompt"
			}
			op := e.dispatch(t, "create_subagent", map[string]string{"profile": "worker", "title": "Draft", "prompt": prompt})
			pid, _ := e.piCalls(t)
			if action == "interrupt" {
				require.That(t, op.State == "accepted", op)
				e.tool(t, "interrupt_subagent", map[string]string{"logicalId": op.LogicalID, "operationId": op.OperationID}, false)
				stopped := e.await(t, op.OperationID, "failed")
				require.That(t, stopped.Reason == "interrupted" && commands(t, e.root, "abort") == 1, stopped)
				waitFor(t, 5*time.Second, "interruption reported to draft parent", func() bool {
					_, inputs := e.piCalls(t)
					return len(inputs) >= 3
				})
				e.requirePiDelivery(t, []string{"/fixture-hold", prompt,
					fmt.Sprintf("[Subagent %s · operation %s · failed]\ninterrupted", op.LogicalID, op.OperationID)}, 2)
				return
			}
			msg, want, steers := "steer draft", "completed", []int{2}
			if action == "rejected" {
				require.That(t, op.State == "failed" && op.Reason == "not_accepted", op)
				msg, want, steers = "/fixture-hold", "accepted", nil
			}
			next := e.dispatch(t, "send_message", map[string]string{"to": op.LogicalID, "message": msg})
			after, _ := e.piCalls(t)
			require.That(t, after == pid && next.LogicalID == op.LogicalID && next.State == want && next.RouteID == op.RouteID && next.OperationID != op.OperationID, next)
			e.requirePiDelivery(t, []string{"/fixture-hold", prompt, msg}, steers...)
		})
	}
}

func TestDelegateDraftParent(t *testing.T) {
	t.Setenv("MOGU_TEST_DRAFT_LEAF", "settings")
	e := newDelegateControl(t, false)
	op := e.dispatch(t, "create_subagent", map[string]string{"profile": "worker", "title": "Worker", "prompt": "/fixture-hold"})
	pid, _ := e.piCalls(t)
	child := e
	child.client = piMCP(t, e.fixture, pid).connect(t)
	report := child.dispatch(t, "send_message", map[string]string{"message": "progress"})
	require.That(t, report.LogicalID == e.op("initial").LogicalID && report.State == "completed", report)
	e.settle(t)
	e.await(t, op.OperationID, "completed")
	waitFor(t, 5*time.Second, "result steered to draft parent", func() bool {
		_, inputs := e.piCalls(t)
		return len(inputs) >= 4
	})
	e.requirePiDelivery(t, []string{"/fixture-hold", "/fixture-hold",
		fmt.Sprintf("[Subagent %s · Worker]\nprogress", op.LogicalID),
		fmt.Sprintf("[Subagent %s · operation %s · completed]\nsettled", op.LogicalID, op.OperationID)}, 2, 3)
}

func TestDelegateBeforeParentACK(t *testing.T) {
	for _, kind := range []string{"manual", "automatic"} {
		t.Run(kind, func(t *testing.T) {
			t.Setenv("MOGU_TEST_DRAFT_LEAF", "settings")
			e := edgeBackendFixture(t, func(cfg *daemon.Config) {
				cfg.Delegates = map[string]daemon.DelegateProfile{
					"worker": {Backend: "pi", Model: "fixture-model", Description: "Run a task"},
				}
			})
			parent := e.newEdgeSession(e.pi, "parent")
			const first = "/controller-before-ack"
			id := e.w.send(proto.MethodSessionSubmit, proto.SubmitParams{Session: parent.Session, RouteID: e.pi, OperationID: "initial", Text: first})
			e.w.until(parent.Session, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.NativeName == "draft sent" })
			ref := e.piControlRef(t)
			pid, _ := e.piCalls(t)
			owner := delegateControl{e, parent.Session, piMCP(t, e.fixture, pid).connect(t)}
			op := owner.dispatch(t, "create_subagent", map[string]string{"profile": "worker", "title": "Worker", "prompt": "/fixture-hold"})

			var done chan askResult
			if kind == "manual" {
				pid, _ := e.piCalls(t)
				child := piMCP(t, e.fixture, pid).connect(t)
				done = make(chan askResult, 1)
				go func() {
					res, err := child.CallTool(t.Context(), &sdk.CallToolParams{Name: "send_message", Arguments: map[string]string{"message": "progress"}})
					done <- askResult{res, err}
				}()
			} else {
				e.settle(t)
				e.await(t, op.OperationID, "completed")
			}
			waitFor(t, 3*time.Second, "report waiting for parent ACK", func() bool { return e.s.PendingDelegateWake(parent.Session) })
			require.That(t, e.op("initial").State == "send_attempting", "parent was not awaiting its first ACK")
			e.requirePiDelivery(t, []string{first, "/fixture-hold"})
			e.control(t, ref, `{"type":"fixture_prompt_response","success":true,"data":{"disposition":"started"}}`)
			var initial proto.OperationStatus
			err := e.w.wait(id, &initial)
			require.That(t, err == nil && initial.State == "accepted", err, initial)

			want := []string{first, "/fixture-hold"}
			steers := []int{2}
			if done != nil {
				got := waitAsk(t, done)
				require.NoError(t, got.err)
				require.That(t, !got.result.IsError, stringify(got.result.Content))
				var report proto.OperationStatus
				require.NoError(t, json.Unmarshal([]byte(stringify(got.result.StructuredContent)), &report))
				require.That(t, report.State == "completed" && report.LogicalID == initial.LogicalID && report.RouteID == initial.RouteID, report)
				want = append(want, fmt.Sprintf("[Subagent %s · Worker]\nprogress", op.LogicalID))
				steers = append(steers, 3)
				e.settle(t)
				e.await(t, op.OperationID, "completed")
			}
			want = append(want, fmt.Sprintf("[Subagent %s · operation %s · completed]\nsettled", op.LogicalID, op.OperationID))
			waitFor(t, 5*time.Second, "result steered after parent ACK", func() bool { return commands(t, e.root, "prompt") >= len(want) })
			e.requirePiDelivery(t, want, steers...)
		})
	}
}

func TestDelegateLongResult(t *testing.T) {
	e := newDelegateControl(t, false)
	op := e.dispatch(t, "create_subagent", map[string]string{"profile": "worker", "title": "Worker", "prompt": "/fixture-hold"})
	reply := strings.Repeat("检查", 1500)
	e.control(t, e.piControlRef(t),
		fmt.Sprintf(`{"type":"message_end","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":%q}]}}`, reply),
		`{"type":"agent_settled"}`)
	e.await(t, op.OperationID, "completed")
	waitFor(t, 5*time.Second, "long completion report", func() bool { return commands(t, e.root, "prompt") >= 3 })
	_, inputs := e.piCalls(t)
	require.That(t, len(inputs) == 3 && strings.Contains(inputs[2], op.OperationID), len(inputs))
	_, report, ok := strings.Cut(inputs[2], "\n")
	const marker = "… [truncated]"
	want := reply[:(8192-len(marker))/3*3] + marker
	require.That(t, ok && report == want, "report bytes", len(report), len(want))

	var list toolList
	res := e.tool(t, "list_subagents", map[string]string{"logicalId": op.LogicalID}, false)
	require.NoError(t, json.Unmarshal([]byte(stringify(res.StructuredContent)), &list))
	require.That(t, len(list.Subagents) == 1)
	last := list.Subagents[0].LastDispatch
	require.That(t, last.OperationID == op.OperationID && last.SummaryTruncated && last.Summary == reply[:(2048-len("…"))/3*3]+"…", "summary bytes", len(last.Summary))
}

func TestDelegateAlreadyReported(t *testing.T) {
	t.Run("normal", func(t *testing.T) { testDelegateAlreadyReported(t, false) })
	t.Run("receipt-retry", func(t *testing.T) { testDelegateAlreadyReported(t, true) })
}

func testDelegateAlreadyReported(t *testing.T, failReceipt bool) {
	e := newDelegateControl(t, false)
	e.settle(t)
	e.await(t, "initial", "completed")
	first := e.dispatch(t, "create_subagent", map[string]string{"profile": "worker", "title": "Worker", "prompt": "/fixture-hold"})
	pid, _ := e.piCalls(t)
	child := e
	child.client = piMCP(t, e.fixture, pid).connect(t)
	// Dispatch can return before the child's native identity is public.
	published := func(row proto.SessionInfo) bool {
		return row.LogicalID == first.LogicalID && row.Source != "" && row.NativeID != ""
	}
	for rows := liveList(e.w); !slices.ContainsFunc(rows, published); {
		rows = readWireEvent[proto.SessionsLive](e.w, proto.EventSessionsLive).Sessions
	}
	h := coldEdge(t, e.edgeFixture, first.LogicalID).Session
	title := "Worker"
	if failReceipt {
		title = "Receipt review"
		e.w.call(proto.MethodSessionsRename, proto.SessionsRenameParams{LogicalID: first.LogicalID, Name: title}, nil)
	}
	// Wait for a subsequent event, not a title that was already visible.
	e.control(t, e.piControlRef(t), `{"type":"fixture_marker","name":"Native worker"}`, `{"type":"compaction_start"}`)
	view := e.w.until(h, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Compacting })
	require.That(t, view.Meta.Title == title, view.Meta.Title)
	e.control(t, e.piControlRef(t), `{"type":"compaction_end"}`)
	args := map[string]string{"message": "settled"}
	if failReceipt {
		parent, id := child.failAcceptance(t, "send_message", args)
		report := e.await(t, id, "completed")
		require.That(t, report.LogicalID == parent && parent == e.op("initial").LogicalID, report)
	} else {
		res := child.tool(t, "send_message", args, false)
		var report proto.OperationStatus
		require.NoError(t, json.Unmarshal([]byte(stringify(res.StructuredContent)), &report))
		require.That(t, !strings.Contains(stringify(res.StructuredContent), `"action"`), res.StructuredContent)
		e.await(t, report.OperationID, "completed")
		_, inputs := e.piCalls(t)
		e.w.fails(proto.CodeConflict, proto.MethodSessionSubmit, proto.SubmitParams{
			Session: e.parent, RouteID: report.RouteID, Thinking: report.Thinking,
			OperationID: report.OperationID, Text: inputs[len(inputs)-1],
		})
	}
	e.settle(t) // Child's final reply is also "settled".
	e.await(t, first.OperationID, "completed")
	waitFor(t, 5*time.Second, "completed dispatch summary", func() bool {
		list := stringify(e.tool(t, "list_subagents", map[string]string{}, false).StructuredContent)
		return strings.Contains(list, first.OperationID) && strings.Contains(list, `"summary":"settled"`)
	})

	// A failed permit does not deliver the report. This dispatch must wake the parent.
	next := e.dispatch(t, "send_message", map[string]string{"to": first.LogicalID, "message": "/controller-hold"})
	daemon.InstallReviewFault(e.s, "", "send_attempting")
	missed := child.dispatch(t, "send_message", args)
	require.That(t, missed.State == "failed" && missed.NotDelivered, missed)
	e.settle(t)
	e.await(t, next.OperationID, "completed")
	awaitQuietReplies(t, e.w, e.parent, 2)
	_, inputs := e.piCalls(t)
	require.That(t, len(inputs) == 5 && strings.Contains(inputs[2], "settled") && !strings.Contains(inputs[2], first.OperationID) && strings.Contains(inputs[4], next.OperationID), inputs)
	e.requirePiDelivery(t, []string{"/fixture-hold", "/fixture-hold", fmt.Sprintf("[Subagent %s · %s]\nsettled", first.LogicalID, title), "/controller-hold", inputs[4]})
}

func TestDelegateOtherParent(t *testing.T) {
	e := newDelegateControl(t, false)
	op, child, d := e.start(t, "private")
	other := e.newEdgeSession(e.pi, "other")
	e.submit(other.Session, e.pi, "unrelated", "/controller-hold", "accepted")
	pid, _ := e.piCalls(t)
	e.client = piMCP(t, e.fixture, pid).connect(t)
	list := e.tool(t, "list_subagents", map[string]string{}, false)
	require.That(t, stringify(list.StructuredContent) == `{"subagents":[]}`, list.StructuredContent)
	list = e.tool(t, "list_subagents", map[string]any{"logicalId": op.LogicalID, "compact": true}, false)
	require.That(t, stringify(list.StructuredContent) == `{"subagents":[]}`, list.StructuredContent)
	missing := e.tool(t, "list_subagents", map[string]string{"operationId": "missing"}, true)
	foreign := e.tool(t, "list_subagents", map[string]string{"operationId": op.OperationID}, true)
	require.That(t, stringify(missing.Content) == stringify(foreign.Content), foreign.Content)
	e.tool(t, "send_message", map[string]string{"to": op.LogicalID, "message": "wrong parent"}, true)
	e.tool(t, "interrupt_subagent", map[string]string{"logicalId": op.LogicalID, "operationId": op.OperationID}, true)
	require.That(t, e.op(op.OperationID).State == "accepted" && e.w.snapshot(child).Meta.Busy)
	edgeAnswer(e.w, child, d)
	e.await(t, op.OperationID, "completed")
	e.tool(t, "archive_subagent", map[string]string{"logicalId": op.LogicalID, "operationId": op.OperationID}, true)
	require.That(t, !e.w.snapshot(child).Meta.Hidden)
	require.That(t, e.cxCount(t, "turn/start") == 1 && e.cxCount(t, "turn/steer") == 0 && e.cxCount(t, "turn/interrupt") == 0)
}

func TestDelegateTargetedInterrupt(t *testing.T) {
	e := newDelegateControl(t, false)
	op, child, _ := e.start(t, "interrupt")
	interrupt := func(id string, wantError bool) {
		t.Helper()
		e.tool(t, "interrupt_subagent", map[string]string{"logicalId": op.LogicalID, "operationId": id}, wantError)
	}
	interrupt(op.OperationID, false)
	stopped := e.await(t, op.OperationID, "failed")
	require.That(t, stopped.Reason == "interrupted" && e.cxCount(t, "turn/interrupt") == 1, stopped)
	waitFor(t, 5*time.Second, "child interruption report", func() bool { return commands(t, e.root, "prompt") >= 2 })
	e.submit(child, e.cx, "user", "direct input", "accepted")
	d := e.w.singleRouteDialog(child, 3*time.Second)
	interrupt(op.OperationID, true) // stale delegated operation
	interrupt("user", true)         // matching current operation, but not delegated
	require.That(t, e.op("user").State == "accepted" && e.w.snapshot(child).Meta.Busy, "direct user turn interrupted")
	edgeAnswer(e.w, child, d)
	e.await(t, "user", "completed")
	e.settle(t)
	e.await(t, "initial", "completed")
	require.That(t, e.cxCount(t, "turn/start") == 2 && e.cxCount(t, "turn/interrupt") == 1 && e.cxCount(t, "command-accepted") == 1)
	_, inputs := e.piCalls(t)
	require.That(t, len(inputs) == 2 && strings.Contains(inputs[1], op.LogicalID) && strings.Contains(inputs[1], "interrupted"), inputs)
}

func (e delegateControl) failAcceptance(t *testing.T, name string, args map[string]string) (child, id string) {
	t.Helper()
	daemon.InstallReviewFault(e.s, "", "accepted")
	res := e.tool(t, name, args, true)
	msg := res.Content[0].(*sdk.TextContent).Text
	n, err := fmt.Sscanf(msg, "reconciliation_required: logicalId=%s operationId=%s", &child, &id)
	require.That(t, err == nil && n == 2 && strings.Contains(msg, "do not resend") && !strings.Contains(msg, e.root), msg)
	if name == "send_message" && args["to"] == "" {
		require.That(t, !strings.Contains(msg, "list_subagents") && strings.Contains(msg, "check delivery status"), msg)
	} else {
		require.That(t, strings.Contains(msg, "list_subagents with operationId alone"), msg)
	}
	return child, id
}

func TestDelegateExitBeforeReceiptRetry(t *testing.T) {
	e := newDelegateControl(t, false)
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{
		"requests": []string{"command"}, "liveProgress": 1, "liveBurst": "gated", "exitAfterRequest": true,
	})
	child, id := e.failAcceptance(t, "create_subagent", map[string]string{"profile": "review", "title": "Review", "prompt": "check"})
	// Release the terminal event and EOF only after the ACK write failed.
	writeJSON(t, filepath.Join(e.cxHome, "release-burst"), true)
	op := e.await(t, id, "completed")
	require.That(t, op.LogicalID == child && op.NativeReceipt != "" && op.Reason == "", op)
	waitFor(t, 5*time.Second, "one delegated result after writer exit", func() bool {
		return commands(t, e.root, "prompt") >= 2
	})
	e.settle(t)
	e.await(t, "initial", "completed")
	report := fmt.Sprintf("[Subagent %s · operation %s · completed]\nfixture answer", child, id)
	e.requirePiDelivery(t, []string{"/fixture-hold", report}, 1)
	list := stringify(e.tool(t, "list_subagents", map[string]string{}, false).StructuredContent)
	require.That(t, strings.Contains(list, id) && strings.Contains(list, `"summary":"fixture answer"`), list)
	require.That(t, e.cxCount(t, "turn/start") == 1 && e.cxCount(t, "turn/steer") == 0 && e.cxCount(t, "thread/resume") == 0)
}

func TestDelegateReceiptErrorIDs(t *testing.T) {
	e := newDelegateControl(t, false)
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"holdTurn": true})
	send := func(name string, args map[string]string) proto.OperationStatus {
		t.Helper()
		child, id := e.failAcceptance(t, name, args)
		op := e.await(t, id, "accepted")
		require.That(t, op.LogicalID == child && op.OperationID == id, op)
		return op
	}
	first := send("create_subagent", map[string]string{"profile": "review", "title": "Review", "prompt": "check"})
	steer := send("send_message", map[string]string{"to": first.LogicalID, "message": "more"})
	require.That(t, first.LogicalID == steer.LogicalID && first.OperationID != steer.OperationID && first.NativeReceipt != "" && first.NativeReceipt == steer.NativeReceipt, first, steer)
	e.checkReceipt(t, first, "dispatch")
	e.checkReceipt(t, steer, "steer")
	e.tool(t, "interrupt_subagent", map[string]string{"logicalId": first.LogicalID, "operationId": first.OperationID}, false)
	e.await(t, first.OperationID, "failed")
	require.That(t, e.cxCount(t, "create") == 1 && e.cxCount(t, "turn/start") == 1 && e.cxCount(t, "turn/steer") == 1 && e.cxCount(t, "turn/interrupt") == 1)
}

func TestDelegateSteerIsNotDispatch(t *testing.T) {
	e := newDelegateControl(t, false)
	op, child, d := e.start(t, "first")
	daemon.InstallReviewFault(e.s, op.OperationID, "completed") // retry only the receipt, then report
	edgeAnswer(e.w, child, d)
	e.await(t, op.OperationID, "completed")
	waitFor(t, 5*time.Second, "first completion", func() bool { return commands(t, e.root, "prompt") == 2 })
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"holdTurn": true})
	e.submit(child, e.cx, "direct", "user turn", "accepted")
	require.That(t, e.cxCount(t, "turn/start") == 2 && e.cxCount(t, "turn/steer") == 0)

	// Parent send_message must not steer a direct user turn or turn it into a fresh dispatch.
	res := e.tool(t, "send_message", map[string]string{"to": op.LogicalID, "message": "additional context"}, true)
	require.That(t, strings.Contains(stringify(res.Content), "writer_busy"), res.Content)
	require.That(t, e.cxCount(t, "turn/start") == 2 && e.cxCount(t, "turn/steer") == 0 && e.cxCount(t, "turn/interrupt") == 0 && e.op("direct").State == "accepted")
	list := stringify(e.tool(t, "list_subagents", map[string]string{}, false).StructuredContent)
	require.That(t, strings.Contains(list, op.OperationID) && strings.Contains(list, "fixture answer"), list)

	// The user can still steer their own active turn; parent send_message stays rejected.
	e.submit(child, e.cx, "user-steer", "user follow-up", "accepted")
	require.That(t, e.cxCount(t, "turn/start") == 2 && e.cxCount(t, "turn/steer") == 1)
	res = e.tool(t, "send_message", map[string]string{"to": op.LogicalID, "message": "still busy"}, true)
	require.That(t, strings.Contains(stringify(res.Content), "writer_busy"), res.Content)
	require.That(t, e.cxCount(t, "turn/start") == 2 && e.cxCount(t, "turn/steer") == 1 && e.op("direct").State == "accepted")
	e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: child, Operation: "direct"}, nil)
	e.await(t, "direct", "failed")
	e.await(t, "user-steer", "failed")

	// Parent send_message can start a new primary dispatch once idle and steer that dispatch,
	// without making the steer interruptible or replacing lastDispatch.
	second := e.dispatch(t, "send_message", map[string]string{"to": op.LogicalID, "message": "second task"})
	require.That(t, second.State == "accepted" && second.OperationID != op.OperationID && e.cxCount(t, "turn/start") == 3 && e.cxCount(t, "turn/steer") == 1, second)
	steer := e.dispatch(t, "send_message", map[string]string{"to": op.LogicalID, "message": "additional context"})
	require.That(t, steer.State == "accepted" && steer.OperationID != second.OperationID && steer.NativeReceipt == second.NativeReceipt &&
		e.cxCount(t, "turn/start") == 3 && e.cxCount(t, "turn/steer") == 2, steer)
	e.tool(t, "interrupt_subagent", map[string]string{"logicalId": op.LogicalID, "operationId": steer.OperationID}, true)
	require.That(t, e.cxCount(t, "turn/interrupt") == 1 && e.op(second.OperationID).State == "accepted")
	list = stringify(e.tool(t, "list_subagents", map[string]string{}, false).StructuredContent)
	require.That(t, strings.Contains(list, second.OperationID) && !strings.Contains(list, steer.OperationID), list)
	e.tool(t, "interrupt_subagent", map[string]string{"logicalId": op.LogicalID, "operationId": second.OperationID}, false)
	e.await(t, second.OperationID, "failed")
	require.That(t, e.cxCount(t, "turn/interrupt") == 2)
}

func TestDelegateUnkeyedUserTurnRejectsParentSteer(t *testing.T) {
	e := newDelegateControl(t, false)
	first := e.dispatch(t, "create_subagent", map[string]string{"profile": "worker", "title": "Worker", "prompt": "first"})
	e.await(t, first.OperationID, "completed")
	waitFor(t, 5*time.Second, "first report", func() bool { return commands(t, e.root, "prompt") == 3 })
	child := coldEdge(t, e.edgeFixture, first.LogicalID)
	e.submit(child.Session, e.pi, "direct-pi", "/fixture-hold", "accepted")
	require.That(t, commands(t, e.root, "prompt") == 4)

	res := e.tool(t, "send_message", map[string]string{"to": first.LogicalID, "message": "should not steer"}, true)
	require.That(t, strings.Contains(stringify(res.Content), "writer_busy"), res.Content)
	require.That(t, commands(t, e.root, "prompt") == 4 && e.op("direct-pi").State == "accepted")

	e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: child.Session, Operation: "direct-pi"}, nil)
	e.await(t, "direct-pi", "failed")

	next := e.dispatch(t, "send_message", map[string]string{"to": first.LogicalID, "message": "/fixture-hold"})
	require.That(t, next.State == "accepted" && next.OperationID != first.OperationID, next)
	steer := e.dispatch(t, "send_message", map[string]string{"to": first.LogicalID, "message": "follow-up"})
	require.That(t, steer.State == "completed" && steer.OperationID != next.OperationID, steer)
	e.tool(t, "interrupt_subagent", map[string]string{"logicalId": first.LogicalID, "operationId": steer.OperationID}, true)
	require.That(t, e.op(next.OperationID).State == "accepted")
	e.tool(t, "interrupt_subagent", map[string]string{"logicalId": first.LogicalID, "operationId": next.OperationID}, false)
	e.await(t, next.OperationID, "failed")
}

func TestDelegateArchive(t *testing.T) {
	e := newDelegateControl(t, false)
	parent := e.awaitPublished(t, e.parent).LogicalID
	op := e.publishedWorker(t, map[string]string{"profile": "worker", "title": "Temporary", "prompt": "check"})
	e.await(t, op.OperationID, "completed")
	child := coldEdge(t, e.edgeFixture, op.LogicalID)
	require.That(t, child.DelegatedAt > 0, child)
	args := map[string]string{"logicalId": op.LogicalID, "operationId": op.OperationID}
	list := func(all bool) string {
		return stringify(e.tool(t, "list_subagents", map[string]bool{"includeArchived": all}, false).StructuredContent)
	}
	for range 2 {
		result := e.tool(t, "archive_subagent", args, false)
		require.That(t, strings.Contains(stringify(result.StructuredContent), op.LogicalID), result)
	}
	require.That(t, e.w.snapshot(child.Session).Meta.Hidden)
	require.That(t, list(false) == `{"subagents":[]}`)
	all := list(true)
	require.That(t, strings.Contains(all, `"archived":true`) && strings.Contains(all, op.OperationID), all)
	e.tool(t, "send_message", map[string]string{"to": op.LogicalID, "message": "stale"}, true)
	e.w.call(proto.MethodSessionsRestore, proto.LogicalRef{LogicalID: op.LogicalID}, nil)
	require.That(t, !e.w.snapshot(child.Session).Meta.Hidden && strings.Contains(list(false), op.OperationID))
	next := e.dispatch(t, "send_message", map[string]string{"to": op.LogicalID, "message": "again"})
	e.await(t, next.OperationID, "completed")
	e.tool(t, "archive_subagent", args, true)
	require.That(t, !e.w.snapshot(child.Session).Meta.Hidden)
	e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: e.parent}, nil)
	e.await(t, "initial", "failed")

	// Archiving a cold child needs neither a profile nor a writer. The
	// parent's deletion preview and confirmation still include this child.
	e.restartParent(t, parent)
	page := callResult[proto.SessionsListResult](e.w, proto.MethodSessionsList, proto.SessionsListParams{DelegatedBy: parent})
	require.That(t, len(page.Sessions) == 1 && page.Sessions[0].DelegatedAt == child.DelegatedAt, page)
	args["operationId"] = next.OperationID
	before := starts(t, e.root)
	e.tool(t, "archive_subagent", args, false)
	require.That(t, list(false) == `{"subagents":[]}` && starts(t, e.root) == before)
	e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: e.parent}, nil)
	e.await(t, "after-restart", "failed")
	del := confirmGroup(t, e.w, proto.SessionsDeleteParams{LogicalID: parent}, 1)
	e.w.call(proto.MethodSessionsDelete, del, nil)
	requireMemberDeleted(t, child.File)
}

func TestDelegateArchiveDeliveryChanges(t *testing.T) {
	e := newDelegateControl(t, false)
	parent := e.awaitPublished(t, e.parent).LogicalID
	op, child, dialog := e.start(t, "first")
	edgeAnswer(e.w, child, dialog)
	e.await(t, op.OperationID, "completed")
	waitFor(t, 5*time.Second, "first report", func() bool { return commands(t, e.root, "prompt") == 2 })
	e.w.call(proto.MethodSessionsHide, proto.LogicalRef{LogicalID: op.LogicalID}, nil)

	// The parent is subscribed to the list, not to the child's receipts.
	check := func(want int, change string, from int) int {
		t.Helper()
		page := callResult[proto.SessionsListResult](e.w, proto.MethodSessionsList, proto.SessionsListParams{DelegatedBy: parent, OmitArchived: true})
		require.That(t, page.Total == want && len(page.Sessions) == want, change, page)
		if from >= 0 && !eventSince(e.w, proto.EventSessionsChanged, from) {
			t.Errorf("missing list notification on %s", change)
		}
		return len(e.w.events)
	}
	mark := check(0, "hide", -1)
	e.submit(child, e.cx, "direct", "user turn", "accepted")
	prompt := e.w.singleRouteDialog(child, 3*time.Second)
	mark = check(1, "direct submission", mark)
	edgeAnswer(e.w, child, prompt)
	e.await(t, "direct", "completed")
	mark = check(0, "direct settlement", mark)

	cfg := filepath.Join(e.cxHome, "fixture.json")
	writeJSON(t, cfg, map[string]any{"lostTurnAck": true, "processLocalRun": true})
	e.submit(child, e.cx, "lost", "another turn", "unknown")
	check(1, "lost acknowledgement", mark)
	list := stringify(e.tool(t, "list_subagents", map[string]bool{"includeArchived": true}, false).StructuredContent)
	if !strings.Contains(list, `"pending":true`) || !strings.Contains(list, op.OperationID) || !strings.Contains(list, `"state":"completed"`) {
		t.Errorf("expected pending work alongside the previous delegation: %s", list)
	}

	// Without an actor, only the successful idle proof clears the tail fence.
	e.stop()
	writeJSON(t, cfg, map[string]any{})
	restartEdge(t, &e.edgeFixture)
	mark = check(1, "restart", -1)
	e.w.call(proto.MethodOperationsAcknowledge, proto.OperationRef{OperationID: "lost"}, nil)
	check(0, "cold reconciliation", mark)
	require.That(t, e.cxCount(t, "turn/start") == 3)
}

func TestDelegateArchivedApproval(t *testing.T) {
	e := newDelegateControl(t, false)
	parent := e.awaitPublished(t, e.parent).LogicalID
	op, child, dialog := e.start(t, "review")
	e.tool(t, "archive_subagent", map[string]string{"logicalId": op.LogicalID, "operationId": op.OperationID}, true)
	require.That(t, !e.w.snapshot(child).Meta.Hidden)
	for _, id := range []string{op.LogicalID, parent} {
		e.w.call(proto.MethodSessionsHide, proto.LogicalRef{LogicalID: id}, nil)
	}
	list := stringify(e.tool(t, "list_subagents", map[string]string{}, false).StructuredContent)
	require.That(t, strings.Contains(list, op.OperationID) && strings.Contains(list, `"archived":true`) && strings.Contains(list, `"status":"waiting"`), list)
	rows := liveList(e.w)
	require.That(t, slices.ContainsFunc(rows, func(r proto.SessionInfo) bool {
		return r.LogicalID == op.LogicalID && r.DelegatedBy == parent && r.Hidden && r.Status == proto.StatusWaiting
	}), rows)
	e.w.call(proto.MethodSessionUnsubscribe, proto.SessionRef{Session: child}, nil)
	opened := callResult[proto.SessionOpened](e.w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: op.LogicalID})
	require.That(t, opened.Session.Session == child, opened)
	prompt := e.w.singleRouteDialog(child, 3*time.Second)
	require.That(t, prompt.ID == dialog.ID && prompt.BindingEpoch == dialog.BindingEpoch && e.cxCount(t, "command-accepted") == 0, prompt)
	edgeAnswer(e.w, child, prompt)
	e.await(t, op.OperationID, "completed")
	meta := e.w.snapshot(child).Meta
	require.That(t, meta.Hidden && len(meta.Dialogs) == 0 && e.cxCount(t, "command-accepted") == 1, meta)
}

func TestDelegateParallelCompletion(t *testing.T) {
	e := newDelegateControl(t, false)
	parent := e.awaitPublished(t, e.parent).LogicalID
	const count = 5
	var children [count]struct {
		op     proto.OperationStatus
		handle string
		dialog proto.Dialog
	}
	for i := range children {
		c := &children[i]
		c.op, c.handle, c.dialog = e.start(t, fmt.Sprintf("parallel %d", i))
	}
	e.settle(t)
	e.await(t, "initial", "completed")
	list := func(state string) bool {
		t.Helper()
		q := proto.SessionsListParams{DelegatedBy: parent, Limit: 2}
		seen := map[string]bool{}
		for {
			var page proto.SessionsListResult
			err := e.w.wait(e.w.send(proto.MethodSessionsList, q), &page)
			// A parent wake can advance the global list generation between
			// pages. Discard the partial snapshot, never the dispatches.
			if err != nil && q.Cursor != "" && err.Code == proto.CodeUnavailable && err.Reason == "list_changed" {
				return false
			}
			require.That(t, err == nil, err)
			require.That(t, page.Total == count && len(seen)+len(page.Sessions) <= count, page)
			require.That(t, len(page.Sessions) > 0 && len(page.Sessions) <= q.Limit, page)
			for _, child := range page.Sessions {
				require.That(t, child.DelegatedBy == parent && child.LastDispatch == state && !seen[child.LogicalID], child)
				seen[child.LogicalID] = true
			}
			if q.Cursor = page.Next; q.Cursor == "" {
				break
			}
		}
		for _, c := range children {
			require.That(t, seen[c.op.LogicalID], c.op)
		}
		return true
	}
	waitFor(t, 3*time.Second, "pending child pages", func() bool { return list("") })
	require.That(t, e.cxCount(t, "command-accepted") == 0)
	// Release every approval without waiting for any terminal event. Each
	// result must reach the model once, even if another wake is starting.
	for _, c := range children {
		edgeAnswer(e.w, c.handle, c.dialog)
	}
	for _, c := range children {
		e.await(t, c.op.OperationID, "completed")
	}
	waitFor(t, 3*time.Second, "completed child pages", func() bool { return list("completed") })
	waitFor(t, 5*time.Second, "all subagent results", func() bool {
		_, inputs := e.piCalls(t)
		return strings.Count(strings.Join(inputs, "\n"), "fixture answer") == count
	})
	e.w.until(e.parent, 3*time.Second, func(s proto.Snapshot) bool { return !s.Meta.Busy })
	_, inputs := e.piCalls(t)
	joined := strings.Join(inputs, "\n")
	for _, c := range children {
		require.That(t, strings.Count(joined, c.op.LogicalID) == 1, inputs)
	}
	require.That(t, e.cxCount(t, "turn/start") == count && e.cxCount(t, "command-accepted") == count)
	users := journeyUsers(e.w.snapshot(e.parent))
	require.That(t, slices.Equal(users, []string{"/fixture-hold"}), users)
}
