package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func questionClient(t *testing.T, session string, tool Tool) *sdk.ClientSession {
	t.Helper()
	a, b := sdk.NewInMemoryTransports()
	server, err := NewServer(session, tool).Connect(t.Context(), a, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { server.Close() })
	cs, err := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, nil).Connect(t.Context(), b, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func checkMessage(t *testing.T, got string, parts ...string) {
	t.Helper()
	if strings.Contains(got, "private") {
		t.Error("leaked private data")
		return
	}
	checkParts(t, got, parts...)
}

func checkParts(t *testing.T, got string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(got, p) {
			t.Errorf("missing %q in %.200q", p, got)
			break
		}
	}
}

func TestToolContract(t *testing.T) {
	t.Parallel()
	cs := questionClient(t, "active", AskQuestionTool(func(string) Host {
		return func(context.Context, string, []Question) (Response, error) { return Response{}, nil }
	}))
	list, err := cs.ListTools(t.Context(), nil)
	if err != nil || len(list.Tools) != 1 {
		t.Fatalf("list tools: %+v, %v", list, err)
	}
	tool := list.Tools[0]
	checkParts(t, tool.Description, "decision", "clarification", "reply", "blocks", "decline", "free text", "order",
		"all questions", "one call", "parallel", "same session", "rejected",
		"4096", "1024", "16384", "8192", "65536", "UTF-8 bytes", "normalized compact JSON", "HTML")
	type object = map[string]any
	qs := tool.InputSchema.(object)["properties"].(object)["questions"].(object)
	fields := qs["items"].(object)["properties"].(object)
	checkString := func(name string, field object, parts ...string) {
		t.Helper()
		if _, ok := field["maxLength"]; ok {
			t.Errorf("%s: maxLength counts code points, not UTF-8 bytes", name)
		}
		desc, _ := field["description"].(string)
		checkParts(t, desc, parts...)
	}
	checkString("question", fields["question"].(object), "4096 UTF-8 bytes", "multiple lines")
	checkString("options[]", fields["options"].(object)["items"].(object), "1024 UTF-8 bytes", "control characters", "tab", "CR", "LF", "bidi")
}

func TestMultiSelectResult(t *testing.T) {
	t.Parallel()
	cs := questionClient(t, "active", AskQuestionTool(func(string) Host {
		return func(_ context.Context, _ string, qs []Question) (Response, error) {
			return Response{Answers: [][]string{{"one"}, {"a, b", "c\x00"}, {"text", "another"}}}, nil
		}
	}))
	r, err := cs.CallTool(t.Context(), &sdk.CallToolParams{Name: "ask_question", Arguments: json.RawMessage(
		`{"questions":[{"question":"One?"},{"question":"More?","label":"Interests","options":["a, b","c"],"multiSelect":true},{"question":"Anything?","multiSelect":true}]}`)})
	want := map[string]any{"cancelled": false, "answers": []any{"one", []any{"a, b", "c"}, []any{"text", "another"}}}
	if err != nil || r.IsError || !reflect.DeepEqual(r.StructuredContent, want) {
		t.Fatalf("ordered single and multi answers: %+v, %v", r, err)
	}
	if got := r.Content[0].(*sdk.TextContent).Text; !strings.Contains(got, `["a, b","c"]`) {
		t.Fatalf("ambiguous text result: %q", got)
	}
}

func singles(values []string) [][]string {
	answers := make([][]string, len(values))
	for i, value := range values {
		answers[i] = []string{value}
	}
	return answers
}

func TestQuestionnaire(t *testing.T) {
	t.Parallel()
	const text = "👩‍💻 می\u200cروم soft\u00adhyphen"
	questions := []Question{{Text: text + "\nColor?", Options: []string{text, "Red"}}, {Text: "Why?"}}
	answers := []string{"x\x00", "\u202a\xff" + text + "\r\n\t\u2069end"}
	original := slices.Clone(answers)
	tool := AskQuestionTool(func(session string) Host {
		if session != "active" {
			return nil
		}
		return func(_ context.Context, id string, qs []Question) (Response, error) {
			if id != session || !reflect.DeepEqual(qs, questions) {
				t.Errorf("unexpected host request: %s %v", id, qs)
			}
			return Response{Answers: singles(answers)}, nil
		}
	})
	ctx := t.Context()
	if list, err := questionClient(t, "unavailable", tool).ListTools(ctx, nil); err != nil || len(list.Tools) != 0 {
		t.Fatalf("tool exposed without host: %+v, %v", list, err)
	}
	cs := questionClient(t, "active", tool)
	res, err := cs.CallTool(ctx, &sdk.CallToolParams{Name: "ask_question", Arguments: askQuestionInput{questions}})
	if err != nil || res.IsError || len(res.Content) != 1 {
		t.Fatalf("call failed: %+v, %v", res, err)
	}
	if !slices.Equal(answers, original) {
		t.Error("modified host answers")
	}
	want := map[string]any{"cancelled": false, "answers": []any{"x", text + "\r\n\tend"}}
	if got := res.Content[0].(*sdk.TextContent).Text; got != "1. x\n2. "+text+"\r\n\tend" || !reflect.DeepEqual(res.StructuredContent, want) {
		t.Errorf("answers: %q, %+v", got, res.StructuredContent)
	}
}

