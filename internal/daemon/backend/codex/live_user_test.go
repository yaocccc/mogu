package codex

import (
	"encoding/json"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex/native"
	"github.com/yaocccc/mogu/internal/daemon/backend/codex/rpc"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

func TestCodexLiveUserAndUsage(t *testing.T) {
	k := driver.NativeKey{Kind: "codex", Namespace: "test", ID: "thread"}
	b := binding{src: driver.Source{Epoch: 1, Key: k}, active: "turn", events: make(chan driver.Event, 8), items: map[string]streamItem{}}
	send := func(method, body string) {
		t.Helper()
		if !b.event(rpc.Event{Method: method, Params: json.RawMessage(body)}) {
			t.Fatal("rejected", method)
		}
	}
	const user = `{"threadId":"thread","turnId":"turn","item":{"id":"u","type":"userMessage","content":[{"type":"text","text":"hello"},{"type":"image","url":"data:image/png;base64,YWJj"}]}}`
	cursor, err := native.Cursor(k, "turn", "u")
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"item/started", "item/completed"} {
		send(method, user)
		select {
		case e := <-b.events:
			if e.Kind != driver.UserUpdated || e.ItemID != cursor || e.Text != "hello" || e.Display == nil || len(e.Display.Images) != 1 || e.Display.Images[0].Data != "YWJj" {
				t.Fatal(e)
			}
		default:
			t.Fatal("missing native user event")
		}
	}
	if b.streamBytes != len("helloYWJj") {
		t.Fatal("double counted user")
	}
	send("thread/tokenUsage/updated", `{"threadId":"thread","turnId":"turn","tokenUsage":{"total":{"outputTokens":900},"last":{"inputTokens":30,"outputTokens":7,"totalTokens":37}}}`)
	select {
	case e := <-b.events:
		d := e.Display
		if e.Kind != driver.StatsUpdated || d == nil || d.InputTokens == nil || *d.InputTokens != 30 || d.OutputTokens == nil || *d.OutputTokens != 7 {
			t.Fatal(e)
		}
	default:
		t.Fatal("missing usage event")
	}
	b.prefixedTurn = true
	send("item/completed", `{"threadId":"thread","turnId":"turn","item":{"id":"handoff","type":"userMessage","content":[{"type":"text","text":"private prefix"}]}}`)
	b.prefixedTurn = false
	send("item/completed", `{"threadId":"thread","turnId":"different","item":{"id":"other","type":"userMessage","content":[{"type":"text","text":"wrong turn"}]}}`)
	if len(b.events) != 0 {
		t.Fatal("leaked transfer or unrelated turn")
	}
}

func TestCodexRunUsage(t *testing.T) {
	b := binding{src: driver.Source{Key: driver.NativeKey{Kind: "codex", Namespace: "test", ID: "thread"}}, active: "a", events: make(chan driver.Event, 8)}
	send := func(turn, usage string) *driver.DisplayUpdate {
		t.Helper()
		data := `{"threadId":"thread","turnId":"` + turn + `","tokenUsage":` + usage + `}`
		if !b.event(rpc.Event{Method: "thread/tokenUsage/updated", Params: json.RawMessage(data)}) {
			t.Fatal("invalid usage")
		}
		select {
		case e := <-b.events:
			return e.Display
		default:
			return nil
		}
	}
	check := func(d *driver.DisplayUpdate, calls, output int) {
		t.Helper()
		if d == nil || d.ModelCalls != calls || d.OutputTokens == nil || *d.OutputTokens != output {
			t.Fatalf("want %d calls and %d tokens, got %+v", calls, output, d)
		}
	}
	const first = `{"total":{"totalTokens":1000,"outputTokens":900},"last":{"inputTokens":30,"outputTokens":7,"totalTokens":37}}`
	const second = `{"total":{"totalTokens":1037,"outputTokens":907},"last":{"inputTokens":30,"outputTokens":7,"totalTokens":37}}`
	const third = `{"total":{"totalTokens":1090,"outputTokens":916},"last":{"inputTokens":44,"outputTokens":9,"totalTokens":53}}`
	one := send("a", first)
	send("a", first)                // repeated usage, no extra call
	check(send("a", second), 2, 14) // same last-call sizes, new cumulative usage
	if send("a", first) != nil {
		t.Fatal("stale usage escaped")
	}
	send("a", `{"last":{"totalTokens":42,"outputTokens":0}}`) // context only
	if send("other", third) != nil {
		t.Fatal("accepted another turn's usage")
	}
	three := send("a", third)
	check(three, 3, 23)
	check(one, 1, 7)
	if *three.InputTokens != 44 || *three.ContextTokens != 53 {
		t.Fatal("latest context was summed", three)
	}
	b.active = "b"
	const partial = `{"last":{"inputTokens":30,"outputTokens":7,"totalTokens":37}}`
	check(send("b", partial), 1, 7)
	send("b", partial)
	check(send("b", `{"last":{"inputTokens":38,"outputTokens":6,"totalTokens":44}}`), 2, 13)
}

