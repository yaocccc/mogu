//go:build linux

package daemon_test

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func routeWireConfig(t *testing.T, cwd string, instances ...driver.Instance) daemon.Config {
	t.Helper()
	reg, err := driver.NewRegistry(instances...)
	require.NoError(t, err)
	return daemon.Config{Token: "secret", Cwd: cwd, StateDir: filepath.Join(cwd, "state"), Backends: reg, NoPlanUsage: true}
}

// This checks the subprocess's audit, not a second assertion on the WS reply.
func TestMultiBackendRoutePiWire(t *testing.T) {
	f := setup(t, 0)
	writeJSON(t, filepath.Join(f.agent, "models.json"), map[string]any{"providers": map[string]any{"test": map[string]any{"models": []any{
		map[string]any{"id": "fixture-model", "reasoning": true, "thinkingLevelMap": map[string]any{"minimal": nil}},
		map[string]any{"id": "fixture-second", "reasoning": true, "thinkingLevelMap": map[string]any{"minimal": nil}},
	}}}})
	w := recoveryPeer(t, f)
	preview := callResult[proto.ModelsPreviewResult](w, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: f.root})
	require.That(t, len(preview.Routes) == 2, preview)
	a, b := preview.Routes[0], preview.Routes[1]
	opened := callResult[proto.SessionOpened](w, proto.MethodSessionNew, proto.SessionNewParams{RouteID: a.RouteID, CreationID: "pi-draft", Cwd: f.root})
	m := w.snapshot(opened.Session.Session).Meta
	selection := callResult[proto.SelectionResult](w, proto.MethodSessionSelectRoute, proto.SelectRouteParams{Session: m.Session, RouteID: b.RouteID, ExpectedSelectionVersion: &m.SelectionVersion})
	w.call(proto.MethodSessionSelectRoute, proto.SelectRouteParams{Session: m.Session, RouteID: b.RouteID, Thinking: "low", ExpectedSelectionVersion: &selection.SelectionVersion}, &selection)
	v := proto.SubmitParams{OperationID: "pi-once", RouteID: b.RouteID, Session: m.Session, ExpectedSelectionVersion: &selection.SelectionVersion, Intent: "next", Text: "fixture input"}
	op := callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, v)
	require.That(t, op.State == "accepted", op)
	w.call(proto.MethodSessionSubmit, v, &op)
	log, err := os.Open(filepath.Join(f.root, "wire.jsonl"))
	require.NoError(t, err)
	defer log.Close()
	sc := bufio.NewScanner(log)
	count := 0
	for sc.Scan() {
		var row struct{ Kind, Model, Thinking string }
		require.NoError(t, json.Unmarshal(sc.Bytes(), &row))
		if row.Kind == "settings_at_prompt" {
			count++
			require.That(t, row.Model == b.Model && row.Thinking == "low", row)
		}
	}
	require.That(t, sc.Err() == nil && count == 1, count, sc.Err())
}

// Pi re-derives the thinking level on set_model. A route asking for the
// level the old model already had must still set it after the switch.
func TestPiRouteSetsSameThinkingAfterModelSwitch(t *testing.T) {
	f := setup(t, 0)
	writeJSON(t, filepath.Join(f.agent, "models.json"), map[string]any{"providers": map[string]any{"test": map[string]any{"models": []any{
		map[string]any{"id": "fixture-model", "reasoning": true},
		map[string]any{"id": "fixture-second", "reasoning": true},
	}}}})
	w := recoveryPeer(t, f)
	preview := callResult[proto.ModelsPreviewResult](w, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: f.root})
	require.That(t, len(preview.Routes) == 2, preview)
	a, b := preview.Routes[0], preview.Routes[1]
	require.That(t, a.Model == "fixture-model" && b.Model == "fixture-second", a, b)
	opened := callResult[proto.SessionOpened](w, proto.MethodSessionNew, proto.SessionNewParams{RouteID: a.RouteID, CreationID: "pi-draft", Cwd: f.root})
	m := w.snapshot(opened.Session.Session).Meta
	// fixture_rpc starts at medium; switching to the second model resets it.
	require.NoError(t, os.WriteFile(filepath.Join(f.root, "model-thinking"), []byte(`{"fixture-second":"low"}`), 0600))
	selection := callResult[proto.SelectionResult](w, proto.MethodSessionSelectRoute, proto.SelectRouteParams{Session: m.Session, RouteID: b.RouteID, Thinking: "medium", ExpectedSelectionVersion: &m.SelectionVersion})
	op := callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, proto.SubmitParams{OperationID: "same-level", RouteID: b.RouteID, Session: m.Session, ExpectedSelectionVersion: &selection.SelectionVersion, Intent: "next", Text: "fixture input"})
	require.That(t, op.State == "accepted", op)
	var row promptSettingsRow
	waitFor(t, 5*time.Second, "prompt never reached Pi", func() bool {
		var ok bool
		row, ok = promptSettings(t, f.root)
		return ok
	})
	require.That(t, row.Model == b.Model && row.Thinking == "medium", row)
}

