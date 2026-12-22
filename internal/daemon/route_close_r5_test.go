//go:build linux

package daemon

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// Hold real controller callbacks at the mailbox. Force cannot displace a
// close, either during its idle probe or after the probe begins release.
func TestPiCloseCompletionOrderR5(t *testing.T) {
	for _, order := range []string{"probe-first", "force-first", "command-after-close", "command-after-reopen"} {
		t.Run(order, func(t *testing.T) {
			afterReopen := order == "command-after-reopen"
			f := newExitFixture(t)
			h, p := f.h, f.p
			s, ctx, file := h.s, p.ctx, h.file
			writer, epoch, version := h.routes.writer, h.routes.epoch, h.routes.version
			request := func(id uint64, method string, v any) {
				t.Helper()
				call := testSessionCall(t, proto.Frame{ID: id, Method: method, Params: marshal(v)})
				f.event(func() { h.routeRequest(p, call) })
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
						require.Thatf(t, f.ID == id && (f.Error == nil) == (reason == "") &&
							(f.Error == nil || f.Error.Code == proto.CodeUnavailable && f.Error.Reason == reason),
							"request %d: %+v: %v", id, f, f.Error)
						return f.Result
					case <-ctx.Done():
						t.Fatal("no reply", id, ctx.Err())
					}
				}
			}
			force := func() {
				request(2, proto.MethodSessionClose, proto.SessionCloseParams{Session: h.id, Force: true})
			}
			var late func()
			if order == "command-after-close" || afterReopen {
				// Give the old writer a different native catalog. Its late reply
				// must not overwrite the replacement's unrestricted routes.
				settings := filepath.Join(s.FileRoot(), "settings.json")
				if afterReopen {
					require.NoError(t, os.WriteFile(settings, []byte(`{"enabledModels":["test/fixture-second"]}`), 0600))
				}
				request(1, proto.MethodSessionModels, proto.SessionRef{Session: h.id})
				late = f.callback()
				force()
				f.exited()
				reply(2, "")
				if afterReopen {
					require.NoError(t, os.Remove(settings))
				} else {
					f.event(late)
					reply(1, "binding_changed")
					require.That(t, len(h.routes.catalog) == 0, "stale model directory installed")
				}
			} else {
				request(1, proto.MethodSessionClose, proto.SessionCloseParams{Session: h.id})
				require.That(t, h.index.phase == indexReading, "close skipped the tail read")
				f.event(f.callback())
				require.That(t, h.routes.ownsProbe(h.routes.close) && h.routes.close.writer == writer, "idle probe not pending")
				probe := f.callback()
				if order == "probe-first" {
					f.event(probe)
					require.That(t, h.routes.releasing(writer), "idle probe did not start release")
				}
				// Test actor admission here; delivery during a graceful release
				// is separately covered by TestStopReleasesPiOffTheActor.
				attempt := h.routes.close
				force()
				reply(2, "binding_closing")
				require.That(t, h.routes.ownsClose(attempt) && h.routes.writer == writer && h.routes.epoch == epoch,
					"overlapping force displaced the closing writer")
				if order == "force-first" {
					require.That(t, h.routes.ownsProbe(attempt), "force started a second release")
					f.event(probe)
				}
				f.exited()
				reply(1, "")
			}
			require.That(t, !h.retired && h.phase == proto.PhaseCold && h.routes.writer == nil && !h.routes.closing() &&
				h.routes.epoch == epoch && !h.gracefulExit.Load() && len(f.replies()) == 0, "watched session not cold or duplicate reply", h.phase)
			// Resume normal actor scheduling. A prompt must open a fresh process
			// on this very handle, not bypass the barrier via another session.
			require.NoError(t, os.WriteFile(filepath.Join(s.FileRoot(), "models.json"), []byte(`{"providers":{"test":{"models":[{"id":"fixture-model"}]}}}`), 0600))
			f.start()
			require.NoError(t, s.dispatchSession(p, proto.Frame{ID: 3, Method: proto.MethodSessionModels, Params: marshal(proto.SessionRef{Session: h.id})}))
			var models proto.ModelsResult
			require.NoError(t, json.Unmarshal(reply(3, ""), &models))
			q := proto.SubmitParams{Session: h.id, OperationID: "reopen", Intent: "next", Text: "r5-reopened",
				LocalRoute: true, ExpectedSelectionVersion: &version}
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
			fresh, ok := askActor(ctx, h, func() bool {
				w := h.routes.writer
				return w != nil && w != writer && h.routes.epoch > epoch && w.Source().Epoch == h.routes.epoch && w.Source().Key == writer.Source().Key
			})
			require.That(t, ok && fresh, "prompt did not reopen the same session on a new writer")
			if afterReopen {
				// Populate the live writer's catalog, not just the cold picker used to reopen.
				require.NoError(t, s.dispatchSession(p, proto.Frame{ID: 5, Method: proto.MethodSessionModels, Params: marshal(proto.SessionRef{Session: h.id})}))
				var live proto.ModelsResult
				require.NoError(t, json.Unmarshal(reply(5, ""), &live))
				require.That(t, len(live.Routes) == 2 && live.Routes[0].Provider == "test", live.Routes)
				intact, ok := askActor(ctx, h, func() bool {
					w, generation := h.routes.writer, h.routes.epoch
					matches := func() bool {
						return h.routes.catalogWriter == w && reflect.DeepEqual(h.routes.catalog, live.Routes)
					}
					if w == nil || w == writer || generation <= epoch || !matches() {
						return false
					}
					late()
					return h.routes.writer == w && h.routes.epoch == generation && matches()
				})
				require.That(t, ok && intact, "replacement writer or catalog missing or changed by stale result")
				reply(1, "binding_changed")
				require.That(t, len(f.replies()) == 0, "duplicate reply after reopen")
			}
			body, err := os.ReadFile(file)
			require.That(t, err == nil && bytes.Contains(body, []byte("r5-reopened")), "missing reopened input", err)
		})
	}
}

