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
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPeerBacklogDropsOnlyStalledSubscriber(t *testing.T) {
	f := setup(t, 0)
	fast := f.connect(t)
	i := fast.create()
	ref := proto.SessionRef{Session: i.Session, MaxBytes: 256 << 10}
	snap := callResult[proto.Snapshot](fast, proto.MethodSessionSubscribe, ref)

	// Limit the slow connection's kernel buffer so the first tool output
	// stalls its writer even on hosts with generous TCP autotuning.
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
				chunks := 0
				for {
					chunks++
					part := callResult[proto.SessionItemChunk](fast, proto.MethodSessionItemChunk, q)
					data = append(data, part.Data...)
					require.That(t, part.Revision == snap.Revision && part.Next == len(data) && part.Next > q.Offset)
					q.Offset = part.Next
					if part.Done {
						break
					}
				}
				require.That(t, chunks > 1 && len(data) == last.DeferredBytes)
				require.NoError(t, json.Unmarshal(data, &last))
			} else if len(want) > ref.MaxBytes {
				require.That(t, last.Text != want, "oversized item was not deferred")
			}
			if last.Text == want {
				return
			}
		}
	}
	// An over-budget update alone sends only a deferred marker. Fill
	// the socket first, then verify both full payloads in multiple chunks.
	oversized := ref.MaxBytes + 64<<10
	f.control(t, i, `{"type":"agent_start"}`)
	for _, size := range []int{160 << 10, 192 << 10, oversized} {
		output := strings.Repeat("x", size)
		f.control(t, i, `{"type":"tool_execution_update","toolCallId":"t","toolName":"bash","partialResult":{"content":[{"type":"text","text":"`+output+`"}]}}`)
		waitForTail(output)
	}
	final := strings.Repeat("y", oversized)
	f.control(t, i, `{"type":"message_end","message":{"role":"toolResult","toolCallId":"t","toolName":"bash","content":[{"type":"text","text":"`+final+`"}]}}`)
	waitForTail(final)
	select {
	case <-detached:
		t.Fatal("slow reader disconnected before the burst")
	default:
	}

	// Pi can batch many deltas into a single patch. Synchronize only with
	// the healthy peer to force more than PeerOutCap distinct revisions.
	var burst []string
	for range 16 {
		burst = append(burst, `{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"ok"}}`)
	}
	var tail string
	for range daemon.PeerOutCap + 16 {
		f.control(t, i, burst...)
		tail += strings.Repeat("ok", len(burst))
		waitForTail(tail)
	}
	select {
	case <-detached:
	case <-time.After(time.Second):
		t.Fatal("stalled subscriber still attached after queue saturation")
	}

	fresh := recoveryPeer(t, f)
	window := callResult[proto.Snapshot](fresh, proto.MethodSessionSubscribe, proto.SessionRef{Session: i.Session, MaxBytes: 64 << 10})
	require.That(t, window.Revision == snap.Revision && len(window.Items) > 0 && window.Items[len(window.Items)-1].Text == tail)
}
