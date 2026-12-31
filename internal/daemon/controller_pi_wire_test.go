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
	return controllerPiWithIdle(t, 0)
}

func controllerPiWithIdle(t *testing.T, idle time.Duration) (edgeFixture, proto.SessionMeta) {
	t.Helper()
	// Seed the secondary native history before the first start. A
	// throwaway boot and model discovery are not part of these scenarios.
	cfg := edgeBackendConfig(t)
	cfg.IdleTimeout = idle
	root := filepath.Join(cfg.Cwd, "secondary")
	dir := filepath.Join(root, "sessions", "proj")
	require.NoError(t, os.MkdirAll(dir, 0700))
	file := filepath.Join(dir, "existing.jsonl")
	require.NoError(t, os.WriteFile(file, []byte(fmt.Sprintf(`{"type":"session","id":"seed","version":3,"cwd":%q}
{"type":"message","id":"seed-u","parentId":null,"message":{"role":"user","content":[{"type":"text","text":"seed"}]}}
`, cfg.Cwd)), 0600))
	writeTransferModels(t, root, 200000)
	cfg.BackendConfigs = append(cfg.BackendConfigs, daemon.BackendConfig{ID: "secondary", Driver: "pi", Root: root, Bin: cfg.BackendConfigs[0].Bin, Enabled: true})
	e := edgeFixture{cfg: cfg, cxHome: cfg.BackendConfigs[1].Root}
	routes := e.startWithRoutes(t)
	e.pi = ""
	var primary string
	for _, r := range routes {
		if r.Model != "fixture-model" {
			continue
		}
		switch r.BackendID {
		case "pi":
			primary = r.RouteID
		case "secondary":
			e.pi = r.RouteID
		}
	}
	require.That(t, e.pi != "" && e.cx != "" && primary != "" && primary != e.pi, routes)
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

func TestPiLiveHistoryAcrossWindow(t *testing.T) {
	p := piScenarioFixture(t, "long history", 0)
	p.hold()
	// A single active run, with enough tool blocks to roll the live projection.
	// The first item after rollover is a tool, not the beginning of the chat.
	var lines []string
	for batch := range 7 {
		calls := make([]string, 73)
		for i := range calls {
			calls[i] = fmt.Sprintf(`{"type":"toolCall","name":"read","id":"call-%d","arguments":{}}`, batch*len(calls)+i)
		}
		lines = append(lines, `{"type":"message_end","message":{"role":"assistant","stopReason":"toolUse","content":[`+strings.Join(calls, ",")+`]}}`)
	}
	p.emit(append(lines,
		`{"type":"message_end","message":{"role":"assistant","stopReason":"toolUse","content":[{"type":"toolCall","name":"read","id":"call-511","arguments":{}}]}}`,
		`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"still working"}]}}`)...)
	p.w.until(p.h, 5*time.Second, piScenarioText("still working"))

	// A fresh paginated subscriber must be able to reach the start before idle.
	s := callResult[proto.Snapshot](p.w, proto.MethodSessionSubscribe, proto.SessionRef{Session: p.h, LazyToolDetails: true})
	require.That(t, s.Meta.Busy && s.Meta.MessageCount == 10, s.Meta.Busy, s.Meta.MessageCount)
	items := s.Items
	for before := s.ItemBase; before > 0; {
		page := callResult[proto.SessionHistoryPage](p.w, proto.MethodSessionHistory, proto.SessionHistoryParams{
			Session: p.h, Revision: s.Revision, Before: before, MaxBytes: 65536,
		})
		require.That(t, page.Revision == s.Revision && len(page.Items) > 0 && page.ItemBase+len(page.Items) == before)
		items, before = append(page.Items, items...), page.ItemBase
	}
	require.That(t, len(items) > 0, "empty active transcript")
	require.Thatf(t, len(items) == 514 && items[0].Role == "user" && items[0].Text == "/controller-hold",
		"missing live prefix: %d rows, first %s at message %d", len(items), items[0].Role, items[0].MessageIndex)
	for i := range 512 {
		require.That(t, items[i+1].ToolID == fmt.Sprintf("call-%d", i), i, items[i+1].ToolID)
	}
	require.That(t, items[513].Text == "still working")
	p.emit(`{"type":"agent_settled"}`)
	p.awaitOp("run", "completed")
	p.requirePiDelivery(t, []string{"/controller-hold"})
}

func TestPiDisplayTurnSettlement(t *testing.T) {
	for _, tc := range []struct{ start, end string }{{"display", "display"}, {"display", ""}, {"", "display"}} {
		t.Run(tc.start+"-"+tc.end, func(t *testing.T) {
			e, m := controllerPi(t)
			e.submit(m.Session, e.pi, "run", "/controller-late-start", "accepted")
			e.control(t, e.piControlRef(t),
				fmt.Sprintf(`{"type":"agent_start","turnId":%q}`, tc.start),
				`{"type":"message_end","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"display reply"}]}}`,
				fmt.Sprintf(`{"type":"agent_settled","turnId":%q}`, tc.end))
			op := e.await(t, "run", "completed")
			require.That(t, op.NativeReceipt == "" && op.Reason == "", op)
			e.w.until(m.Session, 3*time.Second, func(s proto.Snapshot) bool {
				return !s.Meta.Busy && slices.ContainsFunc(s.Items, func(i view.Item) bool { return i.Text == "display reply" })
			})
			e.requirePiInputs(t, "/controller-late-start")
		})
	}
}

func TestPiCompetingRunBeforeIdle(t *testing.T) {
	for _, tc := range []struct {
		name                string
		duringIdle, display bool
	}{
		{"before-ack", false, false},
		{"during-idle-proof", true, false},
		{"display-before-ack", false, true},
		{"display-during-idle-proof", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, m := controllerPi(t)
			peer := recoveryPeer(t, e.fixture)
			in := localInput(m, e.pi, "prompt", "/controller-before-ack")
			id := peer.send(proto.MethodSessionSubmit, in)
			marker := func(name string) {
				t.Helper()
				e.w.until(m.Session, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.NativeName == name })
			}
			marker("draft sent")
			ref := e.piControlRef(t)
			gate := filepath.Join(e.root, "hold-controller-idle")
			require.NoError(t, os.WriteFile(gate, nil, 0600))
			ack := func() {
				t.Helper()
				e.control(t, ref, `{"type":"fixture_prompt_response","success":true,"data":{"disposition":"started"}}`)
				var op proto.OperationStatus
				peer.mustWait(id, &op)
				require.That(t, op.State == "accepted" && op.Reason == "", op)
			}
			// Neither native run has the prompt's request ID. One settles before
			// the ACK; the second starts before a stable idle sample is possible.
			e.control(t, ref, `{"type":"message_end","message":{"role":"assistant","stopReason":"error","content":[]}}`,
				`{"type":"agent_settled"}`, `{"type":"fixture_marker","name":"first ended"}`)
			marker("first ended")
			if tc.duringIdle {
				ack()
				waitControllerIdleRefusal(t, e, m.LogicalID)
			}
			start, end := `{"type":"agent_start"}`, `{"type":"agent_settled"}`
			if tc.display {
				start, end = `{"type":"agent_start","turnId":"other"}`, `{"type":"agent_settled","turnId":"other"}`
			}
			e.control(t, ref, start, `{"type":"message_end","message":{"role":"assistant","stopReason":"stop","content":[]}}`,
				end, `{"type":"fixture_marker","name":"second ended"}`)
			marker("second ended")
			if !tc.duringIdle {
				ack()
			}
			require.NoError(t, os.Remove(gate))
			waitFor(t, 3*time.Second, "unkeyed settlement", func() bool { return e.op(in.OperationID).Seq >= 6 })
			op := e.op(in.OperationID)
			require.That(t, op.State == "accepted" && op.Reason == "terminal_unknown" && !op.NotDelivered && e.local(in) == op, op)
			e.requirePiInputs(t, in.Text)
		})
	}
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
	e.submit(h, e.pi, "run", "/controller-hold", "accepted")
	pid, _ := e.piCalls(t)
	gate := filepath.Join(e.root, "hold-controller-idle")
	require.NoError(t, os.WriteFile(gate, nil, 0600))
	ref := proto.SessionInfo{NativeID: strconv.Itoa(pid)}
	e.control(t, ref, `{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"visible before settlement"}}`)
	untilPatch(func(rows []view.Item) bool {
		return slices.ContainsFunc(rows, func(i view.Item) bool { return i.Text == "visible before settlement" })
	})
	e.control(t, ref, `{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"final reply"}]}}`, `{"type":"agent_settled"}`)
	waitControllerIdleRefusal(t, e, m.LogicalID)
	requireSubmitBusy(e.w, localInput(m, e.pi, "dependent", "after settlement"))
	require.That(t, e.op("run").State == "accepted", "advanced without idle")
	e.requirePiInputs(t, "/controller-hold")
	untilPatch(func(rows []view.Item) bool {
		return slices.ContainsFunc(rows, func(i view.Item) bool { return i.Text == "/controller-hold" }) && slices.ContainsFunc(rows, func(i view.Item) bool { return i.Text == "final reply" }) && !slices.ContainsFunc(rows, func(i view.Item) bool { return i.Text == "visible before settlement" })
	})
	require.NoError(t, os.Remove(gate))
	e.await(t, "run", "completed")
	e.submitCompleted(t, h, e.pi, "dependent", "after settlement")
	untilPatch(func(rows []view.Item) bool {
		return !snapshot.Meta.Busy && snapshot.Meta.Status == proto.StatusIdle &&
			slices.ContainsFunc(rows, func(i view.Item) bool { return i.Text == "Fixture prompt completed" })
	})
	fresh := e.w.snapshot(h).Meta
	require.That(t, !fresh.Busy && fresh.Status == proto.StatusIdle, fresh)
	_, calls := e.piCalls(t)
	require.That(t, slices.Equal(calls, []string{"/controller-hold", "after settlement"}) && commands(t, e.root, "get_commands") == 0, calls)
}

