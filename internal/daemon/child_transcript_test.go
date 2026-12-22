package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/toolview"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

const childID = "00000000-0000-4000-8000-000000000001"

func childBackends(t testing.TB, id, agent string) *driver.Registry {
	t.Helper()
	bin, err := filepath.Abs("../../tests/fake_rpc.py")
	require.NoError(t, err)
	reg, err := configureBackends(&Config{BackendConfigs: []BackendConfig{{
		ID: id, Driver: "pi", Root: agent, Bin: bin, Enabled: true,
	}}})
	require.NoError(t, err)
	return reg
}

// The cache tests supply native message events directly. Project them with
// the test actor, without depending on a backend recording provider.
type childEvents []json.RawMessage

type testRecordingTail view.Item

func (t testRecordingTail) Item() view.Item { return view.Item(t) }

func (prev childEvents) ReplayRecording(events []json.RawMessage, reset bool) (driver.RecordingProjection, error) {
	if reset {
		prev = nil
	}
	next := append(prev[:len(prev):len(prev)], events...)
	state, _ := newPiToolActor(nil)
	for _, raw := range prev {
		applyPiRaw(&state, raw, nil, time.Time{}, nil)
	}
	if len(prev) > 0 && len(events) == 1 {
		base := append([]view.Item(nil), state.Items...)
		_, change := applyPiRaw(&state, events[0], nil, time.Time{}, state.Items)
		if change.Text != "" || change.Thinking != "" {
			return driver.RecordingProjection{Next: next, Items: base, MessageCount: state.MessageCount, Tail: testRecordingTail(state.Items[len(state.Items)-1])}, nil
		}
		return driver.RecordingProjection{Next: next, Items: state.Items, MessageCount: state.MessageCount}, nil
	}
	for _, raw := range events {
		applyPiRaw(&state, raw, nil, time.Time{}, nil)
	}
	return driver.RecordingProjection{Next: next, Items: state.Items, MessageCount: state.MessageCount}, nil
}

func childReplay(t testing.TB) childReplayState {
	t.Helper()
	return newChildReplay(childEvents{})
}

func childFixture(t *testing.T) (*handle, proto.WorkerTranscriptParams) {
	t.Helper()
	h := liveDisplayHandle(t)
	return h, childParent(t, h)
}

func childParent(t *testing.T, h *handle) proto.WorkerTranscriptParams {
	t.Helper()
	h.s.plugins.views.Store(childRegistry(t, "audit.transcript"))
	h.state.Items = []view.Item{{Role: "tool", ToolID: "call", ToolName: "ns.audit", Details: json.RawMessage(`{
		"rpc":"payload.transcript","jobs":[
			{"slot":7,"busy":true,"engine":"local","record":{"version":1,"id":"` + childID + `","method":"payload.transcript"}},
			{"slot":8,"record":{"version":1,"id":"../x"}}, {"slot":9}]}`)}}
	return proto.WorkerTranscriptParams{ToolID: "call", Task: new(7)}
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
	h.observeReport(&h.childReports, &driver.ToolReport{ToolName: name, ToolID: toolID, Details: details})
}

func openChildReports(t *testing.T) (*handle, string) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("MOGU_TEST_DIR", root)
	reg := childBackends(t, "worker", filepath.Join(root, "agent"))
	h := &handle{s: &Server{backends: reg}}
	w, err := h.routes.controller.Open(t.Context(), reg, "worker", driver.OpenRequest{Epoch: 1, CWD: root})
	require.NoError(t, err)
	t.Cleanup(func() { _ = w.Close() })
	h.routes.writer, h.routes.epoch, h.routes.sending = w, 1, &routeInput{}
	h.routes.unkeyedStarted = true
	return h, filepath.Join(root, "control-"+w.Source().Key.ID+".jsonl")
}

