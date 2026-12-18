//go:build linux

package daemon_test

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func (w *wire) routesByBackend(cwd string) map[string]string {
	w.t.Helper()
	preview := callResult[proto.ModelsPreviewResult](w, "models.preview", map[string]string{"cwd": cwd})
	routes := map[string]string{}
	for _, r := range preview.Routes {
		routes[r.BackendID] = r.RouteID
	}
	return routes
}

// Match the last route for a backend, optionally restricted to one model.
func routeIDFor(preview proto.ModelsPreviewResult, backend, model string) string {
	var id string
	for _, r := range preview.Routes {
		if r.BackendID == backend && (model == "" || r.Model == model) {
			id = r.RouteID
		}
	}
	return id
}

func (w *wire) waitCompleted(t *testing.T, op *proto.OperationStatus, id string, timeout time.Duration, what string) {
	t.Helper()
	waitFor(t, timeout, what, func() bool {
		w.call("operations.get", proto.OperationRef{OperationID: id}, op)
		return op.State == "completed"
	})
}

func transferFakes(history []string, gauge *drivertest.WriterGauge, buffer int) func(string) *captureRouteFake {
	return func(id string) *captureRouteFake {
		d := drivertest.New(drivertest.Config{Namespace: id, PublicHistory: history, ContextBytes: 65536, Gauge: gauge, Models: []driver.Model{{Provider: "p", ID: id}}})
		return &captureRouteFake{d, make(chan driver.Binding, buffer)}
	}
}

func fakeTransferConfig(t testing.TB, cwd string, a, b driver.Driver) daemon.Config {
	t.Helper()
	reg, err := driver.NewRegistry(driver.Instance{ID: "a", Kind: "fake", Health: driver.Ready, Driver: a}, driver.Instance{ID: "b", Kind: "fake", Health: driver.Ready, Driver: b})
	require.NoError(t, err)
	return daemon.Config{Token: "secret", Cwd: cwd, StateDir: cwd + "/state", Backends: reg, NoPlanUsage: true}
}

