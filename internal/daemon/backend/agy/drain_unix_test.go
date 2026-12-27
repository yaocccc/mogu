//go:build linux || darwin

package agy

import (
	"os/exec"
	"runtime"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/stdiorpc"
	"github.com/yaocccc/mogu/internal/require"
)

func TestAutomaticReplyPreservesExitTail(t *testing.T) {
	c := &client{pending: map[uint64]chan rpcResponse{}, requests: map[string]*rpcRequest{}, wake: make(chan struct{}, 1)}
	cmd := exec.Command("sh", "-c", `read -r line && echo '{"jsonrpc":"2.0","id":1,"result":{"stopReason":"end_turn"}}'`)
	conn, err := stdiorpc.Start(cmd, c.connOpts())
	require.NoError(t, err)
	c.conn = conn
	defer c.Close()
	_, _, reply, err := c.startCall(t.Context(), "session/prompt", nil, nil)
	require.NoError(t, err)
	require.NoError(t, c.handleFrame([]byte(fencePermission)))
	ev := c.dequeueLocked()

	// Hold the reader before the final reply. Exit observation blocks writes,
	// but the transport has not stopped and stdout still contains the reply.
	deadline := time.Now().Add(5 * time.Second)
	for c.Err() == nil {
		if time.Now().After(deadline) {
			t.Fatal("leader exit not observed")
		}
		runtime.Gosched()
	}
	require.That(t, ev.Request.CancelPermission(t.Context()) == errClientClosed)
	c.readLoop()
	res := <-reply
	require.That(t, res.err == nil && string(res.result) == `{"stopReason":"end_turn"}` && res.afterSeq == 1, res.err)
	require.That(t, c.Err() == errClientClosed && len(c.requests) == 0 && len(c.pending) == 0, "unclean exit")
}
