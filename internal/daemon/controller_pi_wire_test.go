//go:build linux

package daemon_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func waitFixtureMarker(t *testing.T, timeout time.Duration, what, dir, marker string) {
	t.Helper()
	waitFor(t, timeout, what, func() bool {
		_, err := os.Stat(filepath.Join(dir, marker))
		return err == nil
	})
}

func TestPiStartupCleanupIsolation(t *testing.T) {
	cfg := edgeBackendConfig(t)
	other := cfg.BackendConfigs[0]
	other.ID, other.Root = "secondary", filepath.Join(cfg.Cwd, "secondary")
	writeTransferModels(t, other.Root, 200000)
	cfg.BackendConfigs = append(cfg.BackendConfigs, other)

	// Exit on the primary writer's first request, before reporting any identity.
	bin := filepath.Join(cfg.Cwd, "fail-start")
	require.NoError(t, os.WriteFile(bin, []byte(`#!/bin/sh
IFS= read -r request
printf '%s\n' "$request" >> "$MOGU_TEST_DIR/failed-starts.jsonl"
exit 7
`), 0700))
	cfg.BackendConfigs[0].Bin = bin
	f, srv := fixture{root: cfg.Cwd, agent: cfg.BackendConfigs[0].Root}.listen(t, cfg)
	t.Cleanup(func() {
		err := f.s.Close()
		srv.Close()
		require.That(t, errors.Is(err, driver.ErrUnavailable), "lost cleanup failure", err)
	})
	e := edgeFixture{fixture: f, w: f.connect(t), cxHome: cfg.BackendConfigs[1].Root}
	preview := callResult[proto.ModelsPreviewResult](e.w, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: e.root})
	routes := map[string]string{}
	for _, r := range preview.Routes {
		if r.Available && (r.Model == "fixture-model" || r.Model == "codex-fixture") {
			routes[r.BackendID] = r.RouteID
		}
	}
	require.That(t, routes["pi"] != "" && routes["secondary"] != "" && routes["cx"] != "", preview)
	create := func(route, id string) (proto.SessionInfo, *proto.Error) {
		var opened proto.SessionOpened
		err := e.w.wait(e.w.send(proto.MethodSessionNew, proto.SessionNewParams{Cwd: e.root, RouteID: route, CreationID: id}), &opened)
		return opened.Session, err
	}
	_, err := create(routes["pi"], "failed")
	require.That(t, err != nil && err.Reason == "creation_unconfirmed", err)
	_, err = create(routes["pi"], "blocked")
	require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == "cleanup_pending", err)

	pi, piErr := create(routes["secondary"], "other-pi")
	cx, cxErr := create(routes["cx"], "codex")
	require.That(t, piErr == nil && cxErr == nil, "secondary Pi:", piErr, "Codex:", cxErr)
	e.submitCompleted(t, pi.Session, routes["secondary"], "pi-turn", "pi once", pi.SelectionVersion)
	e.submitCompleted(t, cx.Session, routes["cx"], "cx-turn", "cx once", cx.SelectionVersion)

	failed := edgeRows(t, filepath.Join(e.root, "failed-starts.jsonl"))
	require.That(t, len(failed) == 1 && failed[0]["type"] == "get_state", failed)
	require.That(t, e.op("failed").State == "create_unknown")
	_, inputs := e.piCalls(t)
	require.That(t, starts(t, e.root) == 1 && slices.Equal(inputs, []string{"pi once"}), inputs)
	require.That(t, e.cxCount(t, "create") == 1 && e.cxCount(t, "turn/start") == 1)
}

func controllerPi(t *testing.T) (edgeFixture, proto.SessionMeta) {
	t.Helper()
	return controllerPiWithIdle(t, 0)
}

