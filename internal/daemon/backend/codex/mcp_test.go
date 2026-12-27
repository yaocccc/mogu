//go:build unix

package codex

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/mcp"
	"github.com/yaocccc/mogu/internal/require"
)

func TestCodexMCPToolApproval(t *testing.T) {
	b := &binding{active: "turn"}
	b.src.Key.ID = "thread"
	config := make(map[string]any)
	var grant mcp.Grant
	err := b.installMCP(driver.OpenRequest{
		MCPTools: []string{"send_message"},
		IssueMCP: func(g mcp.Grant) (string, string, func(), error) {
			grant = g
			return "http://127.0.0.1:1/mcp", "fixture", func() {}, nil
		},
	}, config)
	require.NoError(t, err)
	require.That(t, grant.Ask != nil && grant.Guard != nil && slices.Equal(grant.Tools, []string{"send_message"}))
	server := config["mcp_servers"].(map[string]any)[b.mcp.server].(map[string]any)
	require.That(t, slices.Equal(server["enabled_tools"].([]string), []string{"ask_question", "send_message"}))
	args := `{"message":"hello","to":"child"}`
	raw := strings.NewReplacer("mogu-1", b.mcp.server, "ask_question", "send_message",
		`{"questions":[{"question":"Color?"}]}`, args).Replace(mcpApprovalForm)
	input := decodeMCPInput("send_message", []byte(`{"to":"child","message":"hello"}`), b.mcp.tools)
	require.That(t, input != nil && decodeMCPInput("list_subagents", []byte("{}"), b.mcp.tools) == nil)
	require.That(t, decodeMCPInput("send_message", []byte(strings.Repeat(" ", 128<<10)+args), b.mcp.tools) == nil)
	b.mcp.calls["item"] = &mcpCall{input: input}
	for _, bad := range []string{
		strings.Replace(raw, "hello", "other", 1),
		strings.Replace(raw, "send_message", "list_subagents", 1),
		strings.Replace(raw, "hello", `hello","message":"hello`, 1),
	} {
		_, err := b.mcpApproval([]byte(bad), &params{})
		require.That(t, err != nil, "accepted mismatched approval")
	}
	var p params
	q, err := b.mcpApproval([]byte(raw), &p)
	require.NoError(t, err)
	require.That(t, p.ItemID == "item" && !q.canApproveOnce() && strings.Contains(q.title, "send_message") && !strings.Contains(q.message, "questionnaire"))
	_, err = b.mcpApproval([]byte(raw), &p)
	require.That(t, err != nil, "reused approval")
}

func TestCodexMCPAcquisition(t *testing.T) {
	r := setup(t)
	var revoked atomic.Int32
	req := driver.OpenRequest{CWD: r.cwd, Epoch: 1, IssueMCP: func(mcp.Grant) (string, string, func(), error) {
		return "", "", nil, errors.New("issuer unavailable")
	}}
	b, err := r.d.Open(t.Context(), req)
	require.That(t, b == nil && errors.Is(err, driver.ErrCreateNotWritten) && r.count(t, "create") == 0, "grant failure started a thread")
	req.IssueMCP = func(mcp.Grant) (string, string, func(), error) {
		return "http://127.0.0.1:1/mcp", "fixture", func() { revoked.Add(1) }, nil
	}
	r.config(t, `{"unavailable":["thread/start"]}`)
	b, err = r.d.Open(t.Context(), req)
	require.That(t, b == nil && err != nil && revoked.Load() == 1, "grant not released on startup failure")
	r.config(t, `{"lostTurnAck":true}`)
	b, err = r.d.Open(t.Context(), req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = b.Close() })
	_, err = b.Send(t.Context(), driver.Input{Text: "exit"})
	require.That(t, err != nil, "expected native exit")
	for range b.Events() {
	}
	require.That(t, revoked.Load() == 2, "grant outlived native exit")
	require.NoError(t, b.Close())
	require.That(t, revoked.Load() == 2, "duplicate release on close")
}

func TestCodexMCPExitWithStalledConsumer(t *testing.T) {
	r := setup(t)
	r.config(t, `{"compactExit":"complete"}`)
	revoked := make(chan struct{})
	writer, err := r.d.Open(t.Context(), driver.OpenRequest{CWD: r.cwd, Epoch: 1, IssueMCP: func(mcp.Grant) (string, string, func(), error) {
		return "http://127.0.0.1:1/mcp", "fixture", func() { close(revoked) }, nil
	}})
	require.NoError(t, err)
	b := writer.(*binding)
	defer b.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- b.CompactWritten(ctx, "", nil) }()
	select {
	case <-b.c.Done():
	case <-ctx.Done():
		t.Fatal("server did not exit")
	}
	// Do not drain the backlog until the dead writer has lost its grant.
	select {
	case <-revoked:
	case <-time.After(time.Second):
		t.Fatal("MCP revocation blocked on actor delivery")
	}
	waitKind(t, b, driver.TurnStarted)
	require.NoError(t, <-result)
	waitKind(t, b, driver.TurnEnded)
}
