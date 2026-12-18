//go:build linux

package daemon_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

type cut struct {
	point, state, transfer             string
	creates, members, pending, effects int
}

// Crash cuts in the legacy segmented writer. For current destination
// replay see TestNativeHandoffCrashReplay.
func TestMultiBackendHandoffCrashMatrix(t *testing.T) {
	for _, c := range []cut{
		{"before_registration", "", "", 0, 1, 0, 0},
		{"registered", "interrupted_unsent", "", 0, 1, 0, 0},
		{"creation_reserved", "interrupted_unsent", "", 0, 1, 1, 0},
		{"created_before_identity", "interrupted_unsent", "", 1, 1, 1, 0},
		{"identity_before_bind", "interrupted_unsent", "", 1, 1, 1, 0},
		{"bound", "interrupted_unsent", "", 1, 2, 0, 0},
		{"before_permit", "interrupted_unsent", "", 1, 2, 0, 0},
		{"permitted", "unknown", "unknown", 1, 2, 0, 0},
		{"received_before_effect", "unknown", "unknown", 1, 2, 0, 0},
		{"native_accept_before_ack", "unknown", "unknown", 1, 2, 0, 1},
		{"ack_before_commit", "unknown", "unknown", 1, 2, 0, 1},
		{"committed", "accepted", "verified", 1, 2, 0, 1},
		{"terminal_before_checkpoint", "accepted", "verified", 1, 2, 0, 1},
	} {
		t.Run(c.point, func(t *testing.T) { crashAt(t, c) })
	}
}

type nativeJournal struct {
	creates, receives, effects, exits int
	receivedID, receipt, native       string
}

func journal(t *testing.T, root string) nativeJournal {
	t.Helper()
	var j nativeJournal
	b, e := os.ReadFile(filepath.Join(root, "native.jsonl"))
	if os.IsNotExist(e) {
		return j
	}
	require.NoError(t, e)
	for _, line := range bytes.SplitAfter(b, []byte{'\n'}) {
		if !bytes.HasSuffix(line, []byte{'\n'}) {
			continue
		}
		var v struct{ Event, Receipt, Native string }
		require.NoError(t, json.Unmarshal(line, &v))
		switch v.Event {
		case "create":
			j.creates++
			j.native = v.Native
		case "receive":
			j.receives++
			j.receivedID = v.Receipt
		case "effect":
			j.effects++
			j.receipt = v.Receipt
		case "exit":
			j.exits++
		default:
			t.Fatal(v)
		}
	}
	return j
}

func crashRoot(t *testing.T) string {
	t.Helper()
	preflightCrash(t)
	root, e := os.MkdirTemp("/tmp", "mogu-e2e.crash-")
	require.NoError(t, e)
	t.Cleanup(func() {
		if err := os.RemoveAll(root); err != nil {
			t.Error(err)
		}
	})
	for _, dir := range []string{"home", "agent", "state", "codex", "tmp", "run"} {
		require.NoError(t, os.Mkdir(filepath.Join(root, dir), 0700))
	}
	for dst, src := range map[string]string{"pi": "testdata/crash_pi.py", "fake_rpc.py": "../../tests/fake_rpc.py"} {
		b, e := os.ReadFile(src)
		require.NoError(t, e)
		crashFile(t, filepath.Join(root, dst), b, 0700)
	}
	writeTransferModels(t, filepath.Join(root, "agent"), 200000)
	return root
}

func crashPiRoute(t *testing.T, w *wire, root string) string {
	t.Helper()
	models := callResult[proto.ModelsPreviewResult](w, "models.preview", map[string]string{"cwd": root})
	route := routeIDFor(models, "pi", "fixture-model")
	require.That(t, route != "", models)
	return route
}

func seedTransferCrash(t *testing.T, root string, claim bool) (catalog.Logical, driver.NativeKey) {
	t.Helper()
	idx, e := catalog.Open(filepath.Join(root, "state"))
	require.NoError(t, e)
	src := driver.NativeKey{Kind: "fake", Namespace: "source", ID: "stable"}
	meta := driver.Metadata{Key: src, CWD: root}
	row, _, e := idx.Observe(t.Context(), "source", meta)
	require.NoError(t, e)
	if claim {
		// The old schema already had an open segment before registration.
		require.NoError(t, idx.Claim(t.Context(), row.ID, "source", meta))
	}
	require.NoError(t, idx.Close())
	return row, src
}

func openTransferCrash(w *wire, id string) proto.SessionInfo {
	return callResult[proto.SessionOpened](w, "session.open", map[string]string{"logicalId": id}).Session
}