func controllerPiWithIdle(t *testing.T, idle time.Duration) (edgeFixture, proto.SessionMeta) {
	t.Helper()
	e := queueEdgeFixture(t)
	e.stop()
	e.cfg.IdleTimeout = idle
	root := filepath.Join(e.root, "secondary")
	dir := filepath.Join(root, "sessions", "proj")
	require.NoError(t, os.MkdirAll(dir, 0700))
	file := filepath.Join(dir, "existing.jsonl")
	require.NoError(t, os.WriteFile(file, []byte(fmt.Sprintf(`{"type":"session","id":"seed","version":3,"cwd":%q}
{"type":"message","id":"seed-u","parentId":null,"message":{"role":"user","content":[{"type":"text","text":"seed"}]}}
`, e.root)), 0600))
	models, err := os.ReadFile(filepath.Join(e.agent, "models.json"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(root, "models.json"), models, 0600))
	e.cfg.BackendConfigs = append(e.cfg.BackendConfigs, daemon.BackendConfig{ID: "secondary", Driver: "pi", Root: root, Bin: e.cfg.BackendConfigs[0].Bin, Enabled: true})
	e.fixture, e.stop = recoveryDaemon(t, e.cfg)
	e.w = recoveryPeer(t, e.fixture)
	pv := callResult[proto.ModelsPreviewResult](e.w, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: e.root})
	e.pi = ""
	for _, r := range pv.Routes {
		if r.BackendID == "secondary" && r.Model == "fixture-model" {
			e.pi = r.RouteID
		}
	}
	require.That(t, e.pi != "", pv)
	e.w.call(proto.MethodSessionsList, proto.SessionsListParams{Refresh: true}, nil)
	var logical string
	waitFor(t, 5*time.Second, "discover secondary pi", func() bool {
		ls := callResult[proto.SessionsListResult](e.w, proto.MethodSessionsList, proto.SessionsListParams{})
		for _, s := range ls.Sessions {
			if s.Source == "secondary" {
				logical = s.LogicalID
			}
		}
		return logical != ""
	})
	o := callResult[proto.SessionOpened](e.w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: logical})
	m := e.w.snapshot(o.Session.Session).Meta
	m.SelectionVersion = e.pick(m.Session, e.pi, m.SelectionVersion)
	return e, m
}

func waitControllerIdleRefusal(t *testing.T, e edgeFixture, logical string) {
	t.Helper()
	// get_state also serves identity checks. Wait for the settlement
	// probe's actual verdict, not just an unrelated state request.
	waitFixtureMarker(t, 2*time.Second, "native idle read", e.root, "controller-idle-probed")
	waitFor(t, 2*time.Second, "idle proof refused", func() bool {
		return daemon.PiProbeRefused(e.s, logical)
	})
}

func TestControllerPiSettlement(t *testing.T) {
	e, m := controllerPi(t)
	h := m.Session
	observer := recoveryPeer(t, e.fixture)
	snapshot := observer.snapshot(h)
	observer.events = nil
	// Advance this subscription only from pushed revisions; no resubscribe,
	// history fetch or open can supply either the transient or the final row.
	untilPatch := func(want func([]view.Item) bool) {
		t.Helper()
		for !want(snapshot.Items) {
			observer.read()
			for _, patch := range decodedWireEvents[proto.Patch](t, observer.events, proto.EventSessionPatch) {
				if patch.Session == h {
					require.NoError(t, snapshot.Apply(patch))
				}
			}
			observer.events = nil
		}
	}
	v := m.SelectionVersion
	e.submit(h, e.pi, "run", "/controller-hold", v, "accepted")
	pid, _ := e.piCalls(t)
	e.submit(h, e.pi, "dependent", "queued input", v, "queued")
	gate := filepath.Join(e.root, "hold-controller-idle")
	require.NoError(t, os.WriteFile(gate, nil, 0600))
	ref := proto.SessionInfo{NativeID: strconv.Itoa(pid)}
	e.control(t, ref, `{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"visible before settlement"}}`)
	untilPatch(func(rows []view.Item) bool {
		return slices.ContainsFunc(rows, func(i view.Item) bool { return i.Text == "visible before settlement" })
	})
	e.control(t, ref, `{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"final reply"}]}}`, `{"type":"agent_settled"}`)
	waitControllerIdleRefusal(t, e, m.LogicalID)
	require.That(t, e.op("run").State == "accepted" && e.op("dependent").State == "queued", "advanced without idle")
	untilPatch(func(rows []view.Item) bool {
		return slices.ContainsFunc(rows, func(i view.Item) bool { return i.Text == "/controller-hold" }) && slices.ContainsFunc(rows, func(i view.Item) bool { return i.Text == "final reply" }) && !slices.ContainsFunc(rows, func(i view.Item) bool { return i.Text == "visible before settlement" })
	})
	require.NoError(t, os.Remove(gate))
	e.await(t, "run", "completed")
	e.await(t, "dependent", "completed")
	untilPatch(func(rows []view.Item) bool {
		return !snapshot.Meta.Busy && snapshot.Meta.Status == proto.StatusIdle &&
			slices.ContainsFunc(rows, func(i view.Item) bool { return i.Text == "Fixture prompt completed" })
	})
	fresh := e.w.snapshot(h).Meta
	require.That(t, !fresh.Busy && fresh.Status == proto.StatusIdle, fresh)
	_, calls := e.piCalls(t)
	require.That(t, slices.Equal(calls, []string{"/controller-hold", "queued input"}) && commands(t, e.root, "get_commands") == 0, calls)
}

