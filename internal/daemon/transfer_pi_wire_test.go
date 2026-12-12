//go:build linux

package daemon_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/backend/pi"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
)

func TestCodexToPiSystemSettingsWire(t *testing.T) {
	t.Setenv("MOGU_TEST_PI_SYSTEM", "1")
	e := queueEdgeFixture(t)
	var opened proto.SessionOpened
	e.w.call("session.new", map[string]string{"creationId": "source", "routeId": e.cx, "cwd": e.root}, &opened)
	m := opened.Session
	e.submit(m.Session, e.cx, "source-turn", "Codex task", m.SelectionVersion, "accepted")
	e.await(t, "source-turn", "completed")
	v := e.pick(m.Session, e.pi, m.SelectionVersion)
	e.submit(m.Session, e.pi, "switch", "Continue on Pi", v, "accepted")
	e.await(t, "switch", "completed")
	// A completed operation can precede publication of the Pi timeline.
	s := e.w.until(m.Session, 3*time.Second, func(s proto.Snapshot) bool {
		for _, item := range s.Items {
			if item.HistoryGap != "" {
				t.Fatalf("history gap after switching to Pi: %s", item.HistoryGap)
			}
		}
		return len(s.Items) >= 4
	})
	if s.Meta.ReadOnly || len(s.Items) != 4 || s.Items[0].Text != "Codex task" ||
		s.Items[2].Source != "pi" || s.Items[2].Role != "user" || s.Items[2].Text != "Continue on Pi" ||
		s.Items[3].Role != "assistant" || s.Items[3].Text != "Fixture prompt completed" {
		t.Fatalf("readOnly=%v, items=%v", s.Meta.ReadOnly, s.Items)
	}
	e.submit(m.Session, e.pi, "followup", "Next task", v, "accepted")
	e.await(t, "followup", "completed")
}

func TestMultiBackendDispatchFreshPiWire(t *testing.T) {
	var pub []string
	for i := 1; i <= 18; i++ {
		pub = append(pub, fmt.Sprintf("turn %d", i), fmt.Sprintf("answer %d", i))
	}
	a := &captureRouteFake{drivertest.New(drivertest.Config{Namespace: "local", PublicHistory: pub, ContextBytes: 65536, Models: []driver.Model{{Provider: "p", ID: "A"}}}), make(chan driver.Binding, 2)}
	f := setupWith(t, "testdata/handoff_pi.py", func(c *daemon.Config) {
		p, e := pi.New(pi.Config{Bin: c.Pi, AgentDir: c.AgentDir})
		if e != nil {
			t.Fatal(e)
		}
		c.Backends, e = driver.NewRegistry(driver.Instance{ID: "a", Kind: "fake", Health: driver.Ready, Driver: a}, driver.Instance{ID: "pi", Kind: "pi", Driver: p, Health: driver.Ready})
		if e != nil {
			t.Fatal(e)
		}
		c.NoPlanUsage = true
		writeJSON(t, filepath.Join(c.AgentDir, "models.json"), map[string]any{"providers": map[string]any{"test": map[string]any{"models": []any{map[string]any{"id": "fixture-model", "contextWindow": 200000}}}}})
	})
	w := f.connect(t)
	w.call("client.enableFeatures", proto.ClientFeatures{Features: []string{"logicalSessionsV1", "modelRoutesV1"}}, nil)
	var pv proto.ModelsPreviewResult
	w.call("models.preview", map[string]string{"cwd": f.root}, &pv)
	rs := map[string]string{}
	for _, r := range pv.Routes {
		rs[r.BackendID] = r.RouteID
	}
	var o proto.SessionOpened
	w.call("session.new", map[string]string{"creationId": "initial", "routeId": rs["a"], "cwd": f.root}, &o)
	h := o.Session.Session
	meta := w.snapshot(h).Meta
	v := meta.SelectionVersion
	var binding driver.Binding
	for n := 1; n <= 18; n++ {
		text := fmt.Sprintf("turn %d", n)
		instance := "a"
		if n >= 11 && n <= 15 {
			instance = "pi"
		}
		if n == 11 || n == 16 {
			var pick proto.SelectionResult
			w.call("session.selectRoute", map[string]any{"session": h, "routeId": rs[instance], "expectedSelectionVersion": v}, &pick)
			v = pick.SelectionVersion
		}
		var op proto.OperationStatus
		w.call("session.submit", map[string]any{"session": h, "operationId": text, "text": text, "routeId": rs[instance], "expectedSelectionVersion": v, "intent": "next"}, &op)
		if op.State != "accepted" {
			t.Fatalf("step %d: %+v", n, op)
		}
		if instance == "a" {
			if n == 1 || n == 16 {
				binding = <-a.opened
			}
			if e := a.AppendAssistant(binding.Source().Key, op.NativeReceipt, fmt.Sprintf("reply-%d", n), fmt.Sprintf("answer %d", n)); e != nil {
				t.Fatal(e)
			}
			if e := a.Emit(binding, driver.Event{Kind: driver.TurnEnded, TurnID: op.NativeReceipt}); e != nil {
				t.Fatal(e)
			}
		}
		waitFor(t, 3*time.Second, "native terminal", func() bool {
			w.call("operations.get", map[string]string{"operationId": text}, &op)
			return op.State == "completed"
		})
	}
	w.call("session.open", map[string]string{"logicalId": meta.LogicalID}, &o)
	// A handle that owns a writer confirms its last finished turn asynchronously;
	// reopening it joins that live projection.
	snap := w.until(h, 3*time.Second, func(s proto.Snapshot) bool { return len(s.Items) >= 36 })
	for n, i := range snap.Items {
		if n%2 == 0 && i.Text != fmt.Sprintf("turn %d", n/2+1) {
			t.Fatalf("incorrect projected input %d", n)
		}
	}
	if len(snap.Items) != 36 || a.Counts().NativeSends != 13 || a.Counts().Created != 1 || starts(t, f.root) != 1 {
		t.Fatal("unexpected projected history or extra creation", len(snap.Items), a.Counts(), starts(t, f.root))
	}
}

