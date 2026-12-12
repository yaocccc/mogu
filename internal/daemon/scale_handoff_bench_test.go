//go:build linux

package daemon_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// Each measured workload has a new logical session. The native stdio is
// replaced by two instrumented storage adapters; the actor, socket, SQLite
// dispatch permit, durable readback and timeline projection are real.
func BenchmarkMultiBackendSwitch30(b *testing.B) {
	b.ReportAllocs()
	b.ResetTimer()
	b.StopTimer()
	for range b.N {
		switch30(b, true)
	}
	b.ReportMetric(30, "handoffs/op")
	b.ReportMetric(100, "preselections/op")
}

// Count projection ranges as well as files. On A→B→A an old sealed
// interval and the new active interval belong to exactly the same native key.
// A native adapter may still authenticate ancestry inside an active-range read.
type scaleAdapter struct {
	*captureRouteFake
	mu    sync.Mutex
	lower map[string]int
}

func (a *scaleAdapter) ReadSpans(ctx context.Context, k driver.NativeKey, spans []driver.Span) ([]driver.History, error) {
	a.mu.Lock()
	for _, span := range spans {
		a.lower[span.After]++
	}
	a.mu.Unlock()
	return a.Fake.ReadSpans(ctx, k, spans)
}
func (a *scaleAdapter) readsAt(after string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.lower[after]
}

// Start each cold read with the full durable ledger, both native stores and a
// fresh server (no projection cache). Creation and shutdown are not timed.
func BenchmarkMultiBackendColdOpenMixed(b *testing.B) {
	b.ReportAllocs()
	b.StopTimer()
	cfg, id := switch30(b, false)
	for range b.N {
		f, stop := legacyRecoveryDaemon(b, cfg)
		w := f.connect(b)
		enableLogical(w)
		var opened proto.SessionOpened
		b.StartTimer()
		w.call(proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: id}, &opened)
		snap := w.snapshot(opened.Session.Session)
		b.StopTimer()
		if len(snap.Items) != 62 || snap.Meta.Phase != proto.PhaseCold {
			b.Fatalf("bad cold mixed snapshot: phase=%s items=%d", snap.Meta.Phase, len(snap.Items))
		}
		for i := range 31 {
			if snap.Items[2*i].Text != fmt.Sprintf("task %d", i) || snap.Items[2*i+1].Text != fmt.Sprintf("answer %d", i) {
				b.Fatalf("incorrect cold history at turn %d", i)
			}
		}
		w.c.CloseNow()
		stop()
	}
}