func TestChildTranscriptLiveReports(t *testing.T) {
	h, control := openChildReports(t)
	q := childParent(t, h)
	item := &h.state.Items[0]
	for _, query := range []proto.WorkerTranscriptParams{q, {ID: childID}} {
		_, err := h.subsessionTask(query)
		require.That(t, err != nil && err.Code == proto.CodeNotFound, "cold history granted access")
	}
	// Exercise both normal occurrences and both recoverable gaps through the
	// real translator. The adapter separately checks ownership and nesting.
	details := string(marshal(item.Details))
	const update = `{"type":"tool_execution_update","toolCallId":"call",`
	lines := []string{
		`{"type":"agent_start"}`,
		update + `"toolName":"ns.audit","partialResult":{"details":` + details + `}}`,
		update + `"partialResult":{}}`,
		update + `"partialResult":3}`,
		`{"type":"tool_execution_end","toolCallId":"call","toolName":"ns.audit","result":{"details":` + details + `}}`,
		`{"type":"agent_settled"}`,
	}
	require.NoError(t, os.WriteFile(control, []byte(strings.Join(lines, "\n")+"\n"), 0600))
	deadline := time.After(5 * time.Second)
	var reports []*driver.ToolReport
read:
	for {
		select {
		case e, ok := <-h.routes.writer.Events():
			require.That(t, ok && e.Kind != driver.BindingError, e.Kind)
			if e.Kind == driver.TurnEnded {
				break read
			}
			if e.Report != nil {
				reports = append(reports, e.Report)
			}
		case <-deadline:
			t.Fatal("Pi report stream stalled", len(reports))
		}
	}
	require.That(t, len(reports) == 4 && !reports[0].End && reports[3].End)
	for _, r := range []*driver.ToolReport{reports[0], reports[3]} {
		h.observeReport(&h.childReports, r)
		for _, query := range []proto.WorkerTranscriptParams{q, {ID: childID}} {
			m, err := h.subsessionTask(query)
			require.That(t, err == nil && m.transcript.ID == childID && m.parent.method == "audit.transcript" && m.active && m.modelID == "local", err)
		}
		h.observeToolReports(r.ToolName, r.ToolID, nil)
		_, err := h.subsessionTask(q)
		require.That(t, err != nil && err.Code == proto.CodeNotFound)
	}
	// Missing details revoke grants without ending the named call.
	check := childAccessCheck(t, h, q)
	for _, r := range reports[1:3] {
		require.That(t, r.ToolName == "" && len(r.Details) == 0 && !r.End)
		h.observeToolReports(item.ToolName, item.ToolID, item.Details)
		check(true)
		h.observeReport(&h.childReports, r)
		check(false)
		h.observeToolReports("", item.ToolID, item.Details)
		check(true)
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
				require.That(t, err == nil && m.transcript.ID == childID, query, err)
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

// Exercise the accepted stream with a visible parent. A cumulative frame
// can contain the old details even if the next occurrence revokes them.
func childStream(h *handle, item view.Item) func(driver.ToolReport) {
	item.ID, item.MessageIndex, item.Running, item.HasResult = "tool:call", 1, true, true
	e := tailStart(h, "turn", item)
	tailAccept(h)
	return func(r driver.ToolReport) {
		row := item
		if len(r.Details) != 0 {
			row.Details = r.Details
		}
		row.Running = !r.End
		r.ToolID = item.ToolID
		e.Kind, e.ItemID, e.Report = driver.ToolUpdated, item.ToolID, &r
		e.Live = &driver.LiveFrame{Items: []view.Item{row}, MessageCount: 1}
		h.displayUpdate(h.routes.writer, e)
	}
}

func TestChildTranscriptLiveCallIdentity(t *testing.T) {
	h, q := childFixture(t)
	item := h.state.Items[0]
	history := childReplay(t)
	history.apply(childReplayRead{page: driver.RecordingPage{Records: []json.RawMessage{
		[]byte(`{"type":"message_end","message":{"role":"assistant","content":[{"type":"toolCall","id":"call","name":"ns.audit","arguments":{}}]}}`),
	}}})
	require.NoError(t, history.err)
	projected := history.view()
	h.state.Items, h.state.MessageCount = projected.Items, projected.MessageCount
	require.That(t, len(h.state.Items) == 1 && h.state.Items[0].ToolName == item.ToolName)
	item.ToolName = h.state.Items[0].ToolName
	apply := childStream(h, item)
	check := childAccessCheck(t, h, q)
	check(false)
	update := driver.ToolReport{Details: item.Details}
	apply(update)
	check(false) // the assistant's historical tool call is not a live name
	apply(driver.ToolReport{Start: true, ToolName: item.ToolName})
	h.displayUpdate(h.routes.writer, driver.Event{Kind: driver.ToolUpdated, Source: h.routes.writer.Source(), TurnID: "turn",
		ItemID: item.ToolID, Live: &driver.LiveFrame{ParentToolID: "outer"},
		Report: &driver.ToolReport{ToolID: item.ToolID, ToolName: "other", Start: true}})
	apply(update)
	check(true)
	apply(driver.ToolReport{End: true, Details: item.Details})
	check(true)
	apply(update)
	check(false) // a completed call's name cannot be borrowed
}

func TestChildTranscriptRevokesStaleRecording(t *testing.T) {
	for _, change := range []string{"missing", "empty", "malformed", "repeated", "invalid", "changed", "descriptor", "reuse", "restart", "rename", "writer", "epoch", "reset"} {
		t.Run(change, func(t *testing.T) {
			h, q := childFixture(t)
			item := h.state.Items[0]
			apply := childStream(h, item)
			access := childAccessCheck(t, h, q)
			// A persisted item can outlive the live overlay. Always ask for the
			// original descriptor, even if the new payload isn't displayable.
			check := func(want bool) {
				t.Helper()
				items := h.state.Items
				h.state.Items = []view.Item{item}
				defer func() { h.state.Items = items }()
				access(want)
			}
			replace := func(old, next string) driver.ToolReport {
				return driver.ToolReport{Details: json.RawMessage(strings.Replace(string(item.Details), old, next, 1))}
			}
			apply(driver.ToolReport{ToolName: item.ToolName, Details: item.Details})
			check(true)
			switch change {
			case "missing":
				apply(driver.ToolReport{End: true})
			case "empty":
				apply(driver.ToolReport{})
			case "repeated":
				apply(driver.ToolReport{})
				check(false)
				apply(driver.ToolReport{})
			case "malformed":
				// A malformed payload translates to a revocation without a frame.
				h.displayUpdate(h.routes.writer, driver.Event{Kind: driver.StateUpdated, Source: h.routes.writer.Source(),
					TurnID: "turn", State: &driver.StateUpdate{}, Report: &driver.ToolReport{ToolID: item.ToolID}})
			case "invalid":
				apply(replace(childID, "../invalid"))
			case "changed":
				apply(replace(childID, "00000000-0000-4000-8000-000000000002"))
			case "descriptor":
				apply(replace(`"version":1`, `"version":1,"incomplete":true`))
			case "reuse":
				apply(driver.ToolReport{Start: true})
			case "restart":
				apply(driver.ToolReport{Start: true, ToolName: item.ToolName, Details: item.Details})
			case "rename":
				apply(driver.ToolReport{ToolName: "other", Details: item.Details})
			case "writer":
				h.routes.writer = liveDisplayHandle(t).routes.writer
			case "epoch":
				h.routes.epoch++
			case "reset":
				h.stopLiveDisplay(true)
				require.NoError(t, h.routes.writer.Close())
				h.coldMember.Key = h.routes.writer.Source().Key
				h.routes.writer = nil
				_, err := h.subsessionTask(q)
				require.That(t, err != nil && err.Reason == proto.WorkerTranscriptNotLive, err)
				h.routes.epoch++
				w, errOpen := h.routes.controller.Open(t.Context(), h.s.backends, "worker", driver.OpenRequest{Epoch: h.routes.epoch, CWD: t.TempDir()})
				require.NoError(t, errOpen)
				t.Cleanup(func() { _ = w.Close() })
				h.routes.writer = w
				apply = childStream(h, item)
			}
			check(false)
			// Only a still-confirmed name can validate a fresh report.
			apply(driver.ToolReport{Details: item.Details})
			switch change {
			case "empty", "malformed", "repeated":
				check(true)
				apply(driver.ToolReport{ToolName: item.ToolName, Details: item.Details})
				check(true)
			case "restart", "invalid", "changed", "descriptor":
				check(true)
			default:
				check(false)
			}
		})
	}
}

func TestChildTranscriptRecoveryRequiresLiveCall(t *testing.T) {
	for _, change := range []string{
		"no-frame", "duplicate", "wrong-item", "wrong-tool", "error", "dropped", "mismatch", "start", "end", "rename",
		"new-run", "writer", "epoch", "start-only", "wrong-gap", "untrusted-name", "unrelated", "nested",
		"repeated-duplicate", "repeated-mismatch", "repeated-end", "repeated-start-only",
	} {
		t.Run(change, func(t *testing.T) {
			h, q := childFixture(t)
			item := h.state.Items[0]
			apply := childStream(h, item)
			check := childAccessCheck(t, h, q)
			apply(driver.ToolReport{ToolName: item.ToolName, Details: item.Details})
			check(true)
			switch change {
			case "start-only":
				apply(driver.ToolReport{Start: true, ToolName: item.ToolName})
				apply(driver.ToolReport{})
			case "untrusted-name":
				apply(driver.ToolReport{End: true})
				h.displayUpdate(h.routes.writer, driver.Event{Kind: driver.StateUpdated, Source: h.routes.writer.Source(),
					TurnID: "turn", State: &driver.StateUpdate{}, Report: &driver.ToolReport{ToolID: item.ToolID, ToolName: item.ToolName}})
			case "wrong-gap":
				h.displayUpdate(h.routes.writer, driver.Event{Kind: driver.StateUpdated, Source: h.routes.writer.Source(),
					TurnID: "other", State: &driver.StateUpdate{}, Report: &driver.ToolReport{ToolID: item.ToolID}})
			default:
				apply(driver.ToolReport{})
			}
			check(false)

			if strings.HasPrefix(change, "repeated-") {
				apply(driver.ToolReport{})
				check(false)
			}
			item.ID, item.MessageIndex, item.Running, item.HasResult = "tool:call", 1, true, true
			e := driver.Event{Kind: driver.ToolUpdated, Source: h.routes.writer.Source(), TurnID: "turn", ItemID: item.ToolID,
				Live:   &driver.LiveFrame{Items: []view.Item{item}, MessageCount: 1},
				Report: &driver.ToolReport{ToolID: item.ToolID, Details: item.Details}}
			switch change {
			case "no-frame":
				e.Live, e.State = nil, &driver.StateUpdate{}
			case "duplicate", "repeated-duplicate":
				e.Live.Items = append(e.Live.Items, item)
			case "wrong-item":
				e.ItemID = "other"
			case "unrelated":
				e.Report.ToolID, e.ItemID, e.Live.Items[0].ToolID = "other", "other", "other"
			case "nested":
				e.Live.ParentToolID = "outer"
			case "wrong-tool":
				e.Live.Items[0].ToolName = "other"
			case "error":
				e.Live.Items[0].Error = true
			case "dropped":
				h.routes.stream.live.tools[item.ToolID] = true
			case "mismatch", "repeated-mismatch":
				e.Live.Items[0].Details = json.RawMessage(`{}`)
			case "start":
				apply(driver.ToolReport{Start: true})
			case "end", "repeated-end":
				apply(driver.ToolReport{End: true})
			case "repeated-start-only":
				apply(driver.ToolReport{Start: true, ToolName: item.ToolName})
				apply(driver.ToolReport{})
			case "rename":
				apply(driver.ToolReport{ToolName: "other"})
			case "new-run":
				h.displayUpdate(h.routes.writer, driver.Event{Kind: driver.TurnStarted, Source: e.Source, State: &driver.StateUpdate{}})
			case "writer":
				h.routes.writer = liveDisplayHandle(t).routes.writer
				e.Source = h.routes.writer.Source()
			case "epoch":
				h.routes.epoch++
			}
			h.displayUpdate(h.routes.writer, e)
			require.That(t, len(h.childReports.grants) == 0, "stale recording authorized")
			check(false)
		})
	}
}

// Drive the actual Pi translator and controller, including frameless revocations.
func TestChildTranscriptPiReportRecovery(t *testing.T) {
	const update = `{"type":"tool_execution_update","toolCallId":"call",`
	for _, tc := range []struct {
		name, gap, fresh, inner string
		repeat, end, recover    bool
	}{
		{name: "empty", gap: `"partialResult":{}`, recover: true},
		{name: "malformed", gap: `"partialResult":3`, recover: true},
		{name: "repeated", gap: `"partialResult":3`, repeat: true, recover: true},
		{name: "repeatedEmpty", gap: `"partialResult":{}`, repeat: true, recover: true},
		{name: "invalidName", gap: `"toolName":3,"partialResult":3`},
		{name: "nullName", gap: `"toolName":null,"partialResult":3`},
		{name: "nullFlag", gap: `"aborted":null,"partialResult":{}`},
		{name: "nullParent", gap: `"parentToolCallId":null,"partialResult":3`},
		{name: "rename", gap: `"toolName":"other","partialResult":3`},
		{name: "invalidFlag", gap: `"aborted":3,"partialResult":3`},
		{name: "invalidPartial", gap: `"partialResult":{"isError":3}`},
		{name: "invalidField", gap: `"assistantMessageEvent":3,"partialResult":3`},
		{name: "aborted", gap: `"aborted":true,"partialResult":{}`},
		{name: "error", gap: `"isError":true,"partialResult":3`},
		{name: "innerError", gap: `"partialResult":{"isError":true}`},
		{name: "wrongID", gap: `"partialResult":{"toolCallId":"other"}`},
		{name: "missing", gap: `"args":{}`},
		{name: "freshNullName", gap: `"partialResult":3`, fresh: `"toolName":null,`},
		{name: "freshNullFlag", gap: `"partialResult":3`, fresh: `"aborted":null,`},
		{name: "freshNullError", gap: `"partialResult":3`, fresh: `"isError":null,`},
		{name: "freshNamedNullFlag", gap: `"partialResult":3`, fresh: `"toolName":"ns.audit","aborted":null,`},
		{name: "freshInvalidFlag", gap: `"partialResult":3`, fresh: `"aborted":3,`},
		{name: "freshNullParent", gap: `"partialResult":3`, fresh: `"parentToolCallId":null,`},
		{name: "freshNullInner", gap: `"partialResult":3`, inner: `"isError":null,`},
		{name: "freshNullID", gap: `"partialResult":3`, inner: `"toolCallId":null,`},
		{name: "endNullError", gap: `"partialResult":3`, end: true, inner: `"isError":null,`},
		{name: "freshValid", gap: `"partialResult":3`, fresh: `"aborted":false,"isError":false,`, inner: `"isError":false,"toolCallId":"call","extra":{"isError":null},`, recover: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, control := openChildReports(t)
			w := h.routes.writer
			q := childParent(t, h)
			check := childAccessCheck(t, h, q)
			details := `"details":` + string(marshal(h.state.Items[0].Details)) + `}}`
			lines := []string{
				`{"type":"agent_start"}`,
				update + `"toolName":"ns.audit","partialResult":{` + details,
				update + tc.gap + `}`,
			}
			last := 3
			if tc.repeat {
				// A nested update with the same ID must neither grant nor end the outer call.
				lines = append(lines, update+tc.gap+`}`,
					update+`"parentToolCallId":"call","toolName":"ns.audit","aborted":null,"partialResult":{`+details)
				last++
			}
			fresh := update + tc.fresh + `"partialResult":{`
			if tc.end {
				fresh = `{"type":"tool_execution_end","toolCallId":"call","result":{`
			}
			lines = append(lines, fresh+tc.inner+details, `{"type":"agent_settled"}`)
			require.NoError(t, os.WriteFile(control, []byte(strings.Join(lines, "\n")+"\n"), 0600))
			deadline := time.After(5 * time.Second)
			reports := 0
			for {
				select {
				case e, ok := <-w.Events():
					require.That(t, ok && e.Kind != driver.BindingError, e.Kind)
					if e.Kind == driver.TurnEnded {
						require.That(t, reports == last || !tc.recover && tc.fresh == "" && tc.inner == "" && reports == 2, reports)
						check(tc.recover)
						if !tc.recover {
							require.That(t, h.childReports.names["call"] == "", "invalid Pi report retained the live name")
						}
						return
					}
					h.displayUpdate(w, e)
					if e.Kind == driver.TurnStarted {
						tailAccept(h)
					}
					if e.Report == nil {
						continue
					}
					reports++
					switch reports {
					case 1:
						check(true)
					case last:
						require.That(t, (len(e.Report.Details) != 0) == tc.recover, "fresh Pi report")
						check(tc.recover)
					default:
						require.That(t, len(e.Report.Details) == 0 && len(h.childReports.grants) == 0)
						check(false)
					}
				case <-deadline:
					t.Fatal("Pi report stream stalled", reports)
				}
			}
		})
	}
}

func TestChildTranscriptFirstEpoch(t *testing.T) {
	h, q := childFixture(t)
	require.That(t, h.routes.epoch == 1)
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
	_, err = toolview.CompileTranscript("example", []byte(`{"driver":["pi"],"tool":"worker","rpc":"audit.transcript"}`))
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
				require.That(t, err == nil && m.transcript.ID == childID, query, err)
			} else {
				require.That(t, err != nil && err.Code == proto.CodeNotFound, query, err)
			}
		}
	}
	h.s.plugins.views.Store(nil)
	h.observeToolReports(item.ToolName, item.ToolID, item.Details)
	check(false)
	tmpl, err := toolview.CompileTranscript("example", []byte(`{"driver":["pi"],"tool":"worker","when":{"path":"details.kind","eq":"worker-ui"},
		"rpc":"audit.transcript","each":"details.tasks","ref":".transcript","index":".index"}`))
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

