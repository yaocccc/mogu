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
		if e = json.Unmarshal(line, &v); e != nil {
			t.Fatal(e)
		}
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
		if e = os.Mkdir(filepath.Join(root, dir), 0700); e != nil {
			t.Fatal(e)
		}
	}
	for dst, src := range map[string]string{"pi": "testdata/crash_pi.py", "fake_rpc.py": "../../tests/fake_rpc.py"} {
		b, e := os.ReadFile(src)
		require.NoError(t, e)
		crashFile(t, filepath.Join(root, dst), b, 0700)
	}
	writeJSON(t, filepath.Join(root, "agent", "models.json"), map[string]any{"providers": map[string]any{"test": map[string]any{"models": []any{map[string]any{"id": "fixture-model", "contextWindow": 200000}}}}})
	return root
}

func crashAt(t *testing.T, c cut) {
	t.Helper()
	root := crashRoot(t)
	state := filepath.Join(root, "state")
	idx, e := catalog.Open(state)
	require.NoError(t, e)
	src := driver.NativeKey{Kind: "fake", Namespace: "source", ID: "stable"}
	row, _, e := idx.Observe(t.Context(), "source", driver.Metadata{Key: src, CWD: root})
	require.NoError(t, e)
	// The old schema already had an open segment before registration.
	require.NoError(t, idx.Claim(t.Context(), row.ID, "source", driver.Metadata{Key: src, CWD: root}))
	if e = idx.Close(); e != nil {
		t.Fatal(e)
	}
	p, w := startCrashProcess(t, root, c.point)
	route := crashPiRoute(t, w, root)
	runCrashSubmit(t, c, root, state, src, row, p, w, route)
}

func crashPiRoute(t *testing.T, w *wire, root string) string {
	t.Helper()
	var models proto.ModelsPreviewResult
	w.call("models.preview", map[string]string{"cwd": root}, &models)
	route := ""
	for _, r := range models.Routes {
		if r.BackendID == "pi" && r.Model == "fixture-model" {
			route = r.RouteID
		}
	}
	require.That(t, route != "", models)
	return route
}

func runCrashSubmit(t *testing.T, c cut, root, state string, src driver.NativeKey, row catalog.Logical, p *crashProcess, w *wire, route string) {
	t.Helper()
	open := func(w *wire) proto.SessionInfo {
		var v proto.SessionOpened
		w.call("session.open", map[string]string{"logicalId": row.ID}, &v)
		return v.Session
	}
	h := open(w)
	var sel proto.SelectionResult
	w.call("session.selectRoute", map[string]any{"session": h.Session, "expectedSelectionVersion": h.SelectionVersion, "routeId": route}, &sel)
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
	if before.creates != c.creates || before.effects != c.effects || before.receives != sent || before.effects > 0 && (before.receipt == "" || before.receivedID != before.receipt) {
		t.Fatalf("at cut: %+v", before)
	}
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
		if got.OperationID != opID || got.LogicalID != row.ID || got.State != c.state || got.RouteID != route || got.SelectionVersion != sel.SelectionVersion || (got.State == "accepted") != (got.NativeReceipt != "") || got.State == "accepted" && got.Reason != "terminal_unknown" {
			t.Fatalf("recovered operation: %+v", got)
		}
	}
	newHandle := open(ws)
	require.Thatf(t, newHandle.Session != h.Session && newHandle.Phase == proto.PhaseCold && newHandle.BindingEpoch == 0, "stale writer on restart: %+v", newHandle)
	snap := ws.snapshot(newHandle.Session)
	raw, _ := json.Marshal(snap.Items)
	if !strings.Contains(string(raw), "known source task") || strings.Contains(string(raw), "outside source append") || strings.Contains(string(raw), "Historical reference only;") {
		t.Fatal("incomplete or unsafe recovered history", string(raw))
	}
	if observed := journal(t, root); observed != before {
		t.Fatal("recovery/open dispatched", observed)
	}
	params["session"] = newHandle.Session
	var replay proto.OperationStatus
	ws.call("session.submit", params, &replay)
	if c.state == "" { // Only an explicit send of a request never registered can dispatch.
		require.That(t, replay.State == "accepted", replay)
		waitFor(t, 5*time.Second, "explicit first dispatch terminal", func() bool { ws.call("operations.get", ref, &got); return got.State == "completed" })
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
		var again proto.OperationStatus
		ws.call("session.submit", params, &again)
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
	if after := journal(t, root); after != before {
		t.Fatalf("replay changed native journal: %+v -> %+v", before, after)
	}
	idx, e := catalog.Open(state)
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
	if len(ts) != 1 || ts[0].State != c.transfer || ts[0].Target.ID != before.native || ts[0].Source.Key != src || ts[0].OperationID != opID || ts[0].Receipt != got.NativeReceipt {
		t.Fatal(ts, got)
	}
	require.That(t, n != 2 || (got.NativeReceipt == before.receipt && ts[0].MessageID != ""), "wrong native receipt or uncorrelated message", got, ts)
	// Settling the turn and crediting the target's progress are one transaction,
	// taken only after the arrival and prefix were re-verified under the idle
	// proof: the checkpoint now covers the handoff message and its one effect.
	if n == 2 && (segments[0].State != "sealed" || segments[1].Key != ts[0].Target || segments[1].ID != ts[0].TargetSegment || segments[0].SeqEnd == 0 || segments[1].SeqStart != segments[0].SeqEnd || segments[1].SeqEnd != segments[1].SeqStart+2 || segments[1].Tail == ts[0].TargetStart || segments[1].Tail.Cursor == "" || segments[1].Tail.Fingerprint == "") {
		t.Fatal("settled turn without its verified checkpoint", segments)
	}
}
