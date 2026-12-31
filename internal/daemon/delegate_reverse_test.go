//go:build linux

package daemon_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestCodexMCPDelegatePi(t *testing.T) {
	for _, mode := range []string{"steer", "failed-before-ack", "busy"} {
		t.Run(mode, func(t *testing.T) { testCodexMCPDelegatePi(t, mode) })
	}
}

func testCodexMCPDelegatePi(t *testing.T, mode string) {
	e := edgeBackendFixture(t, func(cfg *daemon.Config) {
		cfg.Delegates = map[string]daemon.DelegateProfile{
			"worker": {Backend: "pi", Model: "fixture-model", Description: "Run a task"},
		}
	})
	args := map[string]string{"profile": "worker", "title": "Worker", "prompt": "/fixture-hold"}
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"mcp": "direct", "mcpCreate": args})
	parent := e.newEdgeSession(e.cx, "parent")
	grant, server := codexMCP(t, e, "start", "create_subagent", "list_subagents", "send_message", "interrupt_subagent", "archive_subagent")
	e.submit(parent.Session, e.cx, "dispatch", "give work", "accepted")
	assertQuiet := func() {
		t.Helper()
		s := e.w.snapshot(parent.Session)
		require.That(t, !slices.ContainsFunc(s.Items, func(item view.Item) bool {
			return item.ToolName == server+"/create_subagent"
		}), "internal tool visible")
		require.That(t, slices.Equal(journeyUsers(s), []string{"give work"}), journeyUsers(s))
	}
	meta := sdk.Meta{"threadId": parent.NativeID, "callId": "call_ask", "x-codex-turn-metadata": map[string]any{"turn_id": e.op("dispatch").NativeReceipt}}
	call := func(cs *sdk.ClientSession, in *sdk.CallToolParams, want *proto.OperationStatus) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		res, err := cs.CallTool(ctx, in)
		if want == nil {
			if in.Meta != nil || in.Name == "send_message" { // Guard and schema violations are tool errors.
				require.That(t, err == nil && res.IsError && res.StructuredContent == nil, "expected call rejection", in.Name)
			} else { // Calling a tool hidden from the child is a protocol error.
				var rpcErr *jsonrpc.Error
				require.That(t, errors.As(err, &rpcErr) && rpcErr.Code == jsonrpc.CodeInvalidParams, "expected invalid parameters", in.Name)
			}
			return
		}
		require.NoError(t, err)
		require.That(t, !res.IsError, in.Name, res.Content)
		require.NoError(t, json.Unmarshal([]byte(stringify(res.StructuredContent)), want))
	}
	cs := grant.connect(t)
	create := &sdk.CallToolParams{Name: "create_subagent", Arguments: args, Meta: meta}
	// A changed prompt must not consume the native grant; the exact call can run once.
	call(cs, &sdk.CallToolParams{Name: create.Name, Arguments: map[string]string{"profile": "worker", "title": "Worker", "prompt": "different"}, Meta: meta}, nil)
	var op proto.OperationStatus
	call(cs, create, &op)
	assertQuiet()
	call(cs, create, nil)
	require.That(t, op.OperationID != "" && op.LogicalID != "" && op.RouteID == e.pi && op.State == "accepted" && e.op(op.OperationID) == op, op)
	pid, _ := e.piCalls(t)
	child := piMCP(t, e.fixture, pid).connect(t)
	tools := delegateTools(t, child)
	require.That(t, len(tools) == 2 && tools["ask_question"] != nil && tools["send_message"] != nil, "unexpected Pi child tools")
	call(child, &sdk.CallToolParams{Name: "create_subagent", Arguments: args}, nil)
	call(child, &sdk.CallToolParams{Name: "detach_subagent", Arguments: struct{}{}}, nil)
	call(child, &sdk.CallToolParams{Name: "send_message", Arguments: map[string]string{"to": "sibling", "message": "wrong recipient"}}, nil)
	worker := delegateControl{e, parent.Session, child}
	busy := func() {
		t.Helper()
		rejected := worker.tool(t, "send_message", map[string]string{"message": "second"}, true)
		require.That(t, strings.Contains(stringify(rejected.Content), "writer_busy"), rejected.Content)
	}
	if mode == "busy" {
		path := filepath.Join(e.cxHome, "fixture.json")
		writeJSON(t, path, map[string]any{"completeBeforeSteerAck": true})
		worker.dispatch(t, "send_message", map[string]string{"message": "progress"})
		e.await(t, "dispatch", "completed")
		writeJSON(t, path, map[string]any{"holdTurn": true})
		held := worker.dispatch(t, "send_message", map[string]string{"message": "first"})
		require.That(t, held.State == "accepted", held)
		busy()
		require.That(t, e.op(held.OperationID) == held && e.cxCount(t, "turn/start") == 2 && e.cxCount(t, "turn/steer") == 1, "unexpected parent deliveries")
		assertQuiet()
		e.stop()
		restartEdge(t, &e)
		parent.Session = coldEdge(t, e, parent.LogicalID).Session
		assertQuiet()
		return
	}
	if mode == "failed-before-ack" {
		// Keep the steer ACK until the actor has settled the shared parent turn.
		writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"completeBeforeSteerAck": true, "holdSteerAck": true, "failTurn": true})
		done := make(chan askResult, 1)
		go func() {
			res, err := child.CallTool(t.Context(), &sdk.CallToolParams{Name: "send_message", Arguments: map[string]string{"message": "settled"}})
			done <- askResult{res, err}
		}()
		failed := e.await(t, "dispatch", "failed")
		busy() // The previous report still awaits its native ACK.
		assertQuiet()
		require.NoError(t, os.WriteFile(filepath.Join(e.cxHome, "release-steer-ack"), nil, 0600))
		got := waitAsk(t, done)
		require.NoError(t, got.err)
		require.That(t, !got.result.IsError, got.result.Content)
		var report proto.OperationStatus
		require.NoError(t, json.Unmarshal([]byte(stringify(got.result.StructuredContent)), &report))
		require.That(t, report.State == "failed" && report.Reason == "turn_failed" && !report.NotDelivered &&
			report.NativeReceipt != "" && report.NativeReceipt == failed.NativeReceipt, report)
		require.That(t, e.s.RecordedDelegateReport(op.LogicalID, "settled"), "accepted report not recorded")
		assertQuiet()
		e.settle(t)
		e.await(t, op.OperationID, "completed")
		require.That(t, e.cxCount(t, "turn/start") == 1 && e.cxCount(t, "turn/steer") == 1, "unexpected parent deliveries")
		e.stop()
		restartEdge(t, &e)
		parent.Session = coldEdge(t, e, parent.LogicalID).Session
		assertQuiet()
		return
	}
	var report proto.OperationStatus
	call(child, &sdk.CallToolParams{Name: "send_message", Arguments: map[string]string{"message": "progress"}}, &report)
	require.That(t, report.LogicalID == parent.LogicalID && report.State == "accepted" && report.RouteID == e.cx, report)
	e.settle(t)
	e.await(t, op.OperationID, "completed")
	waitFor(t, 5*time.Second, "both reports in native thread", func() bool {
		data, err := os.ReadFile(filepath.Join(e.cxHome, "fixture-threads", parent.NativeID+".json"))
		return err == nil && strings.Contains(string(data), "progress") && strings.Contains(string(data), "settled")
	})
	assertQuiet()
	e.requirePiDelivery(t, []string{"/fixture-hold"})
	require.That(t, e.cxCount(t, "turn/start") == 1 && e.cxCount(t, "turn/steer") == 2, "unexpected parent deliveries")
}
