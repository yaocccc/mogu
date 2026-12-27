//go:build linux

package daemon_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// A delayed native history flush is not an ACK. Restarting with either
// view must preserve the original receipt and must not start a writer.
func TestMultiBackendCodexLateReadback(t *testing.T) {
	for _, mode := range []string{"accepted", "lost-ack"} {
		t.Run(mode, func(t *testing.T) { codexLateReadback(t, mode == "lost-ack") })
	}
}
func codexLateReadback(t *testing.T, lost bool) {
	cfg, cx, d := codexStreamConfig(t, "../../tests/fake_codex_app_server.py")
	configure := func(mode string) {
		writeJSON(t, filepath.Join(cx, "fixture.json"), map[string]any{"readback": mode, "lostTurnAck": lost})
	}
	configure("pending-flush")
	src := transferFakes([]string{"source question", "source answer"}, nil, 2)("src")
	reg, e := driver.NewRegistry(driver.Instance{ID: "cx", Kind: "codex", Driver: d, Health: driver.Ready}, driver.Instance{ID: "src", Kind: "fake", Driver: src, Health: driver.Ready})
	require.NoError(t, e)
	cfg.Backends = reg
	f, stop := recoveryDaemon(t, cfg)
	w := recoveryPeer(t, f)
	preview := callResult[proto.ModelsPreviewResult](w, "models.preview", map[string]string{"cwd": cfg.Cwd})
	from := routeIDFor(preview, "src", "")
	to := routeIDFor(preview, "cx", "codex-fixture")
	require.That(t, from != "" && to != "", preview)
	o := callResult[proto.SessionOpened](w, "session.new", map[string]string{"cwd": cfg.Cwd, "routeId": from})
	h := o.Session.Session
	meta := w.snapshot(h).Meta
	srcID := meta.LogicalID
	op := callResult[proto.OperationStatus](w, "session.submit", proto.SubmitParams{Session: h, OperationID: "source", Text: "source question", RouteID: from})
	b := <-src.opened
	require.NoError(t, src.AppendAssistant(b.Source().Key, op.NativeReceipt, "a1", "source answer"))
	require.NoError(t, src.Emit(b, driver.Event{Kind: driver.TurnEnded, TurnID: op.NativeReceipt, Outcome: driver.TurnCompleted}))
	w.waitCompleted(t, &op, "source", 5*time.Second, "source terminal")
	draft := callResult[proto.SessionHandoffResult](w, proto.MethodSessionHandoff, proto.SessionHandoffParams{Session: h, TargetBackend: "cx"})
	targetOpen := callResult[proto.SessionOpened](w, proto.MethodSessionNew, proto.SessionNewParams{Cwd: draft.Cwd, RouteID: to})
	targetID := targetOpen.Session.LogicalID
	w.snapshot(targetOpen.Session.Session)
	req := proto.SubmitParams{Session: targetOpen.Session.Session, OperationID: "handoff", Text: draft.Text + "new target question", RouteID: to}
	op = proto.OperationStatus{}
	w.call("session.submit", req, &op)
	if lost {
		require.That(t, op.State == "unknown" && op.NativeReceipt == "", op)
	} else {
		require.That(t, op.State == "accepted" && op.NativeReceipt != "", op)
		w.waitCompleted(t, &op, req.OperationID, 5*time.Second, "native terminal, still no readable input")
	}
	require.That(t, op.LogicalID == targetID && targetID != srcID, op)
	stop()
	check := func() {
		t.Helper()
		e := edgeFixture{cxHome: cx}
		require.That(t, e.cxCount(t, "turn/start") == 1 && e.cxCount(t, "turn/steer") == 0 &&
			e.cxCount(t, "create") == 1 && e.cxCount(t, "thread/resume") == 0, "recovery opened writer or replayed")
	}
	check()
	for _, m := range []string{"pending-flush", "flushed"} {
		configure(m)
		f, stop = recoveryDaemon(t, cfg)
		w = recoveryPeer(t, f)
		open := func(id string) proto.SessionInfo {
			return callResult[proto.SessionOpened](w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: id}).Session
		}
		srcSession := open(srcID).Session
		if m == "pending-flush" {
			// Hold the destination's first cold read. It must not block the
			// existing source actor or the already durable submission receipt.
			configure("held-flush")
			other := recoveryPeer(t, f)
			request := other.send(proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: targetID})
			waitFor(t, 5*time.Second, "metadata readback barrier", func() bool { _, err := os.Stat(filepath.Join(cx, "reader-waiting")); return err == nil })
			got := w.snapshot(srcSession)
			require.That(t, got.Meta.LogicalID == srcID && !strings.Contains(stringify(got.Items), "new target question"), "wrong source at barrier")
			require.That(t, callResult[proto.OperationStatus](w, proto.MethodOperationsGet, proto.OperationRef{OperationID: req.OperationID}) == op, "receipt changed while read blocked")
			if _, e := os.Stat(filepath.Join(cx, "gate-timed-out")); !errors.Is(e, os.ErrNotExist) {
				t.Fatal("subscribe waited for readback timeout", e)
			}
			require.NoError(t, os.WriteFile(filepath.Join(cx, "release-reader"), nil, 0600))
			var reopened proto.SessionOpened
			other.mustWait(request, &reopened)
			require.That(t, reopened.Session.LogicalID == targetID, reopened)
		}
		target := open(targetID)
		req.Session = target.Session
		snap := w.snapshot(target.Session)
		replay := callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, req)
		require.That(t, replay == op, "replay changed stored outcome", m, replay, op)
		found := 0
		for _, i := range snap.Items {
			if i.Role == "user" && strings.HasPrefix(i.Text, "# Conversation Handoff") && strings.HasSuffix(i.Text, "new target question") {
				found++
			}
		}
		require.That(t, m == "flushed" && found == 1 || m == "pending-flush" && found == 0, "wrong native input count", m, found)
		if lost {
			// The thread is still active, even when the delayed input is visible.
			require.That(t, snap.Meta.SwitchState == "unknown" && len(snap.Meta.PendingOperations) == 1 && snap.Meta.PendingOperations[0] == op, snap.Meta)
			retry := localInput(snap.Meta, to, "new-attempt-"+m, "not permitted")
			refused := callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, retry)
			require.That(t, refused.State == "failed" && refused.NotDelivered && refused.Reason == "writer_unavailable", refused)
		}
		stop()
		check()
	}
}
