package plugin

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

// loadExamples loads the shipped examples into a fresh manager.
func loadExamples(t *testing.T, ids ...string) *Manager {
	t.Helper()
	m, dir := newTestManager(t)
	for _, id := range ids {
		code, err := os.ReadFile("../../../examples/plugins/" + id + ".lua")
		require.NoError(t, err)
		write(t, dir, id+".lua", string(code))
	}
	require.NoError(t, m.Reload(ids))
	return m
}

// run executes a command and checks its full result.
func run(t *testing.T, m *Manager, name, args string, want Result) {
	t.Helper()
	r, err := m.Run(context.Background(), name, args)
	require.Thatf(t, err == nil && r == want, "%s %q = %+v %v, want %+v", name, args, r, err, want)
}

func card(t *testing.T, m *Manager) string {
	t.Helper()
	c := m.Cards()
	require.Thatf(t, len(c) == 1, "cards %+v", c)
	return c[0].Text
}

func TestMigratedExamples(t *testing.T) {
	m := loadExamples(t, "code-fast", "devFlow", "todo")
	if !slices.Equal(m.IDs(), []string{"code-fast", "devFlow", "todo"}) {
		t.Fatalf("ids %v", m.IDs())
	}
	list, err := m.List(m.IDs())
	require.NoError(t, err)
	names := map[string]string{"code-fast": "Code Fast", "todo": "Todo", "devFlow": "Dev Flow"}
	for _, info := range list {
		require.Thatf(t, info.Name == names[info.ID] && info.Description != "" && info.DescriptionZh != "", "example metadata %+v", info)
	}
	for _, old := range []string{"quota", "plan", "planUsage", "planTodos", "plan_usage", "plan_todos", "devflow", "review"} {
		if _, err := os.Stat("../../../examples/plugins/" + old + ".lua"); !os.IsNotExist(err) {
			t.Fatalf("%s.lua still present: %v", old, err)
		}
	}
}

// Every shipped example loads together and registers its documented commands.
func TestExamplesLoadTogether(t *testing.T) {
	m := loadExamples(t, "todo", "devFlow", "code-fast")
	want := []string{"code-fast.fast", "devFlow.debug", "devFlow.handoff", "devFlow.review",
		"todo.todo", "todo.todo_clear"}
	got := m.Commands()
	require.Thatf(t, slices.Equal(got, want), "commands %v", got)
	if got := len(m.Cards()); got != 1 {
		t.Fatalf("cards %d", got)
	}
	// The todo sidebar item starts hidden.
	if got := m.Sidebar(); len(got) != 0 {
		t.Fatalf("sidebar %+v", got)
	}
}

func TestExampleCodeFast(t *testing.T) {
	m := loadExamples(t, "code-fast")
	for _, args := range []string{"", "normal", "fast", "ultrafast"} {
		run(t, m, "code-fast.fast", args, Result{ForwardNative: true})
	}
	for _, args := range []string{"FAST", "Fast", "fast extra", " normal", "fast ", "fast;/quit", "fast\n/quit", "other"} {
		run(t, m, "code-fast.fast", args, Result{Notify: "Usage: /fast [normal|fast|ultrafast]"})
	}
}

func TestExampleTodoPlugin(t *testing.T) {
	m := loadExamples(t, "todo")
	run(t, m, "todo.todo_clear", "", Result{Notify: "List is empty"})
	run(t, m, "todo.todo", "", Result{Notify: "Usage: /todo <task>", Editor: "/todo "})
	run(t, m, "todo.todo", "  buy milk ", Result{Notify: "Task added", Editor: "/todo "})
	run(t, m, "todo.todo", "买牛奶", Result{Notify: "Task added", Editor: "/todo "})

	// Rejected input changes nothing and comes back as a draft.
	run(t, m, "todo.todo", "a\nb", Result{Notify: "A task must be a single line", Editor: "/todo a\nb"})
	long := strings.Repeat("中", 61) // 183 bytes
	run(t, m, "todo.todo", long, Result{Notify: "Task too long (max 180 bytes)", Editor: "/todo " + long})
	for i := 3; i <= 8; i++ {
		run(t, m, "todo.todo", "t", Result{Notify: "Task added", Editor: "/todo "})
	}
	run(t, m, "todo.todo", "over", Result{
		Notify: "List is full (8 tasks). Use /todo_clear done or /todo_clear", Editor: "/todo over"})
	text := card(t, m)
	require.Thatf(t, strings.HasPrefix(text, "☐ buy milk\n☐ 买牛奶\n☐ t") && !strings.Contains(text, "#") && strings.Count(text, "☐ ") == 8, "card %q", text)
}

func TestExampleDevflowPlugin(t *testing.T) {
	m := loadExamples(t, "devFlow")
	run(t, m, "devFlow.debug", "", Result{Notify: "Usage: /debug <symptom, error message or log>"})

	draft := func(name, args string) string {
		t.Helper()
		r, err := m.Run(context.Background(), name, args)
		require.Thatf(t, err == nil && r.Notify == "" && r.Editor != "", "%s %q = %+v %v", name, args, r, err)
		return r.Editor
	}
	d := draft("devFlow.review", "")
	require.Thatf(t, strings.Contains(d, "评审重点：正确性") && !strings.Contains(d, "```"), "review %q", d)
	// The fence is longer than any backtick run in the user's text.
	d = draft("devFlow.review", "check ```go\nx\n``` block")
	require.Thatf(t, strings.Contains(d, "评审重点：\n````text\ncheck ```go\nx\n``` block\n````\n\n按以下格式输出"), "review focus %q", d)
	d = draft("devFlow.debug", "panic: 中文")
	require.Thatf(t, strings.Contains(d, "现象或日志：\n```text\npanic: 中文\n```\n\n按步骤输出"), "debug %q", d)
	d = draft("devFlow.handoff", "")
	require.Thatf(t, strings.HasSuffix(d, "- 下一步"), "handoff %q", d)
	d = draft("devFlow.handoff", "ship it")
	require.Thatf(t, strings.HasSuffix(d, "- 下一步\n\n接下来要做的事：\n```text\nship it\n```"), "handoff next %q", d)
}
