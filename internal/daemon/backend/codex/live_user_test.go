package codex

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex/native"
	"github.com/yaocccc/mogu/internal/daemon/backend/codex/rpc"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/require"
)

func TestCodexLiveUserAndUsage(t *testing.T) {
	k := driver.NativeKey{Kind: "codex", Namespace: "test", ID: "thread"}
	b := binding{src: driver.Source{Epoch: 1, Key: k}, active: "turn", events: make(chan driver.Event, 8), items: map[string]streamItem{}}
	send := func(method, body string) {
		t.Helper()
		require.That(t, b.event(rpc.Event{Method: method, Params: json.RawMessage(body)}), "rejected", method)
	}
	const user = `{"threadId":"thread","turnId":"turn","item":{"id":"u","type":"userMessage","content":[{"type":"text","text":"hello"},{"type":"image","url":"data:image/png;base64,YWJj"}]}}`
	cursor, err := native.Cursor(k, "turn", "u")
	require.NoError(t, err)
	for _, method := range []string{"item/started", "item/completed"} {
		send(method, user)
		require.That(t, len(b.events) > 0, "missing native user event")
		e := <-b.events
		require.That(t, e.Kind == driver.UserUpdated && e.ItemID == cursor && e.Text == "hello" && e.Display != nil && len(e.Display.Images) == 1 && e.Display.Images[0].Data == "YWJj", e)
	}
	require.That(t, b.streamBytes == len("helloYWJj"), "double counted user")
	send("thread/tokenUsage/updated", `{"threadId":"thread","turnId":"turn","tokenUsage":{"total":{"outputTokens":900},"last":{"inputTokens":30,"outputTokens":7,"totalTokens":37}}}`)
	require.That(t, len(b.events) > 0, "missing usage event")
	e := <-b.events
	d := e.Display
	require.That(t, e.Kind == driver.StatsUpdated && d != nil && d.InputTokens != nil && *d.InputTokens == 30 && d.OutputTokens != nil && *d.OutputTokens == 7, e)
	send("item/completed", `{"threadId":"thread","turnId":"different","item":{"id":"other","type":"userMessage","content":[{"type":"text","text":"wrong turn"}]}}`)
	require.That(t, len(b.events) == 0, "leaked unrelated turn")

	// Even a suppressed malformed user item occupies one native slot.
	send("item/started", `{"threadId":"thread","turnId":"turn","item":{"id":"bad","type":"userMessage","content":null}}`)
	require.That(t, len(b.events) == 0, "malformed item projected")
	send("item/completed", `{"threadId":"thread","turnId":"turn","item":{"id":"u2","type":"userMessage","content":[{"type":"text","text":"hello"}]}}`)
	bad, err := native.Cursor(k, "turn", "bad")
	require.NoError(t, err)
	require.That(t, len(b.events) == 1, "missing completed-only user item")
	want := []string{cursor, bad, (<-b.events).ItemID}
	got := b.UserCursors("turn")
	require.That(t, slices.Equal(got, want) && len(b.UserCursors("different")) == 0, got)
	got[0] = ""
	require.That(t, slices.Equal(b.UserCursors("turn"), want), "caller mutated cursor snapshot")
}

func TestMCPCompletedError(t *testing.T) {
	b := binding{src: driver.Source{Key: driver.NativeKey{Kind: "codex", Namespace: "test", ID: "thread"}}, active: "turn", events: make(chan driver.Event, 8), items: map[string]streamItem{}}
	for _, state := range []string{"started", "completed"} {
		status := "inProgress"
		if state == "completed" {
			status = "completed"
		}
		body := json.RawMessage(`{"threadId":"thread","turnId":"turn","item":{"type":"mcpToolCall","id":"id","server":"local","tool":"example","status":"` + status + `","result":{"isError":true}}}`)
		require.That(t, b.event(rpc.Event{Method: "item/" + state, Params: body}) && len(b.events) == 1, state)
		e := <-b.events
		require.That(t, e.Display != nil && e.Display.Failed == (state == "completed"), e.Display)
	}
}

