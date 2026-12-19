//go:build linux

package daemon_test

import (
	"encoding/json"
	"slices"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

// A later text delta is a FIFO barrier even when the preceding update has no
// projection. Never use the feature under comparison to release the fixture.
func parityText(text string) func(proto.Snapshot) bool {
	return func(s proto.Snapshot) bool {
		return s.Meta.Busy && slices.ContainsFunc(s.Items, func(i view.Item) bool {
			return i.Role == "assistant" && i.Text == text
		})
	}
}

func (p *parityRun) stream() {
	p.hold()
	p.emit(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"First"}}`)
	p.check("first delta", parityText("First"))
	p.emit(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":" and second"}}`)
	p.check("second delta", parityText("First and second"))
	// Isolate a single append: compare its wire shape as well as its effect.
	require.That(p.t, len(p.changes) == 1, p.changes)
	p.note("patch:append", p.changes[0])
	p.emit(
		`{"type":"message_update","assistantMessageEvent":{"type":"thinking_delta","contentIndex":1,"delta":"Consider the target"}}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"!"}}`,
	)
	second := p.check("thinking", parityText("First and second!"))
	hasThought := func(i view.Item) bool { return i.Thinking == "Consider the target" }
	p.note("view:thought", slices.ContainsFunc(second.Items, hasThought))

	p.emit(
		`{"type":"message_update","assistantMessageEvent":{"type":"toolcall_start","contentIndex":2,"id":"write-1","toolName":"write"}}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"toolcall_delta","contentIndex":2,"delta":"{\"path\":\"a.txt\",\"content\":\"first"}}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"."}}`,
	)
	partial := p.check("unclosed write arguments", parityText("First and second!."))
	preview, shown := toolItem(partial.Items, "write")
	p.note("view:preview", shown)
	if shown {
		var args struct{ Path, Content string }
		require.NoError(p.t, json.Unmarshal(preview.Arguments, &args))
		require.That(p.t, preview.ToolID == "write-1" && !preview.HasResult && args.Path == "a.txt" && args.Content == "first", preview)
	}

	const args = `{"path":"a.txt","content":"first line"}`
	const write = `{"type":"toolCall","id":"write-1","name":"write","arguments":` + args + `}`
	const read = `{"type":"toolCall","id":"read-1","name":"read","arguments":{"path":"missing.txt"}}`
	p.emit(
		`{"type":"message_update","assistantMessageEvent":{"type":"toolcall_delta","contentIndex":2,"delta":" line\"}"}}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"toolcall_end","contentIndex":2,"toolCall":`+write+`}}`,
		`{"type":"message_end","message":{"role":"assistant","stopReason":"toolUse","content":[{"type":"text","text":"First and second!."},{"type":"thinking","thinking":"Consider the target"},`+write+`,`+read+`]}}`,
		`{"type":"tool_execution_start","toolCallId":"write-1","toolName":"write","args":`+args+`}`,
		`{"type":"tool_execution_update","toolCallId":"write-1","toolName":"write","args":`+args+`,"partialResult":{"content":[{"type":"text","text":"Writing a.txt"}]}}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"Checking"}}`,
	)
	progress := p.check("execution update", parityText("Checking"))
	w, ok := toolItem(progress.Items, "write")
	require.That(p.t, ok && w.ToolID == "write-1" && w.Running, w)
	p.note("view:progress", w.Text)

	// Observe execution results before toolResult history can fill in the text.
	const success = `"content":[{"type":"text","text":"Wrote a.txt"}]`
	const failure = `"content":[{"type":"text","text":"Missing file"}]`
	p.emit(
		`{"type":"tool_execution_end","toolCallId":"write-1","toolName":"write","isError":false,"result":{`+success+`}}`,
		`{"type":"tool_execution_start","toolCallId":"read-1","toolName":"read","args":{"path":"missing.txt"}}`,
		`{"type":"tool_execution_end","toolCallId":"read-1","toolName":"read","isError":true,"result":{`+failure+`}}`,
	)
	results := p.check("live success and failure", func(s proto.Snapshot) bool {
		r, ok := toolItem(s.Items, "read")
		return s.Meta.Busy && ok && r.HasResult && !r.Running
	})
	w, _ = toolItem(results.Items, "write")
	r, _ := toolItem(results.Items, "read")
	require.That(p.t, w.ToolID == "write-1" && w.HasResult && !w.Error && !w.Running && r.ToolID == "read-1" && r.Error, w, r)
	p.note("view:result", []string{w.Text, r.Text})

	p.emit(
		`{"type":"message_end","message":{"role":"toolResult","toolCallId":"write-1","toolName":"write","isError":false,`+success+`}}`,
		`{"type":"message_end","message":{"role":"toolResult","toolCallId":"read-1","toolName":"read","isError":true,`+failure+`}}`,
		`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"Checking complete"}]}}`,
		`{"type":"agent_settled"}`,
	)
	p.awaitOp("run", "completed")
	final := p.check("persisted tool results", func(s proto.Snapshot) bool {
		return !s.Meta.Busy && slices.ContainsFunc(s.Items, func(i view.Item) bool { return i.Text == "Checking complete" })
	})
	w, _ = toolItem(final.Items, "write")
	r, _ = toolItem(final.Items, "read")
	require.That(p.t, slices.ContainsFunc(final.Items, hasThought) && w.Text == "Wrote a.txt" && !w.Error && r.Text == "Missing file" && r.Error, final.Items)
}

