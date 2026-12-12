//go:build linux

package daemon_test

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
)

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
	mk := func(id string) *captureRouteFake {
		return &captureRouteFake{drivertest.New(drivertest.Config{Namespace: id, PublicHistory: pub, ContextBytes: 65536, Gauge: g, Models: []driver.Model{{Provider: "p", ID: id}}}), make(chan driver.Binding, 3)}
	}
	a, b := mk("a"), mk("b")
	reg, e := driver.NewRegistry(driver.Instance{ID: "a", Kind: "fake", Health: driver.Ready, Driver: a}, driver.Instance{ID: "b", Kind: "fake", Health: driver.Ready, Driver: b})
	if e != nil {
		t.Fatal(e)
	}
	cfg := daemon.Config{Token: "secret", Cwd: cwd, StateDir: cwd + "/state", Backends: reg, NoPlanUsage: true}
	s, e := daemon.New(cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer func() {
		if s != nil {
			_ = s.Close()
		}
	}()
	srv := httptest.NewServer(s.LocalHandler())
	defer srv.Close()
	f := fixture{s: s, url: "ws" + strings.TrimPrefix(srv.URL, "http") + proto.WSPath}
	w := f.connect(t)
	defer w.c.CloseNow()
	w.call("client.enableFeatures", proto.ClientFeatures{Features: []string{"logicalSessionsV1", "modelRoutesV1"}}, nil)
	var preview proto.ModelsPreviewResult
	w.call("models.preview", map[string]string{"cwd": cwd}, &preview)
	routes := map[string]string{}
	for _, r := range preview.Routes {
		routes[r.BackendID] = r.RouteID
	}
	var opened proto.SessionOpened
	w.call("session.new", map[string]string{"creationId": "new", "routeId": routes["a"], "cwd": cwd}, &opened)
	h := opened.Session.Session
	meta := w.snapshot(h).Meta
	v := meta.SelectionVersion
	which, adapter, binding := "a", a, <-a.opened
	original := binding.Source().Key
	for i := 1; i <= 18; i++ {
		if i == 16 && drift {
			hist, e := a.ReadHistory(t.Context(), original, driver.Span{})
			if e != nil {
				t.Fatal(e)
			}
			a.Seed(original.ID, cwd, "outside", append(hist.Records, driver.Record{ID: "outside", Parent: hist.Through, Role: "user", Text: "not part of this logical session"}))
		}
		change := i == 11 || i == 16
		if change {
			which, adapter = "b", b
			if i == 16 {
				which, adapter = "a", a
			}
			var result proto.SelectionResult
			w.call("session.selectRoute", map[string]any{"session": h, "routeId": routes[which], "expectedSelectionVersion": v}, &result)
			v = result.SelectionVersion
		}
		opID := fmt.Sprintf("submission-%d", i)
		var op proto.OperationStatus
		w.call("session.submit", map[string]any{"session": h, "operationId": opID, "routeId": routes[which], "expectedSelectionVersion": v, "text": fmt.Sprintf("task %02d", i), "intent": "next"}, &op)
		if op.State != "accepted" {
			t.Fatalf("turn %d: %+v", i, op)
		}
		if change {
			binding = <-adapter.opened
			if drift && i == 16 {
				if binding.Source().Key != original {
					t.Fatal("did not probe old target")
				}
				binding = <-adapter.opened
				if binding.Source().Key == original {
					t.Fatal("appended to drifted target")
				}
			}
		}
		sealedReads := -1
		if i == 12 {
			waitFor(t, time.Second, "verified active segment", func() bool { s := w.snapshot(h); return len(s.Items) == 23 && s.Items[22].Text == "task 12" })
			sealedReads = a.HistoryReads(original)
			for n := range 16 {
				if e := adapter.Emit(binding, driver.Event{Kind: driver.MessageUpdated, TurnID: op.NativeReceipt, ItemID: fmt.Sprintf("transient-%d", n), Text: "unverified stream content"}); e != nil {
					t.Fatal(e)
				}
			}
		}
		if e := adapter.AppendAssistant(binding.Source().Key, op.NativeReceipt, fmt.Sprintf("answer-%d", i), fmt.Sprintf("result %02d", i)); e != nil {
			t.Fatal(e)
		}
		if e := adapter.Emit(binding, driver.Event{Kind: driver.TurnEnded, TurnID: op.NativeReceipt}); e != nil {
			t.Fatal(e)
		}
		deadline := time.Now().Add(2 * time.Second)
		for op.State != "completed" {
			w.call("operations.get", map[string]string{"operationId": opID}, &op)
			if time.Now().After(deadline) {
				t.Fatal(i, op)
			}
		}
		if sealedReads >= 0 {
			waitFor(t, time.Second, "confirmed suffix", func() bool { s := w.snapshot(h); return len(s.Items) == 24 && s.Items[23].Text == "result 12" })
			if a.HistoryReads(original) != sealedReads {
				t.Fatal("stream reread sealed native source")
			}
			events, _ := json.Marshal(w.events)
			if strings.Contains(string(events), "unverified stream content") {
				t.Fatal("unattributed delta escaped")
			}
		}
	}
	if current, peak := g.Counts(); current != 1 || peak != 1 {
		t.Fatal(current, peak)
	}
	wantCreated := 1
	if drift {
		wantCreated = 2
	}
	if a.Counts().Created != wantCreated || b.Counts().Created != 1 || a.Counts().NativeSends+b.Counts().NativeSends != 18 {
		t.Fatal(a.Counts(), b.Counts())
	}
	out := a.Dispatches()[10].Text
	if strings.Contains(out, "not part of this logical session") || strings.Contains(out, "task 01") != drift || !strings.Contains(out, "task 11") || !strings.HasSuffix(out, "task 16") {
		t.Fatal("return input did not contain just missing delta")
	}
	w.call("session.open", map[string]string{"logicalId": meta.LogicalID}, &opened)
	if opened.Session.Session != h {
		t.Fatal(opened)
	}
	want := 36
	if drift {
		want++
	}
	// Reopening a handle that owns a writer joins its live projection, which
	// confirms each finished turn asynchronously; it is not reloaded for us.
	snap := w.until(h, 3*time.Second, func(s proto.Snapshot) bool { return len(s.Items) >= want })
	raw, _ := json.Marshal(snap)
	if drift {
		if len(snap.Items) <= 20 || snap.Items[20].HistoryGap != "native_tail_advanced" {
			t.Fatal("missing external tail marker")
		}
	}
	if strings.Contains(string(raw), "Historical reference only;") || len(snap.Items) != want {
		t.Fatal("unsafe or incomplete timeline", len(snap.Items))
	}
	i := 0
	for _, item := range snap.Items {
		if item.HistoryGap == "native_tail_advanced" {
			continue
		}
		if item.Text != pub[i] {
			t.Fatalf("item %d not logical history", i)
		}
		i++
	}
	_ = w.c.CloseNow()
	if e = s.Close(); e != nil {
		t.Fatal(e)
	}
	s = nil
	store, e := catalog.Open(cfg.StateDir)
	if e != nil {
		t.Fatal(e)
	}
	gs, e := store.Segments(t.Context(), meta.LogicalID)
	if e != nil || len(gs) != 3 || gs[0].SeqEnd != 20 || gs[1].SeqEnd != 30 || gs[2].SeqEnd != 36 {
		t.Fatal(gs, e)
	}
	ts, e := store.Transfers(t.Context(), meta.LogicalID)
	if e != nil || len(ts) != 2 || ts[0].State != "verified" || ts[1].State != "verified" {
		t.Fatal("unverified ledger", e)
	}
	if e = store.Close(); e != nil {
		t.Fatal(e)
	}
	s, e = daemon.New(cfg)
	if e != nil {
		t.Fatal(e)
	}
	srv2 := httptest.NewServer(s.LocalHandler())
	defer srv2.Close()
	f.s = s
	f.url = "ws" + strings.TrimPrefix(srv2.URL, "http") + proto.WSPath
	peer := f.connect(t)
	defer peer.c.CloseNow()
	peer.call("client.enableFeatures", proto.ClientFeatures{Features: []string{"logicalSessionsV1", "modelRoutesV1"}}, nil)
	peer.call("session.open", map[string]string{"logicalId": meta.LogicalID}, &opened)
	cold := peer.snapshot(opened.Session.Session)
	if !reflect.DeepEqual(snap.Items, cold.Items) {
		t.Fatal("restart changed logical timeline")
	}
	if writers, _ := g.Counts(); writers != 0 {
		t.Fatal("read started a writer")
	}
}
