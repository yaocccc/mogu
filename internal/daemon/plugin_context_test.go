package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/plugin"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

const contextEntries = `{"entries":[
	{"id":"system","type":"message","message":{"role":"system","content":"private prompt","toolsAdded":[{"name":"find","description":"Search files","parameters":{"private_schema":true}}]}},
	{"id":"user","parentId":"system","type":"message","message":{"role":"user","content":"private user"}},
	{"id":"side","type":"message","message":{"role":"system","content":"private side"}}
],"leafId":"user"}`

func pluginContextFixture(t *testing.T) (*handle, func(plugin.SnapshotSource, string, func()) json.RawMessage) {
	t.Helper()
	s := &Server{ctx: t.Context()}
	p := &peer{ctx: t.Context()}
	h := &handle{s: s, id: "h", file: "private.jsonl", phase: proto.PhaseCold, jobs: make(chan func()),
		subs: map[*peer]*transcriptWindow{p: {}}}
	s.handles = map[string]*handle{h.id: h}
	// Cold previews adopt the validated header after loading the branch.
	require.NoError(t, h.state.LoadEntries([]byte(contextEntries)))
	h.state.ID, h.state.File = "native", h.file
	h.snapshot.Revision = 1
	h.snapshot.Meta.SessionInfo = proto.SessionInfo{Session: h.id, NativeID: h.state.ID, File: h.file, Phase: h.phase, SelectedRoute: "codex"}
	h.snapshot.Items = h.state.Items
	read := s.pluginReader(p, proto.PluginRunParams{Session: h.id, BindingEpoch: new(uint64)})
	return h, func(source plugin.SnapshotSource, want string, change func()) json.RawMessage {
		t.Helper()
		var raw json.RawMessage
		var code string
		done := make(chan struct{})
		go func() {
			raw, code = read(t.Context(), "demo", source)
			close(done)
		}()
		for {
			select {
			case job := <-h.jobs:
				job()
				if change != nil {
					change()
					change = nil
				}
			case <-done:
				require.That(t, code == want && (raw == nil) == (want != ""), "unexpected snapshot result", code, len(raw))
				return raw
			}
		}
	}
}

func TestPluginSessionContextColdPrefix(t *testing.T) {
	h, read := pluginContextFixture(t)
	h.s.cfg.AgentDir = t.TempDir()
	path := filepath.Join(t.TempDir(), "preview.jsonl")
	h.file, h.state.File, h.snapshot.Meta.File = path, path, path
	const body = `{"type":"session","id":"native"}
{"type":"message","id":"u","message":{"role":"user","content":"saved"}}
`
	for _, tail := range []string{`{"type":"session","id":"other"}`, `{"type":"message"`, ""} {
		require.NoError(t, os.WriteFile(path, []byte(body+tail), 0600))
		require.NoError(t, h.preview())
		h.snapshot.Items = h.state.Items
		var got sessionStats
		require.NoError(t, json.Unmarshal(read(plugin.SnapshotContext, "", nil), &got))
		require.That(t, got.Partial == (tail != "") && got.Recorded == nil && got.Groups["user"].Count == 1)
	}
}

