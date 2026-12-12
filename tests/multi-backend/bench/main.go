// Workload client for native.sh; it refuses non-sandbox discovery.
package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/endpoint"
	"github.com/yaocccc/mogu/internal/proto"
)

func must(err error) {
	if err != nil {
		panic(err)
	}
}
func main() {
	root := os.Getenv("MOGU_E2E")
	if filepath.Dir(root) != "/tmp" || !strings.HasPrefix(filepath.Base(root), "mogu-e2e.") || os.Getenv("HOME") != root+"/home" || os.Getenv("CODEX_HOME") != root+"/codex" || os.Getenv("MOGU_STATE_DIR") != root+"/state" {
		panic("not the scale sandbox")
	}
	e, err := endpoint.Read(root + "/state")
	must(err)
	if filepath.Dir(e.Socket) != root+"/state" {
		panic("not the sandbox socket")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	c, err := client.DialLocal(ctx, e.URL, e.Token, e.Socket)
	must(err)
	defer c.Close()
	go func() {
		for range c.Events() {
		}
	}()
	call := func(method string, arg, result any) {
		if err := c.Call(ctx, method, arg, result); err != nil {
			panic(fmt.Sprintf("%s: %v", method, err))
		}
	}
	var enabled proto.ClientFeatures
	call("client.enableFeatures", proto.ClientFeatures{Features: []string{proto.FeatureLogicalSessions, proto.FeatureModelRoutes}}, &enabled)
	if !slices.Contains(enabled.Features, proto.FeatureModelRoutes) {
		panic("routes unavailable")
	}
	if len(os.Args) == 2 && os.Args[1] == "cold" {
		var op proto.OperationStatus
		call("operations.get", proto.OperationRef{OperationID: "scale"}, &op)
		if op.LogicalID == "" {
			panic("missing durable creation identity")
		}
		var opened proto.SessionOpened
		var snap proto.Snapshot
		start := time.Now()
		call("session.open", proto.SessionOpenParams{LogicalID: op.LogicalID}, &opened)
		call("session.subscribe", proto.SessionRef{Session: opened.Session.Session}, &snap)
		took := time.Since(start)
		if opened.Session.LogicalID != op.LogicalID || snap.Meta.Phase != proto.PhaseCold {
			panic("cold projection changed identity or acquired a writer")
		}
		checkPairs(snap)
		fmt.Printf("cold mixed open + subscribe: %d ns, 31 ordered pairs\n", took.Nanoseconds())
		return
	}
	var p proto.ModelsPreviewResult
	call("models.preview", map[string]string{"cwd": root + "/proj"}, &p)
	var r [2]string
	for _, m := range p.Routes {
		if m.BackendID == "pi" && m.Model == "fixture-model" {
			r[0] = m.RouteID
		}
		if m.BackendID == "cx" && m.Model == "codex-fixture" {
			r[1] = m.RouteID
		}
	}
	if r[0] == "" || r[1] == "" {
		panic("expected both fixture routes")
	}
	var opened proto.SessionOpened
	call("session.new", proto.SessionNewParams{CreationID: "scale", Cwd: root + "/proj", RouteID: r[0]}, &opened)
	h := opened.Session.Session
	v := opened.Session.SelectionVersion
	selectRoute := func(i int) {
		var s proto.SelectionResult
		call("session.selectRoute", map[string]any{"session": h, "expectedSelectionVersion": v, "routeId": r[i]}, &s)
		v = s.SelectionVersion
	}
	start := time.Now()
	for i := range 100 {
		selectRoute((i + 1) % 2)
	}
	selected := time.Since(start)
	start = time.Now()
	for i := range 31 {
		n := i % 2
		if i > 0 {
			selectRoute(n)
		}
		id := fmt.Sprintf("scale-turn-%02d", i)
		var op proto.OperationStatus
		call("session.submit", proto.SubmitParams{Session: h, OperationID: id, RouteID: r[n], ExpectedSelectionVersion: &v, Intent: "next", Text: id}, &op)
		for op.State != "completed" {
			if !slices.Contains([]string{"accepted", "queued", "send_attempting"}, op.State) {
				panic(fmt.Sprintf("turn %d: %s/%s", i, op.State, op.Reason))
			}
			call("operations.get", proto.OperationRef{OperationID: id}, &op)
			if op.State != "completed" {
				time.Sleep(10 * time.Millisecond)
			}
		}
	}
	dispatched := time.Since(start)
	var snap proto.Snapshot
	call("session.open", proto.SessionOpenParams{LogicalID: opened.Session.LogicalID}, &opened)
	call("session.subscribe", proto.SessionRef{Session: h}, &snap)
	if opened.Session.Session != h || len(snap.Items) != 62 {
		panic("timeline changed identity or lost items")
	}
	checkPairs(snap)
	fmt.Printf("100 selections: %d ns; 31 terminal turns including 30 handoffs: %d ns; stable handle and 31 ordered pairs\n", selected.Nanoseconds(), dispatched.Nanoseconds())
}

func checkPairs(snap proto.Snapshot) {
	if len(snap.Items) != 62 {
		panic("wrong number of projected items")
	}
	for i := range 31 {
		expected := "Fixture prompt completed"
		if i%2 != 0 {
			expected = "fixture answer"
		}
		if snap.Items[2*i].Text != fmt.Sprintf("scale-turn-%02d", i) || snap.Items[2*i+1].Text != expected {
			panic(fmt.Sprintf("wrong native history at turn %d", i))
		}
	}
}