func crashAt(t *testing.T, c cut) {
	t.Helper()
	root := crashRoot(t)
	row, src := seedTransferCrash(t, root, true)
	p, w := startCrashProcess(t, root, c.point)
	route := crashPiRoute(t, w, root)
	h := openTransferCrash(w, row.ID)
	sel := callResult[proto.SelectionResult](w, "session.selectRoute", map[string]any{"session": h.Session, "expectedSelectionVersion": h.SelectionVersion, "routeId": route})
	const opID = "one-dispatch"
	params := map[string]any{"session": h.Session, "operationId": opID, "expectedSelectionVersion": sel.SelectionVersion, "routeId": route, "intent": "next", "text": "one tool effect"}
	w.send("session.submit", params)
	waitFor(t, 10*time.Second, "exact barrier "+c.point, func() bool { b, _ := os.ReadFile(filepath.Join(root, "reached")); return string(b) == c.point })
	p.stop(t, true)
	_ = w.c.CloseNow()
	// The native stdio process, if created, must exit on loss of its owned pipe.
	waitFor(t, 5*time.Second, "native shutdown after SIGKILL", func() bool { return journal(t, root).exits == c.creates })
	before := journal(t, root)
	sent := c.effects
	if c.point == "received_before_effect" {
		sent = 1
	}
	require.Thatf(t, before.creates == c.creates && before.effects == c.effects && before.receives == sent && !(before.effects > 0 && (before.receipt == "" || before.receivedID != before.receipt)), "at cut: %+v", before)
	if c.members == 2 {
		crashFile(t, filepath.Join(root, "outside-append"), []byte("after crash"), 0600)
	}
	q, ws := startCrashProcess(t, root, "recovery")
	ref := proto.OperationRef{OperationID: opID}
	var got proto.OperationStatus
	if c.state == "" {
		ws.fails(proto.CodeNotFound, "operations.get", ref)
	} else {
		ws.call("operations.get", ref, &got)
		require.Thatf(t, got.OperationID == opID && got.LogicalID == row.ID && got.State == c.state && got.RouteID == route && got.SelectionVersion == sel.SelectionVersion && (got.State == "accepted") == (got.NativeReceipt != "") && !(got.State == "accepted" && got.Reason != "terminal_unknown"), "recovered operation: %+v", got)
	}
	newHandle := openTransferCrash(ws, row.ID)
	require.Thatf(t, newHandle.Session != h.Session && newHandle.Phase == proto.PhaseCold && newHandle.BindingEpoch == 0, "stale writer on restart: %+v", newHandle)
	snap := ws.snapshot(newHandle.Session)
	raw := stringify(snap.Items)
	require.That(t, strings.Contains(raw, "known source task") && !strings.Contains(raw, "outside source append") &&
		!strings.Contains(raw, "Historical reference only;"), "incomplete or unsafe recovered history", raw)
	observed := journal(t, root)
	require.That(t, observed == before, "recovery/open dispatched", observed)
	params["session"] = newHandle.Session
	replay := callResult[proto.OperationStatus](ws, "session.submit", params)
	if c.state == "" { // Only an explicit send of a request never registered can dispatch.
		require.That(t, replay.State == "accepted", replay)
		ws.waitCompleted(t, &got, opID, 5*time.Second, "explicit first dispatch terminal")
		ws.call("session.submit", params, &replay)
		require.That(t, replay == got, "first explicit replay changed outcome", replay, got)
	} else if c.state == "accepted" {
		// The cold open settled the accepted turn against the exited target while
		// holding its idle proof. This fixture's records carry no wall-clock
		// evidence, so even a finished turn is conservatively "interrupted". The
		// original ID keeps its receipt and replays that outcome; nothing is resent.
		want := got
		want.State, want.Reason, want.Seq = "failed", "interrupted", replay.Seq
		require.Thatf(t, replay == want && replay.Seq > got.Seq, "reconciled operation: %+v vs %+v", replay, got)
		again := callResult[proto.OperationStatus](ws, "session.submit", params)
		require.Thatf(t, again == replay, "settled replay changed: %+v vs %+v", again, replay)
		got = replay
	} else if replay != got {
		t.Fatalf("original ID changed: %+v vs %+v", replay, got)
	}
	// An unknown delivery keeps its fence. (The settled case becomes writable
	// again; TestHandoffActiveMemberReconcilesOnRestart covers its next submit.)
	if c.state == "unknown" {
		params["operationId"] = "different-dispatch"
		err := ws.wait(ws.send("session.submit", params), nil)
		require.Thatf(t, err != nil && err.Code == proto.CodeUnavailable, "fence not enforced: %+v", err)
	}
	_ = ws.c.CloseNow()
	q.stop(t, false)
	if c.state == "" {
		end := journal(t, root)
		require.That(t, end.effects == 1 && end.receives == 1 && end.receipt == end.receivedID && end.creates == 1 && end.exits == 1, end)
		return
	}
	after := journal(t, root)
	require.Thatf(t, after == before, "replay changed native journal: %+v -> %+v", before, after)
	idx, e := catalog.Open(filepath.Join(root, "state"))
	require.NoError(t, e)
	defer idx.Close()
	ms, e := idx.Members(t.Context(), row.ID)
	require.That(t, e == nil && len(ms) == c.members, ms, e)
	rows, e := idx.List(t.Context(), root, false, 0, 10)
	require.That(t, e == nil && len(rows) == 1 && rows[0].ID == row.ID, "duplicate or missing logical owner", rows, e)
	for _, m := range ms {
		require.That(t, m.Key == src || (m.Instance == "pi" && m.Key.ID == before.native), "wrong target ownership", m)
	}
	intents, e := idx.PendingCreates(t.Context())
	require.That(t, e == nil && len(intents) == c.pending, intents, e)
	for _, i := range intents {
		require.That(t, i.LogicalID == row.ID && i.Instance == "pi", i)
	}
	segments, e := idx.Segments(t.Context(), row.ID)
	require.NoError(t, e)
	n := 1
	if c.state == "accepted" {
		n = 2
	}
	require.That(t, len(segments) == n && segments[0].Key == src && segments[n-1].State == "open", segments)
	ts, e := idx.Transfers(t.Context(), row.ID)
	require.NoError(t, e)
	if c.transfer == "" {
		require.That(t, len(ts) == 0, ts)
		return
	}
	require.That(t, len(ts) == 1 && ts[0].State == c.transfer && ts[0].Target.ID == before.native && ts[0].Source.Key == src &&
		ts[0].OperationID == opID && ts[0].Receipt == got.NativeReceipt, ts, got)
	require.That(t, n != 2 || (got.NativeReceipt == before.receipt && ts[0].MessageID != ""), "wrong native receipt or uncorrelated message", got, ts)
	// Settling the turn and crediting the target's progress are one transaction,
	// taken only after the arrival and prefix were re-verified under the idle
	// proof: the checkpoint now covers the handoff message and its one effect.
	if n == 2 && (segments[0].State != "sealed" || segments[1].Key != ts[0].Target || segments[1].ID != ts[0].TargetSegment || segments[0].SeqEnd == 0 || segments[1].SeqStart != segments[0].SeqEnd || segments[1].SeqEnd != segments[1].SeqStart+2 || segments[1].Tail == ts[0].TargetStart || segments[1].Tail.Cursor == "" || segments[1].Tail.Fingerprint == "") {
		t.Fatal("settled turn without its verified checkpoint", segments)
	}
}

