package plugin

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestTodoLiteralTask(t *testing.T) {
	m := loadExamples(t, "todo")
	empty := m.Cards()[0]
	require.That(t, empty.Text == "No tasks. Add one with /todo <task>." && len(empty.Spans) == 3 &&
		empty.Spans[1] == (Span{Text: "/todo <task>", Code: true}), empty)
	const task = "**bold** ~~done~~ `code` <task>"
	run(t, m, "todo.todo", task, Result{Notify: "Task added"})
	check := func(prefix string, done bool) {
		t.Helper()
		for _, card := range []Card{m.Sidebar()[0], m.Cards()[0]} {
			require.That(t, card.Text == prefix+task && len(card.Spans) == 0 && len(card.Actions) == 1, card)
			a := card.Actions[0]
			require.That(t, a.Text == task && a.Checked == done && a.CanUncheck == done, a)
			if done {
				require.That(t, len(a.Spans) == 1 && a.Spans[0] == (Span{Text: task, Tone: "muted", Strike: true}), a)
			} else {
				require.That(t, len(a.Spans) == 0, a)
			}
		}
	}
	check("☐ ", false)
	card := m.Cards()[0]
	_, err := m.Act(t.Context(), card.ID, card.Actions[0].ID)
	require.NoError(t, err)
	check("✓ ", true)
	card = m.Sidebar()[0]
	_, err = m.Act(t.Context(), card.ID, card.Actions[0].ID)
	require.NoError(t, err)
	check("☐ ", false)
}

func TestTodoActions(t *testing.T) {
	m := loadExamples(t, "todo")
	for range 8 {
		run(t, m, "todo.todo", strings.Repeat("中", 60), Result{Notify: "Task added"})
	}
	side, dash := m.Sidebar()[0], m.Cards()[0]
	require.That(t, len(side.Actions) == 8 && len(dash.Actions) == 8 && side.Checklist && dash.Checklist && side.Title == "TODO" && dash.Title == "TODO")
	for i, a := range side.Actions {
		require.That(t, a.Text == dash.Actions[i].Text && !strings.Contains(a.Text, "#") &&
			a.Checkable && !a.Checked && a.ID != "" && a.ID != dash.Actions[i].ID &&
			a.DeleteActionID != "" && a.DeleteActionID != a.ID && a.DeleteActionID != dash.Actions[i].DeleteActionID)
	}
	side.Actions[0].Label = "not shared"
	require.That(t, m.Sidebar()[0].Actions[0].Label == "Mark complete")
	require.That(t, len(side.Text) <= 512 && strings.Count(side.Text, "☐ ") == 2 && strings.HasSuffix(side.Text, "\n…"), side.Text)

	// Two clients may click the same task on different surfaces. Each
	// transition must run once, even with identical task text.
	clickBoth := func() {
		t.Helper()
		results := make(chan error, 2)
		for _, c := range []Card{m.Sidebar()[0], m.Cards()[0]} {
			go func() {
				_, err := m.Act(t.Context(), c.ID, c.Actions[0].ID)
				results <- err
			}()
		}
		a, b := <-results, <-results
		require.That(t, (a == nil && errors.Is(b, errAction)) || (b == nil && errors.Is(a, errAction)), a, b)
	}
	clickBoth()
	current := m.Sidebar()[0]
	require.That(t, len(current.Actions) == 8 && current.Actions[0].Checked && !current.Actions[1].Checked &&
		current.Actions[1].ID == side.Actions[1].ID && m.Cards()[0].Actions[0].Checked)
	require.That(t, current.Actions[0].CanUncheck && current.Actions[0].Label == "Mark incomplete")
	clickBoth()
	reopened := m.Sidebar()[0].Actions[0]
	require.That(t, !reopened.Checked && !m.Cards()[0].Actions[0].Checked && reopened.Label == "Mark complete")
	_, err := m.Act(t.Context(), side.ID, side.Actions[0].ID)
	require.That(t, errors.Is(err, errAction), "stale completion accepted after reopening")
	_, err = m.Act(t.Context(), side.ID, reopened.ID)
	require.NoError(t, err)
	_, err = m.Act(t.Context(), current.ID, current.Actions[0].ID)
	require.That(t, errors.Is(err, errAction), "stale reopen accepted after completing again")
	_, err = m.Act(t.Context(), dash.ID, dash.Actions[1].ID)
	require.NoError(t, err)
	old := m.Sidebar()[0]
	require.NoError(t, m.Reload([]string{"todo"}))
	_, err = m.Act(t.Context(), old.ID, old.Actions[2].ID)
	require.That(t, errors.Is(err, errAction), "reload retained stale action")
	m.Close()
	n := New(m.dir, nil)
	defer n.Close()
	require.NoError(t, n.Reload([]string{"todo"}))
	current = n.Sidebar()[0]
	require.That(t, len(current.Actions) == 8 && current.Actions[0].Checked && current.Actions[1].Checked)
	for i := 2; i < 8; i++ {
		_, err := n.Act(t.Context(), current.ID, current.Actions[i].ID)
		require.NoError(t, err)
	}
	require.NoError(t, n.Reload([]string{"todo"}))
	require.That(t, len(n.Sidebar()[0].Actions) == 8 && len(n.Cards()[0].Actions) == 8, "completed list disappeared")
	for _, a := range n.Sidebar()[0].Actions {
		require.That(t, a.Checked)
	}
	run(t, n, "todo.todo_clear", "", Result{Notify: "List cleared"})
	require.NoError(t, n.Reload([]string{"todo"}))
	require.That(t, len(n.Sidebar()) == 0 && len(n.Cards()[0].Actions) == 0)
	run(t, n, "todo.todo", "again", Result{Notify: "Task added"})
	for _, location := range []string{"sidebar", "dashboard"} {
		write(t, n.dir, "config.json", fmt.Sprintf(`{"todo":{"%s":false}}`, location))
		require.NoError(t, n.Reload([]string{"todo"}))
		require.That(t, (len(n.Sidebar()) == 0) == (location == "sidebar") && (len(n.Cards()) == 0) == (location == "dashboard"))
	}
}

