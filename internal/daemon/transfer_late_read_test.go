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

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/backend/codex"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestMultiBackendCodexLateReadback(t *testing.T) {
	for _, mode := range []string{"accepted", "lost-ack"} {
		t.Run(mode, func(t *testing.T) { codexLateReadback(t, mode == "lost-ack") })
	}
}
func codexLateReadback(t *testing.T, lost bool) {
	root, e := os.MkdirTemp("/tmp", "mogu-e2e.")
	require.NoError(t, e)
	t.Cleanup(func() { os.RemoveAll(root) })
	home, cx, cwd := filepath.Join(root, "home"), filepath.Join(root, "cx"), filepath.Join(root, "work")
	for _, p := range []string{home, cx, cwd} {
		if e = os.Mkdir(p, 0700); e != nil {
			t.Fatal(e)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", cx)
	bin, e := filepath.Abs("testdata/late_read_codex.py")
	require.NoError(t, e)
	d, e := codex.New(codex.Config{Bin: bin, Home: cx})
	require.NoError(t, e)
	configure := func(mode string) {
		writeJSON(t, filepath.Join(cx, "fixture.json"), map[string]any{"readback": mode, "lostTurnAck": lost})
	}
	configure("pending-flush")
	src := &captureRouteFake{drivertest.New(drivertest.Config{Namespace: "source", PublicHistory: []string{"source question", "source answer"}, ContextBytes: 65536, Models: []driver.Model{{Provider: "p", ID: "A"}}}), make(chan driver.Binding, 2)}
	reg, e := driver.NewRegistry(driver.Instance{ID: "cx", Kind: "codex", Driver: d, Health: driver.Ready}, driver.Instance{ID: "src", Kind: "fake", Driver: src, Health: driver.Ready})
	require.NoError(t, e)
	cfg := daemon.Config{Cwd: cwd, StateDir: filepath.Join(root, "state"), AgentDir: filepath.Join(home, "agent"), Token: "secret", Backends: reg, NoPlanUsage: true}
	f, stop := legacyRecoveryDaemon(t, cfg)
	w := recoveryPeer(t, f)
	var preview proto.ModelsPreviewResult
	w.call("models.preview", map[string]string{"cwd": cwd}, &preview)
	var from, to string
	for _, r := range preview.Routes {
		if r.BackendID == "src" {
			from = r.RouteID
		}
		if r.BackendID == "cx" && r.Model == "codex-fixture" {
			to = r.RouteID
		}
	}
	require.That(t, from != "" && to != "", preview)
	var o proto.SessionOpened
	w.call("session.new", map[string]string{"cwd": cwd, "creationId": "create", "routeId": from}, &o)
	h := o.Session.Session
	meta := w.snapshot(h).Meta
	id := meta.LogicalID
	v := meta.SelectionVersion
	var op proto.OperationStatus
	w.call("session.submit", proto.SubmitParams{Session: h, OperationID: "source", Text: "source question", RouteID: from, ExpectedSelectionVersion: &v, Intent: "next"}, &op)
	b := <-src.opened
	if e = src.AppendAssistant(b.Source().Key, op.NativeReceipt, "a1", "source answer"); e != nil {
		t.Fatal(e)
	}
	if e = src.Emit(b, driver.Event{Kind: driver.TurnEnded, TurnID: op.NativeReceipt}); e != nil {
		t.Fatal(e)
	}
	waitFor(t, 5*time.Second, "source terminal", func() bool {
		w.call("operations.get", proto.OperationRef{OperationID: "source"}, &op)
		return op.State == "completed"
	})
	var selected proto.SelectionResult
	w.call("session.selectRoute", map[string]any{"session": h, "routeId": to, "expectedSelectionVersion": v}, &selected)
	v = selected.SelectionVersion
	req := proto.SubmitParams{Session: h, OperationID: "handoff", Text: "new target question", RouteID: to, ExpectedSelectionVersion: &v, Intent: "next"}
	op = proto.OperationStatus{}
	w.call("session.submit", req, &op)
	if lost {
		require.That(t, op.State == "unknown" && op.NativeReceipt == "", op)
	} else {
		require.That(t, op.State == "accepted" && op.NativeReceipt != "", op)
		waitFor(t, 5*time.Second, "native terminal, still no readable input", func() bool {
			w.call("operations.get", proto.OperationRef{OperationID: req.OperationID}, &op)
			return op.State == "completed"
		})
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
			if got := w.snapshot(o.Session.Session); got.Meta.LogicalID != id {
				t.Fatal("wrong actor at barrier")
			}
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
