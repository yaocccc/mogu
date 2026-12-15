package plugin

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
)

// loadExamples loads the shipped examples into a fresh manager.
func loadExamples(t *testing.T, ids ...string) *Manager {
	t.Helper()
	dir := t.TempDir()
	for _, id := range ids {
		code, err := os.ReadFile("../../../examples/plugins/" + id + ".lua")
		if err != nil {
			t.Fatal(err)
		}
		write(t, dir, id+".lua", string(code))
	}
	m := New(dir, nil)
	t.Cleanup(m.Close)
	if err := m.Reload(ids); err != nil {
		t.Fatal(err)
	}
	return m
}

// run executes a command and checks its full result.
func run(t *testing.T, m *Manager, name, args string, want Result) {
	t.Helper()
	r, err := m.Run(context.Background(), name, args)
	if err != nil || r != want {
		t.Fatalf("%s %q = %+v %v, want %+v", name, args, r, err, want)
	}
}

func card(t *testing.T, m *Manager) string {
	t.Helper()
	c := m.Cards()
	if len(c) != 1 {
		t.Fatalf("cards %+v", c)
	}
	return c[0].Text
}

// Every shipped example loads together and registers its documented commands.
func TestExamplesLoadTogether(t *testing.T) {
	m := loadExamples(t, "todo", "devFlow", "plan")
	want := []string{"devFlow.debug", "devFlow.handoff", "devFlow.review",
		"todo.todo", "todo.todo_clear"}
	if got := m.Commands(); !slices.Equal(got, want) {
		t.Fatalf("commands %v", got)
	}
	if got := len(m.Cards()); got != 1 {
		t.Fatalf("cards %d", got)
	}
	// The todo sidebar item starts hidden.
	if got := m.Sidebar(); len(got) != 0 {
		t.Fatalf("sidebar %+v", got)
	}
}

// plan is enabled only through plugin settings: it registers no command,
// and disabling it removes its backend subscription.
func TestExamplePlanPlugin(t *testing.T) {
	m := loadExamples(t, "plan")
	want := []BackendSubscription{{Driver: "pi", Key: "solpi.plan", Renderer: "todos",
		Tool: "update_plan", Fields: map[string]string{"steps": "details.plan"}}}
	if got := m.BackendSubscriptions(); !slices.EqualFunc(got, want, BackendSubscription.Equal) {
		t.Fatalf("subscriptions %+v", got)
	}
	if m.PlanPlacement() != "" || len(m.Commands()) != 0 || len(m.Cards())+len(m.Sidebar()) != 0 {
		t.Fatalf("placement %q, commands %v", m.PlanPlacement(), m.Commands())
	}
	if _, err := m.Run(context.Background(), "plan.plan_todos", "sidebar"); err == nil {
		t.Fatal("removed command still runs")
	}
	if err := m.Reload(nil); err != nil {
		t.Fatal(err)
	}
	if got := m.BackendSubscriptions(); len(got) != 0 {
		t.Fatalf("disabled subscriptions %+v", got)
	}
}

func TestExampleTodoPlugin(t *testing.T) {
	m := loadExamples(t, "todo")
	run(t, m, "todo.todo_clear", "", Result{Notify: "List is empty"})
	run(t, m, "todo.todo", "", Result{Notify: "Usage: /todo <task>"})
	run(t, m, "todo.todo", "  buy milk ", Result{Notify: "Task added"})
	run(t, m, "todo.todo", "买牛奶", Result{Notify: "Task added"})

	// Rejected input changes nothing and comes back as a draft.
	run(t, m, "todo.todo", "a\nb", Result{Notify: "A task must be a single line", Editor: "/todo a\nb"})
	long := strings.Repeat("中", 61) // 183 bytes
	run(t, m, "todo.todo", long, Result{Notify: "Task too long (max 180 bytes)", Editor: "/todo " + long})
	for i := 3; i <= 8; i++ {
		run(t, m, "todo.todo", "t", Result{Notify: "Task added"})
	}
	run(t, m, "todo.todo", "over", Result{
		Notify: "List is full (8 tasks). Use /todo_clear done or /todo_clear", Editor: "/todo over"})
	if text := card(t, m); !strings.HasPrefix(text, "☐ buy milk\n☐ 买牛奶\n☐ t") || strings.Contains(text, "#") || strings.Count(text, "☐ ") != 8 {
		t.Fatalf("card %q", text)
	}
}

func TestExampleDevflowPlugin(t *testing.T) {
	m := loadExamples(t, "devFlow")
	run(t, m, "devFlow.debug", "", Result{Notify: "Usage: /debug <symptom, error message or log>"})

	draft := func(name, args string) string {
		t.Helper()
		r, err := m.Run(context.Background(), name, args)
		if err != nil || r.Notify != "" || r.Editor == "" {
			t.Fatalf("%s %q = %+v %v", name, args, r, err)
		}
		return r.Editor
	}
	if d := draft("devFlow.review", ""); !strings.Contains(d, "评审重点：正确性") || strings.Contains(d, "```") {
		t.Fatalf("review %q", d)
	}
	// The fence is longer than any backtick run in the user's text.
	if d := draft("devFlow.review", "check ```go\nx\n``` block"); !strings.Contains(d, "评审重点：\n````text\ncheck ```go\nx\n``` block\n````\n\n按以下格式输出") {
		t.Fatalf("review focus %q", d)
	}
	if d := draft("devFlow.debug", "panic: 中文"); !strings.Contains(d, "现象或日志：\n```text\npanic: 中文\n```\n\n按步骤输出") {
		t.Fatalf("debug %q", d)
	}
	if d := draft("devFlow.handoff", ""); !strings.HasSuffix(d, "- 下一步") {
		t.Fatalf("handoff %q", d)
	}
	if d := draft("devFlow.handoff", "ship it"); !strings.HasSuffix(d, "- 下一步\n\n接下来要做的事：\n```text\nship it\n```") {
		t.Fatalf("handoff next %q", d)
	}
}