// The legacy writer reuses or replaces a member. For independent
// destinations see TestNativeHandoffIndependentHistory.
func TestMultiBackendDispatchHandoffWire(t *testing.T) {
	for _, tc := range []struct {
		name  string
		drift bool
	}{{"reuse", false}, {"advanced_target", true}} {
		t.Run(tc.name, func(t *testing.T) { dispatchHandoffWire(t, tc.drift) })
	}
}
func dispatchHandoffWire(t *testing.T, drift bool) {
	cwd := t.TempDir()
	var pub []string
	for i := 1; i <= 18; i++ {
		pub = append(pub, fmt.Sprintf("task %02d", i), fmt.Sprintf("result %02d", i))
	}
	g := new(drivertest.WriterGauge)
	mk := transferFakes(pub, g, 3)
	a, b := mk("a"), mk("b")
	cfg := fakeTransferConfig(t, cwd, a, b)
	f, stop := legacyRecoveryDaemon(t, cfg)
	w := recoveryPeer(t, f)
	defer w.c.CloseNow()
	routes := w.routesByBackend(cwd)
	opened := callResult[proto.SessionOpened](w, "session.new", map[string]string{"creationId": "new", "routeId": routes["a"], "cwd": cwd})
	h := opened.Session.Session
	meta := w.snapshot(h).Meta
	v := meta.SelectionVersion
	which, adapter, binding := "a", a, <-a.opened
	original := binding.Source().Key
	for i := 1; i <= 18; i++ {
		if i == 16 && drift {
			hist, e := a.ReadHistory(t.Context(), original, driver.Span{})
			require.NoError(t, e)
			a.Seed(original.ID, cwd, "outside", append(hist.Records, driver.Record{ID: "outside", Parent: hist.Through, Role: "user", Text: "not part of this logical session"}))
		}
		change := i == 11 || i == 16
		if change {
			which, adapter = "b", b
			if i == 16 {
				which, adapter = "a", a
			}
			result := callResult[proto.SelectionResult](w, "session.selectRoute", map[string]any{"session": h, "routeId": routes[which], "expectedSelectionVersion": v})
			v = result.SelectionVersion
		}
		opID := fmt.Sprintf("submission-%d", i)
		op := callResult[proto.OperationStatus](w, "session.submit", map[string]any{"session": h, "operationId": opID, "routeId": routes[which], "expectedSelectionVersion": v, "text": fmt.Sprintf("task %02d", i), "intent": "next"})
		require.Thatf(t, op.State == "accepted", "turn %d: %+v", i, op)
		if change {
			binding = <-adapter.opened
			if drift && i == 16 {
				require.That(t, binding.Source().Key == original, "did not probe old target")
				binding = <-adapter.opened
				require.That(t, binding.Source().Key != original, "appended to drifted target")
			}
		}
		sealedReads := -1
		if i == 12 {
			waitFor(t, time.Second, "verified active segment", func() bool { s := w.snapshot(h); return len(s.Items) == 23 && s.Items[22].Text == "task 12" })
			sealedReads = a.HistoryReads(original)
			for n := range 16 {
				require.NoError(t, adapter.Emit(binding, driver.Event{Kind: driver.MessageUpdated, TurnID: op.NativeReceipt, ItemID: fmt.Sprintf("transient-%d", n), Text: "unverified stream content"}))
			}
		}
		require.NoError(t, adapter.AppendAssistant(binding.Source().Key, op.NativeReceipt, fmt.Sprintf("answer-%d", i), fmt.Sprintf("result %02d", i)))
		require.NoError(t, adapter.Emit(binding, driver.Event{Kind: driver.TurnEnded, TurnID: op.NativeReceipt}))
		deadline := time.Now().Add(2 * time.Second)
		for op.State != "completed" {
			w.call("operations.get", map[string]string{"operationId": opID}, &op)
			require.That(t, !time.Now().After(deadline), i, op)
		}
		if sealedReads >= 0 {
			waitFor(t, time.Second, "confirmed suffix", func() bool { s := w.snapshot(h); return len(s.Items) == 24 && s.Items[23].Text == "result 12" })
			require.That(t, a.HistoryReads(original) == sealedReads, "stream reread sealed native source")
			require.That(t, !strings.Contains(stringify(w.events), "unverified stream content"), "unattributed delta escaped")
		}
	}
	current, peak := g.Counts()
	require.That(t, current == 1 && peak == 1, current, peak)
	wantCreated := 1
	if drift {
		wantCreated = 2
	}
	if a.Counts().Created != wantCreated || b.Counts().Created != 1 || a.Counts().NativeSends+b.Counts().NativeSends != 18 {
		t.Fatal(a.Counts(), b.Counts())
	}
	out := a.Dispatches()[10].Text
	require.That(t, !strings.Contains(out, "not part of this logical session") && strings.Contains(out, "task 01") == drift &&
		strings.Contains(out, "task 11") && strings.HasSuffix(out, "task 16"), "return input did not contain just missing delta")
	w.call("session.open", map[string]string{"logicalId": meta.LogicalID}, &opened)
	require.That(t, opened.Session.Session == h, opened)
	want := 36
	if drift {
		want++
	}
	// Reopening a handle that owns a writer joins its live projection, which
	// confirms each finished turn asynchronously; it is not reloaded for us.
	snap := w.until(h, 3*time.Second, func(s proto.Snapshot) bool { return len(s.Items) >= want })
	if drift {
		require.That(t, len(snap.Items) > 20 && snap.Items[20].HistoryGap == "native_tail_advanced", "missing external tail marker")
	}
	require.That(t, !strings.Contains(stringify(snap), "Historical reference only;") && len(snap.Items) == want, "unsafe or incomplete timeline", len(snap.Items))
	i := 0
	for _, item := range snap.Items {
		if item.HistoryGap == "native_tail_advanced" {
			continue
		}
		require.Thatf(t, item.Text == pub[i], "item %d not logical history", i)
		i++
	}
	_ = w.c.CloseNow()
	stop()
	store, e := catalog.Open(cfg.StateDir)
	require.NoError(t, e)
	gs, e := store.Segments(t.Context(), meta.LogicalID)
	require.That(t, e == nil && len(gs) == 3 && gs[0].SeqEnd == 20 && gs[1].SeqEnd == 30 && gs[2].SeqEnd == 36, gs, e)
	ts, e := store.Transfers(t.Context(), meta.LogicalID)
	require.That(t, e == nil && len(ts) == 2 && ts[0].State == "verified" && ts[1].State == "verified", "unverified ledger", e)
	require.NoError(t, store.Close())
	f, _ = legacyRecoveryDaemon(t, cfg)
	peer := recoveryPeer(t, f)
	defer peer.c.CloseNow()
	peer.call("session.open", map[string]string{"logicalId": meta.LogicalID}, &opened)
	cold := peer.snapshot(opened.Session.Session)
	require.That(t, reflect.DeepEqual(snap.Items, cold.Items), "restart changed logical timeline")
	writers, _ := g.Counts()
	require.That(t, writers == 0, "read started a writer")
}
