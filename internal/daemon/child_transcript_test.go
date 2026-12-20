package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi"
	"github.com/yaocccc/mogu/internal/daemon/backend/pirpc"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/daemon/toolview"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

const childID = "00000000-0000-4000-8000-000000000001"

func childFixture(t *testing.T) (*handle, proto.WorkerTranscriptParams) {
	t.Helper()
	h := &handle{s: &Server{}, client: &rpc.Client{}}
	h.s.plugins.views.Store(childRegistry(t, "audit.transcript"))
	h.state.Items = []view.Item{{Role: "tool", ToolID: "call", ToolName: "ns.audit", Details: json.RawMessage(`{
		"rpc":"payload.transcript","jobs":[
			{"slot":7,"busy":true,"engine":"local","record":{"version":1,"id":"` + childID + `","method":"payload.transcript"}},
			{"slot":8,"record":{"version":1,"id":"../x"}}, {"slot":9}]}`)}}
	return h, proto.WorkerTranscriptParams{ToolID: "call", Task: new(7)}
}

func childRegistry(t *testing.T, method string) *toolview.Registry {
	t.Helper()
	tmpl, err := toolview.CompileTranscript("example", []byte(`{"driver":["pi"],"tool":"audit",
		"each":"details.jobs","ref":".record","index":".slot","model":".engine",
		"active":{"path":".busy","eq":true},"rpc":"`+method+`"}`))
	require.NoError(t, err)
	return toolview.New(tmpl)
}

func (h *handle) observeToolReports(name, toolID string, details json.RawMessage) {
	h.observeChildCall(&driver.ToolReport{ToolName: name, ToolID: toolID, Details: details})
}

func TestChildTranscriptLiveReports(t *testing.T) {
	h, q := childFixture(t)
	item := &h.state.Items[0]
	for _, query := range []proto.WorkerTranscriptParams{q, {ID: childID}} {
		_, err := h.subsessionTask(query)
		require.That(t, err != nil && err.Code == proto.CodeNotFound, "cold history granted access")
	}
	for _, event := range []struct{ kind, field string }{{"tool_execution_update", "partialResult"}, {"tool_execution_end", "result"}} {
		raw := `{"type":"` + event.kind + `","toolName":"ns.audit","toolCallId":"call","` + event.field + `":{"details":` + string(item.Details) + `}}`
		e, record, ok := pirpc.DecodeActorEvent([]byte(raw))
		r := e.ToolReport
		require.That(t, ok && r != nil && record.Decoded != nil && &r.Details[0] == &record.Decoded.ToolDetails()[0])
		nested, ok := pirpc.DecodeEvent([]byte(`{"parentToolCallId":"p",` + raw[1:]))
		require.That(t, ok && nested.ToolReport == nil)
		h.observeChildCall(r)
		for _, query := range []proto.WorkerTranscriptParams{q, {ID: childID}} {
			m, err := h.subsessionTask(query)
			require.That(t, err == nil && m.Transcript.ID == childID && m.parent.method == "audit.transcript" && m.Active && m.ModelID == "local", err)
		}
		h.observeToolReports(r.ToolName, r.ToolID, nil)
		_, err := h.subsessionTask(q)
		require.That(t, err != nil && err.Code == proto.CodeNotFound)
	}
	for slot, reason := range map[int]string{8: proto.WorkerTranscriptInvalid, 9: proto.WorkerTranscriptNotRecorded} {
		_, err := h.subsessionTask(proto.WorkerTranscriptParams{ToolID: q.ToolID, Task: &slot})
		require.That(t, err != nil && err.Reason == reason, err)
	}
	h.observeToolReports(item.ToolName, item.ToolID, item.Details)
	item.ToolName = "other.audit"
	_, err := h.subsessionTask(q)
	require.That(t, err != nil && err.Code == proto.CodeNotFound, "reused grant across tools")
	item.ToolName = "ns.audit"
	h.coldMember.Key.Kind = "codex"
	_, err = h.subsessionTask(q)
	require.That(t, err != nil && err.Code == proto.CodeNotFound, "non-Pi recording")
}

