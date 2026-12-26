//go:build linux

package daemon_test

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPeerBacklogDropsOnlyStalledSubscriber(t *testing.T) {
	t.Parallel()
	f, drv, route := newRunningFakeDaemon(t)
	fast := f.connect(t)
	i := callResult[proto.SessionOpened](fast, proto.MethodSessionNew, proto.SessionNewParams{
		CreationID: "backlog", RouteID: route, Cwd: f.root,
	}).Session
	ref := proto.SessionRef{Session: i.Session, MaxBytes: 256 << 10}
	snap := callResult[proto.Snapshot](fast, proto.MethodSessionSubscribe, ref)

	// Limit the slow connection's kernel buffer so the first large updates
	// stall its writer even on hosts with generous TCP autotuning.
	detached := make(chan struct{})
	h := f.s.LocalHandler()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(detached)
		h.ServeHTTP(w, r)
	}))
	srv.Config.ConnState = func(c net.Conn, state http.ConnState) {
		if state == http.StateNew {
			if err := c.(*net.TCPConn).SetWriteBuffer(4096); err != nil {
				t.Error(err)
			}
		}
	}
	srv.Start()
	t.Cleanup(srv.Close)
	stalled := f
	stalled.url = "ws" + strings.TrimPrefix(srv.URL, "http") + proto.WSPath
	slow := stalled.connect(t)
	slow.call(proto.MethodSessionSubscribe, ref, nil) // no further reads or requests

	op := callResult[proto.OperationStatus](fast, proto.MethodSessionSubmit, proto.SubmitParams{
		Session: i.Session, RouteID: route, OperationID: "burst-op", Intent: "next", Text: "go",
	})
	bind := <-drv.opened

	waitForTail := func(want string) {
		t.Helper()
		for {
			fast.read()
			follow(t, fast, &snap)
			if len(snap.Items) == 0 {
				continue
			}
			last := snap.Items[len(snap.Items)-1]
			if last.DeferredBytes > 0 && len(want) > ref.MaxBytes {
				q := proto.SessionItemChunkParams{Session: i.Session, Index: snap.ItemBase + len(snap.Items) - 1, Revision: snap.Revision}
				var data []byte
				for {
					part := callResult[proto.SessionItemChunk](fast, proto.MethodSessionItemChunk, q)
					data = append(data, part.Data...)
					require.That(t, part.Revision == snap.Revision && part.Next == len(data) && part.Next > q.Offset)
					q.Offset = part.Next
					if part.Done {
						break
					}
				}
				require.That(t, len(data) == last.DeferredBytes)
				require.NoError(t, json.Unmarshal(data, &last))
			}
			if last.Text == want {
				return
			}
		}
	}
	// A 1 MiB update alone sends only a deferred marker. Fill the stalled
	// socket with in-window updates first, then verify the full output.
	for _, size := range []int{160 << 10, 192 << 10, 1 << 20} {
		output := strings.Repeat("x", size)
		require.NoError(t, drv.Emit(bind, driver.Event{Kind: driver.MessageUpdated, TurnID: op.NativeReceipt, ItemID: "msg-large", Text: output}))
		waitForTail(output)
	}
	final := strings.Repeat("y", 1<<20)
	require.NoError(t, drv.Emit(bind, driver.Event{Kind: driver.MessageUpdated, TurnID: op.NativeReceipt, ItemID: "msg-final", Text: final}))
	waitForTail(final)
	select {
	case <-detached:
		t.Fatal("slow reader disconnected before the burst")
	default:
	}

	// Synchronize only with the healthy peer to force more than PeerOutCap distinct revisions.
	var tail string
	for range daemon.PeerOutCap + 16 {
		tail += strings.Repeat("ok", 16)
		require.NoError(t, drv.Emit(bind, driver.Event{Kind: driver.MessageUpdated, TurnID: op.NativeReceipt, ItemID: "msg-tail", Text: tail}))
		waitForTail(tail)
	}
	select {
	case <-detached:
	case <-time.After(2 * time.Second):
		t.Fatal("stalled subscriber still attached after queue saturation")
	}

	fresh := recoveryPeer(t, f)
	window := callResult[proto.Snapshot](fresh, proto.MethodSessionSubscribe, proto.SessionRef{Session: i.Session, MaxBytes: 64 << 10})
	require.That(t, window.Revision == snap.Revision && len(window.Items) > 0 && window.Items[len(window.Items)-1].Text == tail)
}
