// Local, read-only WebSocket probes for rollback.sh, not an operator tool.
package main

import (
	"context"
	"encoding/json"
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

func assert(b bool, s string) {
	if !b {
		panic(s)
	}
}
func must(e error) {
	if e != nil {
		panic(e)
	}
}
func main() {
	r := os.Getenv("MOGU_E2E")
	state := os.Getenv("MOGU_STATE_DIR")
	assert(filepath.Dir(r) == "/tmp" && strings.HasPrefix(filepath.Base(r), "mogu-e2e.") && os.Getenv("HOME") == r+"/home" && state == r+"/state", "not the sandbox")
	e, err := endpoint.Read(state)
	must(err)
	assert(filepath.Dir(e.Socket) == state, "non-local endpoint")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	dial := func() *client.Client {
		c, err := client.DialLocal(ctx, e.URL, e.Token, e.Socket)
		must(err)
		go func() {
			for range c.Events() {
			}
		}()
		return c
	}
	p := dial()
	defer p.Close()
	if os.Args[1] == "old" {
		var rows proto.SessionsListResult
		must(p.Call(ctx, "sessions.list", proto.SessionsListParams{Cwd: r + "/proj"}, &rows))
		assert(len(rows.Sessions) == 1, "legacy scope not pure")
		var o proto.SessionOpened
		must(p.Call(ctx, "session.open", map[string]string{"file": rows.Sessions[0].File}, &o))
		var snap proto.Snapshot
		must(p.Call(ctx, "session.subscribe", map[string]string{"session": o.Session.Session}, &snap))
		for _, i := range snap.Items {
			if i.Text == "legacy request" {
				fmt.Println("old version read pure Pi copy")
				return
			}
		}
		panic("wrong history")
	}
	assert(os.Args[1] == "disabled" || os.Args[1] == "receipts", "unknown phase")
	both := []string{proto.FeatureLogicalSessions, proto.FeatureModelRoutes}
	var enabled proto.ClientFeatures
	must(p.Call(ctx, "client.enableFeatures", proto.ClientFeatures{Features: both}, &enabled))
	assert(slices.Contains(enabled.Features, proto.FeatureLogicalSessions) && slices.Contains(enabled.Features, proto.FeatureModelRoutes), "not negotiated")
	if os.Args[1] == "receipts" {
		out := json.NewEncoder(os.Stdout)
		for _, first := range []string{"cx", "pi"} {
			for n := 1; n <= 18; n++ {
				id := fmt.Sprintf("%s-turn-%d", first, n)
				var op proto.OperationStatus
				must(p.Call(ctx, "operations.get", map[string]string{"operationId": id}, &op))
				assert(op.OperationID == id && op.State == "completed" && op.LogicalID != "" && op.RouteID != "", "missing operation outcome")
				must(out.Encode(op))
			}
		}
		return
	}
	var want []struct{ ID string }
	b, err := os.ReadFile(r + "/hot.json")
	must(err)
	must(json.Unmarshal(b, &want))
	var rows proto.SessionsListResult
	must(p.Call(ctx, "sessions.list", proto.SessionsListParams{Cwd: r + "/proj"}, &rows))
	assert(len(rows.Sessions) == len(want) && len(want) == 2, "members leaked")
	for _, id := range want {
		assert(slices.ContainsFunc(rows.Sessions, func(s proto.SessionSummary) bool { return s.LogicalID == id.ID && s.Source == "mixed" && s.File == "" }), "lost mixed ownership")
		var o proto.SessionOpened
		must(p.Call(ctx, "session.open", map[string]string{"logicalId": id.ID}, &o))
		var s proto.Snapshot
		must(p.Call(ctx, "session.subscribe", map[string]string{"session": o.Session.Session}, &s))
		gap, readable := false, false
		for _, i := range s.Items {
			gap = gap || i.HistoryGap != ""
			readable = readable || (i.Source == "pi" && i.Role == "user" && i.Text != "")
		}
		assert(gap && readable, "disabled segment not represented as a gap alongside readable Pi")
	}
	legacy := dial()
	defer legacy.Close()
	var oldRows proto.SessionsListResult
	must(legacy.Call(ctx, "sessions.list", proto.SessionsListParams{Cwd: r + "/proj"}, &oldRows))
	assert(len(oldRows.Sessions) == 0, "legacy list revealed mixed members")
	n := 0
	must(filepath.WalkDir(os.Getenv("PI_CODING_AGENT_DIR")+"/sessions", func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && filepath.Ext(path) == ".jsonl" {
			n++
			err := legacy.Call(ctx, "session.open", map[string]string{"file": path}, nil)
			assert(err != nil && strings.Contains(err.Error(), "logical_session_required"), "legacy file alias not rejected for logical ownership")
		}
		return nil
	}))
	assert(n == 2, "wrong mixed Pi member count")
	fmt.Println("disabled Codex: both logical IDs retained, missing segments explicit, both Pi file aliases refused")
}
