//go:build linux

package daemon_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// Missing, invalid or busy native state cannot authorize writer release.
func TestReleaseRequiresValidIdleCertificate(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"busy", "compacting", "pending", "malformed", "negative", "idle"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			f := setupWith(t, "", func(c *daemon.Config) {
				c.IdleTimeout = 40 * time.Millisecond
				withFixtureEnv(t, c, map[string]string{"MOGU_TEST_NATIVE_IDLE": mode})
			})
			a := f.connect(t)
			i := a.create()
			defer func() {
				require.That(t, commands(t, f.root, "prompt") == 0 && commands(t, f.root, "get_commands") == 0,
					"idle check sent a prompt or tried to discover extension commands")
			}()
			if mode != "idle" {
				requireIdleVeto(t, f, a, i)
				return
			}
			waitFor(t, 2*time.Second, "idle writer reclaimed", func() bool { return len(liveList(a)) == 0 })
			gone(t, pidOf(t, i))
		})
	}
}

// A second automatic probe proves the first finished without releasing the writer.
func requireIdleVeto(t *testing.T, f fixture, a *wire, i proto.SessionInfo) {
	t.Helper()
	before := commands(t, f.root, "get_state")
	waitFor(t, 2*time.Second, "idle checks resumed", func() bool {
		return commands(t, f.root, "get_state") >= before+2
	})
	live := liveList(a)
	require.That(t, len(live) == 1 && live[0].Session == i.Session && live[0].Phase == proto.PhaseLive, live)
	a.fails(proto.CodeBusy, proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session})
	a.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session, Force: true}, nil)
	gone(t, pidOf(t, i))
}

func TestInterruptedPromptNotRetried(t *testing.T) {
	t.Parallel()
	f := setup(t, 0)
	a := f.connect(t)
	i := a.create()
	a.snapshot(i.Session)
	q := a.submitParams(i, "/crash-fixture")
	op := callResult[proto.OperationStatus](a, proto.MethodSessionSubmit, q)
	require.That(t, op.OperationID == q.OperationID && op.State == "unknown", op)
	snap := a.until(i.Session, time.Second, func(s proto.Snapshot) bool { return s.Meta.Phase == proto.PhaseFailed })
	require.That(t, snap.Meta.Error != "" && len(snap.Items) != 0 && len(snap.Meta.Dialogs) == 0, "incorrect crash projection")
	require.That(t, starts(t, f.root) == 1, "Pi automatically restarted")
	prompts := wireCommands(t, f.root, "prompt")
	require.That(t, len(prompts) == 1 && prompts[0]["message"] == "/crash-fixture", prompts)
}

func TestExtensionUIRemainsAuthoritative(t *testing.T) {
	t.Parallel()
	f := setup(t, 0)
	a := f.connect(t)
	i := a.create()
	snap := a.snapshot(i.Session)
	a.events = nil
	f.control(t, i,
		`{"type":"extension_ui_request","method":"setStatus","statusKey":"fixture","statusText":"ready"}`,
		`{"type":"extension_ui_request","method":"setWidget","widgetKey":"panel","widgetLines":["one","two"]}`,
		`{"type":"extension_ui_request","method":"notify","message":"hello","notifyType":"warning"}`,
		`{"type":"extension_ui_request","method":"set_editor_text","text":"draft text"}`,
		`{"type":"extension_ui_request","id":"choice","method":"select","options":["A","B"]}`,
	)
	for len(snap.Meta.Dialogs) == 0 {
		require.NoError(t, snap.Apply(readWireEvent[proto.Patch](a, proto.EventSessionPatch)))
	}
	require.That(t, hasEvent(a.events, proto.EventSessionEditor) && hasEvent(a.events, proto.EventSessionNotify),
		"missing transient extension events")
	before := snap.Meta
	require.That(t, before.Statuses["fixture"] == "ready" && len(before.Widgets) == 1 && len(before.Dialogs) == 1,
		"missing extension metadata")

	// An asynchronous action update can arrive while resubscribing.
	from := len(a.events)
	resub := a.snapshot(i.Session)
	require.That(t, stringify(before.Statuses) == stringify(resub.Meta.Statuses) &&
		stringify(before.Widgets) == stringify(resub.Meta.Widgets) && stringify(before.Dialogs) == stringify(resub.Meta.Dialogs),
		"extension metadata did not survive resubscription")
	for _, patch := range decodedWireEvents[proto.Patch](t, a.events[from:], proto.EventSessionPatch) {
		require.NoError(t, snap.Apply(patch))
	}
	require.That(t, stringify(snap) == stringify(resub), "patched snapshot differs from resubscription")
	wrong := "C"
	a.fails(proto.CodeBadRequest, proto.MethodSessionDialog, proto.DialogResponse{Session: i.Session, Dialog: snap.Meta.Dialogs[0].ID, BindingEpoch: &snap.Meta.Dialogs[0].BindingEpoch, Value: &wrong})
	a.call(proto.MethodSessionDialog, proto.DialogResponse{Session: i.Session, Dialog: snap.Meta.Dialogs[0].ID, BindingEpoch: &snap.Meta.Dialogs[0].BindingEpoch, Cancelled: true}, nil)
	require.That(t, len(a.snapshot(i.Session).Meta.Dialogs) == 0, "cancel did not clear dialog")
}

// Overlapping session.compact requests must not form a waiting pipeline:
// every request either runs directly or fails immediately with busy, and only
// accepted compactions reach Pi.
func TestConcurrentCompactsDoNotPipeline(t *testing.T) {
	t.Parallel()
	f := setup(t, 0)
	w := f.connect(t)
	s := appliedPiSession(t, w)
	var ids []uint64
	for i := range 16 {
		ids = append(ids, w.send(proto.MethodSessionCompact, proto.CompactParams{Session: s.Session, Instructions: fmt.Sprint(i)}))
	}
	var accepted []string
	for i, id := range ids {
		err := w.wait(id, nil)
		if err == nil {
			accepted = append(accepted, fmt.Sprint(i))
		} else {
			require.Thatf(t, err.Code == proto.CodeBusy, "request %d returned %v instead of busy", i, err)
		}
	}
	require.That(t, len(accepted) >= 1, "at least the first compaction must succeed")
	calls := wireCommands(t, f.root, "compact")
	require.Thatf(t, len(calls) == len(accepted), "Pi received %d calls for %d accepted compactions", len(calls), len(accepted))
	for i, call := range calls {
		require.Thatf(t, call["customInstructions"] == accepted[i], "accepted compaction %d delivered %v, want %s", i, call["customInstructions"], accepted[i])
	}
}
