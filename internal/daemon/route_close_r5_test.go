//go:build linux

package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/pirpc"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// Drive the actor mailbox by hand until both native results are available.
// A fast process exit must not make either order probabilistic.
func TestPiCloseCompletionOrderR5(t *testing.T) {
	for _, order := range []string{"probe-first", "force-first", "command-after-close"} {
		t.Run(order, func(t *testing.T) {
			root := t.TempDir()
			agent := filepath.Join(root, "agent")
			t.Setenv("HOME", root)
			t.Setenv("MOGU_TEST_DIR", root)
			t.Setenv("MOGU_STATE_DIR", filepath.Join(root, "state"))
			bin, err := filepath.Abs("../../tests/fake_rpc.py")
			require.NoError(t, err)
			s, err := New(Config{Token: "test", Cwd: root, AgentDir: agent, Pi: bin})
			require.NoError(t, err)
			defer s.Close()
			file := filepath.Join(agent, "sessions", "project", "watched.jsonl")
			require.NoError(t, os.MkdirAll(filepath.Dir(file), 0700))
			h := newHandle(s, file, root)
			h.client, h.selected, err = pirpc.Start(bin, root, agent, file, "", nil, nil)
			require.NoError(t, err)
			defer h.client.Close()
			h.phase, h.routes.epoch = proto.PhaseLive, 1
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			p := &peer{s: s, ctx: ctx, cancel: cancel, out: make(chan outgoing, 128)}
			h.subscribeTestPeer(p, proto.SessionRef{})
			request := func(id uint64, method string, v any) {
				h.request(p, testSessionCall(t, proto.Frame{ID: id, Method: method, Params: marshal(v)}))
			}
			callback := func() func() {
				t.Helper()
				select {
				case f := <-h.jobs:
					return f
				case <-ctx.Done():
					t.Fatal("no close callback", ctx.Err())
					return nil
				}
			}
			if order == "command-after-close" {
				// A command queued on the old writer cannot acknowledge its replacement.
				var result error
				h.call(pirpc.Models(), time.Second, func(_ json.RawMessage, err error) { result = err }, func() { t.Error("lost actor") })
				late := callback()
				h.client = nil
				late()
				require.That(t, result != nil && wireErr(result).Code == proto.CodeUnknown && result.Error() == "Pi instance stopped; command not retried", result)
				return
			}
			reply := func(id uint64, reason string) json.RawMessage {
				t.Helper()
				for {
					select {
					case msg := <-p.out:
						var f proto.Frame
						require.NoError(t, json.Unmarshal(msg.data, &f))
						if f.Event != "" {
							continue
						}
						require.Thatf(t, f.ID == id && (f.Error == nil) == (reason == "") && (f.Error == nil || f.Error.Reason == reason), "request %d: %+v: %v", id, f, f.Error)
						return f.Result
					case <-ctx.Done():
						t.Fatal("no reply", id, ctx.Err())
					}
				}
			}
			request(1, proto.MethodSessionClose, proto.SessionCloseParams{Session: h.id})
			probe := callback()
			request(2, proto.MethodSessionClose, proto.SessionCloseParams{Session: h.id, Force: true})
			force := callback()
			if order == "probe-first" {
				probe()
				reply(1, "stale_binding")
				force()
				reply(2, "")
			} else {
				force()
				reply(2, "")
				probe()
				reply(1, "stale_binding")
			}
			require.That(t, !h.retired && h.phase == proto.PhaseCold && h.client == nil, "watched session not cold", h.phase)
			// Resume normal actor scheduling. A prompt must open a fresh process
			// on this very handle, not bypass the barrier via another session.
			row, _, err := s.fileMember(ctx, file, true)
			require.NoError(t, err)
			h.logicalID = row.ID
			h.setSelection(row)
			require.NoError(t, os.WriteFile(filepath.Join(agent, "models.json"), []byte(`{"providers":{"test":{"models":[{"id":"fixture-model"}]}}}`), 0600))
			require.NoError(t, s.startHandle(h))
			require.NoError(t, s.dispatchSession(p, proto.Frame{ID: 3, Method: proto.MethodSessionModels, Params: marshal(proto.SessionRef{Session: h.id})}))
			var models proto.ModelsResult
			require.NoError(t, json.Unmarshal(reply(3, ""), &models))
			q := proto.SubmitParams{Session: h.id, OperationID: "reopen", Intent: "next", Text: "r5-reopened",
				LocalRoute: true, ExpectedSelectionVersion: &row.SelectionVersion}
			for _, route := range models.Routes {
				if route.Available && route.Model == "fixture-model" {
					q.RouteID = route.RouteID
				}
			}
			require.That(t, q.RouteID != "", models)
			require.NoError(t, s.dispatchSession(p, proto.Frame{ID: 4, Method: proto.MethodSessionSubmit, Params: marshal(q)}))
			var op proto.OperationStatus
			require.NoError(t, json.Unmarshal(reply(4, ""), &op))
			require.That(t, op.OperationID == q.OperationID && op.State == "accepted", op)
			body, err := os.ReadFile(file)
			require.That(t, err == nil && bytes.Contains(body, []byte("r5-reopened")), "missing reopened input", err)
		})
	}
}

func TestCloseRespectsControllerAndNativeMutationR5(t *testing.T) {
	w := new(execution.Session)
	h := &handle{}
	check := func(want string) {
		t.Helper()
		for _, force := range []bool{false, true} {
			err := h.stopFrameTarget(testSessionCall(t, proto.Frame{Method: proto.MethodSessionClose, Params: marshal(proto.SessionCloseParams{Force: force})}))
			require.That(t, (err == nil) == (want == "") && (err == nil || wireErr(err).Reason == want), force, err)
		}
	}
	h.routes.writer, h.routes.closing = w, w // ordinary ConfirmIdle in flight
	check("binding_closing")
	h.routes.releasing = w // releaseClosedRoute owns Close
	check("binding_closing")
	h.routes.nativeMutationPending = true // logical rename/delete retains admission until commit
	h.routes.transition.Store(true)
	h.routes.writer, h.routes.closing, h.routes.releasing = nil, nil, nil
	check("binding_closing")
	h.routes.transition.Store(false)
	h.routes.nativeMutationPending = false
	check("")
}
