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

// A missing bridge allows native idle, but a present bridge that cannot
// certify its own activities must not silently degrade to native idle.
func TestReleaseRequiresValidIdleCertificate(t *testing.T) {
	for _, mode := range []string{"unavailable", "malformed", "busy", "idle"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("MOGU_TEST_BRIDGE", mode)
			// fake_rpc.py answers every bridge method as session.activity; the
			// proxy answers codex-fast.* like a bridge with that capability.
			f := setupPi(t, 40*time.Millisecond, codexPi(t))
			a := f.connect(t)
			i := a.create()
			time.Sleep(150 * time.Millisecond)
			var live proto.SessionsLive
			a.call(proto.MethodSessionsLive, nil, &live)
			if mode == "idle" {
				// Reclaimed writers leave the running list.
				deadline := time.Now().Add(2 * time.Second)
				for len(live.Sessions) != 0 && time.Now().Before(deadline) {
					time.Sleep(10 * time.Millisecond)
					a.call(proto.MethodSessionsLive, nil, &live)
				}
				require.That(t, len(live.Sessions) == 0, live)
				gone(t, pidOf(t, i))
				return
			}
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
	a.fails(proto.CodeUnknown, proto.MethodSessionPrompt, proto.PromptParams{Session: i.Session, Text: "/crash-fixture"})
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
	file, err := os.OpenFile(filepath.Join(f.root, fmt.Sprintf("control-%d.jsonl", pidOf(t, i))), os.O_APPEND|os.O_WRONLY, 0600)
	require.NoError(t, err)
	for _, line := range []string{`{"type":"extension_ui_request","method":"setStatus","statusKey":"fixture","statusText":"ready"}`, `{"type":"extension_ui_request","method":"setWidget","widgetKey":"panel","widgetLines":["one","two"]}`, `{"type":"extension_ui_request","method":"notify","message":"hello","notifyType":"warning"}`, `{"type":"extension_ui_request","method":"set_editor_text","text":"draft text"}`, `{"type":"extension_ui_request","id":"choice","method":"select","options":["A","B"]}`} {
		if _, err = fmt.Fprintln(file, line); err != nil {
			t.Fatal(err)
		}
	}
	file.Close()
	for len(snap.Meta.Dialogs) == 0 {
		a.read()
		last := a.events[len(a.events)-1]
		if last.Event == proto.EventSessionPatch {
			var p proto.Patch
			if err = json.Unmarshal(last.Data, &p); err != nil {
				t.Fatal(err)
			}
			if err = snap.Apply(p); err != nil {
				t.Fatal(err)
			}
		}
	}
	if !hasEvent(a.events, proto.EventSessionEditor) || !hasEvent(a.events, proto.EventSessionNotify) || snap.Meta.Statuses["fixture"] != "ready" || len(snap.Meta.Widgets) != 1 || stringify(snap) != stringify(a.snapshot(i.Session)) {
		t.Fatal("extension metadata did not survive resubscription")
	}
	wrong := "C"
	a.fails(proto.CodeBadRequest, proto.MethodSessionDialog, proto.DialogResponse{Session: i.Session, Dialog: "choice", Value: &wrong})
	a.call(proto.MethodSessionDialog, proto.DialogResponse{Session: i.Session, Dialog: "choice", Cancelled: true}, nil)
	require.That(t, len(a.snapshot(i.Session).Meta.Dialogs) == 0, "cancel did not clear dialog")
}

// Concurrent response waits must not reorder commands from one input stream.
func TestPipelinedCommandsReachPiInOrder(t *testing.T) {
	f := setup(t, 0)
	w := f.connect(t)
	s := w.create()
	var ids []uint64
	for i := range 16 {
		ids = append(ids, w.send(proto.MethodSessionSetThinking, proto.SetThinkingParams{Session: s.Session, Level: fmt.Sprint(i)}))
	}
	for _, id := range ids {
		if err := w.wait(id, nil); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(filepath.Join(f.root, "wire.jsonl"))
	require.NoError(t, err)
	index := 0
	for line := range strings.SplitSeq(strings.TrimSpace(string(raw)), "\n") {
		var log struct {
			Kind    string
			Command struct{ Type, Level string }
		}
		if err = json.Unmarshal([]byte(line), &log); err != nil {
			t.Fatal(err)
		}
		if log.Kind == "command" && log.Command.Type == "set_thinking_level" {
			if log.Command.Level != fmt.Sprint(index) {
				t.Fatalf("command %d delivered at %s", index, log.Command.Level)
			}
			index++
		}
	}
	require.Thatf(t, index == len(ids), "Pi received %d/%d requests", index, len(ids))
}