func switch30(b *testing.B, measure bool) (daemon.Config, string) {
	root := b.TempDir()
	g := new(drivertest.WriterGauge)
	var public []string
	for i := range 31 {
		public = append(public, fmt.Sprintf("task %d", i), fmt.Sprintf("answer %d", i))
	}
	var adapters [2]*scaleAdapter
	var instances []driver.Instance
	for i, id := range []string{"a", "b"} {
		f := &captureRouteFake{drivertest.New(drivertest.Config{Namespace: id, PublicHistory: public, ContextBytes: 65536, Gauge: g, Models: []driver.Model{{Provider: "p", ID: id}}}), make(chan driver.Binding, 1)}
		adapters[i] = &scaleAdapter{captureRouteFake: f, lower: make(map[string]int)}
		instances = append(instances, driver.Instance{ID: id, Kind: "fake", Health: driver.Ready, Driver: adapters[i]})
	}
	reg, err := driver.NewRegistry(instances...)
	require.NoError(b, err)
	cfg := daemon.Config{Token: "secret", Cwd: root, StateDir: root + "/state", Backends: reg, NoPlanUsage: true}
	f, stop := legacyRecoveryDaemon(b, cfg)
	w := f.connect(b)
	defer w.c.CloseNow()
	w.call("client.enableFeatures", proto.ClientFeatures{Features: []string{"logicalSessionsV1", "modelRoutesV1"}}, nil)
	var preview proto.ModelsPreviewResult
	w.call("models.preview", map[string]string{"cwd": root}, &preview)
	var r [2]string
	for _, m := range preview.Routes {
		switch m.BackendID {
		case "a":
			r[0] = m.RouteID
		case "b":
			r[1] = m.RouteID
		}
	}
	if r[0] == "" || r[1] == "" {
		b.Fatal("missing routes")
	}
	var opened proto.SessionOpened
	w.call("session.new", map[string]string{"creationId": "create", "routeId": r[0], "cwd": root}, &opened)
	h := opened.Session.Session
	first := w.snapshot(h)
	version := first.Meta.SelectionVersion
	selectRoute := func(route string) {
		var v proto.SelectionResult
		w.call("session.selectRoute", map[string]any{"session": h, "routeId": route, "expectedSelectionVersion": version}, &v)
		version = v.SelectionVersion
	}
	if measure {
		b.StartTimer()
	}
	for i := range 100 {
		selectRoute(r[(i+1)%2])
	}
	if adapters[0].Counts().Opened != 1 || adapters[1].Counts().Opened != 0 || adapters[0].Counts().NativeSends+adapters[1].Counts().NativeSends != 0 {
		b.Fatal("selection executed native work")
	}
	var keys [2]driver.NativeKey
	var previousLower [2][]string
	for i := range 31 {
		n := i % 2
		a := adapters[n]
		if i > 0 {
			selectRoute(r[n])
		}
		id := fmt.Sprintf("op-%d", i)
		var op proto.OperationStatus
		w.call("session.submit", map[string]any{"session": h, "operationId": id, "routeId": r[n], "expectedSelectionVersion": version, "text": public[2*i], "intent": "next"}, &op)
		if op.State != "accepted" {
			b.Fatal(i, op.State, op.Reason)
		}
		var binding driver.Binding
		select {
		case binding = <-a.opened:
		case <-time.After(time.Second):
			b.Fatal("no target writer")
		}
		if i >= 2 && binding.Source().Key != keys[n] {
			b.Fatal("target not reused")
		}
		keys[n] = binding.Source().Key
		// A visible answer can precede checkpoint confirmation. Wait for
		// idle as well before submitting the next turn or stopping the server.
		waitItems := func(size int, waitIdle bool) {
			deadline := time.Now().Add(2 * time.Second)
			for {
				snap := w.snapshot(h)
				if len(snap.Items) == size && snap.Items[size-1].Text == public[size-1] && (!waitIdle || !snap.Meta.Busy) {
					return
				}
				if time.Now().After(deadline) {
					b.Fatalf("turn %d got %d items (busy=%t), want %d (waitIdle=%t)", i, len(snap.Items), snap.Meta.Busy, size, waitIdle)
				}
				time.Sleep(time.Millisecond)
			}
		}
		waitItems(2*i+1, false)
		other := adapters[1-n]
		reads := other.HistoryReads(keys[1-n])
		sealed := map[string]int{}
		for _, lower := range previousLower[n] {
			sealed[lower] = a.readsAt(lower)
		}
		for j := 0; i > 0 && j < 4; j++ {
			require.NoError(b, a.Emit(binding, driver.Event{Kind: driver.MessageUpdated, TurnID: op.NativeReceipt, ItemID: fmt.Sprint(j), Text: "unverified update"}))
		}
		require.NoError(b, a.AppendAssistant(keys[n], op.NativeReceipt, fmt.Sprintf("result-%d", i), public[2*i+1]))
		require.NoError(b, a.Emit(binding, driver.Event{Kind: driver.TurnEnded, TurnID: op.NativeReceipt}))
		require.NoError(b, a.Emit(binding, driver.Event{Kind: driver.HistoryStable, TurnID: op.NativeReceipt, ItemID: fmt.Sprintf("result-%d", i)}))
		waitItems(2*i+2, true)
		if i > 0 && other.HistoryReads(keys[1-n]) != reads {
			b.Fatal("stream reread sealed native history")
		}
		for lower, count := range sealed {
			if a.readsAt(lower) != count {
				b.Fatalf("turn %d: reread sealed projection of reused native writer, lower %q", i, lower)
			}
		}
		lower := ""
		if i >= 2 {
			lower = fmt.Sprintf("result-%d", i-2)
		}
		previousLower[n] = append(previousLower[n], lower)
		w.events = nil
	}
	if measure {
		b.StopTimer()
	}
	if current, peak := g.Counts(); current != 1 || peak != 1 {
		b.Fatal(current, peak)
	}
	if a, c := adapters[0].Counts(), adapters[1].Counts(); a.Created+c.Created != 2 || a.AcceptedTurns+c.AcceptedTurns != 31 || a.NativeSends+c.NativeSends != 31 {
		b.Fatal(a, c)
	}
	w.c.CloseNow()
	stop()
	if n, _ := g.Counts(); n != 0 {
		b.Fatal("writer leaked")
	}
	st, err := catalog.Open(cfg.StateDir)
	require.NoError(b, err)
	defer st.Close()
	ts, err := st.Transfers(b.Context(), first.Meta.LogicalID)
	if err != nil || len(ts) != 30 {
		b.Fatal("handoffs", len(ts), err)
	}
	for _, t := range ts {
		if t.State != "verified" {
			b.Fatal(t.State)
		}
	}
	return cfg, first.Meta.LogicalID
}