// Crash the daemon running the legacy writer before BeginTransfer commits.
// The native journal survives both daemon processes.
func TestPostBindCrashAllowsOneExplicitRetry(t *testing.T) {
	for _, point := range []string{"bound", "before_permit"} {
		t.Run(point, func(t *testing.T) {
			root := crashRoot(t)
			row, _ := seedTransferCrash(t, root, false)
			p, w := startCrashProcess(t, root, point)
			route := crashPiRoute(t, w, root)
			h := openTransferCrash(w, row.ID)
			sel := callResult[proto.SelectionResult](w, "session.selectRoute", map[string]any{"session": h.Session, "routeId": route, "expectedSelectionVersion": h.SelectionVersion})
			params := map[string]any{"session": h.Session, "operationId": "before-crash", "routeId": route, "expectedSelectionVersion": sel.SelectionVersion, "intent": "next", "text": "one effect"}
			w.send("session.submit", params)
			waitFor(t, 8*time.Second, point, func() bool { b, _ := os.ReadFile(filepath.Join(root, "reached")); return string(b) == point })
			p.stop(t, true)
			w.c.CloseNow()
			waitFor(t, 5*time.Second, "writer process exited", func() bool { return journal(t, root).exits == 1 })
			before := journal(t, root)
			require.That(t, before.creates == 1 && before.receives == 0, before)
			q, ws := startCrashProcess(t, root, "explicit-retry")
			h = openTransferCrash(ws, row.ID)
			params["session"] = h.Session
			op := callResult[proto.OperationStatus](ws, "session.submit", params)
			require.That(t, op.State == "interrupted_unsent" && journal(t, root) == before, "old operation dispatched", op)
			params["operationId"] = "explicit-retry"
			ws.call("session.submit", params, &op)
			require.That(t, op.State == "accepted", op)
			ws.waitCompleted(t, &op, "explicit-retry", 5*time.Second, "retry completed")
			ws.call("session.submit", params, &op)
			ws.c.CloseNow()
			q.stop(t, false)
			end := journal(t, root)
			require.That(t, end.creates == 1 && end.native == before.native && end.effects == 1 && end.receives == 1, end)
		})
	}
}
