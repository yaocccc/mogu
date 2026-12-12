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
	var want []struct {
		ID, NativeID, Source string
		Items                []string
	}
	b, err := os.ReadFile(r + "/hot.json")
	must(err)
	must(json.Unmarshal(b, &want))
	assert(len(want) == 6, "expected six independent sessions")
	if os.Args[1] == "receipts" {
		out := json.NewEncoder(os.Stdout)
		for journey, first := range []string{"cx", "pi"} {
			sessions := want[journey*3 : journey*3+3]
			current := 0
			for n := 1; n <= 18; n++ {
				id := fmt.Sprintf("%s-turn-%d", first, n)
				var op proto.OperationStatus
				must(p.Call(ctx, "operations.get", map[string]string{"operationId": id}, &op))
				assert(op.OperationID == id && op.State == "completed" && op.LogicalID != "" && op.RouteID != "", "missing operation outcome")
				assert(op.LogicalID == sessions[current].ID, "wrong receipt origin")
				if n == 11 || n == 16 {
					current++
					assert(op.TargetLogicalID == sessions[current].ID, "incorrect receipt destination")
				} else {
					assert(op.TargetLogicalID == "", "unexpected redirection")
				}
				must(out.Encode(op))
			}
		}
		return
	}
	var rows proto.SessionsListResult
	must(p.Call(ctx, "sessions.list", proto.SessionsListParams{Cwd: r + "/proj"}, &rows))
	assert(len(rows.Sessions) == len(want), "disabled backend changed the list")
	piFiles := map[string]string{}
	for _, saved := range want {
		i := slices.IndexFunc(rows.Sessions, func(row proto.SessionSummary) bool { return row.LogicalID == saved.ID })
		assert(i >= 0, "lost session")
		row := rows.Sessions[i]
		assert(row.NativeID == saved.NativeID && row.Source == saved.Source && row.ParentLogicalID == "", "native ownership changed")
		var o proto.SessionOpened
		must(p.Call(ctx, "session.open", map[string]string{"logicalId": saved.ID}, &o))
		var s proto.Snapshot
		assert(o.Session.LogicalID == saved.ID && o.Session.Source == saved.Source, "wrong handle identity")
		err := p.Call(ctx, "session.subscribe", map[string]string{"session": o.Session.Session}, &s)
		if saved.Source == "cx" {
			problem, ok := err.(*proto.Error)
			assert(row.Availability == "disabled" && o.Session.ReadOnly && row.File == "" && ok && problem.Code == proto.CodeUnavailable && problem.Reason == "disabled", "disabled Codex exposed readable history")
			continue
		}
		must(err)
		assert(saved.Source == "pi" && row.Availability == "available" && row.File != "" && len(s.Items) == len(saved.Items), "Pi history missing")
		for j, item := range s.Items {
			assert(item.HistoryGap == "" && item.SegmentID == "" && item.Text == saved.Items[j], "Pi history changed")
		}
		piFiles[row.File] = o.Session.Session
	}
	legacy := dial()
	defer legacy.Close()
	var oldRows proto.SessionsListResult
	must(legacy.Call(ctx, "sessions.list", proto.SessionsListParams{Cwd: r + "/proj"}, &oldRows))
	assert(len(piFiles) == 3 && len(oldRows.Sessions) == 3, "wrong number of confirmed Pi files")
	for _, row := range oldRows.Sessions {
		assert(piFiles[row.File] != "", "legacy list exposed another backend")
		var opened proto.SessionOpened
		must(legacy.Call(ctx, "session.open", map[string]string{"file": row.File}, &opened))
		assert(opened.Session.Session == piFiles[row.File], "legacy alias did not join the same native session")
		delete(piFiles, row.File)
	}
	fmt.Println("disabled Codex retained three read-only identities and all three Pi histories remained independently readable")
}