func TestCodexCompletedAnswer(t *testing.T) {
	b := binding{src: driver.Source{Key: driver.NativeKey{Kind: "codex", Namespace: "test", ID: "thread"}}, active: "turn", events: make(chan driver.Event, 8), items: map[string]streamItem{}}
	for _, phase := range []string{"commentary", "final_answer"} {
		body := json.RawMessage(`{"threadId":"thread","turnId":"turn","item":{"type":"agentMessage","id":"` + phase + `","text":"answer","phase":"` + phase + `"}}`)
		for _, method := range []string{"item/started", "item/completed"} {
			require.That(t, b.event(rpc.Event{Method: method, Params: body}), method)
			require.That(t, len(b.events) > 0, "missing agent message")
			e := <-b.events
			want := phase == "final_answer" && method == "item/completed"
			require.That(t, e.Kind == driver.MessageUpdated && e.Display != nil && e.Display.Finished == want, e)
		}
	}
}

func TestCodexStandaloneAnswer(t *testing.T) {
	k := driver.NativeKey{Kind: "codex", Namespace: "test", ID: "thread"}
	b := binding{src: driver.Source{Key: k}, active: "turn", events: make(chan driver.Event, 4), items: map[string]streamItem{}}
	send := func(turn string) bool {
		body := json.RawMessage(`{"threadId":"thread","turnId":"` + turn + `","item":{"type":"agentMessage","id":"m","text":"checking","phase":"commentary"}}`)
		return b.event(rpc.Event{Method: "item/completed", Params: body})
	}
	require.That(t, send("previous") && len(b.events) == 0, "stale completion escaped")
	require.That(t, send("turn") && len(b.events) == 1, "lost self-contained commentary")
	e := <-b.events
	id, err := native.Cursor(k, "turn", "m")
	require.NoError(t, err)
	require.That(t, e.Kind == driver.MessageUpdated && e.ItemID == id && e.Text == "checking" && e.Display != nil && !e.Display.Finished, e)
	require.That(t, !send("turn") && len(b.events) == 0, "accepted a duplicate completion")
}

func TestCodexRunUsage(t *testing.T) {
	b := binding{src: driver.Source{Key: driver.NativeKey{Kind: "codex", Namespace: "test", ID: "thread"}}, active: "a", events: make(chan driver.Event, 8)}
	send := func(turn, usage string) *driver.DisplayUpdate {
		t.Helper()
		data := `{"threadId":"thread","turnId":"` + turn + `","tokenUsage":` + usage + `}`
		require.That(t, b.event(rpc.Event{Method: "thread/tokenUsage/updated", Params: json.RawMessage(data)}), "invalid usage")
		select {
		case e := <-b.events:
			return e.Display
		default:
			return nil
		}
	}
	check := func(d *driver.DisplayUpdate, calls, output int) {
		t.Helper()
		require.Thatf(t, d != nil && d.ModelCalls == calls && d.OutputTokens != nil && *d.OutputTokens == output, "want %d calls and %d tokens, got %+v", calls, output, d)
	}
	const first = `{"total":{"totalTokens":1000,"outputTokens":900},"last":{"inputTokens":30,"outputTokens":7,"totalTokens":37}}`
	const second = `{"total":{"totalTokens":1037,"outputTokens":907},"last":{"inputTokens":30,"outputTokens":7,"totalTokens":37}}`
	const third = `{"total":{"totalTokens":1090,"outputTokens":916},"last":{"inputTokens":44,"outputTokens":9,"totalTokens":53}}`
	one := send("a", first)
	send("a", first)                // repeated usage, no extra call
	check(send("a", second), 2, 14) // same last-call sizes, new cumulative usage
	require.That(t, send("a", first) == nil, "stale usage escaped")
	send("a", `{"last":{"totalTokens":42,"outputTokens":0}}`) // context only
	require.That(t, send("other", third) == nil, "accepted another turn's usage")
	three := send("a", third)
	check(three, 3, 23)
	check(one, 1, 7)
	require.That(t, *three.InputTokens == 44 && *three.ContextTokens == 53, "latest context was summed", three)
	b.active = "b"
	const partial = `{"last":{"inputTokens":30,"outputTokens":7,"totalTokens":37}}`
	check(send("b", partial), 1, 7)
	send("b", partial)
	check(send("b", `{"last":{"inputTokens":38,"outputTokens":6,"totalTokens":44}}`), 2, 13)
}