func TestBindingCloseQueueFence(t *testing.T) {
	h := newCatalogActor(t, drivertest.New(drivertest.Config{Kind: "pi"})).h
	r := &h.routes
	j := &routeInput{op: catalog.Operation{ID: "pending", Route: "model", Intent: "next", State: "queued"},
		route: proto.ModelRoute{RouteID: "model", BackendID: h.source, Available: true}}
	enqueueInputs(t, &r.queue, j)
	blocked := func(stage string) {
		t.Helper()
		h.pumpRoute()
		require.That(t, r.sending == nil && r.queue.len() == 1 && r.queue.head() == j, "dequeued during", stage)
	}
	_, ok := r.beginCloseProbe()
	require.That(t, ok, "probe not admitted")
	blocked("probe")
	release, ok := r.beginRelease()
	require.That(t, ok, "release not admitted")
	blocked("release")
	require.That(t, r.finishClose(release), "release not completed")
	r.cleanupFenced = true
	blocked("cleanup")
	r.cleanupFenced = false
	h.pumpRoute()
	require.That(t, r.sending == j && r.queue.len() == 0, "queue not dispatchable without the fence")
}

func TestCloseRespectsControllerAndNativeMutationR5(t *testing.T) {
	w := new(execution.Session)
	h := &handle{}
	check := func(want string) {
		t.Helper()
		for _, force := range []bool{false, true} {
			err := h.checkCloseTarget(testSessionCall(t, proto.Frame{Method: proto.MethodSessionClose, Params: marshal(proto.SessionCloseParams{Force: force})}).ref)
			require.That(t, (err == nil) == (want == "") && (err == nil || wireErr(err).Reason == want), force, err)
		}
	}
	h.routes.writer = w
	_, ok := h.routes.beginCloseProbe()
	require.That(t, ok, "probe not admitted")
	check("binding_closing")
	release, ok := h.routes.beginRelease()
	require.That(t, ok, "release not admitted")
	check("binding_closing")
	h.routes.nativeMutationPending = true // logical rename/delete retains admission until commit
	h.routes.transition.Store(true)
	require.That(t, h.routes.finishClose(release), "release not completed")
	h.routes.writer = nil
	check("binding_closing")
	h.routes.transition.Store(false)
	h.routes.nativeMutationPending = false
	check("")
}
