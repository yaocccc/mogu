package daemon

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/backend/pirpc"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/plugin"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestToolResultProjection(t *testing.T) {
	s := &Server{ctx: t.Context()}
	d := &plugin.BackendSubscription{Driver: "pi", Key: "example", Renderer: "custom", Tool: "example",
		Fields: map[string]string{"list": "details.payload.items", "id": "details.id"}}
	cfg := extensionConfig{{Driver: "pi", Key: "other", Renderer: "custom"}, d}
	s.plugins.backend.Store(&cfg)
	h := newHandle(s, "", "/fixture")
	p := &peer{ctx: t.Context()}
	h.subs[p] = nil
	h.syncExtensions()
	const raw = `{"id":9007199254740993,"payload":{"items":[1],"hidden":true},"secret":"private"}`
	const want = `{"id":9007199254740993,"list":[1]}`
	item := view.Item{Role: "tool", ToolName: d.Tool, HasResult: true, Details: json.RawMessage(raw)}
	h.state.Items = []view.Item{item}
	before := h.extensionViews()
	require.That(t, h.client == nil && len(before) == 1 && string(before[0].Data) == want, before)
	h.acceptExtension(pirpc.ExtensionState{Key: d.Key, Revision: 42, Data: json.RawMessage(`{}`)})
	for _, skip := range []view.Item{
		{Role: "tool", ToolName: d.Tool, HasResult: true, Error: true},
		{Role: "tool", ToolName: d.Tool, HasResult: true, Running: true},
		{Role: "tool", ToolName: d.Tool}, {Role: "tool", ToolName: "other", HasResult: true},
	} {
		h.state.Items = append(h.state.Items, skip)
	}
	v := h.extensionViews()
	require.That(t, len(v) == 1 && v[0].Revision == 1 && string(v[0].Data) == want, v)
	for _, invalid := range []string{
		"{", `{"id":42}`, `{"id":42,"payload":[]}`, strings.Repeat(" ", pirpc.MaxToolDetails) + raw,
		`{"id":42,"payload":{"items":"` + strings.Repeat("x", 16<<10) + `"}}`,
		`{"id":42,"payload":{"items":` + strings.Repeat("[", 32) + strings.Repeat("]", 32) + `}}`,
	} {
		bad := item
		bad.Details = json.RawMessage(invalid)
		h.state.Items = []view.Item{item, bad}
		require.That(t, len(h.extensionViews()) == 0, "invalid result exposed data")
	}
	h.state.Items = []view.Item{item}
	require.That(t, h.extensionViews()[0].Revision == 3 && string(before[0].Data) == want, "branch restoration or immutability")
	h.coldMember.Key.Kind = "codex"
	require.That(t, len(h.extensionViews()) == 0, "wrong driver")
	h.timelineMembers = []catalog.Member{}
	h.routes.displayKey.Kind, h.routes.displaySegment = "pi", "new"
	h.state.Items[0].SegmentID = "old"
	require.That(t, len(h.extensionViews()) == 0, "stale segment")
	h.state.Items[0].SegmentID = "new"
	require.That(t, len(h.extensionViews()) == 1, "active segment")
	h.removeSubscriber(p)
	require.That(t, h.extensions.config == nil && h.extensionViews() == nil, "last detach retained view")
}