func TestPluginSessionContext(t *testing.T) {
	h, read := pluginContextFixture(t)
	read(plugin.SnapshotExtension, "not_live", nil)
	for _, phase := range []proto.Phase{proto.PhaseCold, proto.PhaseLive} {
		if phase == proto.PhaseLive {
			h.phase, h.snapshot.Meta.Phase, h.client = phase, phase, new(rpc.Client)
			state := []byte(`{"sessionId":"native","sessionFile":"private.jsonl"}`)
			fresh, err := h.state.SnapshotPreparation().Prepare(state, []byte(strings.Replace(contextEntries, "Search files", "New search", 1)), nil)
			require.NoError(t, err)
			h.state.ApplySnapshot(fresh)
			h.snapshot.Items = h.state.Items
		}
		raw := read(plugin.SnapshotContext, "", nil)
		var got sessionStats
		require.NoError(t, json.Unmarshal(raw, &got))
		require.That(t, got.Driver == "pi" && got.Phase == phase && got.Groups["user"].Count == 1 && len(got.Tools) == 0 && !got.Partial)
		r := got.Recorded
		require.That(t, r != nil && len(r.Tools) == 1 && r.Tools[0].Name == "find" && r.Tools[0].Tokens > 0 && r.Categories["tools"] == r.Tools[0].Tokens && r.Categories["calls"] == 0)
		require.That(t, r.Tools[0].Description == map[proto.Phase]string{proto.PhaseCold: "Search files", proto.PhaseLive: "New search"}[phase])
		require.That(t, !bytes.Contains(raw, []byte("private")))
		legacy := read(plugin.SnapshotSession, "", nil)
		got.Recorded = nil
		want, err := json.Marshal(got)
		require.NoError(t, err)
		require.That(t, bytes.Equal(legacy, want), "session grant changed", string(legacy))
	}
}

func livePluginContextFixture(t *testing.T) (*handle, func(plugin.SnapshotSource, string, func()) json.RawMessage) {
	t.Helper()
	h, read := pluginContextFixture(t)
	for p := range h.subs {
		p.out, h.subs[p] = make(chan outgoing, 32), nil
	}
	h.phase, h.client = proto.PhaseLive, new(rpc.Client)
	// Hold the query slots: events can request reads but never use the stub client.
	h.refreshing, h.ctxStats.client = 1, h.client
	h.publish()
	return h, read
}

