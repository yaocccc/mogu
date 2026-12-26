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
	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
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
	t.Parallel()
	cfg := edgeBackendConfig(t)
	other := cfg.BackendConfigs[0]
	other.ID, other.Root = "secondary", filepath.Join(cfg.Cwd, "secondary")
	writeTransferModels(t, other.Root, 200000)
	cfg.BackendConfigs = append(cfg.BackendConfigs, other)

	// Exit on the primary writer's first request, before reporting any identity.
	bin := filepath.Join(cfg.Cwd, "fail-start")
	failedLog := filepath.Join(cfg.Cwd, "failed-starts.jsonl")
	require.NoError(t, os.WriteFile(bin, []byte(fmt.Sprintf(`#!/bin/sh
IFS= read -r request
printf '%%s\n' "$request" >> %s
exit 7
`, shellQuote(failedLog))), 0700))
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
	create := func(route string) (proto.SessionInfo, *proto.Error) {
		var opened proto.SessionOpened
		err := e.w.wait(e.w.send(proto.MethodSessionNew, proto.SessionNewParams{Cwd: e.root, RouteID: route}), &opened)
		return opened.Session, err
	}
	_, err := create(routes["pi"])
	require.That(t, err != nil && err.Reason == "creation_unconfirmed", err)
	_, err = create(routes["pi"])
	require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == "cleanup_pending", err)

	pi, piErr := create(routes["secondary"])
	cx, cxErr := create(routes["cx"])
	require.That(t, piErr == nil && cxErr == nil, "secondary Pi:", piErr, "Codex:", cxErr)
	e.submitCompleted(t, pi.Session, routes["secondary"], "pi-turn", "pi once")
	e.submitCompleted(t, cx.Session, routes["cx"], "cx-turn", "cx once")

	failed := edgeRows(t, filepath.Join(e.root, "failed-starts.jsonl"))
	require.That(t, len(failed) == 1 && failed[0]["type"] == "get_state", failed)
	idx, idxErr := catalog.Open(cfg.StateDir, backend.IndexFormat())
	require.NoError(t, idxErr)
	defer idx.Close()
	pending, idxErr := idx.PendingCreates(t.Context())
	require.That(t, idxErr == nil && len(pending) == 1 && creationReceipt(t, idx, pending[0].OperationID).State == "create_unknown", pending, idxErr)
	_, inputs := e.piCalls(t)
	require.That(t, starts(t, e.root) == 1 && slices.Equal(inputs, []string{"pi once"}), inputs)
	require.That(t, e.cxCount(t, "create") == 1 && e.cxCount(t, "turn/start") == 1)
}

func controllerPi(t *testing.T) (edgeFixture, proto.SessionMeta) {
	t.Helper()
	return controllerPiWithConfig(t)
}

func controllerPiWithIdle(t *testing.T, idle time.Duration) (edgeFixture, proto.SessionMeta) {
	t.Helper()
	return controllerPiWithConfig(t, func(c *daemon.Config) { c.IdleTimeout = idle })
}

func controllerPiWithCodex(t *testing.T, configure ...func(*daemon.Config)) (edgeFixture, proto.SessionMeta) {
	t.Helper()
	return controllerPiFixture(t, true, configure...)
}

func controllerPiWithConfig(t *testing.T, configure ...func(*daemon.Config)) (edgeFixture, proto.SessionMeta) {
	t.Helper()
	return controllerPiFixture(t, false, configure...)
}

func controllerPiFixture(t *testing.T, includeCodex bool, configure ...func(*daemon.Config)) (edgeFixture, proto.SessionMeta) {
	t.Helper()
	cfg := edgeBackendConfig(t)
	root, agent, cx := cfg.Cwd, cfg.BackendConfigs[0].Root, cfg.BackendConfigs[1].Root
	secondaryRoot := filepath.Join(root, "secondary")
	dir := filepath.Join(secondaryRoot, "sessions", "proj")
	require.NoError(t, os.MkdirAll(dir, 0700))
	file := filepath.Join(dir, "existing.jsonl")
	require.NoError(t, os.WriteFile(file, []byte(fmt.Sprintf(`{"type":"session","id":"seed","version":3,"cwd":%q}
{"type":"message","id":"seed-u","parentId":null,"message":{"role":"user","content":[{"type":"text","text":"seed"}]}}
`, root)), 0600))
	models, err := os.ReadFile(filepath.Join(agent, "models.json"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(secondaryRoot, "models.json"), models, 0600))
	secondary := daemon.BackendConfig{ID: "secondary", Driver: "pi", Root: secondaryRoot, Bin: cfg.BackendConfigs[0].Bin, Enabled: true}
	if includeCodex {
		cfg.BackendConfigs = append(cfg.BackendConfigs, secondary)
	} else {
		cfg.BackendConfigs = []daemon.BackendConfig{cfg.BackendConfigs[0], secondary}
	}
	for _, fn := range configure {
		fn(&cfg)
	}
	f, stop := recoveryDaemon(t, cfg)
	w := recoveryPeer(t, f)
	e := edgeFixture{fixture: f, cxHome: cx, w: w, cfg: cfg, stop: stop}
	pv := callResult[proto.ModelsPreviewResult](e.w, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: e.root})
	e.bindEdgeRoutes(pv.Routes)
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
	t.Parallel()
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
	e.submit(h, e.pi, "run", "/controller-hold", "accepted")
	pid, _ := e.piCalls(t)
	e.submit(h, e.pi, "dependent", "queued input", "queued")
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
	require.That(e.w.t, slices.Equal(m.Intents, []string{"next"}), m.Intents)
	return m
}

