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
	// Each crossing must allocate a distinct native session. On restart,
	// recover those identities solely from receipts, then check each history.
	verify := func(cold bool) {
		seen := map[string]bool{}
		for i := range 31 {
			var creation proto.OperationStatus
			call("operations.get", proto.OperationRef{OperationID: creationID(i)}, &creation)
			current := creation.LogicalID
			var op proto.OperationStatus
			call("operations.get", proto.OperationRef{OperationID: turnID(i)}, &op)
			if op.State != "completed" || op.LogicalID != current {
				panic("unexpected native operation receipt")
			}
			if current == "" || seen[current] {
				panic("duplicated native session")
			}
			seen[current] = true
			var opened proto.SessionOpened
			call("session.open", proto.SessionOpenParams{LogicalID: current}, &opened)
			var snap proto.Snapshot
			for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
				snap = proto.Snapshot{}
				call("session.subscribe", proto.SessionRef{Session: opened.Session.Session, MaxBytes: 64 << 10, ToolDisplay: true}, &snap)
				if cold || len(snap.Items) >= 2 || time.Now().After(deadline) {
					break
				}
			}
			if snap.Meta.LogicalID != current || snap.Meta.NativeID == "" || snap.Meta.ParentLogicalID != "" || cold && snap.Meta.Phase != proto.PhaseCold {
				panic("changed session identity or acquired a writer on cold read")
			}
			checkPair(i, snap)
		}
		var page proto.SessionsListResult
		call("sessions.list", proto.SessionsListParams{Cwd: root + "/proj"}, &page)
		if len(page.Sessions) != len(seen) || page.Next != "" {
			panic("missing independent sessions")
		}
		for _, row := range page.Sessions {
			if !seen[row.LogicalID] {
				panic("unrecognized or duplicate session")
			}
			delete(seen, row.LogicalID)
		}
	}
	if len(os.Args) == 2 && os.Args[1] == "cold" {
		start := time.Now()
		verify(true)
		fmt.Printf("Cold receipt lookup, open, subscribe and list for 31 native sessions took %d ns\n", time.Since(start).Nanoseconds())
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
	call("session.new", proto.SessionNewParams{CreationID: creationID(0), Cwd: root + "/proj", RouteID: r[0]}, &opened)
	h := opened.Session.Session
	v := opened.Session.SelectionVersion
	selectRoute := func(i int) {
		var s proto.SelectionResult
		call("session.selectRoute", map[string]any{"session": h, "expectedSelectionVersion": v, "routeId": r[i]}, &s)
		v = s.SelectionVersion
	}
	start := time.Now()
	for range 100 {
		selectRoute(0)
	}
	selected := time.Since(start)
	start = time.Now()
	for i := range 31 {
		n := i % 2
		id := turnID(i)
		text := id
		if i > 0 {
			targetBackend, _ := owner(i)
			var draft proto.SessionHandoffResult
			call(proto.MethodSessionHandoff, proto.SessionHandoffParams{Session: h, TargetBackend: targetBackend}, &draft)
			call("session.new", proto.SessionNewParams{CreationID: creationID(i), Cwd: draft.Cwd, RouteID: r[n]}, &opened)
			h, v = opened.Session.Session, opened.Session.SelectionVersion
			text = draft.Text + id
		}
		var op proto.OperationStatus
		call("session.submit", proto.SubmitParams{Session: h, LocalRoute: true, OperationID: id, RouteID: r[n], ExpectedSelectionVersion: &v, Intent: "next", Text: text}, &op)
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
	verify(false)
	fmt.Printf("100 selections took %d ns. 31 terminal turns with 30 explicit handoffs took %d ns. Verified 31 independent sessions.\n", selected.Nanoseconds(), dispatched.Nanoseconds())
}

func creationID(i int) string { return fmt.Sprintf("scale-%02d", i) }
func turnID(i int) string     { return fmt.Sprintf("scale-turn-%02d", i) }

func owner(i int) (string, string) {
	if i%2 == 0 {
		return "pi", "Fixture prompt completed"
	}
	return "cx", "fixture answer"
}

func checkPair(i int, snap proto.Snapshot) {
	source, answer := owner(i)
	if snap.Meta.Source != source || len(snap.Items) != 2 || snap.Items[0].Role != "user" || snap.Items[1].Role != "assistant" || snap.Items[1].Text != answer {
		panic(fmt.Sprintf("wrong native history at turn %d", i))
	}
	body := snap.Items[0].Text
	if i == 0 {
		if body != turnID(0) {
			panic("first turn had unexpected history")
		}
		return
	}
	if !strings.HasPrefix(body, "# Conversation Handoff\n") || strings.Count(body, "# Conversation Handoff") != 1 {
		panic("missing or nested handoff")
	}
	_, body, ok := strings.Cut(body, "## Previous Conversation\n\n")
	if !ok {
		panic("missing conversation section")
	}
	for prior := range i {
		_, reply := owner(prior)
		body, ok = strings.CutPrefix(body, "### User\n\n"+turnID(prior)+"\n\n### Assistant\n\n"+reply+"\n\n")
		if !ok {
			panic(fmt.Sprintf("lost prior pair %d in turn %d", prior, i))
		}
	}
	if body != "## Current Request\n\n"+turnID(i) {
		panic("wrong current request")
	}
}
