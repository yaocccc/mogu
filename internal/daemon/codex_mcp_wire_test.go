//go:build linux

package daemon_test

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

// Read only the fake writer's private handoff. Never print the config on failure.
func codexMCP(t *testing.T, e edgeFixture, method string) (writerMCP, string) {
	t.Helper()
	path := filepath.Join(e.cxHome, "fixture-mcp-"+method+".json")
	st, err := os.Lstat(path)
	require.NoError(t, err)
	require.That(t, st.Mode() == 0600, "expected private MCP handoff")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var servers map[string]struct {
		URL     string
		Headers map[string]string `json:"http_headers"`
		Tools   []string          `json:"enabled_tools"`
		Timeout float64           `json:"tool_timeout_sec"`
	}
	require.That(t, json.Unmarshal(data, &servers) == nil, "invalid MCP config")
	require.That(t, len(servers) == 1, "thread/"+method+": expected exactly one configured MCP server, got", len(servers))
	for name, spec := range servers {
		suffix, prefixed := strings.CutPrefix(name, "mogu_")
		require.That(t, name == "mogu" || prefixed && suffix != "", "unexpected MCP server name")
		token, bearer := strings.CutPrefix(spec.Headers["Authorization"], "Bearer ")
		u, err := url.Parse(spec.URL)
		require.That(t, err == nil && u.Scheme == "http" && u.Hostname() == "127.0.0.1" && u.Port() != "" && u.User == nil, "expected loopback MCP endpoint")
		require.That(t, bearer && token != "" && !strings.Contains(spec.URL, token), "invalid MCP writer grant")
		require.That(t, slices.Equal(spec.Tools, []string{"ask_question"}) && spec.Timeout > 0, "invalid MCP tools or timeout")
		return writerMCP{endpoint: spec.URL, token: token}, name
	}
	return writerMCP{}, ""
}

