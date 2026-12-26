package codex

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex/rpc"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func testStreamLimits(t *testing.T) streamLimits {
	t.Helper()
	require.That(t, maxStreamItems == 1024 && maxStreamText == 1<<20 && streamBudget == (4<<20)-maxStreamItems*len(truncated), "production stream limits changed")
	if os.Getenv("MOGU_STRESS") == "1" {
		return streamLimits{}
	}
	return streamLimits{maxItems: 64, maxText: 8 << 10, totalCap: 32 << 10}
}

func TestStreamControlSaturation(t *testing.T) {
	t.Parallel()
	b := binding{events: make(chan driver.Event, 1)}
	for range 128 {
		require.That(t, b.publish(driver.Event{Kind: driver.ApprovalRequested}), "premature overflow")
	}
	require.That(t, !b.publish(driver.Event{Kind: driver.TurnEnded}), "silently lost control or expanded queue")
}

func TestStreamPreviewReplacement(t *testing.T) {
	t.Parallel()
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

func TestStreamOutputLimits(t *testing.T) {
	t.Parallel()
	lim := testStreamLimits(t)
	maxText, totalCap := lim.text(), lim.total()
	b := binding{src: driver.Source{Key: driver.NativeKey{Kind: "codex", Namespace: "test", ID: "thread"}}, active: "turn", events: make(chan driver.Event, 1), items: map[string]streamItem{}, files: map[string]*fileScope{}, streamLimits: lim}
	send := func(method, fields string) {
		t.Helper()
		body := `{"threadId":"thread","turnId":"turn",` + fields + `}`
		require.That(t, b.event(rpc.Event{Method: method, Params: json.RawMessage(body)}), "binding stopped", method)
		require.That(t, b.streamBytes <= totalCap, "turn budget exceeded", b.streamBytes)
	}
	read := func(finished, clipped bool) driver.Event {
		t.Helper()
		require.That(t, len(b.events) == 1, "missing preview")
		e := <-b.events
		require.That(t, e.Display != nil && e.Display.Finished == finished && e.HistoryFingerprint == "" && e.Kind != driver.HistoryStable, "wrong display evidence", e.Kind)
		require.That(t, len(e.Text) <= maxText && utf8.ValidString(e.Text) && strings.HasSuffix(e.Text, truncated) == clipped, "wrong preview", len(e.Text))
		return e
	}
	full := strings.Repeat("x", maxText)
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

	wide := "x" + strings.Repeat("文", maxText/3+1)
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
	// Completed previews release their share of the turn cap to a reply.
	send("item/started", `"item":{"type":"agentMessage","id":"b","text":"`+full+`"}`)
	read(false, false)
	// Tools still running keep theirs, so a later tool fits only a marker.
	for n := range 3 {
		id := strconv.Itoa(n)
		send("item/started", `"item":{"type":"commandExecution","id":"`+id+`","status":"inProgress","command":"demo"}`)
		read(false, false)
		send("item/commandExecution/outputDelta", `"itemId":"`+id+`","delta":"`+full+`"`)
		read(false, n == 2)
	}
	send("item/started", `"item":{"type":"commandExecution","id":"last","status":"inProgress","command":"demo"}`)
	read(false, true)
	send("item/completed", `"item":{"type":"commandExecution","id":"last","status":"completed","command":"demo","aggregatedOutput":"short"}`)
	read(true, true)
	send("item/completed", `"item":{"type":"collabAgentToolCall","id":"worker","tool":"spawnAgent","status":"completed","agentsStates":{"child":{"status":"completed","message":"`+strings.Repeat("x", 4096)+`"}}}`)
	worker := read(true, true)
	require.That(t, worker.Display.DisplayOnly && worker.Display.ToolName == "worker" && len(worker.Display.Details) == 0, "lost worker identity or exceeded budget")
	before := b.streamBytes
	send("item/completed", `"item":{"type":"agentMessage","id":"b","text":"corrected"}`)
	require.That(t, read(true, false).Text == "corrected" && before-b.streamBytes > maxText*9/10, "replacement did not release budget")
}

func TestStreamAfterLongTurn(t *testing.T) {
	t.Parallel()
	lim := testStreamLimits(t)
	maxItems, maxText, totalCap := lim.items(), lim.text(), lim.total()
	for _, mode := range []string{"rows", "finished", "tool", "running", "assistant", "parallel", "oversized"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			b := binding{src: driver.Source{Key: driver.NativeKey{Kind: "codex", Namespace: "test", ID: "thread"}}, active: "turn", events: make(chan driver.Event, 1), items: map[string]streamItem{}, streamLimits: lim}
			send := func(method, fields string) bool {
				return b.event(rpc.Event{Method: method, Params: json.RawMessage(`{"threadId":"thread","turnId":"turn",` + fields + `}`)})
			}
			display := func(method, fields string) driver.Event {
				t.Helper()
				require.That(t, send(method, fields), "disconnected", method)
				require.That(t, len(b.events) == 1, "missing live event", method)
				total := 0
				for _, item := range b.items {
					total += item.size
				}
				require.That(t, b.streamBytes == total && total <= totalCap && len(b.items) <= maxItems, "preview grew past limit")
				return <-b.events
			}
			switch mode {
			case "rows":
				for n := range maxItems + 45 {
					require.Thatf(t, send("item/completed", `"item":{"id":"`+strconv.Itoa(n)+`","type":"contextCompaction"}`), "disconnected at %d", n)
				}
				require.That(t, len(b.events) == 0)
			case "finished", "tool", "running", "assistant", "parallel":
				chunk := strings.Repeat("x", maxText)
				for n := range 4 {
					id := strconv.Itoa(n)
					// Only tools still running may crowd out another tool.
					var e driver.Event
					if mode == "parallel" {
						e = display("item/started", `"item":{"id":"`+id+`","type":"agentMessage","text":"`+chunk+`"}`)
					} else {
						display("item/started", `"item":{"id":"`+id+`","type":"commandExecution","status":"inProgress","command":"demo"}`)
						e = display("item/commandExecution/outputDelta", `"itemId":"`+id+`","delta":"`+chunk+`"`)
					}
					require.That(t, (len(e.Text) == maxText) != (mode == "running" && n == 3), "wrong preview clipped", n)
					if mode != "running" && mode != "parallel" {
						display("item/completed", `"item":{"id":"`+id+`","type":"commandExecution","status":"completed","command":"demo"}`)
					}
				}
			}
			if mode == "tool" {
				display("item/started", `"item":{"id":"next","type":"commandExecution","status":"inProgress","command":"demo"}`)
				next := display("item/commandExecution/outputDelta", `"itemId":"next","delta":"fresh"`)
				require.That(t, next.Text == "fresh" && next.Display.Command == "demo", "finished previews hid a running tool")
			}
			if mode != "assistant" {
				text := "continue"
				if mode == "oversized" {
					text += strings.Repeat("文", maxText/3)
				}
				for _, method := range []string{"item/started", "item/completed"} {
					u := display(method, `"item":{"type":"userMessage","id":"input","content":[{"type":"text","text":"`+text+`"}]}`)
					if mode == "oversized" {
						require.That(t, len(u.Text) <= maxText && utf8.ValidString(u.Text) && strings.HasPrefix(u.Text, "continue") && strings.HasSuffix(u.Text, truncated))
					} else {
						require.That(t, u.Text == text && u.Kind == driver.UserUpdated, "missing user input")
					}
				}
			}
			display("item/started", `"item":{"id":"answer","type":"agentMessage"}`)
			a := display("item/agentMessage/delta", `"itemId":"answer","delta":"latest"`)
			require.That(t, a.Text == "latest" && a.Kind == driver.MessageUpdated)
			if mode == "running" {
				done := display("item/completed", `"item":{"id":"0","type":"commandExecution","status":"completed","command":"demo","aggregatedOutput":"ok"}`)
				require.That(t, done.Display.Finished && done.Text == "ok")
			}
			if mode != "oversized" {
				require.That(t, !send("item/started", `"item":{"id":"0","type":"agentMessage"}`), "lost duplicate protection")
			}
		})
	}
}
