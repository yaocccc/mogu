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
	opened := callResult[proto.SessionOpened](w, proto.MethodSessionNew, proto.SessionNewParams{RouteID: a.RouteID, Cwd: f.root})
	m := w.snapshot(opened.Session.Session).Meta
	v := proto.SubmitParams{OperationID: "pi-once", RouteID: b.RouteID, Thinking: "low", Session: m.Session, Text: "fixture input"}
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
	opened := callResult[proto.SessionOpened](w, proto.MethodSessionNew, proto.SessionNewParams{RouteID: a.RouteID, Cwd: f.root})
	m := w.snapshot(opened.Session.Session).Meta
	// fixture_rpc starts at medium; switching to the second model resets it.
	require.NoError(t, os.WriteFile(filepath.Join(f.root, "model-thinking"), []byte(`{"fixture-second":"low"}`), 0600))
	op := callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, proto.SubmitParams{OperationID: "same-level", RouteID: b.RouteID, Thinking: "medium", Session: m.Session, Text: "fixture input"})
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
	f := setup(t, 0)
	creator, routed := f.connect(t), f.connect(t)
	original := creator.create()
	opened := callResult[proto.SessionOpened](routed, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: original.LogicalID})
	require.That(t, opened.Session.Session == original.Session && opened.Session.NativeID == original.NativeID, opened, original)
	models := callResult[proto.ModelsResult](routed, proto.MethodSessionModels, proto.SessionRef{Session: original.Session})
	require.That(t, len(models.Routes) == 2 && len(models.Models) == 2 && models.Current.ID != "", models)
	r := models.Routes[1]
	require.That(t, slices.Equal(r.Thinking, []string{"off", "low", "medium", "high"}), r)
	op := callResult[proto.OperationStatus](routed, proto.MethodSessionSubmit, proto.SubmitParams{Session: original.Session, RouteID: r.RouteID, OperationID: "adopt", Text: "routed"})
	if op.State != "accepted" || starts(t, f.root) != 1 {
		t.Fatal(op, starts(t, f.root))
	}
	creator.call(proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: original.LogicalID}, &opened)
	require.That(t, opened.Session.Session == original.Session && opened.Session.NativeID == original.NativeID, opened)
}

func TestMultiBackendRouteRecoveryWire(t *testing.T) {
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
	opened := callResult[proto.SessionOpened](a, proto.MethodSessionNew, proto.SessionNewParams{Cwd: cfg.Cwd, RouteID: r})
	h := opened.Session
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	fk.Plan("uncertain", drivertest.Script{AfterAccept: drivertest.Gate{Entered: entered, Release: release}})
	v := proto.SubmitParams{Session: h.Session, RouteID: r, OperationID: "uncertain", Text: "must not repeat"}
	a.send(proto.MethodSessionSubmit, v)
	waitRouteSignal(t, entered, 2*time.Second, "fake never accepted")
	v.OperationID = "unsent"
	requireSubmitBusy(b, v)
	b.call(proto.MethodSessionAbort, proto.SessionRef{Session: h.Session}, nil)
	require.That(t, fk.Counts().Stops == 1, "abort waited for prompt ACK")
	stop()
	stop = nil
	a, _, stop = start()
	op := callResult[proto.OperationStatus](a, proto.MethodOperationsGet, proto.OperationRef{OperationID: "uncertain"})
	require.That(t, op.State == "unknown" && op.LogicalID == h.LogicalID, op)
	a.fails(proto.CodeNotFound, proto.MethodOperationsGet, proto.OperationRef{OperationID: "unsent"})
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
	f, srv := fixture{}.listen(t, routeWireConfig(t, cwd, driver.Instance{ID: "local", Kind: "fake", Driver: capture, Health: driver.Ready, Capabilities: driver.Capabilities{Steer: true}}))
	defer f.s.Close()
	defer srv.Close()
	a, b := f.connect(t), f.connect(t)
	defer a.c.CloseNow()
	defer b.c.CloseNow()
	preview := callResult[proto.ModelsPreviewResult](a, "models.preview", map[string]any{"cwd": cwd})
	require.That(t, len(preview.Routes) == 2, preview)
	r := preview.Routes[0].RouteID
	opened := callResult[proto.SessionOpened](a, "session.new", map[string]any{"routeId": r, "cwd": cwd})
	h := opened.Session.Session
	meta := a.snapshot(h).Meta
	require.That(t, h != "" && meta.LogicalID != "" && meta.File == "", meta)
	require.That(t, fake.Counts().NativeSends == 0, fake.Counts())
	first := proto.SubmitParams{Session: h, RouteID: r, Text: "once", OperationID: "op-a"}
	op := callResult[proto.OperationStatus](a, proto.MethodSessionSubmit, first)
	require.That(t, op.State == "accepted" && op.NativeReceipt != "", op)
	require.That(t, callResult[proto.OperationStatus](b, proto.MethodSessionSubmit, first) == op && len(fake.Dispatches()) == 1, fake.Dispatches())
	// A different model cannot inject. A changed input cannot reuse a receipt.
	next := proto.SubmitParams{Session: h, RouteID: preview.Routes[1].RouteID, OperationID: "op-b", Text: "other model"}
	err := b.wait(b.send(proto.MethodSessionSubmit, next), nil)
	require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == "active_route_mismatch", err)
	b.fails(proto.CodeNotFound, proto.MethodOperationsGet, proto.OperationRef{OperationID: next.OperationID})
	changed := first
	changed.Text = "changed"
	b.fails(proto.CodeConflict, proto.MethodSessionSubmit, changed)
	require.That(t, len(fake.Dispatches()) == 1, fake.Dispatches())

	inject := proto.SubmitParams{Session: h, RouteID: r, OperationID: "inject", Text: "continue"}
	steer := callResult[proto.OperationStatus](b, proto.MethodSessionSubmit, inject)
	require.That(t, steer.State == "accepted" && steer.NativeReceipt == op.NativeReceipt, steer)
	require.That(t, callResult[proto.OperationStatus](a, proto.MethodSessionSubmit, inject) == steer)
	require.That(t, callResult[proto.OperationStatus](b, proto.MethodOperationsGet, proto.OperationRef{OperationID: first.OperationID}) == op)
	require.That(t, fake.Counts().NativeSends == 2 && fake.Counts().AcceptedTurns == 1, fake.Counts())
	binding := <-capture.opened
	require.NoError(t, fake.Emit(binding, driver.Event{Kind: driver.TurnEnded, TurnID: op.NativeReceipt, Outcome: driver.TurnCompleted}))
	a.waitCompleted(t, &op, first.OperationID, 3*time.Second, "first receipt")
	b.waitCompleted(t, &steer, inject.OperationID, 3*time.Second, "injected receipt")
	require.That(t, callResult[proto.OperationStatus](a, proto.MethodSessionSubmit, inject) == steer)
	b.fails(proto.CodeNotFound, proto.MethodOperationsGet, proto.OperationRef{OperationID: next.OperationID})
	// Only a new explicit submission can start the other model.
	switched := callResult[proto.OperationStatus](b, proto.MethodSessionSubmit, next)
	require.That(t, switched.State == "accepted" && switched.RouteID == next.RouteID && switched.NativeReceipt != op.NativeReceipt, switched)
	calls := fake.Dispatches()
	require.That(t, len(calls) == 3 && calls[0].Text == first.Text && calls[0].Intent == "next" &&
		calls[1].Text == inject.Text && calls[1].Intent == "steer" && calls[2].Text == next.Text && calls[2].Model == preview.Routes[1].Model && calls[2].Intent == "next", calls)
}
