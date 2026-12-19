package askquestion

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
	"github.com/yaocccc/mogu/internal/daemon/mcp"
)

func client(t *testing.T, session string, tool mcp.Tool) *sdk.ClientSession {
	t.Helper()
	a, b := sdk.NewInMemoryTransports()
	server, err := mcp.NewServer(session, tool).Connect(t.Context(), a, nil)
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

func TestQuestionnaire(t *testing.T) {
	questions := []Question{{Text: "Color?", Options: []string{"Green", "Red"}}, {Text: "Why?"}}
	tool := Tool(func(session string) Host {
		if session != "active" {
			return nil
		}
		return func(_ context.Context, id string, qs []Question) (Response, error) {
			if id != session || !reflect.DeepEqual(qs, questions) {
				t.Errorf("unexpected host request: %s %v", id, qs)
			}
			return Response{Answers: []string{"Blue", "The sea"}}, nil
		}
	})
	ctx := t.Context()
	if list, err := client(t, "unavailable", tool).ListTools(ctx, nil); err != nil || len(list.Tools) != 0 {
		t.Fatalf("tool exposed without host: %+v, %v", list, err)
	}
	cs := client(t, "active", tool)
	res, err := cs.CallTool(ctx, &sdk.CallToolParams{Name: "ask_question", Arguments: input{questions}})
	if err != nil || res.IsError || len(res.Content) != 1 {
		t.Fatalf("call failed: %+v, %v", res, err)
	}
	want := map[string]any{"cancelled": false, "answers": []any{"Blue", "The sea"}}
	if got := res.Content[0].(*sdk.TextContent).Text; got != "1. Blue\n2. The sea" || !reflect.DeepEqual(res.StructuredContent, want) {
		t.Errorf("answers: %q, %+v", got, res.StructuredContent)
	}
}

func TestFormLimits(t *testing.T) {
	cs := client(t, "active", Tool(func(string) Host {
		return func(_ context.Context, _ string, qs []Question) (Response, error) {
			if len(qs) != 16 || len(qs[0].Options) != 16 {
				t.Errorf("invalid form reached host: %d questions", len(qs))
			}
			return Response{Cancelled: true, Answers: []string{"private"}}, nil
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
	res := call(input{many})
	if res.IsError || len(res.Content) != 1 || res.Content[0].(*sdk.TextContent).Text != "User declined to answer." ||
		!reflect.DeepEqual(res.StructuredContent, map[string]any{"cancelled": true}) {
		t.Errorf("declining should be a normal result with no partial answers: %+v", res)
	}
	for name, args := range map[string]any{
		"extra":        json.RawMessage(`{"questions":[{"question":"Q"}],"session":"other"}`),
		"extra field":  json.RawMessage(`{"questions":[{"question":"Q","id":1}]}`),
		"empty":        input{[]Question{}},
		"count":        input{append(many, Question{Text: "Q"})},
		"text":         input{[]Question{{Text: " \t"}}},
		"text bytes":   input{[]Question{{Text: strings.Repeat("界", 1366)}}},
		"control":      input{[]Question{{Text: "\x1b[0m"}}},
		"options":      input{[]Question{{Text: "Q", Options: slices.Repeat([]string{"a"}, 17)}}},
		"blank option": input{[]Question{{Text: "Q", Options: []string{" "}}}},
		"option bytes": input{[]Question{{Text: "Q", Options: []string{strings.Repeat("界", 342)}}}},
		"total":        input{slices.Repeat([]Question{{Text: strings.Repeat("a", 4096)}}, 4)},
	} {
		if !call(args).IsError {
			t.Errorf("accepted invalid input: %s", name)
		}
	}
}

func TestAnswerLimits(t *testing.T) {
	full := strings.Repeat("b", 8192)
	for _, tc := range []struct {
		n       int
		answers []string
		failure error
	}{
		{2, []string{"A"}, nil}, {1, []string{"A", "B"}, nil}, {1, []string{" "}, nil},
		{1, []string{full + "a"}, nil}, {8, slices.Repeat([]string{full}, 8), nil},
		{1, []string{"x\x00"}, nil}, {1, nil, errors.New("private detail")},
	} {
		ask := handler(&sync.Map{}, func(context.Context, string, []Question) (Response, error) {
			return Response{Answers: tc.answers}, tc.failure
		})
		res, err := ask(t.Context(), mcp.Call{}, input{slices.Repeat([]Question{{Text: "Q"}}, tc.n)})
		if err == nil || strings.Contains(err.Error(), "private") || res.Structured != nil || res.Text != "" {
			t.Errorf("unsafe handling of host response: %d answers for %d questions, err=%v", len(tc.answers), tc.n, err)
		}
	}
}

func TestCancelledBeforePrompt(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ask := handler(&sync.Map{}, func(context.Context, string, []Question) (Response, error) {
		t.Error("opened a prompt after cancellation")
		return Response{}, nil
	})
	call := mcp.Call{Progress: func(float64, string) error {
		cancel()
		return ctx.Err()
	}}
	if _, err := ask(ctx, call, input{[]Question{{Text: "Q"}}}); !errors.Is(err, context.Canceled) {
		t.Errorf("expected cancellation, got %v", err)
	}
}

func TestRebindDuringWithdrawal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls []string
		var withdrawing bool
		release := make(chan struct{})
		tool := Tool(func(string) Host {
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
		old := client(t, "A", tool)
		params := func() *sdk.CallToolParams {
			return &sdk.CallToolParams{Name: "ask_question", Arguments: input{[]Question{{Text: "Q"}}}}
		}
		ctx, cancel := context.WithCancel(t.Context())
		go old.CallTool(ctx, params())
		synctest.Wait()
		cancel()
		synctest.Wait()
		if !withdrawing {
			t.Error("old prompt did not start withdrawing")
		}
		a := client(t, "A", tool)
		if r, err := a.CallTool(t.Context(), params()); err != nil || !r.IsError {
			t.Errorf("expected busy result on rebind: %+v, %v", r, err)
		}
		if r, err := client(t, "B", tool).CallTool(t.Context(), params()); err != nil || r.IsError {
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
			return Response{Answers: []string{"answer"}}, nil
		}
		var pending sync.Map
		a, b := handler(&pending, host), handler(&pending, host)
		q := input{[]Question{{Text: "Q"}}}
		progress := make(chan float64, 128)
		call := mcp.Call{Session: "A", Progress: func(n float64, _ string) error {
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
		if _, err := a(t.Context(), mcp.Call{Session: "A"}, q); err == nil {
			t.Error("accepted concurrent questionnaire in same session")
		}
		if _, err := b(t.Context(), mcp.Call{Session: "B"}, q); err != nil {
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
		if _, err := a(t.Context(), mcp.Call{Session: "A"}, q); err != nil {
			t.Errorf("session still occupied: %v", err)
		}
	})
}