// A new writer can acknowledge the prompt before the binding's asynchronous
// directory and delivery checks have published its available intents.
func (e edgeFixture) activePiMeta(h string) proto.SessionMeta {
	e.w.t.Helper()
	m := e.w.until(h, 2*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Intents) > 0 }).Meta
	require.That(e.w.t, slices.Equal(m.Intents, []string{"next", "steer", "followUp"}), m.Intents)
	return m
}

func TestControllerPiSteerPendingIdle(t *testing.T) {
	e, m := controllerPi(t)
	h, v := m.Session, m.SelectionVersion
	e.submit(h, e.pi, "run", "/controller-hold", v, "accepted")
	e.activePiMeta(h)
	pid, _ := e.piCalls(t)
	gate := filepath.Join(e.root, "hold-controller-idle")
	require.NoError(t, os.WriteFile(gate, nil, 0600))
	e.control(t, proto.SessionInfo{NativeID: strconv.Itoa(pid)}, `{"type":"agent_settled"}`)
	waitControllerIdleRefusal(t, e, m.LogicalID)
	e.w.until(h, 2*time.Second, func(s proto.Snapshot) bool {
		return s.Meta.Busy && slices.Equal(s.Meta.Intents, []string{"next"})
	})
	in := proto.SubmitParams{Session: h, RouteID: e.pi, ExpectedSelectionVersion: &v, OperationID: "late", Intent: "steer", Text: "too late"}
	er := e.w.wait(e.w.send(proto.MethodSessionSubmit, in), nil)
	require.That(t, er != nil && er.Code == proto.CodeUnavailable && er.Reason == "active_route_mismatch", er)
	in.OperationID, in.Intent = "next", "followUp"
	er = e.w.wait(e.w.send(proto.MethodSessionSubmit, in), nil)
	require.That(t, er != nil && er.Code == proto.CodeUnavailable && er.Reason == "active_route_mismatch", er)
	// The rejected followUp must not reserve the next operation ID.
	_, inputs := e.piCalls(t)
	require.That(t, slices.Equal(inputs, []string{"/controller-hold"}) && e.op("run").State == "accepted", inputs)
	e.submit(h, e.pi, "next", "queued", v, "queued")
	require.NoError(t, os.Remove(gate))
	e.await(t, "run", "completed")
	e.await(t, "next", "completed")
}

func TestControllerPiAbortQueue(t *testing.T) {
	e, m := controllerPi(t)
	h, v := m.Session, m.SelectionVersion
	e.submit(h, e.pi, "run", "/controller-hold", v, "accepted")
	meta := e.activePiMeta(h)
	in := proto.SubmitParams{Session: h, RouteID: e.pi, ExpectedSelectionVersion: &v, OperationID: "steer", Intent: "steer", Text: "steer once"}
	op := callResult[proto.OperationStatus](e.w, proto.MethodSessionSubmit, in)
	require.That(t, op.State == "accepted", op)
	// This steer has already joined the turn when it is aborted.
	// TestAbortQueueStatus covers unconsumed inputs left in the native queue.
	e.w.until(h, 2*time.Second, func(s proto.Snapshot) bool {
		return s.Meta.Busy && slices.Equal(s.Meta.Steering, []string{in.Text})
	})
	e.control(t, e.piControlRef(t), `{"type":"fixture_consume_steer"}`)
	e.w.until(h, 2*time.Second, func(s proto.Snapshot) bool {
		return s.Meta.Busy && len(s.Meta.Steering) == 0
	})
	e.submit(h, e.pi, "later", "after", v, "queued")
	e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: h, BindingEpoch: &meta.BindingEpoch, Operation: "run"}, nil)
	e.await(t, "run", "failed")
	e.await(t, "steer", "failed")
	require.That(t, e.w.snapshot(h).Meta.QueuePaused && e.op("later").State == "queued", "abort did not pause next")
	e.w.call(proto.MethodSessionResumePending, proto.SessionRef{Session: h}, nil)
	e.await(t, "later", "completed")
	_, calls := e.piCalls(t)
	require.That(t, slices.Equal(calls, []string{"/controller-hold", "steer once", "after"}), calls)
}