func TestPluginSessionPiStream(t *testing.T) {
	h, read := livePluginContextFixture(t)
	partial := func(stage string) {
		t.Helper()
		raw := read(plugin.SnapshotContext, "", nil)
		require.That(t, bytes.Contains(raw, []byte(`"partial":true`)) && !bytes.Contains(raw, []byte(`"recorded"`)), stage)
		require.That(t, bytes.Equal(raw, read(plugin.SnapshotSession, "", nil)), stage)
	}

	rev := h.rev
	old, err := h.state.SnapshotPreparation().Prepare(nil, []byte(contextEntries), nil)
	require.NoError(t, err)
	h.apply([]rpc.Event{{Data: []byte(`{"type":"agent_start"}`)}})
	partial("run started")
	h.apply([]rpc.Event{
		{Data: []byte(`{"type":"message_end","message":{"role":"system","content":"transient private prompt"}}`)},
		{Data: []byte(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"answer"}}`)},
	})
	require.That(t, h.state.RecordedContext() != nil, "test needs a cached branch")
	partial("streaming")
	h.finishRefresh(1, h.client, rev, snapshotResult{prepared: old})
	require.That(t, h.piHistoryGap, "overtaken refresh cleared the history gap")
	partial("overtaken refresh")

	// A full read can complete during the run. Even if it already contains
	// the reply, settlement must still fence the next read.
	h.apply([]rpc.Event{{Data: []byte(`{"type":"message_end","message":{"role":"assistant","content":"answer"}}`)}})
	entries := strings.Replace(contextEntries, `],"leafId":"user"`, `,
		{"id":"reply","parentId":"user","type":"message","message":{"role":"assistant","content":"answer"}}
	],"leafId":"reply"`, 1)
	full, err := h.state.SnapshotPreparation().Prepare(nil, []byte(entries), nil)
	require.NoError(t, err)
	h.refreshing, h.refreshAgain = 2, false
	h.finishRefresh(2, h.client, h.rev, snapshotResult{prepared: full})
	partial("full read during run")

	h.refreshing = 3
	h.apply([]rpc.Event{{Data: []byte(`{"type":"agent_settled"}`)}})
	require.That(t, !h.runActive() && h.refreshAgain)
	partial("settled before confirmation")
	h.refreshAgain = false // deliver the requested refresh manually
	h.finishRefresh(3, h.client, h.rev, snapshotResult{err: errors.New("history unavailable")})
	partial("failed refresh")

	h.refreshing = 4
	h.finishRefresh(4, new(rpc.Client), h.rev, snapshotResult{prepared: full})
	h.finishRefresh(3, h.client, h.rev, snapshotResult{prepared: full})
	partial("foreign or late refresh")
	// Pi need not persist the transient system message. Its presence in the
	// live overlay must not invalidate an otherwise confirmed branch.
	entries = strings.Replace(entries, "Search files", "Updated search", 1)
	confirmed, err := h.state.SnapshotPreparation().Prepare(nil, []byte(entries), nil)
	require.NoError(t, err)
	h.finishRefresh(4, h.client, h.rev, snapshotResult{prepared: confirmed})
	var got sessionStats
	require.NoError(t, json.Unmarshal(read(plugin.SnapshotContext, "", nil), &got))
	require.That(t, !got.Partial && got.Recorded != nil && len(got.Recorded.Tools) == 1 && got.Recorded.Tools[0].Description == "Updated search")
	require.That(t, got.Groups["assistant"].Count == 1)
	require.That(t, !bytes.Contains(read(plugin.SnapshotSession, "", nil), []byte(`"recorded"`)))

	read(plugin.SnapshotContext, "unavailable", func() { clear(h.subs) })
	read(plugin.SnapshotSession, "unavailable", nil)
}

func TestPluginSessionPiHistoryEvents(t *testing.T) {
	for _, event := range []string{
		`{"type":"entry_appended"}`,
		`{"type":"message_start","message":{"role":"assistant"}}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"a"}}`,
		`{"type":"message_end","message":{"role":"user","content":"next"}}`,
		`{"type":"tool_execution_start","toolCallId":"t","toolName":"find"}`,
		`{"type":"tool_execution_update","toolCallId":"t","toolName":"find"}`,
		`{"type":"tool_execution_end","toolCallId":"t","toolName":"find"}`,
		`{"type":"compaction_start"}`,
		`{"type":"compaction_end"}`,
	} {
		h, read := livePluginContextFixture(t)
		// Even an append without a visible patch must fence an in-flight read.
		read(plugin.SnapshotContext, "unavailable", func() {
			h.apply([]rpc.Event{{Data: []byte(event)}})
		})
		raw := read(plugin.SnapshotContext, "", nil)
		require.That(t, bytes.Contains(raw, []byte(`"partial":true`)) && bytes.Equal(raw, read(plugin.SnapshotSession, "", nil)), event)
	}

	h, read := livePluginContextFixture(t)
	h.apply([]rpc.Event{
		{Data: []byte(`{"type":"extension_ui_request","method":"setStatus","statusKey":"test","statusText":"ready"}`)},
		{Data: []byte(`{"type":"queue_update","steering":["queued"]}`)},
		{Data: []byte(`{"type":"session_info_changed","name":"rename"}`)},
		{Data: []byte(`{"type":"thinking_level_changed","level":"medium"}`)},
		{Data: []byte(`{"type":"tool_execution_update","parentToolCallId":"outer","toolCallId":"nested"}`)},
	})
	var got sessionStats
	require.NoError(t, json.Unmarshal(read(plugin.SnapshotContext, "", nil), &got))
	require.That(t, !got.Partial && got.Recorded != nil, "non-transcript events invalidated the branch")
}

func TestPluginSessionContextPrivateNames(t *testing.T) {
	h, read := pluginContextFixture(t)
	// Names hidden from the declaration list must not reappear as observed
	// usage or model labels.
	require.NoError(t, h.state.LoadEntries([]byte(`{"entries":[{"id":"s","type":"message","message":{"role":"system","toolsAdded":[
		{"name":"ghp_12345678"},{"name":"sk-123456789"},{"name":"find","description":"Connect to 10.23.45.67:8443"},
		{"name":"grep","description":"Never logs tokens; v1.2.3 via [::1]:80"},{"name":"ls","description":"Lists entries. Does not print tokens."}]}}]}`)))
	h.snapshot.Items = []view.Item{{Role: "tool", ToolName: "ghp_12345678", EstimatedTokens: 1}, {Role: "tool", ToolName: "sk-123456789", EstimatedTokens: 1}, {Role: "tool", ToolName: "ls", EstimatedTokens: 1}}
	for _, model := range []string{"sk-123456789", "10.23.45.67:8443"} {
		h.snapshot.Meta.Model.ID = model
		raw := read(plugin.SnapshotContext, "", nil)
		for _, hidden := range []string{"ghp_", "sk-", "12345678", "10.23", "8443", "::1"} {
			require.That(t, !bytes.Contains(raw, []byte(hidden)), "private text disclosed", hidden)
		}
		var got sessionStats
		require.NoError(t, json.Unmarshal(raw, &got))
		require.That(t, got.Partial && got.Model == "" && len(got.Tools) == 2 && got.Tools[0].Name == "" && got.Tools[0].Count == 2 && got.Tools[1].Name == "ls")
		r := got.Recorded
		require.That(t, r != nil && r.Partial && len(r.Tools) == 3 && r.Tools[0].Name == "find" && r.Tools[0].Description == "" && r.Tools[1].Description == "")
		require.That(t, r.Tools[2].Name == "ls" && r.Tools[2].Description == "Lists entries. Does not print tokens.")
	}
	h.snapshot.Meta.Model.ID = "claude-sonnet-4-5-20250929"
	var got sessionStats
	require.NoError(t, json.Unmarshal(read(plugin.SnapshotContext, "", nil), &got))
	require.That(t, got.Model == "claude-sonnet-4-5-20250929")
}

func TestPluginSessionContextFences(t *testing.T) {
	h, read := pluginContextFixture(t)
	// Change only the cached branch, without a new revision, client or epoch.
	read(plugin.SnapshotContext, "unavailable", func() {
		require.NoError(t, h.state.LoadEntries([]byte(strings.Replace(contextEntries, `"leafId":"user"`, `"leafId":"side"`, 1))))
	})
	var side sessionStats
	require.NoError(t, json.Unmarshal(read(plugin.SnapshotContext, "", nil), &side))
	require.That(t, side.Recorded != nil && side.Recorded.Categories["system"] > 0 && len(side.Recorded.Tools) == 0)
	read(plugin.SnapshotContext, "unavailable", func() { h.state.ID = "other" })

	for _, change := range []string{"file", "anonymous", "gap", "segmented", "no system"} {
		t.Run(change, func(t *testing.T) {
			h, read := pluginContextFixture(t)
			switch change {
			case "file":
				h.state.File = "different"
			case "anonymous":
				h.state.ID, h.snapshot.Meta.NativeID = "", ""
			case "gap":
				h.piHistoryGap = true
			case "segmented":
				h.timelineMembers = []catalog.Member{}
				h.routes.displayKey, h.routes.displaySegment = driver.NativeKey{Kind: "pi", ID: h.state.ID}, "seg"
				h.snapshot.Items = []view.Item{{Role: "user", SegmentID: "seg"}}
			case "no system":
				require.NoError(t, h.state.LoadEntries([]byte(`{"entries":[{"type":"message","id":"u","message":{"role":"user","content":"text"}}]}`)))
				h.snapshot.Items = h.state.Items
			}
			raw := read(plugin.SnapshotContext, "", nil)
			require.That(t, bytes.Equal(raw, read(plugin.SnapshotSession, "", nil)) && !bytes.Contains(raw, []byte(`"recorded"`)))
			require.That(t, bytes.Contains(raw, []byte(`"partial":true`)) == (change == "gap"))
		})
	}
}

func loadContextLimitTools(t *testing.T, h *handle, clipped bool) []driver.ContextTool {
	t.Helper()
	defs := make([]driver.ContextTool, 64)
	for i := range defs {
		name := fmt.Sprintf("%s%02d", strings.Repeat("a.", 63), i)
		defs[i] = driver.ContextTool{Name: name, Description: strings.Repeat("<>&", 171)[:512]}
	}
	if clipped {
		defs[0].Description += " clipped"
	}
	encoded, err := json.Marshal(defs)
	require.NoError(t, err)
	require.NoError(t, h.state.LoadEntries([]byte(`{"entries":[{"id":"s","type":"message","message":{"role":"system","toolsAdded":`+string(encoded)+`}}]}`)))
	return defs
}

func TestPluginSessionContextSize(t *testing.T) {
	h, read := pluginContextFixture(t)
	loadContextLimitTools(t, h, true)
	var items []view.Item
	for i := range 64 {
		items = append(items, view.Item{Role: "tool", ToolName: fmt.Sprintf("%s%02d", strings.Repeat("a.", 47), i)})
	}
	h.snapshot.Items = append(items, view.Item{Role: "tool", ToolName: "extra"})
	raw := read(plugin.SnapshotContext, "", nil)
	require.That(t, len(raw) <= 128<<10, "oversized Lua input", len(raw))
	var got sessionStats
	require.NoError(t, json.Unmarshal(raw, &got))
	require.That(t, got.Partial && len(got.Tools) == 65 && got.Recorded != nil && !got.Recorded.Partial && len(got.Recorded.Tools) == 64)
	require.That(t, reflect.DeepEqual(got.Recorded, h.state.RecordedContext()))
	require.That(t, strings.HasSuffix(got.Recorded.Tools[0].Description, "…"))
	// The public panel still escapes HTML. Include each description once.
	tab := proto.PluginPanelTab{Title: "Tools"}
	for _, d := range got.Recorded.Tools {
		require.That(t, len(d.Name) == 128 && len(d.Description) == 512)
		tab.Items = append(tab.Items, proto.PluginPanelItem{Title: d.Name, Detail: []proto.PluginPanelBlock{{Kind: "text", Text: d.Description}}})
	}
	for _, u := range got.Tools {
		tab.Items = append(tab.Items, proto.PluginPanelItem{Title: "Usage: " + u.Name, Detail: []proto.PluginPanelBlock{{Kind: "text", Text: "Calls: 1"}}})
	}
	panel, err := json.Marshal(proto.PluginPanel{Title: "Context", Tabs: []proto.PluginPanelTab{tab}})
	require.NoError(t, err)
	_, err = decodePanel(string(panel))
	require.NoError(t, err)
}

func TestPluginPanelContextLimits(t *testing.T) {
	// Exercise both encoders: Lua receives unescaped descriptions, but the
	// final wire panel pays for every HTML escape, including repeated spans.
	h, read := pluginContextFixture(t)
	defs := loadContextLimitTools(t, h, false)
	h.snapshot.Items = nil
	for i := range 65 {
		name := fmt.Sprintf("%s%02d", strings.Repeat("b.", 47), i)
		h.snapshot.Items = append(h.snapshot.Items, view.Item{Role: "tool", ToolName: name, EstimatedTokens: 12345})
	}
	raw := read(plugin.SnapshotContext, "", nil)
	dir := t.TempDir()
	script, err := os.ReadFile("../../examples/plugins/context.lua")
	require.NoError(t, err)
	require.NoError(t, os.Mkdir(filepath.Join(dir, "plugins"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "plugins", "context.lua"), script, 0600))
	m := plugin.New(dir, nil)
	t.Cleanup(m.Close)
	require.NoError(t, m.Reload([]string{"context"}))
	result, err := m.RunWithSnapshot(t.Context(), "context.context", "", func(_ context.Context, _ string, source plugin.SnapshotSource) (json.RawMessage, string) {
		require.That(t, source == plugin.SnapshotContext)
		return raw, ""
	})
	require.NoError(t, err)
	panel, err := decodePanel(string(result.Panel))
	require.NoError(t, err)
	items := panel.Tabs[1].Items
	require.That(t, len(items) == 129 && items[128].Title == "Unnamed / grouped", len(items))
	for i, def := range defs {
		desc := items[i].Detail[0]
		require.That(t, items[i].Title == def.Name && desc.Text == def.Description && desc.Spans == nil, i)
	}
}