func TestTodoLegacyStateAndClear(t *testing.T) {
	m := loadExamples(t, "todo")
	require.NoError(t, os.Mkdir(filepath.Join(m.dir, stateDirectory), 0700))
	state := filepath.Join(m.dir, stateDirectory, "todo.json")
	require.NoError(t, os.WriteFile(state, []byte(`{"version":1,"nextId":23,"tasks":[{"id":18,"text":"old"},{"id":22,"text":"new"}]}`), 0600))
	require.NoError(t, m.Reload([]string{"todo"}))
	for _, name := range []string{"todo.done", "todo.complete", "todo.reopen", "todo.remove", "todo.tasks", "todo.todo-clear"} {
		_, err := m.Run(t.Context(), name, "18")
		require.That(t, err != nil, "obsolete or private command exposed", name)
	}
	first := m.Sidebar()[0]
	require.That(t, first.Text == "☐ old\n☐ new" && !first.Actions[0].Checked)
	_, err := m.Act(t.Context(), first.ID, first.Actions[0].ID)
	require.NoError(t, err)
	require.That(t, m.Sidebar()[0].Text == "✓ old\n☐ new")
	for _, bad := range []string{"bad", "completed", "done extra", "#18"} {
		run(t, m, "todo.todo_clear", bad, Result{Notify: "Usage: /todo_clear [done]", Editor: "/todo_clear " + bad})
		require.That(t, m.Sidebar()[0].Text == "✓ old\n☐ new")
	}
	run(t, m, "todo.todo_clear", "done", Result{Notify: "Completed tasks cleared"})
	require.That(t, m.Sidebar()[0].Text == "☐ new")
	run(t, m, "todo.todo_clear", "done", Result{Notify: "No completed tasks"})
	run(t, m, "todo.todo_clear", "", Result{Notify: "List cleared"})
	run(t, m, "todo.todo_clear", "", Result{Notify: "List is empty"})
	run(t, m, "todo.todo", "new", Result{Notify: "Task added"})
	_, err = m.Act(t.Context(), first.ID, first.Actions[1].ID)
	require.That(t, errors.Is(err, errAction) && !m.Sidebar()[0].Actions[0].Checked)
	require.NoError(t, m.Reload([]string{"todo"}))
	require.That(t, m.Sidebar()[0].Text == "☐ new")
}

