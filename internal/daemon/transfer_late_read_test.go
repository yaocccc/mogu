//go:build linux

package daemon_test

import (
	"encoding/json"
	"errors"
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

// The legacy writer must recover prefix evidence from delayed Codex history, including after restart.
func TestMultiBackendCodexLateReadback(t *testing.T) {
	for _, mode := range []string{"accepted", "lost-ack"} {
		t.Run(mode, func(t *testing.T) { codexLateReadback(t, mode == "lost-ack") })
	}
}
func codexLateReadback(t *testing.T, lost bool) {
	cfg, cx, d := codexStreamConfig(t, "testdata/late_read_codex.py")
	configure := func(mode string) {
		writeJSON(t, filepath.Join(cx, "fixture.json"), map[string]any{"readback": mode, "lostTurnAck": lost})
	}
	configure("pending-flush")
	src := codexStreamSource()
	reg, e := driver.NewRegistry(driver.Instance{ID: "cx", Kind: "codex", Driver: d, Health: driver.Ready}, driver.Instance{ID: "src", Kind: "fake", Driver: src, Health: driver.Ready})
	require.NoError(t, e)
	cfg.Backends = reg
	f, stop := legacyRecoveryDaemon(t, cfg)
	w := recoveryPeer(t, f)
	preview := callResult[proto.ModelsPreviewResult](w, "models.preview", map[string]string{"cwd": cfg.Cwd})
	from := routeIDFor(preview, "src", "")
	to := routeIDFor(preview, "cx", "codex-fixture")
	require.That(t, from != "" && to != "", preview)
	o := callResult[proto.SessionOpened](w, "session.new", map[string]string{"cwd": cfg.Cwd, "creationId": "create", "routeId": from})
	h := o.Session.Session
	meta := w.snapshot(h).Meta
	id := meta.LogicalID
	v := meta.SelectionVersion
	op := callResult[proto.OperationStatus](w, "session.submit", proto.SubmitParams{Session: h, OperationID: "source", Text: "source question", RouteID: from, ExpectedSelectionVersion: &v, Intent: "next"})
	b := <-src.opened
	require.NoError(t, src.AppendAssistant(b.Source().Key, op.NativeReceipt, "a1", "source answer"))
	require.NoError(t, src.Emit(b, driver.Event{Kind: driver.TurnEnded, TurnID: op.NativeReceipt}))
	w.waitCompleted(t, &op, "source", 5*time.Second, "source terminal")
	selected := callResult[proto.SelectionResult](w, "session.selectRoute", map[string]any{"session": h, "routeId": to, "expectedSelectionVersion": v})
	v = selected.SelectionVersion
	req := proto.SubmitParams{Session: h, OperationID: "handoff", Text: "new target question", RouteID: to, ExpectedSelectionVersion: &v, Intent: "next"}
	op = proto.OperationStatus{}
	w.call("session.submit", req, &op)
	if lost {
		require.That(t, op.State == "unknown" && op.NativeReceipt == "", op)
	} else {
		require.That(t, op.State == "accepted" && op.NativeReceipt != "", op)
		w.waitCompleted(t, &op, req.OperationID, 5*time.Second, "native terminal, still no readable input")
	}
	receipt := op.NativeReceipt
	stop()
	check := func(state string) {
		t.Helper()
		s, err := catalog.Open(cfg.StateDir)
		require.NoError(t, err)
		defer s.Close()
		ts, err := s.Transfers(t.Context(), id)
		require.That(t, err == nil && len(ts) == 1, err, len(ts))
		tr := ts[0]
		if tr.State != state || tr.Receipt != receipt || (tr.MessageID != "") != (state == "verified") {
			t.Fatalf("ledger state=%s receiptMatch=%v hasID=%v want=%s", tr.State, tr.Receipt == receipt, tr.MessageID != "", state)
		}
		// Exercise the actual durable admission fence without touching a native writer.
		probe := catalog.Operation{ID: "probe", LogicalID: id, Route: to, Version: v, Intent: "next"}
		_, _, err = s.RegisterOperation(t.Context(), probe, []byte("probe"))
		require.That(t, (state == "verified" || errors.Is(err, catalog.ErrUnresolved)) && (state != "verified" || err == nil), "dispatch fence", state, err)
		log, err := os.ReadFile(filepath.Join(cx, "fixture-counts.jsonl"))
		require.NoError(t, err)
		var sends, resumes, creates int
		for _, line := range strings.Split(strings.TrimSpace(string(log)), "\n") {
			var row struct{ Action string }
			require.That(t, json.Unmarshal([]byte(line), &row) == nil, "bad native journal")
			switch row.Action {
			case "turn/start", "turn/steer":
				sends++
			case "thread/resume":
				resumes++
			case "create":
				creates++
			}
		}
		require.That(t, sends == 1 && creates == 1 && resumes == 0, "recovery opened writer or replayed", sends, creates, resumes)
	}
	state := "accepted"
	modes := []string{"pending-flush", "wrong-thread", "wrong-turn", "duplicate", "wrong-position", "wrong-branch", "different-prefix", "different-input", "flushed"}
	if lost {
		state = "unknown"
		modes = []string{"flushed"}
	}
	check(state)
	for _, m := range modes {
		configure(m)
		f, stop = legacyRecoveryDaemon(t, cfg)
		w = recoveryPeer(t, f)
		w.call("session.open", map[string]string{"logicalId": id}, &o)
		snap := w.snapshot(o.Session.Session)
		req.Session = o.Session.Session
		op = proto.OperationStatus{}
		w.call("session.submit", req, &op)
		require.That(t, op.NativeReceipt == receipt && (!lost || op.State == "unknown") && (lost || op.State == "completed"), "replay changed stored outcome", m, op)
		raw, _ := json.Marshal(snap)
		require.That(t, !strings.Contains(string(raw), "Historical reference only;"), "wrapped input exposed", m)
		found := 0
		for _, i := range snap.Items {
			if i.Role == "user" && i.Text == req.Text {
				found++
			}
		}
		if !lost && m == "flushed" {
			state = "verified"
			require.That(t, found == 1, "missing verified input", found)
		} else if found != 0 {
			t.Fatal("unverified input exposed", m)
		}
		if m == "pending-flush" {
			// Suspend the explicit reopen in its native history read. Existing
			// subscribers must still be able to request an actor snapshot.
			configure("held-flush")
			other := recoveryPeer(t, f)
			request := other.send("session.open", map[string]string{"logicalId": id})
			waitFor(t, 5*time.Second, "metadata readback barrier", func() bool { _, err := os.Stat(filepath.Join(cx, "reader-waiting")); return err == nil })
			got := w.snapshot(o.Session.Session)
			require.That(t, got.Meta.LogicalID == id, "wrong actor at barrier")
			if _, e := os.Stat(filepath.Join(cx, "gate-timed-out")); !errors.Is(e, os.ErrNotExist) {
				t.Fatal("subscribe waited for readback timeout", e)
			}
			require.NoError(t, os.WriteFile(filepath.Join(cx, "release-reader"), nil, 0600))
			var reopened proto.SessionOpened
			if e := other.wait(request, &reopened); e != nil || reopened.Session.Session != o.Session.Session {
				t.Fatal(reopened, e)
			}
		}
		stop()
		check(state)
	}
}