func childAccessCheck(t *testing.T, h *handle, q proto.WorkerTranscriptParams) func(bool) {
	t.Helper()
	return func(want bool) {
		t.Helper()
		for _, query := range []proto.WorkerTranscriptParams{q, {ID: childID}} {
			m, err := h.subsessionTask(query)
			if want {
				require.That(t, err == nil && m.Transcript.ID == childID, query, err)
			} else {
				require.That(t, err != nil && err.Code == proto.CodeNotFound, query, err)
			}
		}
	}
}

func TestChildTranscriptEscapedRecordingID(t *testing.T) {
	h, q := childFixture(t)
	item := &h.state.Items[0]
	escaped := strings.Replace(childID, "-", `\u002d`, 1)
	item.Details = json.RawMessage(strings.Replace(string(item.Details), childID, escaped, 1))
	check := childAccessCheck(t, h, q)
	check(false)
	h.observeToolReports(item.ToolName, item.ToolID, item.Details)
	check(true)
	h.observeToolReports(item.ToolName, item.ToolID, nil)
	check(false)
}

func TestChildTranscriptLiveCallIdentity(t *testing.T) {
	fixture, q := childFixture(t)
	h := newHandle(fixture.s, "", "/fixture")
	h.client, h.routes.epoch = fixture.client, 1
	require.NoError(t, h.state.LoadMessages([]byte(`{"messages":[{"role":"assistant","content":[{"type":"toolCall","id":"call","name":"ns.audit","arguments":{}}]}]}`)))
	result := `{"details":` + string(fixture.state.Items[0].Details) + `}`
	apply := func(fields string) {
		h.apply([]rpc.Event{{Data: []byte(`{"toolCallId":"call",` + fields + `}`)}})
	}
	check := childAccessCheck(t, h, q)
	const start = `"type":"tool_execution_start","toolName":"ns.audit"`
	const update = `"type":"tool_execution_update","partialResult":`
	apply(update + result)
	check(false) // the assistant's historical tool call is not a live name
	apply(start)
	apply(`"parentToolCallId":"outer","toolName":"other","type":"tool_execution_start"`)
	apply(update + result)
	check(true)
	apply(`"type":"tool_execution_end","result":` + result)
	check(true)
	apply(update + result)
	check(false) // a completed call's name cannot be borrowed
}

func TestChildTranscriptRevokesStaleRecording(t *testing.T) {
	fixture, q := childFixture(t)
	result := `{"details":` + string(fixture.state.Items[0].Details) + `}`
	const update = `"type":"tool_execution_update","partialResult":`
	for _, change := range []string{"missing", "empty", "malformed", "invalid", "changed", "descriptor", "reuse", "restart", "rename", "writer", "epoch", "reset"} {
		t.Run(change, func(t *testing.T) {
			h := newHandle(fixture.s, "", "/fixture")
			h.client, h.routes.epoch = &rpc.Client{}, 1
			apply := func(fields string) {
				h.apply([]rpc.Event{{Data: []byte(`{"toolCallId":"call",` + fields + `}`)}})
			}
			access := childAccessCheck(t, h, q)
			// A persisted item can outlive the live overlay. Always ask for the
			// original descriptor, even if the new payload isn't displayable.
			check := func(want bool) {
				t.Helper()
				items := h.state.Items
				h.state.Items = fixture.state.Items
				defer func() { h.state.Items = items }()
				access(want)
			}
			apply(`"toolName":"ns.audit",` + update + result)
			check(true)
			switch change {
			case "missing":
				apply(`"type":"tool_execution_end"`)
			case "empty":
				apply(update + `{}`)
			case "malformed":
				apply(update + `3`)
			case "invalid":
				apply(update + strings.Replace(result, childID, "../invalid", 1))
			case "changed":
				apply(update + strings.Replace(result, childID, "00000000-0000-4000-8000-000000000002", 1))
			case "descriptor":
				apply(update + strings.Replace(result, `"version":1`, `"version":1,"incomplete":true`, 1))
			case "reuse":
				apply(`"type":"tool_execution_start"`)
			case "restart":
				apply(`"type":"tool_execution_start","toolName":"ns.audit","partialResult":` + result)
			case "rename":
				apply(`"toolName":"other",` + update + result)
			case "writer":
				h.client = &rpc.Client{}
			case "epoch":
				h.routes.epoch++
			case "reset":
				h.resetLive()
			}
			check(false)
			// Only a still-confirmed name can validate a fresh report.
			apply(update + result)
			switch change {
			case "restart", "empty", "malformed", "invalid", "changed", "descriptor":
				check(true)
			default:
				check(false)
			}
		})
	}
}