func TestTodoCompletionKeepsOrderUntilExplicitClear(t *testing.T) {
	m := loadExamples(t, "todo")
	for _, text := range []string{"one", "two", "three", "four", "five"} {
		run(t, m, "todo.todo", text, Result{Notify: "Task added"})
	}
	original := m.Cards()[0]
	for _, i := range []int{3, 1} {
		r, err := m.Act(t.Context(), original.ID, original.Actions[i].ID)
		require.That(t, err == nil && r == (Result{}), err, r)
	}
	require.That(t, card(t, m) == "☐ one\n✓ two\n☐ three\n✓ four\n☐ five")
	side := m.Sidebar()[0]
	require.That(t, side.Text == "☐ one\n✓ two\n☐ three\n…" && len(side.Actions) == 5)
	_, err := m.Act(t.Context(), side.ID, side.Actions[1].ID)
	require.NoError(t, err)
	require.NoError(t, m.Reload([]string{"todo"}))
	require.That(t, card(t, m) == "☐ one\n☐ two\n☐ three\n✓ four\n☐ five")
	lastID := m.Cards()[0].Actions[4].ID
	run(t, m, "todo.todo_clear", " done ", Result{Notify: "Completed tasks cleared"})
	require.That(t, card(t, m) == "☐ one\n☐ two\n☐ three\n☐ five" && m.Sidebar()[0].Text == card(t, m))
	require.That(t, m.Cards()[0].Actions[3].ID == lastID)
}

func TestTodoDeleteOne(t *testing.T) {
	m := loadExamples(t, "todo")
	for _, text := range []string{"same", "same", "last"} {
		run(t, m, "todo.todo", text, Result{Notify: "Task added"})
	}
	old := m.Cards()[0]
	act := func(id string) error {
		t.Helper()
		r, err := m.Act(t.Context(), old.ID, id)
		require.That(t, r == (Result{}), r)
		return err
	}
	require.NoError(t, act(old.Actions[1].ID))
	require.That(t, errors.Is(act(old.Actions[1].DeleteActionID), errAction), "toggle retained stale delete")
	require.That(t, card(t, m) == "☐ same\n✓ same\n☐ last")
	// The second item has the same text as the first. Only its own IDs expire.
	dash, side := m.Cards()[0], m.Sidebar()[0]
	results := make(chan error, 2)
	for _, c := range []Card{dash, side} {
		go func() {
			_, err := m.Act(t.Context(), c.ID, c.Actions[1].DeleteActionID)
			results <- err
		}()
	}
	a, b := <-results, <-results
	require.That(t, a == nil && errors.Is(b, errAction) || b == nil && errors.Is(a, errAction), a, b)
	require.That(t, card(t, m) == "☐ same\n☐ last" && m.Sidebar()[0].Text == card(t, m))
	require.That(t, errors.Is(act(side.Actions[1].ID), errAction))
	require.That(t, m.Cards()[0].Actions[1].DeleteActionID == old.Actions[2].DeleteActionID)
	require.NoError(t, act(old.Actions[0].DeleteActionID))
	run(t, m, "todo.todo", "same", Result{Notify: "Task added"})
	require.That(t, errors.Is(act(old.Actions[0].DeleteActionID), errAction), "deleted a replacement task")
	require.NoError(t, m.Reload([]string{"todo"}))
	require.That(t, card(t, m) == "☐ last\n☐ same" && errors.Is(act(old.Actions[2].DeleteActionID), errAction))
	require.NoError(t, act(m.Sidebar()[0].Actions[1].DeleteActionID))
	require.NoError(t, act(m.Cards()[0].Actions[0].DeleteActionID))
	require.NoError(t, m.Reload([]string{"todo"}))
	require.That(t, len(m.Sidebar()) == 0 && len(m.Cards()[0].Actions) == 0)
}