func TestMultiBackendPiDispatchHandoffWire(t *testing.T) {
	var pub []string
	for n := 11; n <= 15; n++ {
		pub = append(pub, fmt.Sprintf("request %d", n), fmt.Sprintf("reply %d", n))
	}
	b := &captureRouteFake{drivertest.New(drivertest.Config{Namespace: "test-B", PublicHistory: pub, ContextBytes: 65536, Models: []driver.Model{{Provider: "local", ID: "B"}}}), make(chan driver.Binding, 2)}
	f := setupWith(t, "testdata/handoff_pi.py", func(c *daemon.Config) {
		p, e := pi.New(pi.Config{Bin: c.Pi, AgentDir: c.AgentDir})
		if e != nil {
			t.Fatal(e)
		}
		c.Backends, e = driver.NewRegistry(driver.Instance{ID: "pi", Kind: "pi", Driver: p, Health: driver.Ready, Capabilities: driver.Capabilities{SetModel: true, SetThinking: true}}, driver.Instance{ID: "b", Kind: "fake", Driver: b, Health: driver.Ready})
		if e != nil {
			t.Fatal(e)
		}
		c.NoPlanUsage = true
		writeJSON(t, filepath.Join(c.AgentDir, "models.json"), map[string]any{"providers": map[string]any{"test": map[string]any{"models": []any{map[string]any{"id": "fixture-model", "contextWindow": 200000}}}}})
	})
	w := f.connect(t)
	w.call("client.enableFeatures", proto.ClientFeatures{Features: []string{"logicalSessionsV1", "modelRoutesV1"}}, nil)
	var preview proto.ModelsPreviewResult
	w.call("models.preview", map[string]string{"cwd": f.root}, &preview)
	routes := map[string]string{}
	for _, r := range preview.Routes {
		routes[r.BackendID] = r.RouteID
	}
	var open proto.SessionOpened
	w.call("session.new", map[string]string{"creationId": "pi-first", "cwd": f.root, "routeId": routes["pi"]}, &open)
	path := open.Session.File
	h := open.Session.Session
	meta := w.snapshot(h).Meta
	v := meta.SelectionVersion
	var binding driver.Binding
	for n := 1; n <= 18; n++ {
		id := fmt.Sprintf("pi-handoff-%d", n)
		instance := "b"
		if n <= 10 || n >= 16 {
			instance = "pi"
		}
		if n == 11 || n == 16 {
			var pick proto.SelectionResult
			w.call("session.selectRoute", map[string]any{"session": h, "routeId": routes[instance], "expectedSelectionVersion": v}, &pick)
			v = pick.SelectionVersion
		}
		var op proto.OperationStatus
		w.call("session.submit", map[string]any{"session": h, "routeId": routes[instance], "operationId": id, "intent": "next", "text": fmt.Sprintf("request %d", n), "expectedSelectionVersion": v}, &op)
		if op.State != "accepted" {
			t.Fatalf("turn %d: %+v", n, op)
		}
		if n == 11 {
			binding = <-b.opened
		}
		if n >= 11 && n <= 15 {
			if e := b.AppendAssistant(binding.Source().Key, op.NativeReceipt, fmt.Sprintf("a%d", n), fmt.Sprintf("reply %d", n)); e != nil {
				t.Fatal(e)
			}
			if e := b.Emit(binding, driver.Event{Kind: driver.TurnEnded, TurnID: op.NativeReceipt}); e != nil {
				t.Fatal(e)
			}
		}
		waitFor(t, 3*time.Second, fmt.Sprintf("terminal %d", n), func() bool {
			w.call("operations.get", map[string]string{"operationId": id}, &op)
			return op.State == "completed"
		})
	}
	w.call("session.open", map[string]string{"logicalId": meta.LogicalID}, &open)
	snap := w.until(h, 3*time.Second, func(s proto.Snapshot) bool { return len(s.Items) >= 36 })
	if len(snap.Items) != 36 {
		t.Fatal(len(snap.Items))
	}
	for n, i := range snap.Items {
		if n%2 == 0 && i.Text != fmt.Sprintf("request %d", n/2+1) {
			t.Fatalf("incorrect projected input %d", n)
		}
		if strings.Contains(i.Text, "Historical reference only;") {
			t.Fatal("wrapper in projection")
		}
	}
	raw, e := os.ReadFile(path)
	if e != nil || strings.Count(string(raw), "Historical reference only;") != 1 || starts(t, f.root) != 2 {
		t.Fatal("native resume/dispatch count", e, starts(t, f.root))
	}
}