func TestControllerPiStaleAbort(t *testing.T) {
	for _, paused := range []bool{false, true} {
		t.Run("paused="+strconv.FormatBool(paused), func(t *testing.T) {
			e, m := controllerPi(t)
			h, v := m.Session, m.SelectionVersion
			e.submit(h, e.pi, "run", "/controller-hold", v, "accepted")
			pid, _ := e.piCalls(t)
			if paused {
				op := callResult[proto.OperationStatus](e.w, proto.MethodSessionSubmit, proto.SubmitParams{Session: h, RouteID: e.pi, ExpectedSelectionVersion: &v, OperationID: "reject", Intent: "steer", Text: "/reject-steer"})
				require.That(t, op.State == "failed" && e.w.snapshot(h).Meta.QueuePaused, op)
			}
			e.submit(h, e.pi, "later", "after", v, "queued")
			gate := filepath.Join(e.root, "hold-controller-idle")
			require.NoError(t, os.WriteFile(gate, nil, 0600))
			epoch := e.w.snapshot(h).Meta.BindingEpoch
			e.control(t, proto.SessionInfo{NativeID: strconv.Itoa(pid)}, `{"type":"agent_settled"}`)
			waitControllerIdleRefusal(t, e, m.LogicalID)
			er := e.w.wait(e.w.send(proto.MethodSessionAbort, proto.SessionRef{Session: h, Operation: "run", BindingEpoch: &epoch}), nil)
			require.That(t, er != nil && er.Reason == "stale_operation", er)
			require.That(t, e.op("run").State == "accepted" && e.op("later").State == "queued", "advanced without idle")
			require.NoError(t, os.Remove(gate))
			e.await(t, "run", "completed")
			meta := e.w.snapshot(h).Meta
			require.That(t, meta.QueuePaused == paused, meta)
			if paused {
				require.That(t, e.op("later").State == "queued", "lost independent pause")
				e.w.call(proto.MethodSessionResumePending, proto.SessionRef{Session: h}, nil)
			}
			e.await(t, "later", "completed")
		})
	}
}

func TestControllerPiHandled(t *testing.T) {
	e, m := controllerPi(t)
	before := e.w.snapshot(m.Session)
	e.submit(m.Session, e.pi, "extension", "/fixture-handled", m.SelectionVersion, "completed")
	after := e.w.snapshot(m.Session)
	require.That(t, len(before.Items) == len(after.Items) && !after.Meta.Busy && len(after.Meta.PendingOperations) <= 0, after.Meta)
}
func TestRejectedControlDoesNotFailTurn(t *testing.T) {
	for _, mode := range []string{"abort", "steer"} {
		t.Run(mode, func(t *testing.T) {
			e, m := controllerPi(t)
			e.submit(m.Session, e.pi, "original", "/controller-hold", m.SelectionVersion, "accepted")
			pid, _ := e.piCalls(t)
			if mode == "abort" {
				require.NoError(t, os.WriteFile(filepath.Join(e.root, "reject-abort"), nil, 0600))
				er := e.w.wait(e.w.send(proto.MethodSessionAbort, proto.SessionRef{Session: m.Session}), nil)
				require.That(t, er != nil, "abort not rejected")
			} else {
				op := callResult[proto.OperationStatus](e.w, proto.MethodSessionSubmit, proto.SubmitParams{Session: m.Session, OperationID: "steer", RouteID: e.pi, Intent: "steer", Text: "/reject-steer", ExpectedSelectionVersion: &m.SelectionVersion})
				require.That(t, op.State == "failed", op)
			}
			e.control(t, proto.SessionInfo{NativeID: strconv.Itoa(pid)}, `{"type":"agent_settled"}`)
			e.await(t, "original", "completed")
		})
	}
}

func TestControllerPiPublicErrorsAreBodyFree(t *testing.T) {
	e, m := controllerPi(t)
	observer := recoveryPeer(t, e.fixture)
	_ = observer.snapshot(m.Session)
	observer.events = nil
	e.submit(m.Session, e.pi, "original", "/controller-hold", m.SelectionVersion, "accepted")
	require.NoError(t, os.WriteFile(filepath.Join(e.root, "reject-abort"), nil, 0600))
	er := e.w.wait(e.w.send(proto.MethodSessionAbort, proto.SessionRef{Session: m.Session}), nil)
	require.That(t, er != nil && !strings.Contains(stringify(er), "fixture rejected"), "raw abort rejection escaped")
	pid, _ := e.piCalls(t)
	e.control(t, proto.SessionInfo{NativeID: strconv.Itoa(pid)},
		`{"type":"extension_ui_request","method":"notify","notifyType":"error","message":"auth: demo-credential"}`,
		`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"ordinary reply"}],"stopReason":"error","errorMessage":"auth: demo-credential"}}`,
		`{"type":"agent_settled"}`)
	e.await(t, "original", "failed")
	observer.call(proto.MethodOperationsGet, proto.OperationRef{OperationID: "original"}, nil)
	for _, w := range []*wire{e.w, observer} {
		for _, f := range w.events {
			require.That(t, f.Event != proto.EventSessionNotify || !strings.Contains(string(f.Data), "demo-credential"), "native error escaped in session.notify")
		}
	}
}