func TestChildTranscriptFirstEpoch(t *testing.T) {
	h, q := childFixture(t)
	h.routes.epoch = 1
	item := &h.state.Items[0]
	check := childAccessCheck(t, h, q)
	check(false)
	h.observeToolReports(item.ToolName, "other", item.Details)
	check(false)
	h.observeToolReports("other.audit", item.ToolID, item.Details)
	check(false)
	h.observeToolReports(item.ToolName, item.ToolID, json.RawMessage(strings.Replace(string(item.Details), `"slot":7`, `"slot":6`, 1)))
	check(false)
	other := strings.Replace(string(item.Details), childID, "00000000-0000-4000-8000-000000000002", 1)
	h.observeToolReports(item.ToolName, item.ToolID, json.RawMessage(other))
	check(false)
	h.observeToolReports(item.ToolName, item.ToolID, item.Details)
	check(true)
	h.coldMember.Key.Kind = "codex"
	check(false)
	h.coldMember.Key.Kind = ""
	h.s.plugins.views.Store(childRegistry(t, "other.transcript"))
	check(false)
}

func TestChildTranscriptReaderSelection(t *testing.T) {
	r := childRegistry(t, "audit.transcript")
	require.That(t, r.HasChildren("pi", "ns.audit") && !r.HasChildren("pi", "other"))
	var empty *toolview.Registry
	require.That(t, !empty.HasChildren("pi", "worker") && !empty.HasChildren("pi", "ns.worker"))
	tmpl, err := toolview.Compile("example", []byte(`{"driver":["pi"],"tool":"worker","card":{"title":"only"}}`))
	require.NoError(t, err)
	require.That(t, !toolview.New(tmpl).HasChildren("pi", "worker"), "display-only declaration exposed a reader")
	_, err = toolview.CompileTranscript("example", []byte(`{"driver":["pi"],"tool":"worker","rpc":"worker.transcript"}`))
	require.That(t, err != nil, "RPC alone must not authorize a reader")
}

func TestChildTranscriptAmbiguousReport(t *testing.T) {
	h, q := childFixture(t)
	item := &h.state.Items[0]
	const other = "00000000-0000-4000-8000-000000000002"
	item.Details = json.RawMessage(`{"jobs":[{"slot":7,"record":{"version":1,"id":"` + childID + `"}},
		{"slot":7,"record":{"version":1,"id":"` + other + `"}}]}`)
	h.observeToolReports(item.ToolName, item.ToolID, item.Details)
	for _, query := range []proto.WorkerTranscriptParams{q, {ID: childID}, {ID: other}} {
		_, err := h.subsessionTask(query)
		require.That(t, err != nil && err.Code == proto.CodeNotFound, query, err)
	}
}

