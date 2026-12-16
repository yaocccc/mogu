package codex

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex/rpc"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestStreamControlSaturation(t *testing.T) {
	b := binding{events: make(chan driver.Event, 1)}
	for range 128 {
		require.That(t, b.publish(driver.Event{Kind: driver.ApprovalRequested}), "premature overflow")
	}
	require.That(t, !b.publish(driver.Event{Kind: driver.TurnEnded}), "silently lost control or expanded queue")
}

func TestStreamPreviewReplacement(t *testing.T) {
	var item streamItem
	e := driver.Event{Text: "a", Display: &driver.DisplayUpdate{Command: "demo"}}
	item.preview(&e, "文", streamBudget)
	first := e
	item.preview(&e, "!", streamBudget)
	second := e
	e.Text = "b字?" // A same-length snapshot can correct the entire prefix.
	item.preview(&e, "", streamBudget)
	size := item.preview(&e, "+", streamBudget)
	require.That(t, first.Text == "a文" && second.Text == "a文!", "published prefix changed")
	require.That(t, e.Text == "b字?+" && size == len("demob字?+"), "stale prefix or budget", e.Text, size)
}

func BenchmarkStreamItemPreview(b *testing.B) {
	delta := strings.Repeat("x", 64)
	const count = 1024
	b.SetBytes(int64(count * len(delta)))
	b.ReportAllocs()
	for b.Loop() {
		var item streamItem
		e := driver.Event{Display: &driver.DisplayUpdate{}}
		for range count {
			item.preview(&e, delta, streamBudget)
		}
		if len(e.Text) != count*len(delta) {
			b.Fatal("lost streamed text")
		}
	}
}

func TestStreamOutputLimits(t *testing.T) {
	b := binding{src: driver.Source{Key: driver.NativeKey{Kind: "codex", Namespace: "test", ID: "thread"}}, active: "turn", events: make(chan driver.Event, 1), items: map[string]streamItem{}, files: map[string]*fileScope{}}
	send := func(method, fields string) {
		t.Helper()
		body := `{"threadId":"thread","turnId":"turn",` + fields + `}`
		require.That(t, b.event(rpc.Event{Method: method, Params: json.RawMessage(body)}), "binding stopped", method)
		require.That(t, b.streamBytes <= 4<<20, "turn budget exceeded", b.streamBytes)
	}
	read := func(finished, clipped bool) driver.Event {
		t.Helper()
		require.That(t, len(b.events) == 1, "missing preview")
		e := <-b.events
		require.That(t, e.Display != nil && e.Display.Finished == finished && e.HistoryFingerprint == "" && e.Kind != driver.HistoryStable, "wrong display evidence", e.Kind)
		require.That(t, len(e.Text) <= 1<<20 && utf8.ValidString(e.Text) && strings.HasSuffix(e.Text, truncated) == clipped, "wrong preview", len(e.Text))
		return e
	}
	full := strings.Repeat("x", 1<<20)
	send("item/started", `"item":{"type":"commandExecution","id":"c","command":"demo","status":"inProgress"}`)
	read(false, false)
	send("item/commandExecution/outputDelta", `"itemId":"c","delta":"`+full+`"`)
	require.That(t, read(false, false).Text == full, "clipped exact limit")
	send("item/commandExecution/outputDelta", `"itemId":"c","delta":"y"`)
	read(false, true)
	send("item/commandExecution/outputDelta", `"itemId":"c","delta":"ignored"`)
	require.That(t, len(b.events) == 0, "extended an incomplete prefix")
	send("item/completed", `"item":{"type":"commandExecution","id":"c","status":"completed","command":"demo","aggregatedOutput":"final`+full+`"}`)
	require.That(t, strings.HasPrefix(read(true, true).Text, "final"), "aggregate did not replace clipped preview")

	wide := "x" + strings.Repeat("文", (1<<20)/3+1)
	send("item/started", `"item":{"type":"fileChange","id":"f","changes":[],"status":"inProgress"}`)
	read(false, false)
	send("item/fileChange/outputDelta", `"itemId":"f","delta":"`+wide+`"`)
	file := read(false, true)
	send("item/completed", `"item":{"type":"fileChange","id":"f","changes":[],"status":"failed"}`)
	failed := read(true, true)
	require.That(t, failed.Text == file.Text && failed.Display.Failed && json.Valid(failed.Display.Details), "lost clipped file result")

	send("item/started", `"item":{"type":"agentMessage","id":"a"}`)
	read(false, false)
	send("item/agentMessage/delta", `"itemId":"a","delta":"`+wide+`"`)
	read(false, true)
	send("item/completed", `"item":{"type":"agentMessage","id":"a","text":"`+wide+`"}`)
	read(true, true)
	send("item/started", `"item":{"type":"collabAgentToolCall","id":"worker","tool":"spawnAgent","status":"inProgress"}`)
	require.That(t, len(read(false, false).Display.Details) > 0, "missing worker start")
	// Each of the next two snapshots fits the item cap, not the turn cap.
	send("item/started", `"item":{"type":"agentMessage","id":"b","text":"`+full+`"}`)
	read(false, true)
	send("item/started", `"item":{"type":"commandExecution","id":"last","status":"inProgress","command":"demo"}`)
	read(false, true)
	send("item/completed", `"item":{"type":"commandExecution","id":"last","status":"completed","command":"demo","aggregatedOutput":"short"}`)
	read(true, true)
	send("item/completed", `"item":{"type":"collabAgentToolCall","id":"worker","tool":"spawnAgent","status":"completed","agentsStates":{"child":{"status":"completed","message":"`+strings.Repeat("x", 4096)+`"}}}`)
	worker := read(true, true)
	require.That(t, worker.Display.ToolName == "worker" && len(worker.Display.Details) == 0, "lost worker identity or exceeded budget")
	before := b.streamBytes
	send("item/completed", `"item":{"type":"agentMessage","id":"b","text":"corrected"}`)
	require.That(t, read(true, false).Text == "corrected" && before-b.streamBytes > 900<<10, "replacement did not release budget")
}
