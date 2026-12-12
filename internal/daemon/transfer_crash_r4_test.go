//go:build linux

package daemon_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// Crash the actual daemon on either side of the post-creation setup, before
// BeginTransfer commits. The native journal survives both daemon processes.
func TestPostBindCrashAllowsOneExplicitRetry(t *testing.T) {
	for _, point := range []string{"bound", "before_permit"} {
		t.Run(point, func(t *testing.T) {
			root := crashRoot(t)
			idx, e := catalog.Open(filepath.Join(root, "state"))
			require.NoError(t, e)
			row, _, e := idx.Observe(t.Context(), "source", driver.Metadata{Key: driver.NativeKey{Kind: "fake", Namespace: "source", ID: "stable"}, CWD: root})
			require.NoError(t, e)
			if e = idx.Close(); e != nil {
				t.Fatal(e)
			}
			p, w := startCrashProcess(t, root, point)
			route := crashPiRoute(t, w, root)
			open := func(w *wire) proto.SessionInfo {
				var r proto.SessionOpened
				w.call("session.open", map[string]string{"logicalId": row.ID}, &r)
				return r.Session
			}
			h := open(w)
			var sel proto.SelectionResult
			w.call("session.selectRoute", map[string]any{"session": h.Session, "routeId": route, "expectedSelectionVersion": h.SelectionVersion}, &sel)
			params := map[string]any{"session": h.Session, "operationId": "before-crash", "routeId": route, "expectedSelectionVersion": sel.SelectionVersion, "intent": "next", "text": "one effect"}
			w.send("session.submit", params)
			waitFor(t, 8*time.Second, point, func() bool { b, _ := os.ReadFile(filepath.Join(root, "reached")); return string(b) == point })
			p.stop(t, true)
			w.c.CloseNow()
			waitFor(t, 5*time.Second, "leased process exited", func() bool { return journal(t, root).exits == 1 })
			before := journal(t, root)
			require.That(t, before.creates == 1 && before.receives == 0, before)
			q, ws := startCrashProcess(t, root, "explicit-retry")
			h = open(ws)
			params["session"] = h.Session
			var op proto.OperationStatus
			ws.call("session.submit", params, &op)
			require.That(t, op.State == "interrupted_unsent" && journal(t, root) == before, "old operation dispatched", op)
			params["operationId"] = "explicit-retry"
			ws.call("session.submit", params, &op)
			require.That(t, op.State == "accepted", op)
			waitFor(t, 5*time.Second, "retry completed", func() bool {
				ws.call("operations.get", map[string]string{"operationId": "explicit-retry"}, &op)
				return op.State == "completed"
			})
			ws.call("session.submit", params, &op)
			ws.c.CloseNow()
			q.stop(t, false)
			end := journal(t, root)
			require.That(t, end.creates == 1 && end.native == before.native && end.effects == 1 && end.receives == 1, end)
		})
	}
}