type promptSettingsRow struct{ Kind, Model, Thinking string }

func promptSettings(t *testing.T, root string) (promptSettingsRow, bool) {
	t.Helper()
	log, err := os.Open(filepath.Join(root, "wire.jsonl"))
	if os.IsNotExist(err) {
		return promptSettingsRow{}, false
	}
	require.NoError(t, err)
	defer log.Close()
	sc := bufio.NewScanner(log)
	for sc.Scan() {
		var row promptSettingsRow
		require.NoError(t, json.Unmarshal(sc.Bytes(), &row))
		if row.Kind == "settings_at_prompt" {
			return row, true
		}
	}
	require.NoError(t, sc.Err())
	return promptSettingsRow{}, false
}

func TestMultiBackendRoutedLegacyBinding(t *testing.T) {
	f := setup(t, 0)
	legacy, routed := f.connect(t), f.connect(t)
	old := legacy.create()
	routed.call(proto.MethodClientEnableFeatures, proto.ClientFeatures{Features: []string{proto.FeatureLogicalSessions, proto.FeatureModelRoutes}}, nil)
	opened := callResult[proto.SessionOpened](routed, proto.MethodSessionOpen, proto.SessionOpenParams{File: old.File})
	require.That(t, opened.Session.Session == old.Session && opened.Session.NativeID == old.NativeID, opened, old)
	models := callResult[proto.ModelsResult](routed, proto.MethodSessionModels, proto.SessionRef{Session: old.Session})
	require.That(t, len(models.Routes) == 2 && len(models.Models) == 2 && models.Current.ID != "", models)
	r := models.Routes[1]
	require.That(t, slices.Equal(r.Thinking, []string{"off", "low", "medium", "high"}), r)
	ver := callResult[proto.SelectionResult](routed, proto.MethodSessionSelectRoute, proto.SelectRouteParams{Session: old.Session, RouteID: r.RouteID, ExpectedSelectionVersion: &opened.Session.SelectionVersion})
	legacy.fails(proto.CodeUnavailable, proto.MethodSessionPrompt, proto.PromptParams{Session: old.Session, Text: "must not dispatch"})
	legacy.fails(proto.CodeUnavailable, proto.MethodSessionsDelete, proto.SessionsDeleteParams{File: old.File, Force: true})
	op := callResult[proto.OperationStatus](routed, proto.MethodSessionSubmit, proto.SubmitParams{Session: old.Session, RouteID: r.RouteID, OperationID: "adopt", Intent: "next", ExpectedSelectionVersion: &ver.SelectionVersion, Text: "routed"})
	if op.State != "accepted" || starts(t, f.root) != 1 {
		t.Fatal(op, starts(t, f.root))
	}
	routed.call(proto.MethodSessionOpen, proto.SessionOpenParams{File: old.File}, &opened)
	require.That(t, opened.Session.Session == old.Session && opened.Session.NativeID == old.NativeID, opened)
}

