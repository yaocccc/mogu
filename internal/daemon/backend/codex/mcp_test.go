//go:build unix

package codex

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/mcp/askquestion"
	"github.com/yaocccc/mogu/internal/require"
)

func TestCodexMCPAcquisition(t *testing.T) {
	r := setup(t)
	var revoked atomic.Int32
	req := driver.OpenRequest{CWD: r.cwd, Epoch: 1, IssueMCP: func(askquestion.Host) (string, string, func(), error) {
		return "", "", nil, errors.New("issuer unavailable")
	}}
	b, err := r.d.Open(t.Context(), req)
	require.That(t, b == nil && errors.Is(err, driver.ErrCreateNotWritten) && r.count(t, "create") == 0, "grant failure started a thread")
	req.IssueMCP = func(askquestion.Host) (string, string, func(), error) {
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
	writer, err := r.d.Open(t.Context(), driver.OpenRequest{CWD: r.cwd, Epoch: 1, IssueMCP: func(askquestion.Host) (string, string, func(), error) {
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