func TestChildTranscriptRequiresCurrentDeclaration(t *testing.T) {
	h, q := childFixture(t)
	item := &h.state.Items[0]
	item.ToolName = "worker"
	item.Details = json.RawMessage(`{"kind":"worker-ui","tasks":[{"index":7,"transcript":{"version":1,"id":"` + childID + `"}}]}`)
	check := func(allowed bool) {
		t.Helper()
		for _, query := range []proto.WorkerTranscriptParams{q, {ID: childID}} {
			m, err := h.subsessionTask(query)
			if allowed {
				require.That(t, err == nil && m.Transcript.ID == childID, query, err)
			} else {
				require.That(t, err != nil && err.Code == proto.CodeNotFound, query, err)
			}
		}
	}
	h.s.plugins.views.Store(nil)
	h.observeToolReports(item.ToolName, item.ToolID, item.Details)
	check(false)
	tmpl, err := toolview.CompileTranscript("example", []byte(`{"driver":["pi"],"tool":"worker","when":{"path":"details.kind","eq":"worker-ui"},
		"rpc":"worker.transcript","each":"details.tasks","ref":".transcript","index":".index"}`))
	require.NoError(t, err)
	h.s.plugins.views.Store(toolview.New(tmpl))
	check(false) // reports before opt-in cannot authorize access
	h.observeToolReports(item.ToolName, item.ToolID, item.Details)
	check(true)
	details := item.Details
	item.Details = json.RawMessage(strings.Replace(string(details), "worker-ui", "other", 1))
	check(false)
	item.Details = details
	h.s.plugins.views.Store(nil)
	check(false)
}

func TestChildTranscriptDraftAccess(t *testing.T) {
	agent := t.TempDir()
	d, err := pi.New(pi.Config{AgentDir: agent})
	require.NoError(t, err)
	h, q := childFixture(t)
	creator, observer := &peer{}, &peer{}
	for _, p := range []*peer{creator, observer} {
		p.ctx, p.out = t.Context(), make(chan outgoing, 1)
		h.subscribeTestPeer(p, proto.SessionRef{ToolDisplay: true})
	}
	h.phase, h.state.ID = proto.PhaseLive, "native"
	h.routes.epoch = 1
	q.BindingEpoch = new(h.routes.epoch)
	h.s.backends, err = driver.NewRegistry(driver.Instance{ID: "owner", Kind: "pi", Driver: d, Health: driver.Ready, Capabilities: pi.Capabilities()})
	require.NoError(t, err)
	h.creation = &sessionCreation{creator: creator, reader: d, rel: "draft.jsonl", cwd: agent, instance: "owner"}
	h.file = filepath.Join(agent, "sessions", h.creation.rel)
	require.NoError(t, os.Mkdir(filepath.Dir(h.file), 0700))
	require.NoError(t, os.WriteFile(h.file, nil, 0600))
	h.selected, err = os.Stat(h.file)
	require.NoError(t, err)

	denied := func(p *peer, code, reason string) {
		t.Helper()
		require.That(t, len(p.out) == 1, "expected immediate rejection")
		var frame proto.Frame
		require.NoError(t, json.Unmarshal((<-p.out).data, &frame))
		require.That(t, len(frame.Result) == 0 && frame.Error != nil && frame.Error.Code == code && frame.Error.Reason == reason &&
			!strings.Contains(frame.Error.Message, h.creation.rel), frame)
	}
	h.subsessionTranscript(creator, 1, marshal(q))
	denied(creator, proto.CodeUnavailable, "identity_pending") // no logical ID
	h.logicalID = "reserved"
	// Even the creator cannot use an item from history without a live grant.
	h.subsessionTranscript(creator, 2, marshal(q))
	denied(creator, proto.CodeNotFound, "")
	item := h.state.Items[0]
	h.observeToolReports(item.ToolName, item.ToolID, item.Details)
	m, problem := h.subsessionTask(q)
	require.That(t, problem == nil, problem)
	e := &transcriptEntry{transcriptBinding: m.binding(h.routes.epoch), reading: true, used: time.Now()}
	h.transcripts = map[string]*transcriptEntry{childID: e}
	h.subsessionTranscript(observer, 3, marshal(q))
	denied(observer, proto.CodeUnavailable, "identity_pending")
	delete(h.subs, creator)
	h.subsessionTranscript(creator, 4, marshal(q))
	denied(creator, proto.CodeUnavailable, "binding_changed")
	h.subscribeTestPeer(creator, proto.SessionRef{ToolDisplay: true})
	h.subsessionTranscript(creator, 5, marshal(q))
	require.That(t, len(e.waiters) == 1 && len(creator.out) == 0)

	// The header can be mid-append when the bridge returns. Neither the
	// delayed reply nor a subsequent cache hit may bypass the inode check.
	require.NoError(t, os.WriteFile(h.file, []byte(`{"type":`), 0600))
	e.reading, e.shown, e.readAt = false, true, time.Now()
	e.waiters[0].reply()
	denied(creator, proto.CodeUnavailable, "identity_pending")
	require.NoError(t, os.Rename(h.file, h.file+".moved"))
	h.subsessionTranscript(creator, 6, marshal(q))
	denied(creator, proto.CodeUnavailable, "binding_changed")
	require.NoError(t, os.WriteFile(h.file, nil, 0600))
	h.subsessionTranscript(creator, 7, marshal(q))
	denied(creator, proto.CodeUnavailable, "binding_changed")
}