func (p *parityRun) workers() {
	p.hold()
	// Use the completed recording from fake_rpc.py. The real Worker reader
	// requires both a live report granting access and a persisted declaration.
	const args = `{"tasks":[{"mode":"implement","title":"Inspect cards","objective":"Inspect cards.go"}]}`
	const taskFields = `"index":0,"mode":"implement","title":"Inspect cards","objective":"Inspect cards.go","modelId":"test/fixture-worker","transcript":{"version":1,"id":"` + tDone + `"}`
	const batch = `"kind":"worker-ui","batchId":"inspect","total":1`
	const running = `{` + batch + `,"status":"running","tasks":[{` + taskFields + `,"status":"running"}]}`
	const done = `{` + batch + `,"status":"completed","completed":1,"tasks":[{` + taskFields + `,"status":"completed","activities":[{"id":"child-read-1","type":"tool","status":"completed","label":"read","detail":"cards.go"}]}]}`
	p.emit(
		`{"type":"message_end","message":{"role":"assistant","stopReason":"toolUse","content":[{"type":"toolCall","id":"parent","name":"worker","arguments":`+args+`}]}}`,
		`{"type":"tool_execution_start","toolCallId":"parent","toolName":"worker","args":`+args+`}`,
		`{"type":"tool_execution_update","toolCallId":"parent","toolName":"worker","partialResult":{"content":[{"type":"text","text":"Inspecting"}],"details":`+running+`}}`,
		`{"type":"tool_execution_start","parentToolCallId":"parent","toolCallId":"child-read-1","toolName":"read","args":{"path":"cards.go"}}`,
		`{"type":"tool_execution_update","parentToolCallId":"parent","toolCallId":"child-read-1","toolName":"read","partialResult":{"content":[{"type":"text","text":"Reading cards.go"}]}}`,
		`{"type":"tool_execution_end","parentToolCallId":"parent","toolCallId":"child-read-1","toolName":"read","result":{"content":[{"type":"text","text":"WORKER_CHILD_TOOL_OUTPUT"}]}}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"Reviewing"}}`,
	)
	parent := func(s proto.Snapshot) view.Item {
		p.t.Helper()
		for _, i := range s.Items {
			require.That(p.t, i.ToolID != "child-read-1" && i.ToolName != "read" && i.Text != "WORKER_CHILD_TOOL_OUTPUT", "orphan child", i)
		}
		item, ok := toolItem(s.Items, "worker")
		require.That(p.t, ok && item.ToolID == "parent", s.Items)
		return item
	}
	live := parent(p.check("nested read under worker", parityText("Reviewing")))
	require.That(p.t, live.Running, live)
	if len(live.Details) > 0 {
		var d workerDetails
		require.NoError(p.t, json.Unmarshal(live.Details, &d))
		require.That(p.t, d.Kind == "worker-ui" && len(d.Tasks) == 1 && d.Tasks[0].Status == "running", live)
	}

	const result = `"content":[{"type":"text","text":"Cards inspected"}],"details":` + done
	p.emit(
		`{"type":"tool_execution_end","toolCallId":"parent","toolName":"worker","result":{`+result+`}}`,
		`{"type":"message_end","message":{"role":"toolResult","toolCallId":"parent","toolName":"worker","isError":false,`+result+`}}`,
		`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"Reviewing complete"}]}}`,
		`{"type":"agent_settled"}`,
	)
	p.awaitOp("run", "completed")
	final := p.check("worker task recorded", func(s proto.Snapshot) bool {
		return !s.Meta.Busy && slices.ContainsFunc(s.Items, func(i view.Item) bool { return i.Text == "Reviewing complete" })
	})
	item := parent(final)
	var details workerDetails
	require.NoError(p.t, json.Unmarshal(item.Details, &details))
	require.That(p.t, item.HasResult && !item.Running && details.Kind == "worker-ui" && len(details.Tasks) == 1 &&
		details.Tasks[0].Title == "Inspect cards" && details.Tasks[0].Status == "completed", item)
	ref := proto.WorkerTranscriptParams{Session: p.h, ToolID: item.ToolID, Task: task(0), BindingEpoch: &final.Meta.BindingEpoch}
	var child proto.WorkerTranscript
	if err := p.call(proto.MethodSessionWorkerTranscript, ref, &child); err != nil {
		// The full rejection is a measured difference, not an empty transcript.
		return
	}
	read, ok := toolItem(child.Items, "read")
	require.That(p.t, child.ID == tDone && child.Ended && !child.Incomplete && ok && read.ToolID == "child-read-1" &&
		read.Text == "WORKER_CHILD_TOOL_OUTPUT" && slices.ContainsFunc(child.Items, func(i view.Item) bool { return i.Text == "WORKER_CHILD_DONE 2" }), child)
}