// Use the native catalog and draft store, but no agent. Access checks must
// finish before a recording read, including when joining an existing read.
type childRecordingDriver struct{ driver.Driver }

type childRecordingBinding struct {
	source driver.Source
	events chan driver.Event
}

func (childRecordingDriver) Open(_ context.Context, r driver.OpenRequest) (driver.Binding, error) {
	return &childRecordingBinding{source: driver.Source{Key: *r.Resume, Epoch: r.Epoch}, events: make(chan driver.Event)}, nil
}

func (b *childRecordingBinding) Source() driver.Source       { return b.source }
func (b *childRecordingBinding) Events() <-chan driver.Event { return b.events }
func (b *childRecordingBinding) Stop(context.Context) error  { return nil }
func (b *childRecordingBinding) Close() error {
	if b.events != nil {
		close(b.events)
		b.events = nil
	}
	return nil
}
func (*childRecordingBinding) Send(context.Context, driver.Input) (driver.Receipt, error) {
	panic("unexpected send during recording access check")
}
func (*childRecordingBinding) ReadRecording(context.Context, driver.RecordingRequest) (driver.RecordingPage, error) {
	panic("unexpected bridge read during recording access check")
}

func bindChildHistory(t *testing.T, h *handle) {
	t.Helper()
	bindTestPiHistory(t, h)
	m, err := h.s.index.CurrentMember(t.Context(), h.logicalID)
	require.NoError(t, err)
	h.coldMember, h.source, h.availability, h.phase = m, m.Instance, m.Availability, proto.PhaseCold
}

