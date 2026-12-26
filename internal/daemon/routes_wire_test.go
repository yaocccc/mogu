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
	t.Parallel()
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
	v := proto.SubmitParams{OperationID: "pi-once", RouteID: b.RouteID, Thinking: "low", Session: m.Session, Intent: "next", Text: "fixture input"}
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
	t.Parallel()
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
	op := callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, proto.SubmitParams{OperationID: "same-level", RouteID: b.RouteID, Thinking: "medium", Session: m.Session, Intent: "next", Text: "fixture input"})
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

func TestMultiBackendRoutedSharedPiBinding(t *testing.T) {
	t.Parallel()
	f := setup(t, 0)
	creator, routed := f.connect(t), f.connect(t)
	original := creator.create()
	opened := callResult[proto.SessionOpened](routed, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: original.LogicalID})
	require.That(t, opened.Session.Session == original.Session && opened.Session.NativeID == original.NativeID, opened, original)
	models := callResult[proto.ModelsResult](routed, proto.MethodSessionModels, proto.SessionRef{Session: original.Session})
	require.That(t, len(models.Routes) == 2 && len(models.Models) == 2 && models.Current.ID != "", models)
	r := models.Routes[1]
	require.That(t, slices.Equal(r.Thinking, []string{"off", "low", "medium", "high"}), r)
	op := callResult[proto.OperationStatus](routed, proto.MethodSessionSubmit, proto.SubmitParams{Session: original.Session, RouteID: r.RouteID, OperationID: "adopt", Intent: "next", Text: "routed"})
	if op.State != "accepted" || starts(t, f.root) != 1 {
		t.Fatal(op, starts(t, f.root))
	}
	creator.call(proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: original.LogicalID}, &opened)
	require.That(t, opened.Session.Session == original.Session && opened.Session.NativeID == original.NativeID, opened)
}

func TestMultiBackendRouteRecoveryWire(t *testing.T) {
	t.Parallel()
	cfg, fk := routedFakeConfig(t, "native", "store")
	start := func() (*wire, *wire, func()) {
		f, closeServer := recoveryDaemon(t, cfg)
		a, b := f.connect(t), f.connect(t)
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
	v := proto.SubmitParams{Session: h.Session, RouteID: r, OperationID: "uncertain", Intent: "next", Text: "must not repeat"}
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
	t.Parallel()
	cwd := t.TempDir()
	fake := drivertest.New(drivertest.Config{Kind: "fake", Namespace: "store", Models: []driver.Model{{Provider: "p", ID: "a"}, {Provider: "p", ID: "b"}}})
	capture := &captureRouteFake{fake, make(chan driver.Binding, 1)}
	f, srv := fixture{}.listen(t, routeWireConfig(t, cwd, driver.Instance{ID: "local", Kind: "fake", Driver: capture, Health: driver.Ready, Capabilities: driver.Capabilities{Steer: true}}))
	defer f.s.Close()
	defer srv.Close()
	a, b := f.connect(t), f.connect(t)
	defer a.c.CloseNow()
	defer b.c.CloseNow()
	preview := callResult[proto.ModelsPreviewResult](a, "models.preview", map[string]any{"cwd": cwd})
	require.That(t, len(preview.Routes) == 2, preview)
	r := preview.Routes[0].RouteID
	opened := callResult[proto.SessionOpened](a, "session.new", map[string]any{"creationId": "create-direct", "routeId": r, "cwd": cwd})
	h := opened.Session.Session
	meta := a.snapshot(h).Meta
	require.That(t, h != "" && meta.LogicalID != "" && meta.File == "", meta)
	require.That(t, fake.Counts().NativeSends == 0, fake.Counts())
	sub := map[string]any{"session": h, "routeId": r, "intent": "next", "text": "once", "operationId": "op-a"}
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
	// A different model cannot steer this turn. A changed input cannot reuse a receipt.
	sub["operationId"], sub["intent"], sub["routeId"] = "wrong-steer", "steer", preview.Routes[1].RouteID
	b.fails(proto.CodeUnavailable, "session.submit", sub)
	sub["intent"], sub["routeId"] = "next", r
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
	// A second input may use a different model without changing the active turn.
	sub["operationId"], sub["intent"], sub["routeId"] = "frozen", "next", preview.Routes[1].RouteID
	b.call("session.submit", sub, &op)
	require.That(t, op.State == "queued" && op.RouteID == preview.Routes[1].RouteID, op)
	require.That(t, fake.Counts().NativeSends == 2, fake.Counts())
	binding := <-capture.opened
	require.That(t, fake.Counts().AcceptedTurns == 1, fake.Counts())
	require.NoError(t, fake.Emit(binding, driver.Event{Kind: driver.TurnEnded, TurnID: "turn-1", Outcome: driver.TurnCompleted}))
	deadline := time.Now().Add(3 * time.Second)
	for op.State != "accepted" {
		require.That(t, !time.Now().After(deadline), "queued turn did not dispatch", op)
		b.call("operations.get", map[string]string{"operationId": "frozen"}, &op)
		require.That(t, op.State == "queued" || op.State == "send_attempting" || op.State == "accepted", op)
	}
	calls := fake.Dispatches()
	require.That(t, len(calls) == 3 && calls[2].Model == preview.Routes[1].Model && calls[2].Intent == "next", calls)
}