func TestPluginActionValidation(t *testing.T) {
	dir := t.TempDir()
	m := New(dir, nil)
	defer m.Close()
	const src = `return {id="a",setup=function(m)
		m.command("change",function(c) c:notify("done "..c.args) end)
        m.action("complete",function(c) c:notify("ok") end)
		m.dashboard.register("id",{title="T", render=function()
			local good={text="Item",label="Done",command="change",args="7"}
			return {text="Fallback",actions=%s}
		end})
	end}`
	for _, rows := range []string{
		`{{text="A",label="Go",command="change",deleteAction="complete"}}`,
		`{{text="A",label="Go",command="change",checked=false,deleteAction="change"}}`,
		`{{text="A",label="Go",command="change",checked=false,deleteAction=true}}`,
		`{{text="A",label="Go",command="change",checked=true,deleteAction="other.complete"}}`,
		`{{text="A",label="Go",command="change",canUncheck=true}}`,
		`{{text="A",label="Go",command="change",checked=true,canUncheck="yes"}}`,
		`{{text="A",label="Go",command="change",checked=1}}`, `{{text="A",label="Go",command="change",action="complete"}}`,
		`{{text="A",label="Go",action="change"}}`, `{{text="A",label="Go",command="complete"}}`,
		"false", "{1}", "{[2]=good}", `{good,key=good}`, "{" + strings.Repeat("good,", 11) + "}",
		`{{text="A",label="Go",command="other.change"}}`, `{{text="A",label="Go",command="missing"}}`,
		`{{text="A",label=" ",command="change"}}`, `{{text="A",label="Go",command="change",args=false}}`,
		`{{text="A",label="\27",command="change"}}`, `{{text="A\nB",label="Go",command="change"}}`,
	} {
		write(t, dir, "a.lua", fmt.Sprintf(src, rows))
		require.That(t, m.Reload([]string{"a"}) != nil, "invalid action accepted", rows)
	}
	for _, flag := range []string{"true", "1", `"yes"`} {
		mixed := strings.Replace(src, "actions=%s", "checklist="+flag+",actions=%s", 1)
		write(t, dir, "a.lua", fmt.Sprintf(mixed, "{good}"))
		require.That(t, m.Reload([]string{"a"}) != nil, "invalid checklist accepted", flag)
	}
	write(t, dir, "a.lua", fmt.Sprintf(src, `{{text="A",label="Done",command="change",checked=true}}`))
	require.NoError(t, m.Reload([]string{"a"}))
	locked := m.Cards()[0]
	_, err := m.Act(t.Context(), locked.ID, locked.Actions[0].ID)
	require.That(t, errors.Is(err, errAction), "completed row without canUncheck was active")
	write(t, dir, "a.lua", fmt.Sprintf(src, "{good}"))
	require.NoError(t, m.Reload([]string{"a"}))
	c := m.Cards()[0]
	for _, id := range []string{"a.other", "b.id", "../a.id", "a.id.x"} {
		_, err := m.Act(t.Context(), id, c.Actions[0].ID)
		require.That(t, errors.Is(err, errAction))
	}
	r, err := m.Act(t.Context(), c.ID, c.Actions[0].ID)
	require.That(t, err == nil && r.Notify == "done 7")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "plugins", "a.lua"), []byte("broken"), 0600))
	require.That(t, m.Reload([]string{"a"}) != nil)
	_, err = m.Act(t.Context(), c.ID, c.Actions[0].ID)
	require.NoError(t, err)
	require.NoError(t, m.Reload(nil))
	_, err = m.Act(t.Context(), c.ID, c.Actions[0].ID)
	require.That(t, errors.Is(err, errAction))
}
