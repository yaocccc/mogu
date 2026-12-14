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

// sideText returns the only visible sidebar item's text, or "" when hidden.
func sideText(t *testing.T, m *Manager) string {
	t.Helper()
	s := m.Sidebar()
	switch len(s) {
	case 0:
		return ""
	case 1:
		return s[0].Text
	}
	t.Fatalf("sidebar %+v", s)
	return ""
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
	m := loadExamples(t, "board", "devFlow", "pin", "planTodos")
	want := []string{"board.done", "board.tasks", "board.todo", "board.待办",
		"devFlow.debug", "devFlow.handoff", "devFlow.review",
		"pin.pin", "pin.unpin"}
	if got := m.Commands(); !slices.Equal(got, want) {
		t.Fatalf("commands %v", got)
	}
	if got := len(m.Cards()); got != 1 {
		t.Fatalf("cards %d", got)
	}
	// The pin sidebar item starts hidden.
	if got := m.Sidebar(); len(got) != 0 {
		t.Fatalf("sidebar %+v", got)
	}
}

// planTodos is enabled only through plugin settings: it registers no command,
// and disabling it removes its backend subscription.
func TestExamplePlanTodosPlugin(t *testing.T) {
	m := loadExamples(t, "planTodos")
	want := []BackendSubscription{{Driver: "pi", Key: "solpi.plan", Renderer: "todos",
		Tool: "update_plan", Fields: map[string]string{"steps": "details.plan"}}}
	if got := m.BackendSubscriptions(); !slices.EqualFunc(got, want, BackendSubscription.Equal) {
		t.Fatalf("subscriptions %+v", got)
	}
	if m.PlanPlacement() != "" || len(m.Commands()) != 0 || len(m.Cards())+len(m.Sidebar()) != 0 {
		t.Fatalf("placement %q, commands %v", m.PlanPlacement(), m.Commands())
	}
	if _, err := m.Run(context.Background(), "planTodos.plan_todos", "sidebar"); err == nil {
		t.Fatal("removed command still runs")
	}
	if err := m.Reload(nil); err != nil {
		t.Fatal(err)
	}
	if got := m.BackendSubscriptions(); len(got) != 0 {
		t.Fatalf("disabled subscriptions %+v", got)
	}
}

func TestExamplePinPlugin(t *testing.T) {
	m := loadExamples(t, "pin")
	if len(m.Cards()) != 0 || sideText(t, m) != "" {
		t.Fatalf("initial %+v %+v", m.Cards(), m.Sidebar())
	}
	run(t, m, "pin.pin", "", Result{Notify: "Usage: /pin <note>"})
	run(t, m, "pin.unpin", "", Result{Notify: "Nothing pinned"})

	run(t, m, "pin.pin", "  发布前跑 make test\n别忘 changelog ", Result{Notify: "Pinned to the sidebar"})
	if s := m.Sidebar(); len(s) != 1 || s[0] != (Card{"pin.note", "Pinned note", "发布前跑 make test\n别忘 changelog"}) {
		t.Fatalf("pinned %+v", s)
	}
	run(t, m, "pin.pin", "", Result{Notify: "Edit the note and send it to pin it again",
		Editor: "/pin 发布前跑 make test\n别忘 changelog"})

	// Oversized notes keep the old note and give the input back.
	five := "a\nb\nc\nd\ne"
	run(t, m, "pin.pin", five, Result{Notify: "Note too long (max 4 lines, 512 bytes)", Editor: "/pin " + five})
	long := strings.Repeat("中", 171) // 513 bytes
	run(t, m, "pin.pin", long, Result{Notify: "Note too long (max 4 lines, 512 bytes)", Editor: "/pin " + long})
	if got := sideText(t, m); got != "发布前跑 make test\n别忘 changelog" {
		t.Fatalf("after rejects %q", got)
	}
	run(t, m, "pin.pin", strings.Repeat("中", 170), Result{Notify: "Pinned to the sidebar"}) // 510 bytes

	// /unpin with an argument removes nothing.
	run(t, m, "pin.unpin", "now", Result{Notify: "Usage: /unpin (takes no arguments)", Editor: "/unpin now"})
	if sideText(t, m) == "" {
		t.Fatal("unpin with arguments cleared the note")
	}
	run(t, m, "pin.unpin", "", Result{Notify: "Note removed"})
	if got := m.Sidebar(); len(got) != 0 {
		t.Fatalf("hidden %+v", got)
	}
}

func TestExampleBoardPlugin(t *testing.T) {
	m := loadExamples(t, "board")
	run(t, m, "board.tasks", "", Result{Notify: "No open tasks"})
	run(t, m, "board.todo", "", Result{Notify: "Usage: /todo <task>"})
	run(t, m, "board.todo", "  buy milk ", Result{Notify: "Added task #1"})
	run(t, m, "board.待办", "买牛奶", Result{Notify: "Added task #2"})

	// Rejected input changes nothing and comes back as a draft.
	run(t, m, "board.todo", "a\nb", Result{Notify: "A task must be a single line", Editor: "/todo a\nb"})
	long := strings.Repeat("中", 61) // 183 bytes
	run(t, m, "board.待办", long, Result{Notify: "Task too long (max 180 bytes)", Editor: "/待办 " + long})
	run(t, m, "board.done", "x", Result{Notify: "Usage: /done <id>, e.g. /done 3", Editor: "/done x"})
	run(t, m, "board.done", "99", Result{Notify: "No task #99"})

	// IDs are not reused after removal.
	run(t, m, "board.done", "#1", Result{Notify: "Done: task #1"})
	run(t, m, "board.todo", "c", Result{Notify: "Added task #3"})
	for i := 4; i <= 9; i++ {
		r, err := m.Run(context.Background(), "board.todo", "t")
		if err != nil || r.Notify == "" || r.Editor != "" {
			t.Fatalf("fill %d: %+v %v", i, r, err)
		}
	}
	run(t, m, "board.todo", "over", Result{
		Notify: "Board is full (8 tasks); finish one with /done <id>", Editor: "/todo over"})

	r, err := m.Run(context.Background(), "board.tasks", "")
	if err != nil || r.Notify != "8 open task(s) copied to the input box" ||
		!strings.HasPrefix(r.Editor, "Open tasks:\n- [ ] 买牛奶\n- [ ] c\n- [ ] t") ||
		strings.Count(r.Editor, "\n- [ ] ") != 8 {
		t.Fatalf("tasks %+v %v", r, err)
	}
	if text := card(t, m); !strings.HasPrefix(text, "#2  买牛奶\n#3  c\n#4  t") ||
		!strings.HasSuffix(text, "Shared by all clients · cleared on reload") {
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