func (e edgeFixture) activePiMeta(h string) proto.SessionMeta {
	e.w.t.Helper()
	return e.w.until(h, 2*time.Second, func(s proto.Snapshot) bool {
		m := s.Meta
		return m.Busy && m.Working.Active && m.BindingEpoch != 0 && m.Availability == "available" &&
			len(m.PendingOperations) == 1 && m.PendingOperations[0].State == "accepted"
	}).Meta
}

func TestControllerPiDirectDelivery(t *testing.T) {
	e, m := controllerPi(t)
	h := m.Session
	e.submit(h, e.pi, "run", "/controller-hold", "accepted")
	meta := e.activePiMeta(h)
	in := localInput(meta, e.pi, "later", "same text")
	mismatch := in
	mismatch.Thinking = "high"
	err := e.w.wait(e.w.send(proto.MethodSessionSubmit, mismatch), nil)
	require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == "active_route_mismatch", err)
	e.w.fails(proto.CodeNotFound, proto.MethodOperationsGet, proto.OperationRef{OperationID: in.OperationID})
	e.w.fails(proto.CodeUnknownMethod, "session.dequeue", proto.SessionRef{Session: h})
	e.requirePiInputs(t, "/controller-hold")
	op := e.local(in)
	require.That(t, op.State == "completed" && op.OperationID == in.OperationID && e.local(in) == op, op)
	e.w.fails(proto.CodeConflict, proto.MethodSessionSubmit, mismatch)
	active := e.w.snapshot(h).Meta
	require.That(t, active.Busy && active.BindingEpoch == meta.BindingEpoch && active.Working.Active &&
		slices.Equal(active.PendingOperations, meta.PendingOperations) && e.op("run").State == "accepted", active)
	e.requirePiDelivery(t, []string{"/controller-hold", in.Text}, 1)
	e.settle(t)
	e.await(t, "run", "completed")
	require.That(t, e.local(in) == op && !e.w.snapshot(h).Meta.Busy, "idle replay started a turn")
	e.requirePiDelivery(t, []string{"/controller-hold", in.Text}, 1)
}