func TestFormLimits(t *testing.T) {
	t.Parallel()
	cs := questionClient(t, "private-session", AskQuestionTool(func(string) Host {
		return func(_ context.Context, _ string, qs []Question) (Response, error) {
			if len(qs) != 16 || len(qs[0].Options) != 16 {
				t.Errorf("invalid form reached host: %d questions", len(qs))
			}
			return Response{Cancelled: true, Answers: [][]string{{"private"}}}, nil
		}
	}))
	call := func(args any) *sdk.CallToolResult {
		t.Helper()
		r, err := cs.CallTool(t.Context(), &sdk.CallToolParams{Name: "ask_question", Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	many := slices.Repeat([]Question{{Text: "Q"}}, 16)
	many[0].Text = strings.Repeat("a", 4096)
	many[0].Options = slices.Repeat([]string{"A"}, 16)
	many[0].Options[0] = strings.Repeat("b", 1024)
	res := call(askQuestionInput{many})
	if res.IsError || len(res.Content) != 1 || res.Content[0].(*sdk.TextContent).Text != "User declined to answer." ||
		!reflect.DeepEqual(res.StructuredContent, map[string]any{"cancelled": true}) {
		t.Errorf("declining should be a normal result with no partial answers: %+v", res)
	}
	for name, args := range map[string]any{
		"extra":       json.RawMessage(`{"questions":[{"question":"Q"}],"session":"other"}`),
		"extra field": json.RawMessage(`{"questions":[{"question":"Q","id":1}]}`),
		"empty":       askQuestionInput{[]Question{}},
		"count":       askQuestionInput{append(many, Question{Text: "Q"})},
		"options":     askQuestionInput{[]Question{{Text: "Q", Options: slices.Repeat([]string{"a"}, 17)}}},
	} {
		if !call(args).IsError {
			t.Errorf("accepted invalid input: %s", name)
		}
	}
	reject := func(qs []Question, want ...string) {
		t.Helper()
		r := call(askQuestionInput{qs})
		if !r.IsError || len(r.Content) != 1 || r.StructuredContent != nil {
			t.Errorf("expected only a tool error for %v", want)
			return
		}
		checkMessage(t, r.Content[0].(*sdk.TextContent).Text, want...)
	}
	reject([]Question{{Text: " \t"}}, "questions[0].question", "blank")
	reject([]Question{{Text: "private"}, {}}, "questions[1].question", "blank")
	reject([]Question{{Text: "private\x1b[0m"}}, "questions[0].question", "U+001B")
	reject([]Question{{Text: "private\u202e"}}, "questions[0].question", "U+202E")
	reject([]Question{{Text: strings.Repeat("界", 1366)}}, "question", "4098 UTF-8 bytes", "4096", "over by 2")
	reject([]Question{{Text: "private" + strings.Repeat("a", 4090)}}, "question", "4097 UTF-8 bytes", "4096", "over by 1")
	option := func(s string) []Question { return []Question{{Text: "private", Options: []string{"A", s}}} }
	reject(option(" "), "questions[0].options[1]", "blank")
	reject(option(""), "options[1]", "blank")
	reject(option("private\n"), "options[1]", "U+000A")
	reject(option("private\u2066"), "options[1]", "U+2066")
	reject(option(strings.Repeat("界", 342)), "options[1]", "1026 UTF-8 bytes", "1024", "over by 2")
	reject(option(strings.Repeat("a", 1025)), "options[1]", "1025 UTF-8 bytes", "1024", "over by 1")
	reject(slices.Repeat([]Question{{Text: strings.Repeat("a", 4096)}}, 4), "questions", "16463 UTF-8 bytes", "16384", "over by 79")
}

func TestAnswerLimits(t *testing.T) {
	t.Parallel()
	full := "private" + strings.Repeat("b", 8192-len("private"))
	for _, tc := range []struct {
		n       int
		answers []string
		failure error
		want    []string
	}{
		{2, []string{"private"}, nil, []string{"answer", "expected 2", "received 1"}},
		{1, []string{"A", "B"}, nil, []string{"answer", "expected 1", "received 2"}},
		{1, []string{" "}, nil, []string{"answers[0]", "blank"}},
		{2, []string{"private", "\x00\u202e\u2066"}, nil, []string{"answers[1]", "blank"}},
		{1, []string{full + "\x00a"}, nil, []string{"answers[0]", "8193 UTF-8 bytes", "8192", "over by 1"}},
		{8, slices.Repeat([]string{full}, 8), nil, []string{"answers", "65591 UTF-8 bytes", "65536", "over by 55"}},
		{1, []string{"private"}, errors.New("private detail"), []string{"answer"}},
	} {
		ask := askQuestionHandler(&sync.Map{}, func(context.Context, string, []Question) (Response, error) {
			return Response{Answers: singles(tc.answers)}, tc.failure
		})
		res, err := ask(t.Context(), Call{}, askQuestionInput{slices.Repeat([]Question{{Text: "Q"}}, tc.n)})
		if err == nil || res.Structured != nil || res.Text != "" {
			t.Errorf("unsafe handling of host response: %d answers for %d questions, err=%v", len(tc.answers), tc.n, err)
			continue
		}
		checkMessage(t, err.Error(), tc.want...)
	}

	// Eight answers add 55 bytes of JSON framing. Both limits apply after cleaning.
	answers := slices.Repeat([]string{full + "\x00"}, 8)
	answers[7] = full[:8192-55]
	if _, err := (Response{Answers: singles(answers)}).result(make([]Question, 8)); err != nil {
		t.Errorf("rejected cleaned answers at the byte limits: %v", err)
	}
}

func TestCancelledBeforePrompt(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ask := askQuestionHandler(&sync.Map{}, func(context.Context, string, []Question) (Response, error) {
		t.Error("opened a prompt after cancellation")
		return Response{}, nil
	})
	call := Call{Progress: func(float64, string) error {
		cancel()
		return ctx.Err()
	}}
	if _, err := ask(ctx, call, askQuestionInput{[]Question{{Text: "Q"}}}); !errors.Is(err, context.Canceled) {
		t.Errorf("expected cancellation, got %v", err)
	}
}

func TestRebindDuringWithdrawal(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var calls []string
		var withdrawing bool
		release := make(chan struct{})
		tool := AskQuestionTool(func(string) Host {
			return func(ctx context.Context, id string, _ []Question) (Response, error) {
				calls = append(calls, id)
				if len(calls) == 1 {
					<-ctx.Done()
					withdrawing = true
					<-release
				}
				return Response{Cancelled: true}, nil
			}
		})
		old := questionClient(t, "A", tool)
		params := func() *sdk.CallToolParams {
			return &sdk.CallToolParams{Name: "ask_question", Arguments: askQuestionInput{[]Question{{Text: "Q"}}}}
		}
		ctx, cancel := context.WithCancel(t.Context())
		go old.CallTool(ctx, params())
		synctest.Wait()
		cancel()
		synctest.Wait()
		if !withdrawing {
			t.Error("old prompt did not start withdrawing")
		}
		a := questionClient(t, "A", tool)
		if r, err := a.CallTool(t.Context(), params()); err != nil || !r.IsError {
			t.Errorf("expected busy result on rebind: %+v, %v", r, err)
		} else {
			checkMessage(t, r.Content[0].(*sdk.TextContent).Text, "all questions", "one call", "parallel")
		}
		if r, err := questionClient(t, "B", tool).CallTool(t.Context(), params()); err != nil || r.IsError {
			t.Errorf("blocked other session: %+v, %v", r, err)
		}
		close(release)
		synctest.Wait()
		if r, err := a.CallTool(t.Context(), params()); err != nil || r.IsError {
			t.Errorf("blocked after withdrawal: %+v, %v", r, err)
		}
		if !slices.Equal(calls, []string{"A", "B", "A"}) {
			t.Errorf("host calls: %v", calls)
		}
	})
}

func TestWaiting(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var started, withdrawn bool
		host := func(ctx context.Context, id string, _ []Question) (Response, error) {
			if id == "A" && !started {
				started = true
				<-ctx.Done()
				withdrawn = true
			}
			return Response{Answers: [][]string{{"answer"}}}, nil
		}
		var pending sync.Map
		a, b := askQuestionHandler(&pending, host), askQuestionHandler(&pending, host)
		q := askQuestionInput{[]Question{{Text: "Q"}}}
		progress := make(chan float64, 128)
		call := Call{Session: "A", Progress: func(n float64, _ string) error {
			progress <- n
			return nil
		}}
		go func() {
			res, err := a(ctx, call, q)
			if !errors.Is(err, context.Canceled) || res.Text != "" || res.Structured != nil {
				t.Errorf("late answer: %+v, %v", res, err)
			}
		}()
		synctest.Wait()
		if !started || len(progress) != 1 {
			t.Fatal("missing prompt or initial progress")
		}
		if _, err := a(t.Context(), Call{Session: "A"}, q); err == nil {
			t.Error("accepted concurrent questionnaire in same session")
		}
		if _, err := b(t.Context(), Call{Session: "B"}, q); err != nil {
			t.Errorf("blocked another session: %v", err)
		}
		time.Sleep(10 * time.Minute)
		synctest.Wait()
		if withdrawn || len(progress) < 20 {
			t.Fatalf("withdrawn=%v, %d updates", withdrawn, len(progress))
		}
		last := float64(-1)
		for range len(progress) {
			n := <-progress
			if n <= last {
				t.Fatalf("non-increasing progress: %v after %v", n, last)
			}
			last = n
		}
		cancel()
		synctest.Wait()
		time.Sleep(time.Minute)
		synctest.Wait()
		if !withdrawn || len(progress) != 0 {
			t.Fatal("cancellation did not withdraw prompt and stop progress")
		}
		if _, err := a(t.Context(), Call{Session: "A"}, q); err != nil {
			t.Errorf("session still occupied: %v", err)
		}
	})
}