func TestCodexMCPAskQuestion(t *testing.T) {
	for _, tc := range []struct{ name, mode string }{
		{"accepted", "approval"}, {"declined", "approval"}, {"resume", "direct"},
		{"abort", "direct"}, {"wrong_server", "other"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := queueEdgeFixture(t)
			w := e.w
			config := filepath.Join(e.cxHome, "fixture.json")
			writeJSON(t, config, map[string]string{"mcp": "capture"})
			h := e.newEdgeSession(e.cx, "fresh").Session
			m := w.snapshot(h).Meta
			grant, server := codexMCP(t, e, "start")
			turns := 1
			if tc.name == "resume" {
				e.submitCompleted(t, h, e.cx, "seed", "first turn", m.SelectionVersion)
				w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: h}, nil)
				turns++
			}
			writeJSON(t, config, map[string]string{"mcp": tc.mode})
			e.submit(h, e.cx, "ask", "ask me", m.SelectionVersion, "accepted")
			if tc.name == "resume" {
				old := grant
				grant, server = codexMCP(t, e, "resume")
				old.unauthorized(t, grant.endpoint)
			}
			if tc.mode == "other" {
				server = "other"
			}
			waitCall := func(id string) string {
				t.Helper()
				w.until(h, 3*time.Second, func(s proto.Snapshot) bool {
					return slices.ContainsFunc(s.Items, func(item view.Item) bool {
						return item.Running && item.ToolName == server+"/ask_question"
					})
				})
				turn := e.op(id).NativeReceipt
				require.That(t, turn != "", "missing native turn")
				return turn
			}
			turn := waitCall("ask")
			require.That(t, e.cxCount(t, "unexpected-mcp-config") == 0, "MCP config outside writer acquisition")
			for _, file := range []string{"fixture-counts.jsonl", filepath.Join("fixture-threads", m.NativeID+".json")} {
				raw, err := os.ReadFile(filepath.Join(e.cxHome, file))
				require.NoError(t, err)
				require.That(t, !strings.Contains(string(raw), grant.token), "MCP credential leaked into native history or counters")
			}
			cs := grant.connect(t)
			const args = `[{"question":"Color?","options":["red","blue"]}]`
			metadata := func(thread, call, turn string) map[string]any {
				return map[string]any{"threadId": thread, "callId": call, "x-codex-turn-metadata": map[string]any{"turn_id": turn}}
			}
			meta := metadata(m.NativeID, "call_ask", turn)
			reject := func(meta map[string]any, questions string) {
				t.Helper()
				got := waitAsk(t, askMCP(t.Context(), cs, meta, questions))
				require.That(t, got.err == nil && got.result.IsError, "unexpectedly admitted MCP call")
			}
			if tc.mode == "approval" {
				d := w.singleRouteDialog(h, 3*time.Second)
				require.That(t, d.Method == "confirm" && d.TrustDirectory == "" && d.Questionnaire == nil, "expected separate one-time MCP approval")
				waitFor(t, 3*time.Second, "reject stale and mismatched approvals", func() bool { return e.cxCount(t, "mcp-rejected") == 3 })
				reject(meta, args) // unanswered approval cannot open a questionnaire
				p := proto.DialogResponse{Session: h, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, TrustDirectory: true}
				w.fails(proto.CodeBadRequest, proto.MethodSessionDialog, p)
				p.TrustDirectory, p.Confirmed = false, new(tc.name == "accepted")
				w.call(proto.MethodSessionDialog, p, nil)
				waitFor(t, 3*time.Second, "exact MCP elicitation reply", func() bool { return e.cxCount(t, "mcp-"+tc.name) == 1 })
			}
			if tc.name == "declined" || tc.mode == "other" {
				reject(meta, args)
				return
			}
			if tc.name == "accepted" {
				reject(nil, args)
				reject(meta, `[{"question":"Color?","options":["red","blue"],"multiSelect":false}]`)
				reject(metadata("another", "call_ask", turn), args)
				reject(metadata(m.NativeID, "another", turn), args)
				reject(metadata(m.NativeID, "call_ask", "previous"), args)
				reject(map[string]any{"threadId": m.NativeID, "callId": "call_ask"}, args)
				reject(map[string]any{"threadId": m.NativeID, "callId": "call_ask", "x-codex-turn-metadata": turn}, args)
				reject(meta, `[{"question":"Something else?"}]`)
			}
			done := askMCP(t.Context(), cs, meta, args)
			d := w.singleRouteDialog(h, 3*time.Second)
			require.That(t, d.Method == "select" && d.Questionnaire != nil && strings.Contains(d.Message, "Color?"), "missing MCP question")
			w.call(proto.MethodSessionDialog, proto.DialogResponse{Session: h, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, Value: new("blue")}, nil)
			send := reviewQuestion(t, w, h, "blue")
			select {
			case <-done:
				t.Fatal("MCP returned an unconfirmed answer")
			default:
			}
			if tc.name == "abort" {
				w.call(proto.MethodSessionAbort, proto.SessionRef{Session: h}, nil)
				got := waitAsk(t, done)
				require.That(t, got.err != nil || got.result.IsError, "abort released an answer")
				w.until(h, 3*time.Second, func(s proto.Snapshot) bool { return !s.Meta.Busy && len(s.Meta.Dialogs) == 0 })
			} else {
				w.call(proto.MethodSessionDialog, send, nil)
				checkAsk(t, done, `{"answers":["blue"],"cancelled":false}`)
				reject(meta, args) // one native item cannot collect a second answer
			}
			w.fails(proto.CodeNotFound, proto.MethodSessionDialog, send)
			if tc.name == "abort" {
				// A new turn can reuse the exact call ID and arguments. Replaying
				// the first turn's HTTP request must not claim its successor.
				e.submit(h, e.cx, "again", "ask again", m.SelectionVersion, "accepted")
				turns++
				require.That(t, waitCall("again") != turn, "reused turn id")
				reject(meta, args)
			}
			require.That(t, e.cxCount(t, "turn/start") == turns && e.cxCount(t, "turn/steer") == 0, "MCP response sent as user input")
		})
	}
}