func TestChildTranscriptRechecksBinding(t *testing.T) {
	for _, change := range []string{"method", "generation", "descriptor", "epoch", "disabled"} {
		t.Run(change, func(t *testing.T) {
			h, q := childFixture(t)
			bindTestPiHistory(t, h)
			h.source, h.availability = "instance", "available"
			h.phase, h.routes.epoch = proto.PhaseLive, 1
			q.BindingEpoch = new(h.routes.epoch)
			item := &h.state.Items[0]
			h.observeToolReports(item.ToolName, item.ToolID, item.Details)
			m, err := h.subsessionTask(q)
			require.That(t, err == nil, err)
			e := &transcriptEntry{transcriptBinding: m.binding(h.routes.epoch), parent: m.parent, reading: true, used: time.Now()}
			h.transcripts = map[string]*transcriptEntry{childID: e}
			p := &peer{ctx: t.Context(), out: make(chan outgoing, 2)}
			h.subscribeTestPeer(p, proto.SessionRef{ToolDisplay: true})
			h.subsessionTranscript(p, 1, marshal(q))
			require.That(t, len(e.waiters) == 1)
			switch change {
			case "method":
				h.s.plugins.views.Store(childRegistry(t, "other.transcript"))
				_, err = h.subsessionTask(q)
				require.That(t, err != nil && err.Code == proto.CodeNotFound, "old report authorized another method")
				h.observeToolReports(item.ToolName, item.ToolID, item.Details)
			case "disabled":
				h.s.plugins.views.Store(nil)
			case "generation":
				h.s.plugins.views.Store(childRegistry(t, "audit.transcript"))
			case "descriptor":
				item.Details = json.RawMessage(strings.Replace(string(item.Details), `"version":1`, `"version":1,"incomplete":true`, 1))
			case "epoch":
				h.routes.epoch++
			}
			e.reading, e.shown = false, true
			e.waiters[0].reply()
			var frame proto.Frame
			require.NoError(t, json.Unmarshal((<-p.out).data, &frame))
			require.That(t, frame.Error != nil && frame.Error.Reason == "binding_changed", frame)
			// Recheck the live grant at the current epoch. Even a fresh grant
			// cannot expose the previous generation's cache after stopping.
			q.BindingEpoch = new(h.routes.epoch)
			if change == "generation" || change == "method" {
				current, err := h.subsessionTask(q)
				require.That(t, err == nil && current.binding(h.routes.epoch) != e.transcriptBinding, "expected a new recording binding")
				h.phase, h.client = proto.PhaseCold, nil
			}
			h.subsessionTranscript(p, 2, marshal(q))
			var retry proto.Frame
			require.NoError(t, json.Unmarshal((<-p.out).data, &retry))
			if change == "disabled" || change == "descriptor" || change == "epoch" {
				require.That(t, retry.Error != nil && retry.Error.Code == proto.CodeNotFound, retry)
			} else {
				require.That(t, retry.Error != nil && retry.Error.Reason == proto.WorkerTranscriptNotLive, retry)
			}
		})
	}
}
