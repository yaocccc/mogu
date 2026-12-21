//go:build linux

package daemon_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// Missing, invalid or busy native state cannot authorize writer release.
func TestReleaseRequiresValidIdleCertificate(t *testing.T) {
	for _, mode := range []string{"busy", "compacting", "pending", "malformed", "negative", "idle"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("MOGU_TEST_NATIVE_IDLE", mode)
			f := setup(t, 40*time.Millisecond)
			a := f.connect(t)
			i := a.create()
			defer func() {
				require.That(t, commands(t, f.root, "prompt") == 0 && commands(t, f.root, "get_commands") == 0,
					"idle check sent a prompt or tried to discover extension commands")
			}()
			if mode == "idle" {
				waitFor(t, 2*time.Second, "idle writer released", func() bool {
					return len(callResult[proto.SessionsLive](a, proto.MethodSessionsLive, nil).Sessions) == 0
				})
				gone(t, pidOf(t, i))
				return
			}
			before := commands(t, f.root, "get_state")
			waitFor(t, 2*time.Second, "native idle check", func() bool {
				return commands(t, f.root, "get_state") > before
			})
			live := callResult[proto.SessionsLive](a, proto.MethodSessionsLive, nil)
			require.That(t, len(live.Sessions) == 1, live)
			require.Thatf(t, live.Sessions[0].Phase == proto.PhaseLive, "%s incorrectly released: %+v", mode, live)
			a.fails(proto.CodeBusy, proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session})
			a.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session, Force: true}, nil)
			gone(t, pidOf(t, i))
		})
	}
}

func TestInterruptedPromptNotRetried(t *testing.T) {
	f := setup(t, 0)
	a := f.connect(t)
	i := a.create()
	a.snapshot(i.Session)
	q := submitParams(i, "/crash-fixture")
	op := callResult[proto.OperationStatus](a, proto.MethodSessionSubmit, q)
	require.That(t, op.OperationID == q.OperationID && op.State == "unknown", op)
	deadline := time.Now().Add(time.Second)
	for {
		snap := a.snapshot(i.Session)
		if snap.Meta.Phase == proto.PhaseFailed {
			require.That(t, snap.Meta.Error != "" && len(snap.Items) != 0 && len(snap.Meta.Dialogs) == 0, "incorrect crash projection")
			break
		}
		require.That(t, !time.Now().After(deadline), "Pi crash was not detected")
		time.Sleep(10 * time.Millisecond)
	}
	require.That(t, starts(t, f.root) == 1, "Pi automatically restarted")
	b, err := os.ReadFile(filepath.Join(f.root, "wire.jsonl"))
	require.That(t, err == nil && strings.Count(string(b), `"message": "/crash-fixture"`) == 1, "prompt unexpectedly retried")
}
func TestExtensionUIRemainsAuthoritative(t *testing.T) {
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
	require.That(t, hasEvent(a.events, proto.EventSessionEditor) && hasEvent(a.events, proto.EventSessionNotify) &&
		snap.Meta.Statuses["fixture"] == "ready" && len(snap.Meta.Widgets) == 1 && stringify(snap) == stringify(a.snapshot(i.Session)),
		"extension metadata did not survive resubscription")
	wrong := "C"
	a.fails(proto.CodeBadRequest, proto.MethodSessionDialog, proto.DialogResponse{Session: i.Session, Dialog: snap.Meta.Dialogs[0].ID, BindingEpoch: &snap.Meta.Dialogs[0].BindingEpoch, Value: &wrong})
	a.call(proto.MethodSessionDialog, proto.DialogResponse{Session: i.Session, Dialog: snap.Meta.Dialogs[0].ID, BindingEpoch: &snap.Meta.Dialogs[0].BindingEpoch, Cancelled: true}, nil)
	require.That(t, len(a.snapshot(i.Session).Meta.Dialogs) == 0, "cancel did not clear dialog")
}

// Concurrent response waits must not reorder commands from one input stream.
// Compact carries a distinct marker and uses the direct Pi command path;
// routed turns would instead test the bounded, serialized input queue.
func TestPipelinedCommandsReachPiInOrder(t *testing.T) {
	f := setup(t, 0)
	w := f.connect(t)
	s := appliedPiSession(t, w)
	var ids []uint64
	for i := range 16 {
		ids = append(ids, w.send(proto.MethodSessionCompact, proto.CompactParams{Session: s.Session, Instructions: fmt.Sprint(i)}))
	}
	for _, id := range ids {
		w.mustWait(id, nil)
	}
	raw, err := os.ReadFile(filepath.Join(f.root, "wire.jsonl"))
	require.NoError(t, err)
	index := 0
	for line := range strings.SplitSeq(strings.TrimSpace(string(raw)), "\n") {
		var log struct {
			Kind    string
			Command struct{ Type, CustomInstructions string }
		}
		require.NoError(t, json.Unmarshal([]byte(line), &log))
		if log.Kind == "command" && log.Command.Type == "compact" {
			require.Thatf(t, log.Command.CustomInstructions == fmt.Sprint(index), "command %d delivered at %s", index, log.Command.CustomInstructions)
			index++
		}
	}
	require.Thatf(t, index == len(ids), "Pi received %d/%d requests", index, len(ids))
}