func TestCodexAsyncMessageQuestions(t *testing.T) {
	b := binding{src: driver.Source{Key: driver.NativeKey{Kind: "codex", Namespace: "test", ID: "thread"}}, active: "turn", events: make(chan driver.Event, 8), items: map[string]streamItem{}}
	body := json.RawMessage(`{"threadId":"thread","turnId":"turn","item":{"type":"agentMessage","id":"Q","delivery":"async","questions":[{"title":"Which?","options":["yes","no"]},{"title":"Details?","options":null}]}}`)
	for i, method := range []string{"item/started", "item/completed"} {
		if !b.event(rpc.Event{Method: method, Params: body}) || len(b.events) != 1 {
			t.Fatal(method)
		}
		ev := <-b.events
		if i == 1 && len(ev.Display.Questions) != 0 {
			t.Fatal("duplicate prompt")
		}
		if i == 0 && (len(ev.Display.Questions) != 2 || ev.Display.Questions[0].Options[1] != "no" || ev.Display.Questions[1].Text != "Details?") {
			t.Fatal(ev.Display)
		}
	}
}

func TestCodexQuestionForm(t *testing.T) {
	const method = "item/tool/requestUserInput"
	var p params
	if !decodeRequest(method, json.RawMessage(`{"threadId":"thread","turnId":"turn","itemId":"item","isBlocking":false,"questions":[{"id":"a","question":"Choose","isOther":true,"options":[{"label":"one","description":"test"}]},{"id":"b","question":"Why?"}]}`), &p) {
		t.Fatal("decode")
	}
	q, err := ask(method, p, "")
	if err != nil || q.title != driver.QuestionnaireTitle || len(q.form) != 2 || q.keys[1] != "b" {
		t.Fatal(q, err)
	}
	if _, ok := q.form.Answers(`{"answers":[{"completed":true,"answers":["one"]}]}`); ok {
		t.Fatal("incomplete reply accepted")
	}
	p.Questions[1].IsSecret = true
	if _, err = ask(method, p, ""); err == nil {
		t.Fatal("secret prompt exposed")
	}
}

func TestCodexSpeedTiers(t *testing.T) {
	var m model
	if err := json.Unmarshal([]byte(`{"serviceTiers":[{"id":"priority","name":"Fast"},{"id":"ultra_fast","name":"Ultra Fast"},{"id":"unrelated"}]}`), &m); err != nil {
		t.Fatal(err)
	}
	tiers := m.speeds()
	if len(tiers) != 3 || tiers["normal"] != "default" || tiers["fast"] != "priority" || tiers["ultrafast"] != "ultra_fast" {
		t.Fatal(tiers)
	}
	if (model{}).speeds() != nil {
		t.Fatal("invented tiers")
	}
	if tiers := (model{AdditionalSpeedTiers: []string{"fast"}}).speeds(); tiers["fast"] != "fast" || tiers["ultrafast"] != "" {
		t.Fatal(tiers)
	}
}

func TestCodexColdDisplaySettings(t *testing.T) {
	var v thread
	if err := json.Unmarshal([]byte(`{"name":"Imported title","model":"gpt-example","modelProvider":"external","reasoningEffort":"high"}`), &v); err != nil {
		t.Fatal(err)
	}
	var p session.ProjectedSpan
	v.displaySettings(&p)
	if p.Name != "Imported title" || p.Model.ID != "gpt-example" || p.Model.Provider != "codex" || p.Thinking != "high" {
		t.Fatal(p)
	}
}