// This writer has no way to pin a prompt to the running turn. A rejected
// intent must neither write nor reserve the operation ID for a later next.
func TestControllerPiNextOnly(t *testing.T) {
	t.Parallel()
	e, m := controllerPi(t)
	h := m.Session
	e.submit(h, e.pi, "run", "/controller-hold", "accepted")
	meta := e.w.until(h, 2*time.Second, func(s proto.Snapshot) bool {
		return s.Meta.Busy && len(s.Meta.Intents) > 0
	}).Meta
	require.That(t, slices.Equal(meta.Intents, []string{"next"}), meta.Intents)
	in := proto.SubmitParams{Session: h, RouteID: e.pi, OperationID: "later", Text: "same text", Intent: "followUp"}
	e.w.fails(proto.CodeBadRequest, proto.MethodSessionSubmit, in)
	e.w.fails(proto.CodeUnknownMethod, "session.dequeue", proto.SessionRef{Session: h})
	in.Intent = "steer"
	e.w.fails(proto.CodeUnavailable, proto.MethodSessionSubmit, in)
	in.Intent = "next"
	op := callResult[proto.OperationStatus](e.w, proto.MethodSessionSubmit, in)
	require.That(t, op.State == "queued", op)
	e.requirePiInputs(t, "/controller-hold")
	e.settle(t)
	e.await(t, "run", "completed")
	e.await(t, "later", "completed")
	e.requirePiInputs(t, "/controller-hold", in.Text)
}

func TestControllerPiAbortQueue(t *testing.T) {
	t.Parallel()
	e, m := controllerPi(t)
	h := m.Session
	e.submit(h, e.pi, "run", "/controller-hold", "accepted")
	meta := e.activePiMeta(h)
	e.submit(h, e.pi, "later", "after", "queued")
	e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: h, BindingEpoch: &meta.BindingEpoch, Operation: "run"}, nil)
	e.await(t, "run", "failed")
	e.requirePiInputs(t, "/controller-hold")
	require.That(t, e.w.snapshot(h).Meta.QueuePaused && e.op("later").State == "queued", "abort did not pause next")
	e.w.call(proto.MethodSessionResumePending, proto.SessionRef{Session: h}, nil)
	e.await(t, "later", "completed")
	e.requirePiInputs(t, "/controller-hold", "after")
}

func TestControllerPiStaleAbort(t *testing.T) {
	t.Parallel()
	for _, paused := range []bool{false, true} {
		t.Run("paused="+strconv.FormatBool(paused), func(t *testing.T) {
			e, m := controllerPi(t)
			h := m.Session
			e.submit(h, e.pi, "run", "/controller-hold", "accepted")
			pid, _ := e.piCalls(t)
			if paused {
				// A rejected abort pauses delivery without ending the run.
				e.submit(h, e.pi, "later", "after", "queued")
				require.NoError(t, os.WriteFile(filepath.Join(e.root, "reject-abort"), nil, 0600))
				er := e.w.wait(e.w.send(proto.MethodSessionAbort, proto.SessionRef{Session: h}), nil)
				active := e.w.snapshot(h).Meta
				require.That(t, er != nil && active.QueuePaused && active.Busy && active.Status == proto.StatusWorking, er, active)
				require.That(t, commands(t, e.root, "abort") == 1, "abort never reached Pi")
			}
			gate := filepath.Join(e.root, "hold-controller-idle")
			require.NoError(t, os.WriteFile(gate, nil, 0600))
			aborts := commands(t, e.root, "abort")
			epoch := e.w.snapshot(h).Meta.BindingEpoch
			e.control(t, proto.SessionInfo{NativeID: strconv.Itoa(pid)},
				`{"type":"message_end","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"settled"}]}}`,
				`{"type":"agent_settled"}`)
			waitControllerIdleRefusal(t, e, m.LogicalID)
			if !paused {
				// A terminal event alone must not release a newly submitted next.
				e.submit(h, e.pi, "later", "after", "queued")
			}
			er := e.w.wait(e.w.send(proto.MethodSessionAbort, proto.SessionRef{Session: h, Operation: "run", BindingEpoch: &epoch}), nil)
			require.That(t, er != nil && er.Reason == "stale_operation", er)
			require.That(t, commands(t, e.root, "abort") == aborts, "stale abort reached Pi")
			require.That(t, e.op("run").State == "accepted" && e.op("later").State == "queued", "advanced without idle")
			e.requirePiInputs(t, "/controller-hold")
			require.NoError(t, os.Remove(gate))
			e.await(t, "run", "completed")
			meta := e.w.snapshot(h).Meta
			require.That(t, meta.QueuePaused == paused, meta)
			if paused {
				require.That(t, e.op("later").State == "queued", "lost independent pause")
				e.w.call(proto.MethodSessionResumePending, proto.SessionRef{Session: h}, nil)
			}
			e.await(t, "later", "completed")
			e.requirePiInputs(t, "/controller-hold", "after")
		})
	}
}

func TestControllerPiHandled(t *testing.T) {
	t.Parallel()
	e, m := controllerPi(t)
	before := e.w.snapshot(m.Session)
	e.submit(m.Session, e.pi, "extension", "/fixture-handled", "completed")
	after := e.w.snapshot(m.Session)
	require.That(t, len(before.Items) == len(after.Items) && !after.Meta.Busy && len(after.Meta.PendingOperations) <= 0, after.Meta)
}

func TestControllerPiPublicErrorsAreBodyFree(t *testing.T) {
	t.Parallel()
	e, m := controllerPi(t)
	observer := recoveryPeer(t, e.fixture)
	_ = observer.snapshot(m.Session)
	observer.events = nil
	e.submit(m.Session, e.pi, "original", "/controller-hold", "accepted")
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
