// Local, read-only WebSocket probes for rollback.sh, not an operator tool.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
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

// Only rollback.sh's pinned pre-v2 binary reads this separate, pure Pi copy.
// Never retry a v2 connection with this protocol.
func checkOldCopy(ctx context.Context, e proto.Endpoint, root string) {
	assert(os.Getenv("PI_CODING_AGENT_DIR") == root+"/revert-agent", "not the rollback copy")
	c, _, err := websocket.Dial(ctx, "ws://localhost/ws", &websocket.DialOptions{
		HTTPClient: endpoint.UnixClient(e.Socket),
		HTTPHeader: http.Header{"Authorization": {"Bearer " + e.Token}},
	})
	must(err)
	defer c.CloseNow()
	call := func(id uint64, method string, params map[string]string, out any) {
		must(wsjson.Write(ctx, c, map[string]any{"id": id, "method": method, "params": params}))
		for {
			var f proto.Frame
			must(wsjson.Read(ctx, c, &f))
			if f.ID == id {
				assert(f.Error == nil, method+" failed")
				must(json.Unmarshal(f.Result, out))
				return
			}
		}
	}
	var rows proto.SessionsListResult
	call(1, "sessions.list", map[string]string{"cwd": root + "/proj"}, &rows)
	assert(len(rows.Sessions) == 1 && rows.Sessions[0].File != "", "rollback scope not pure")
	var o proto.SessionOpened
	call(2, "session.open", map[string]string{"file": rows.Sessions[0].File}, &o)
	var snap proto.Snapshot
	call(3, "session.subscribe", map[string]string{"session": o.Session.Session}, &snap)
	for _, i := range snap.Items {
		if i.Text == "pi-only-request" {
			fmt.Println("old version read pure Pi copy")
			return
		}
	}
	panic("wrong history")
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
	if os.Args[1] == "old" {
		checkOldCopy(ctx, e, r)
		return
	}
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
	assert(os.Args[1] == "disabled" || os.Args[1] == "receipts", "unknown phase")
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
		var raw json.RawMessage
		assert(o.Session.LogicalID == saved.ID && o.Session.Source == saved.Source, "wrong handle identity")
		err := p.Call(ctx, "session.subscribe", proto.SessionRef{Session: o.Session.Session, MaxBytes: 64 << 10, ToolDisplay: true}, &raw)
		if saved.Source == "cx" {
			problem, ok := err.(*proto.Error)
			assert(row.Availability == "disabled" && o.Session.ReadOnly && row.File == "" && ok && problem.Code == proto.CodeUnavailable && problem.Reason == "disabled", "disabled Codex exposed readable history")
			continue
		}
		must(err)
		var fields struct {
			Items []map[string]json.RawMessage `json:"items"`
		}
		must(json.Unmarshal(raw, &fields))
		for _, item := range fields.Items {
			assert(item["segmentId"] == nil && item["historyGap"] == nil, "unexpected segmented Pi history")
		}
		var s proto.Snapshot
		must(json.Unmarshal(raw, &s))
		assert(saved.Source == "pi" && row.Availability == "available" && row.File != "" && len(s.Items) == len(saved.Items), "Pi history missing")
		for j, item := range s.Items {
			assert(item.Text == saved.Items[j], "Pi history changed")
		}
		piFiles[row.File] = o.Session.Session
	}
	second := dial()
	defer second.Close()
	var again proto.SessionsListResult
	must(second.Call(ctx, "sessions.list", proto.SessionsListParams{Cwd: r + "/proj"}, &again))
	assert(len(piFiles) == 3 && len(again.Sessions) == len(want), "wrong number of native sessions")
	for _, row := range again.Sessions {
		if row.Source == "cx" {
			assert(row.Availability == "disabled" && row.File == "", "disabled backend exposed a file")
			continue
		}
		assert(row.Source == "pi" && piFiles[row.File] != "", "unknown Pi file")
		var opened proto.SessionOpened
		// Independent file selection must resolve to the same logical session.
		must(second.Call(ctx, "session.open", proto.SessionOpenParams{File: row.File}, &opened))
		assert(opened.Session.LogicalID == row.LogicalID && opened.Session.Session == piFiles[row.File], "file selected a different native session")
		delete(piFiles, row.File)
	}
	assert(len(piFiles) == 0, "missing Pi file on second client")
	fmt.Println("disabled Codex retained three read-only identities and all three Pi histories remained independently readable")
}
