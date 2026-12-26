//go:build linux

package daemon_test

import (
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// A second subscriber must join the live destination, not replace a
// provisional delta with cold history or cause a reread of the source.
func TestNativeHandoffStreamReopen(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	mk := transferFakes([]string{"first task"}, nil, 1)
	a, b := mk("a"), mk("b")
	f, _ := recoveryDaemon(t, fakeTransferConfig(t, cwd, a, b))
	w := recoveryPeer(t, f)
	routes := w.routesByBackend(cwd)
	opened := callResult[proto.SessionOpened](w, proto.MethodSessionNew, proto.SessionNewParams{CreationID: "create", RouteID: routes["a"], Cwd: cwd})
	m := w.snapshot(opened.Session.Session).Meta
	first := callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, localInput(m, routes["a"], "first", "first task"))
	source := <-a.opened
	require.That(t, first.State == "accepted", first)
	require.NoError(t, a.Emit(source, driver.Event{Kind: driver.TurnEnded, TurnID: first.NativeReceipt, Outcome: driver.TurnCompleted}))
	w.waitCompleted(t, &first, "first", 3*time.Second, "source complete")
	draft := callResult[proto.SessionHandoffResult](w, proto.MethodSessionHandoff, proto.SessionHandoffParams{Session: m.Session, TargetBackend: "b"})
	next := callResult[proto.SessionOpened](w, proto.MethodSessionNew, proto.SessionNewParams{CreationID: "create-b", RouteID: routes["b"], Cwd: draft.Cwd}).Session
	nm := w.snapshot(next.Session).Meta
	op := callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, localInput(nm, routes["b"], "middle", draft.Text+"middle task"))
	require.That(t, op.State == "accepted" && op.LogicalID == next.LogicalID && next.LogicalID != m.LogicalID, op)
	target := <-b.opened
	ref := proto.SessionOpenParams{LogicalID: next.LogicalID}
	h := callResult[proto.SessionOpened](w, proto.MethodSessionOpen, ref).Session.Session
	w.until(h, 3*time.Second, func(s proto.Snapshot) bool { return strings.Contains(stringify(s.Items), "middle task") })
	reads := a.HistoryReads(source.Source().Key)
	for _, body := range []string{"stream delta one", "stream delta two"} {
		require.NoError(t, b.Emit(target, driver.Event{Kind: driver.MessageUpdated, TurnID: op.NativeReceipt, ItemID: "in-flight", Text: body, Display: &driver.DisplayUpdate{}}))
		w.until(h, 3*time.Second, func(s proto.Snapshot) bool { return strings.Contains(stringify(s.Items), body) })
	}
	other := recoveryPeer(t, f)
	again := callResult[proto.SessionOpened](other, proto.MethodSessionOpen, ref)
	require.That(t, again.Session.Session == h && strings.Contains(stringify(other.snapshot(h).Items), "stream delta two"), "reopen replaced the live projection")
	require.That(t, a.HistoryReads(source.Source().Key) == reads && b.Counts().NativeSends == 1, "reopening the target touched native history or resent input")
	require.NoError(t, b.Emit(target, driver.Event{Kind: driver.TurnEnded, TurnID: op.NativeReceipt, Outcome: driver.TurnCompleted}))
	w.waitCompleted(t, &op, "middle", 3*time.Second, "destination complete")
}
