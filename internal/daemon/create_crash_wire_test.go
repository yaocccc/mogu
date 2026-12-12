//go:build linux

package daemon_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/proto"
)

// Reconnect with the client creationId, not the private native path or the
// handle from the dead daemon. A durable header alone is not a create reply.
func TestMultiBackendCreationCrashReplay(t *testing.T) {
	root := crashRoot(t)
	const point = "created_before_identity"
	p, w := startCrashProcess(t, root, point)
	route := crashPiRoute(t, w, root)
	const id = "client-first-create"
	params := map[string]string{"creationId": id, "cwd": root, "routeId": route}
	w.send("session.new", params)
	waitFor(t, 8*time.Second, "native create before RPC identity", func() bool { b, _ := os.ReadFile(filepath.Join(root, "reached")); return string(b) == point })
	p.stop(t, true)
	_ = w.c.CloseNow()
	waitFor(t, 5*time.Second, "native pipe exit", func() bool { return journal(t, root).exits == 1 })
	orig := journal(t, root)
	if orig.native == "" || orig.creates != 1 || orig.effects != 0 {
		t.Fatal(orig)
	}
	q, ws := startCrashProcess(t, root, "recovery")
	var status, again proto.OperationStatus
	ref := proto.OperationRef{OperationID: id}
	ws.call("operations.get", ref, &status)
	if status.OperationID != id || status.LogicalID == "" || status.State != "create_unknown" {
		t.Fatal(status)
	}
	ws.fails(proto.CodeUnavailable, "session.new", params)
	ws.call("operations.get", ref, &again)
	if again != status {
		t.Fatal(again, status)
	}
	_ = ws.c.CloseNow()
	q.stop(t, false)
	if end := journal(t, root); end != orig {
		t.Fatal(end, orig)
	}
	idx, e := catalog.Open(filepath.Join(root, "state"))
	if e != nil {
		t.Fatal(e)
	}
	defer idx.Close()
	intents, e := idx.PendingCreates(t.Context())
	if e != nil || len(intents) != 1 || intents[0].OperationID != id || intents[0].LogicalID != status.LogicalID {
		t.Fatal(intents, e)
	}
	ms, e := idx.Members(t.Context(), status.LogicalID)
	if e != nil || len(ms) != 0 {
		t.Fatal("guessed native ownership", ms, e)
	}
}