func TestCodexAsyncItemDoesNotRequestInput(t *testing.T) {
	b := binding{src: driver.Source{Key: driver.NativeKey{Kind: "codex", Namespace: "test", ID: "thread"}}, active: "turn", events: make(chan driver.Event, 8), items: map[string]streamItem{}}
	body := json.RawMessage(`{"threadId":"thread","turnId":"turn","item":{"type":"agentMessage","id":"Q","delivery":"async","questions":[{"title":"Which?","options":["yes","no"]}]}}`)
	require.That(t, b.event(rpc.Event{Method: "item/completed", Params: body}), "rejected assistant item")
	require.That(t, len(b.events) == 0, "a standalone question-only item produced an interactive event")
}

func TestCodexUnsupportedInput(t *testing.T) {
	const method = "item/tool/requestUserInput"
	for name, body := range map[string]string{
		"secret":          `"isBlocking":true,"questions":[{"id":"a","question":"Choose","isSecret":true}]`,
		"empty":           `"isBlocking":true,"questions":[]`,
		"dup_id":          `"isBlocking":true,"questions":[{"id":"a","question":"Q1"},{"id":"a","question":"Q2"}]`,
		"control_in_text": `"isBlocking":true,"questions":[{"id":"a","question":"Bad\u0007bell"}]`,
		"bidi_in_text":    `"isBlocking":true,"questions":[{"id":"a","question":"Bad\u202etext"}]`,
		"dup_option":      `"isBlocking":true,"questions":[{"id":"a","question":"Q","options":[{"label":"x","description":""},{"label":"x","description":""}]}]`,
	} {
		t.Run(name, func(t *testing.T) {
			var p params
			require.That(t, decodeRequest(method, json.RawMessage(`{"threadId":"thread","turnId":"turn","itemId":"item",`+body+`}`), &p), "decode")
			_, err := ask(method, p, "")
			require.That(t, err == unsupported, "unexpected input prompt")
		})
	}
	// Default mode may send isBlocking:false or omit it, and ordinary questions
	// may contain newlines or technical terms like "token" / "password".
	for name, body := range map[string]string{
		"nonblocking": `"isBlocking":false,"questions":[{"id":"auth","header":"Auth","question":"Line 1\nUse JWT access token or password auth?","isOther":true,"options":[{"label":"JWT token","description":"Stateless bearer token"}]}]`,
		"omitted":     `"questions":[{"id":"q1","question":"Pick?"},{"id":"q2","question":"Why?"}]`,
	} {
		t.Run("accept_"+name, func(t *testing.T) {
			var p params
			require.That(t, decodeRequest(method, json.RawMessage(`{"threadId":"thread","turnId":"turn","itemId":"item",`+body+`}`), &p), "decode")
			q, err := ask(method, p, "")
			require.That(t, err == nil && q.userInput != nil, q, err)
		})
	}
}

func TestCodexSpeedTiers(t *testing.T) {
	var m model
	require.NoError(t, json.Unmarshal([]byte(`{"serviceTiers":[{"id":"priority","name":"Fast"},{"id":"ultra_fast","name":"Ultra Fast"},{"id":"unrelated"}]}`), &m))
	tiers := m.speeds()
	require.That(t, len(tiers) == 3 && tiers["normal"] == "default" && tiers["fast"] == "priority" && tiers["ultrafast"] == "ultra_fast", tiers)
	require.That(t, (model{}).speeds() == nil, "invented tiers")
	tiers = (model{AdditionalSpeedTiers: []string{"fast"}}).speeds()
	require.That(t, tiers["fast"] == "fast" && tiers["ultrafast"] == "", tiers)
}

func TestCodexColdDisplaySettings(t *testing.T) {
	var v thread
	require.NoError(t, json.Unmarshal([]byte(`{"name":"Imported title","model":"gpt-example","modelProvider":"external","reasoningEffort":"high"}`), &v))
	var p session.ProjectedSpan
	v.displaySettings(&p)
	require.That(t, p.Name == "Imported title" && p.Model.ID == "gpt-example" && p.Model.Provider == "codex" && p.Thinking == "high", p)
}