func TestMultiBackendRouteRecoveryWire(t *testing.T) {
	cfg, fk := routedFakeConfig(t, "native", "store")
	start := func() (*wire, *wire, func()) {
		f, closeServer := recoveryDaemon(t, cfg)
		a, b := f.connect(t), f.connect(t)
		for _, w := range []*wire{a, b} {
			w.call(proto.MethodClientEnableFeatures, proto.ClientFeatures{Features: []string{proto.FeatureLogicalSessions, proto.FeatureModelRoutes}}, nil)
		}
		return a, b, func() {
			a.c.CloseNow()
			b.c.CloseNow()
			closeServer()
		}
	}
	a, b, stop := start()
	defer func() {
		if stop != nil {
			stop()
		}
	}()
	models := callResult[proto.ModelsPreviewResult](a, proto.MethodModelsPreview, nil)
	r := models.Routes[0].RouteID
	opened := callResult[proto.SessionOpened](a, proto.MethodSessionNew, proto.SessionNewParams{Cwd: cfg.Cwd, CreationID: "create", RouteID: r})
	h := opened.Session
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	fk.Plan("uncertain", drivertest.Script{AfterAccept: drivertest.Gate{Entered: entered, Release: release}})
	v := proto.SubmitParams{Session: h.Session, RouteID: r, ExpectedSelectionVersion: &h.SelectionVersion, OperationID: "uncertain", Intent: "next", Text: "must not repeat"}
	a.send(proto.MethodSessionSubmit, v)
	waitRouteSignal(t, entered, 2*time.Second, "fake never accepted")
	v.OperationID = "unsent"
	op := callResult[proto.OperationStatus](b, proto.MethodSessionSubmit, v)
	require.That(t, op.State == "queued", op)
	b.call(proto.MethodSessionAbort, proto.SessionRef{Session: h.Session}, nil)
	require.That(t, fk.Counts().Stops == 1, "abort waited for prompt ACK")
	stop()
	stop = nil
	a, _, stop = start()
	for id, state := range map[string]string{"uncertain": "unknown", "unsent": "interrupted_unsent", "create": "bound"} {
		op = proto.OperationStatus{}
		a.call(proto.MethodOperationsGet, proto.OperationRef{OperationID: id}, &op)
		require.That(t, op.State == state && op.LogicalID == h.LogicalID, id, op)
	}
	count := fk.Counts()
	require.That(t, count.NativeSends == 1 && count.AcceptedTurns == 1 && count.Writers == 0, count)
}

type captureRouteFake struct {
	*drivertest.Fake
	opened chan driver.Binding
}

