//go:build linux

package daemon_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

func controllerPi(t *testing.T) (edgeFixture, proto.SessionMeta) {
	t.Helper()
	t.Setenv("MOGU_TEST_BRIDGE", "worker")
	e := queueEdgeFixture(t)
	e.stop()
	root := filepath.Join(e.root, "secondary")
	dir := filepath.Join(root, "sessions", "proj")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "existing.jsonl")
	if err := os.WriteFile(file, []byte(fmt.Sprintf(`{"type":"session","id":"seed","version":3,"cwd":%q}
{"type":"message","id":"seed-u","parentId":null,"message":{"role":"user","content":[{"type":"text","text":"seed"}]}}
`, e.root)), 0600); err != nil {
		t.Fatal(err)
	}
	models, err := os.ReadFile(filepath.Join(e.agent, "models.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "models.json"), models, 0600); err != nil {
		t.Fatal(err)
	}
	e.cfg.BackendConfigs = append(e.cfg.BackendConfigs, daemon.BackendConfig{ID: "secondary", Driver: "pi", Root: root, Bin: e.cfg.BackendConfigs[0].Bin, Enabled: true})
	e.fixture, e.stop = recoveryDaemon(t, e.cfg)
	e.w = recoveryPeer(t, e.fixture)
	var pv proto.ModelsPreviewResult
	e.w.call(proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: e.root}, &pv)
	e.pi = ""
	for _, r := range pv.Routes {
		if r.BackendID == "secondary" && r.Model == "fixture-model" {
			e.pi = r.RouteID
		}
	}
	if e.pi == "" {
		t.Fatal(pv)
	}
	e.w.call(proto.MethodSessionsList, proto.SessionsListParams{Refresh: true}, nil)
	var logical string
	waitFor(t, 5*time.Second, "discover secondary pi", func() bool {
		var ls proto.SessionsListResult
		e.w.call(proto.MethodSessionsList, proto.SessionsListParams{}, &ls)
		for _, s := range ls.Sessions {
			if s.Source == "secondary" {
				logical = s.LogicalID
			}
		}
		return logical != ""
	})
	var o proto.SessionOpened
	e.w.call(proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: logical}, &o)
	m := e.w.snapshot(o.Session.Session).Meta
	m.SelectionVersion = e.pick(m.Session, e.pi, m.SelectionVersion)
	return e, m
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
			for _, ev := range observer.events {
				if ev.Event != proto.EventSessionPatch {
					continue
				}
				var patch proto.Patch
				if err := json.Unmarshal(ev.Data, &patch); err != nil {
					t.Fatal(err)
				}
				if patch.Session == h {
					if err := snapshot.Apply(patch); err != nil {
						t.Fatal(err)
					}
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
	if err := os.WriteFile(gate, nil, 0600); err != nil {
		t.Fatal(err)
	}
	ref := proto.SessionInfo{NativeID: strconv.Itoa(pid)}
	e.control(t, ref, `{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"visible before settlement"}}`)
	untilPatch(func(rows []view.Item) bool {
		return slices.ContainsFunc(rows, func(i view.Item) bool { return i.Text == "visible before settlement" })
	})
	e.control(t, ref, `{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"final reply"}]}}`, `{"type":"agent_settled"}`)
	waitFor(t, 2*time.Second, "idle probe while busy", func() bool { _, err := os.Stat(filepath.Join(e.root, "controller-idle-probed")); return err == nil })
	if e.op("run").State != "accepted" || e.op("dependent").State != "queued" {
		t.Fatal("advanced without idle")
	}
	untilPatch(func(rows []view.Item) bool {
		return slices.ContainsFunc(rows, func(i view.Item) bool { return i.Text == "/controller-hold" }) && slices.ContainsFunc(rows, func(i view.Item) bool { return i.Text == "final reply" }) && !slices.ContainsFunc(rows, func(i view.Item) bool { return i.Text == "visible before settlement" })
	})
	if err := os.Remove(gate); err != nil {
		t.Fatal(err)
	}
	e.await(t, "run", "completed")
	e.await(t, "dependent", "completed")
}
func TestControllerPiHandled(t *testing.T) {
	e, m := controllerPi(t)
	before := e.w.snapshot(m.Session)
	e.submit(m.Session, e.pi, "extension", "/fixture-handled", m.SelectionVersion, "completed")
	after := e.w.snapshot(m.Session)
	if len(before.Items) != len(after.Items) || after.Meta.Busy || len(after.Meta.PendingOperations) > 0 {
		t.Fatal(after.Meta)
	}
}
func TestRejectedControlDoesNotFailTurn(t *testing.T) {
	for _, mode := range []string{"abort", "steer"} {
		t.Run(mode, func(t *testing.T) {
			e, m := controllerPi(t)
			e.submit(m.Session, e.pi, "original", "/controller-hold", m.SelectionVersion, "accepted")
			pid, _ := e.piCalls(t)
			if mode == "abort" {
				if err := os.WriteFile(filepath.Join(e.root, "reject-abort"), nil, 0600); err != nil {
					t.Fatal(err)
				}
				if er := e.w.wait(e.w.send(proto.MethodSessionAbort, proto.SessionRef{Session: m.Session}), nil); er == nil {
					t.Fatal("abort not rejected")
				}
			} else {
				var op proto.OperationStatus
				e.w.call(proto.MethodSessionSubmit, proto.SubmitParams{Session: m.Session, OperationID: "steer", RouteID: e.pi, Intent: "steer", Text: "/reject-steer", ExpectedSelectionVersion: &m.SelectionVersion}, &op)
				if op.State != "failed" {
					t.Fatal(op)
				}
			}
			e.control(t, proto.SessionInfo{NativeID: strconv.Itoa(pid)}, `{"type":"agent_settled"}`)
			e.await(t, "original", "completed")
		})
	}
}