func openChildWriter(t *testing.T, h *handle, key driver.NativeKey) {
	t.Helper()
	instance, err := h.s.backends.Writer(h.source)
	require.NoError(t, err)
	// Keep the native file store for alias and inode checks. Only the
	// controller opens a recording-capable test binding.
	instance.Capabilities.WorkerTranscript = true
	h.s.backends, err = driver.NewRegistry(instance)
	require.NoError(t, err)
	instance.Driver = childRecordingDriver{instance.Driver}
	reg, err := driver.NewRegistry(instance)
	require.NoError(t, err)
	w, err := h.routes.controller.Open(t.Context(), reg, h.source, driver.OpenRequest{
		Epoch: h.routes.epoch + 1, CWD: h.state.Cwd, Resume: &key,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = w.Close() })
	h.routes.writer, h.routes.epoch, h.routes.writerInstance = w, w.Source().Epoch, h.source
	h.phase = proto.PhaseLive
}

func TestChildTranscriptDraftAccess(t *testing.T) {
	agent := t.TempDir()
	h := newHandle(&Server{}, "", agent)
	q := childParent(t, h)
	creator, observer := &peer{}, &peer{}
	for _, p := range []*peer{creator, observer} {
		p.ctx, p.out = t.Context(), make(chan outgoing, 1)
		h.subscribeTestPeer(p, proto.SessionRef{ToolDisplay: true})
	}
	h.source, h.state.ID = "owner", "native"
	h.s.backends = childBackends(t, h.source, agent)
	owner, err := h.s.backends.Writer(h.source)
	require.NoError(t, err)
	d, ok := owner.Driver.(interface {
		driver.DraftStore
		FileKey(string, string, os.FileInfo) (driver.NativeKey, error)
	})
	require.That(t, ok)
	const rel = "draft.jsonl"
	h.file = filepath.Join(agent, "sessions", rel)
	require.NoError(t, os.Mkdir(filepath.Dir(h.file), 0700))
	require.NoError(t, os.WriteFile(h.file, nil, 0600))
	h.selected, err = os.Stat(h.file)
	require.NoError(t, err)
	key, err := d.FileKey(rel, h.state.ID, h.selected)
	require.NoError(t, err)
	h.creation = &sessionCreation{creator: creator, store: d, key: key, cwd: agent, instance: h.source}
	openChildWriter(t, h, key)
	q.BindingEpoch = new(h.routes.epoch)

	denied := func(p *peer, code, reason string) {
		t.Helper()
		require.That(t, len(p.out) == 1, "expected immediate rejection")
		var frame proto.Frame
		require.NoError(t, json.Unmarshal((<-p.out).data, &frame))
		require.That(t, len(frame.Result) == 0 && frame.Error != nil && frame.Error.Code == code && frame.Error.Reason == reason &&
			!strings.Contains(frame.Error.Message, rel), frame)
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

	// The header can be mid-append when the read returns. Neither the
	// delayed reply nor a subsequent cache hit may bypass the inode check.
	require.NoError(t, os.WriteFile(h.file, []byte(`{"type":`), 0600))
	e.reading, e.shown, e.readAt = false, true, time.Now()
	e.waiters[0].reply()
	denied(creator, proto.CodeUnavailable, "binding_changed")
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
			h := newHandle(&Server{}, "", "/fixture")
			q := childParent(t, h)
			bindChildHistory(t, h)
			openChildWriter(t, h, h.coldMember.Key)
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
			if change == "epoch" {
				// The old writer alone cannot serve the new epoch.
				h.subsessionTranscript(p, 2, marshal(proto.WorkerTranscriptParams{ID: childID, BindingEpoch: new(h.routes.epoch)}))
				var stale proto.Frame
				require.NoError(t, json.Unmarshal((<-p.out).data, &stale))
				require.That(t, stale.Error != nil && stale.Error.Reason == "binding_changed", stale)
				require.NoError(t, h.routes.writer.Close())
				openChildWriter(t, h, h.coldMember.Key)
			}
			q.BindingEpoch = new(h.routes.epoch)
			if change == "generation" || change == "method" {
				current, err := h.subsessionTask(q)
				require.That(t, err == nil && current.binding(h.routes.epoch) != e.transcriptBinding, "expected a new recording binding")
				require.NoError(t, h.routes.writer.Close())
				h.phase, h.routes.writer = proto.PhaseCold, nil
			}
			h.subsessionTranscript(p, 3, marshal(q))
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