func (f *captureRouteFake) Open(ctx context.Context, req driver.OpenRequest) (driver.Binding, error) {
	b, e := f.Fake.Open(ctx, req)
	if e == nil {
		f.opened <- b
	}
	return b, e
}
func TestMultiBackendRouteOperationsWire(t *testing.T) {
	cwd := t.TempDir()
	fake := drivertest.New(drivertest.Config{Kind: "fake", Namespace: "store", Models: []driver.Model{{Provider: "p", ID: "a"}, {Provider: "p", ID: "b"}}})
	capture := &captureRouteFake{fake, make(chan driver.Binding, 1)}
	f, srv := fixture{}.listen(t, routeWireConfig(t, cwd, driver.Instance{ID: "local", Kind: "fake", Driver: capture, Health: driver.Ready, Capabilities: driver.Capabilities{Steer: true, FollowUp: true, SetModel: true}}))
	defer f.s.Close()
	defer srv.Close()
	a, b := f.connect(t), f.connect(t)
	defer a.c.CloseNow()
	defer b.c.CloseNow()
	for _, w := range []*wire{a, b} {
		w.call("client.enableFeatures", proto.ClientFeatures{Features: []string{"logicalSessionsV1", "modelRoutesV1"}}, nil)
	}
	preview := callResult[proto.ModelsPreviewResult](a, "models.preview", map[string]any{"cwd": cwd})
	require.That(t, len(preview.Routes) == 2, preview)
	r := preview.Routes[0].RouteID
	opened := callResult[proto.SessionOpened](a, "session.new", map[string]any{"creationId": "create-direct", "routeId": r, "cwd": cwd})
	h := opened.Session.Session
	meta := a.snapshot(h).Meta
	require.That(t, h != "" && meta.LogicalID != "" && meta.SelectedRoute == r && meta.File == "", meta)
	v := meta.SelectionVersion
	before := fake.Counts()
	for i := range 100 {
		r = preview.Routes[i%2].RouteID
		var got struct {
			SelectionVersion uint64 `json:"selectionVersion"`
		}
		a.call("session.selectRoute", map[string]any{"session": h, "routeId": r, "expectedSelectionVersion": v}, &got)
		v = got.SelectionVersion
	}
	after := fake.Counts()
	require.That(t, after.Opened == before.Opened && after.NativeSends == before.NativeSends, before, after)
	b.fails(proto.CodeUnavailable, "session.selectRoute", map[string]any{"session": h, "routeId": r, "expectedSelectionVersion": v - 1})
	sub := map[string]any{"session": h, "routeId": r, "expectedSelectionVersion": v, "intent": "next", "text": "once", "operationId": "op-a"}
	op := callResult[proto.OperationStatus](a, "session.submit", sub)
	b.call("session.submit", sub, &op)
	if op.State != "accepted" || len(fake.Dispatches()) != 1 {
		t.Fatal(op, fake.Dispatches())
	}
	sub["operationId"] = "op-b"
	a.call("session.submit", sub, &op)
	require.That(t, op.State == "queued" && len(fake.Dispatches()) == 1, op)
	b.call("session.cancelPending", map[string]any{"session": h, "operationId": "op-b"}, &op)
	require.That(t, op.State == "cancelled", op)
	b.call("operations.get", map[string]string{"operationId": "op-a"}, &op)
	require.That(t, op.State == "accepted", op)
	// Stale and conflicting input has no native dispatch. Another ID carrying
	// exactly the same text is independent, including a busy native steer.
	sub["operationId"] = "stale"
	sub["expectedSelectionVersion"] = v - 1
	b.fails(proto.CodeUnavailable, "session.submit", sub)
	sub["expectedSelectionVersion"] = v
	sub["operationId"] = "op-a"
	sub["text"] = "changed"
	b.fails(proto.CodeConflict, "session.submit", sub)
	if len(fake.Dispatches()) != 1 {
		t.Fatal(fake.Dispatches())
	}
	sub["text"] = "once"
	sub["operationId"] = "steer"
	sub["intent"] = "steer"
	b.call("session.submit", sub, &op)
	require.That(t, op.State == "accepted" && fake.Dispatches()[1].Intent == "steer", op)
	// Both clients CAS the same version. Exactly one update is committed.
	pick := map[string]any{"session": h, "routeId": preview.Routes[0].RouteID, "expectedSelectionVersion": v}
	aID, bID := a.send("session.selectRoute", pick), b.send("session.selectRoute", pick)
	ea, eb := a.wait(aID, nil), b.wait(bID, nil)
	require.That(t, (ea == nil) != (eb == nil) && (ea == nil || ea.Reason == "selection_conflict") && (eb == nil || eb.Reason == "selection_conflict"), ea, eb)
	v++
	sub["routeId"] = preview.Routes[0].RouteID
	sub["operationId"] = "frozen"
	sub["expectedSelectionVersion"] = v
	b.fails(proto.CodeUnavailable, "session.submit", sub)
	sub["intent"] = "next"
	b.call("session.submit", sub, &op)
	require.That(t, op.State == "queued", op)
	pick["expectedSelectionVersion"] = v
	pick["routeId"] = r
	a.call("session.selectRoute", pick, nil)
	binding := <-capture.opened
	for _, turn := range []string{"turn-1", "turn-2"} {
		require.NoError(t, fake.Emit(binding, driver.Event{Kind: driver.TurnEnded, TurnID: turn}))
	}
	deadline := time.Now().Add(3 * time.Second)
	for op.State != "accepted" {
		require.That(t, !time.Now().After(deadline), "queued turn did not dispatch", op)
		b.call("operations.get", map[string]string{"operationId": "frozen"}, &op)
		require.That(t, op.State == "queued" || op.State == "send_attempting" || op.State == "accepted", op)
	}
	calls := fake.Dispatches()
	require.That(t, len(calls) == 3 && calls[2].Model == preview.Routes[0].Model && calls[2].Intent == "next", calls)
}