func TestControllerPiAbortAfterDelivery(t *testing.T) {
	e, m := controllerPi(t)
	h := m.Session
	e.submit(h, e.pi, "run", "/controller-hold", "accepted")
	meta := e.activePiMeta(h)
	delivered := e.submitNext(h, "adjust", "adjust")
	require.That(t, delivered.State == "completed", delivered)
	stop := proto.SessionRef{Session: h, BindingEpoch: &meta.BindingEpoch, Operation: "adjust"}
	err := e.w.wait(e.w.send(proto.MethodSessionAbort, stop), nil)
	require.That(t, err != nil && err.Reason == "stale_operation" && commands(t, e.root, "abort") == 0, err)
	stop.Operation = "run"
	e.w.call(proto.MethodSessionAbort, stop, nil)
	run := e.await(t, "run", "failed")
	require.That(t, run.Reason == "interrupted" && commands(t, e.root, "abort") == 1 && e.op("adjust") == delivered, run)
	e.submitCompleted(t, h, e.pi, "later", "after")
	e.requirePiDelivery(t, []string{"/controller-hold", "adjust", "after"}, 1)
}

func TestControllerPiStaleAbort(t *testing.T) {
	for _, rejected := range []bool{false, true} {
		t.Run("prior-rejection="+strconv.FormatBool(rejected), func(t *testing.T) {
			e, m := controllerPi(t)
			h := m.Session
			e.submit(h, e.pi, "run", "/controller-hold", "accepted")
			pid, _ := e.piCalls(t)
			if rejected {
				// The prompt ACK can reach us before the actor processes agent_start.
				e.activePiMeta(h)
				require.NoError(t, os.WriteFile(filepath.Join(e.root, "reject-abort"), nil, 0600))
				er := e.w.wait(e.w.send(proto.MethodSessionAbort, proto.SessionRef{Session: h}), nil)
				active := e.w.snapshot(h).Meta
				require.That(t, er != nil && er.Code == proto.CodeBackend && active.Busy && active.Status == proto.StatusWorking, er, active)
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
			requireSubmitBusy(e.w, localInput(m, e.pi, "later", "after"))
			er := e.w.wait(e.w.send(proto.MethodSessionAbort, proto.SessionRef{Session: h, Operation: "run", BindingEpoch: &epoch}), nil)
			require.That(t, er != nil && er.Reason == "stale_operation", er)
			require.That(t, commands(t, e.root, "abort") == aborts, "stale abort reached Pi")
			require.That(t, e.op("run").State == "accepted", "advanced without idle")
			e.requirePiInputs(t, "/controller-hold")
			require.NoError(t, os.Remove(gate))
			e.await(t, "run", "completed")
			meta := e.w.snapshot(h).Meta
			require.That(t, !meta.Busy && len(meta.PendingOperations) == 0, meta)
			e.submitCompleted(t, h, e.pi, "later", "after")
			e.requirePiDelivery(t, []string{"/controller-hold", "after"})
		})
	}
}

func TestControllerPiHandled(t *testing.T) {
	e, m := controllerPi(t)
	before := e.w.snapshot(m.Session)
	e.submit(m.Session, e.pi, "extension", "/fixture-handled", "completed")
	after := e.w.snapshot(m.Session)
	require.That(t, len(before.Items) == len(after.Items) && !after.Meta.Busy && len(after.Meta.PendingOperations) <= 0, after.Meta)
}

func TestControllerPiPublicErrorsAreBodyFree(t *testing.T) {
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
