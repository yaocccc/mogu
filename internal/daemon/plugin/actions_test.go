package plugin

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/yaocccc/mogu/internal/require"
)

func tasks(t *testing.T, c Card) []row {
	t.Helper()
	return cardBlocks(t, c)[0].Rows
}

func TestTodoLiteralTask(t *testing.T) {
	t.Parallel()
	m := loadExamples(t, "todo")
	empty := m.Cards()[0]
	blocks := cardBlocks(t, empty)
	require.That(t, len(m.Sidebar()) == 0 && len(blocks) == 2 && blocks[1].Kind == "list" && len(blocks[1].Rows) == 0, empty)
	require.That(t, empty.Text == "No tasks. Add one with /todo <task>." && len(cardBlocks(t, empty)[0].Spans) == 3 &&
		cardBlocks(t, empty)[0].Spans[1] == (Span{Text: "/todo <task>", Code: true}), empty)
	const task = "**bold** ~~done~~ `code` <task>"
	run(t, m, "todo.todo", task, Result{Notify: "Task added", Editor: "/todo "})
	check := func(prefix string, done bool) {
		t.Helper()
		for i, card := range []Card{m.Sidebar()[0], m.Cards()[0]} {
			blocks := cardBlocks(t, card)
			require.That(t, len(blocks) == 1 && blocks[0].Kind == "list", card)
			rows := blocks[0].Rows
			want := Span{Text: task}
			if done {
				want.Tone, want.Strike = "muted", i == 1
				if i == 0 {
					want.Tone = "dim"
				}
			}
			require.That(t, card.Text == prefix+task && len(rows) == 1, card)
			a := rows[0]
			require.That(t, *a.Checked == done && len(a.Spans) == 1 && a.Spans[0] == want && a.Action != nil, a)
		}
	}
	check("☐ ", false)
	card := m.Cards()[0]
	_, err := m.Act(t.Context(), card.ID, tasks(t, card)[0].Action.ID)
	require.NoError(t, err)
	check("✓ ", true)
	card = m.Sidebar()[0]
	_, err = m.Act(t.Context(), card.ID, tasks(t, card)[0].Action.ID)
	require.NoError(t, err)
	check("☐ ", false)
}

func TestTodoActions(t *testing.T) {
	t.Parallel()
	synctest.Test(t, testTodoActions)
}

func testTodoActions(t *testing.T) {
	m := loadExamples(t, "todo")
	var first string
	for i := range 8 {
		run(t, m, "todo.todo", strings.Repeat("中", 60), Result{Notify: "Task added", Editor: "/todo "})
		id := tasks(t, m.Sidebar()[0])[0].Action.ID
		if i == 0 {
			first = id
		}
		require.That(t, id == first, "adding a task invalidated an unchanged task")
	}
	side, dash := m.Sidebar()[0], m.Cards()[0]
	sideRows, dashRows := tasks(t, side), tasks(t, dash)
	require.That(t, len(sideRows) == 8 && len(dashRows) == 8 && side.Title == "TODO" && dash.Title == "TODO")
	for i, a := range sideRows {
		require.That(t, a.Spans[0].Text == dashRows[i].Spans[0].Text && !strings.Contains(a.Spans[0].Text, "#") &&
			a.Checked != nil && !*a.Checked && a.Action.ID != "" && a.Action.ID != dashRows[i].Action.ID &&
			a.Actions[0].ID != "" && a.Actions[0].ID != a.Action.ID && a.Actions[0].ID != dashRows[i].Actions[0].ID)
	}
	m.Sidebar()[0].Blocks = "not shared"
	require.That(t, tasks(t, m.Sidebar()[0])[0].Action.Label == "Mark complete")
	require.That(t, len(side.Text) <= 512 && strings.Count(side.Text, "☐ ") == 2 && strings.HasSuffix(side.Text, "\n…"), side.Text)

	// Two clients may click the same task on different surfaces. Each
	// transition must run once, even with identical task text.
	clickBoth := func() {
		t.Helper()
		results := make(chan error, 2)
		for _, c := range []Card{m.Sidebar()[0], m.Cards()[0]} {
			id := tasks(t, c)[0].Action.ID
			go func() {
				_, err := m.Act(t.Context(), c.ID, id)
				results <- err
			}()
		}
		a, b := <-results, <-results
		require.That(t, (a == nil && errors.Is(b, errAction)) || (b == nil && errors.Is(a, errAction)), a, b)
	}
	clickBoth()
	current := m.Sidebar()[0]
	currentRows := tasks(t, current)
	require.That(t, len(currentRows) == 8 && *currentRows[0].Checked && !*currentRows[1].Checked &&
		currentRows[1].Action.ID == sideRows[1].Action.ID && *tasks(t, m.Cards()[0])[0].Checked)
	require.That(t, currentRows[0].Action.Label == "Mark incomplete")
	clickBoth()
	reopened := tasks(t, m.Sidebar()[0])[0]
	require.That(t, !*reopened.Checked && !*tasks(t, m.Cards()[0])[0].Checked && reopened.Action.Label == "Mark complete")
	_, err := m.Act(t.Context(), side.ID, sideRows[0].Action.ID)
	require.That(t, errors.Is(err, errAction), "stale completion accepted after reopening")
	_, err = m.Act(t.Context(), side.ID, reopened.Action.ID)
	require.NoError(t, err)
	_, err = m.Act(t.Context(), current.ID, currentRows[0].Action.ID)
	require.That(t, errors.Is(err, errAction), "stale reopen accepted after completing again")
	_, err = m.Act(t.Context(), dash.ID, dashRows[1].Action.ID)
	require.NoError(t, err)
	old := m.Sidebar()[0]
	require.NoError(t, m.Reload([]string{"todo"}))
	_, err = m.Act(t.Context(), old.ID, tasks(t, old)[2].Action.ID)
	require.That(t, errors.Is(err, errAction), "reload retained stale action")
	m.Close()
	n := New(m.dir, nil)
	defer n.Close()
	require.NoError(t, n.Reload([]string{"todo"}))
	current = n.Sidebar()[0]
	currentRows = tasks(t, current)
	require.That(t, len(currentRows) == 8 && *currentRows[0].Checked && *currentRows[1].Checked)
	for i := 2; i < 8; i++ {
		_, err := n.Act(t.Context(), current.ID, currentRows[i].Action.ID)
		require.NoError(t, err)
	}
	require.NoError(t, n.Reload([]string{"todo"}))
	require.That(t, len(tasks(t, n.Sidebar()[0])) == 8 && len(tasks(t, n.Cards()[0])) == 8, "completed list disappeared")
	for _, a := range tasks(t, n.Sidebar()[0]) {
		require.That(t, *a.Checked)
	}
	run(t, n, "todo.todo_clear", "", Result{Notify: "List cleared"})
	require.NoError(t, n.Reload([]string{"todo"}))
	require.That(t, len(n.Sidebar()) == 0 && len(tasks(t, n.Cards()[0])) == 0)
	run(t, n, "todo.todo", "again", Result{Notify: "Task added", Editor: "/todo "})
	for _, location := range []string{"sidebar", "dashboard"} {
		write(t, n.dir, "config.json", fmt.Sprintf(`{"todo":{"%s":false}}`, location))
		require.NoError(t, n.Reload([]string{"todo"}))
		require.That(t, (len(n.Sidebar()) == 0) == (location == "sidebar") && (len(n.Cards()) == 0) == (location == "dashboard"))
	}
}

func TestTodoEscapedLegacyState(t *testing.T) {
	t.Parallel()
	// Check escaping and size limits, not speed. TestBoundedCallbacksAndErrors
	// and TestTodoLiteralTask exercise real deadlines.
	synctest.Test(t, testTodoEscapedLegacyState)
}

func testTodoEscapedLegacyState(t *testing.T) {
	m := loadExamples(t, "todo")
	require.NoError(t, os.Mkdir(filepath.Join(m.dir, stateDirectory), 0700))
	state := filepath.Join(m.dir, stateDirectory, "todo.json")
	task := strings.Repeat("&", 180)
	const first = 999999992
	var items []string
	for i := range 8 {
		items = append(items, fmt.Sprintf(`{"id":%d,"text":"%s"}`, first+i, task))
	}
	legacy := `{"version":1,"nextId":1000000000,"tasks":[` + strings.Join(items, ",") + `]}`
	require.NoError(t, os.WriteFile(state, []byte(legacy), 0600))
	reload := func(done bool) {
		t.Helper()
		require.NoError(t, m.Reload([]string{"todo"}))
		for _, card := range []Card{m.Cards()[0], m.Sidebar()[0]} {
			rows := tasks(t, card)
			require.That(t, len(rows) == 8)
			for i, r := range rows {
				require.That(t, r.Key == fmt.Sprint(first+i) && r.Spans[0].Text == task && *r.Checked == done)
				require.That(t, r.Action.ID != "" && r.Actions[0].ID != "")
			}
		}
	}
	reload(false)
	got, err := os.ReadFile(state)
	require.NoError(t, err)
	require.That(t, string(got) == legacy, "render rewrote legacy state")
	for _, done := range []bool{true, false} {
		card := m.Cards()[0]
		if !done {
			card = m.Sidebar()[0]
		}
		for _, r := range tasks(t, card) {
			_, err := m.Act(t.Context(), card.ID, r.Action.ID)
			require.NoError(t, err)
		}
		reload(done)
	}
}

func TestTodoLegacyStateAndClear(t *testing.T) {
	t.Parallel()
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
	require.That(t, first.Text == "☐ old\n☐ new" && !*tasks(t, first)[0].Checked)
	_, err := m.Act(t.Context(), first.ID, tasks(t, first)[0].Action.ID)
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
	run(t, m, "todo.todo", "new", Result{Notify: "Task added", Editor: "/todo "})
	_, err = m.Act(t.Context(), first.ID, tasks(t, first)[1].Action.ID)
	require.That(t, errors.Is(err, errAction) && !*tasks(t, m.Sidebar()[0])[0].Checked)
	require.NoError(t, m.Reload([]string{"todo"}))
	require.That(t, m.Sidebar()[0].Text == "☐ new")
}

func TestTodoCompletionKeepsOrderUntilExplicitClear(t *testing.T) {
	t.Parallel()
	m := loadExamples(t, "todo")
	for _, text := range []string{"one", "two", "three", "four", "five"} {
		run(t, m, "todo.todo", text, Result{Notify: "Task added", Editor: "/todo "})
	}
	original := m.Cards()[0]
	for _, i := range []int{3, 1} {
		r, err := m.Act(t.Context(), original.ID, tasks(t, original)[i].Action.ID)
		require.That(t, err == nil && r == (Result{}), err, r)
	}
	require.That(t, card(t, m) == "☐ one\n✓ two\n☐ three\n✓ four\n☐ five")
	side := m.Sidebar()[0]
	require.That(t, side.Text == "☐ one\n✓ two\n☐ three\n…" && len(tasks(t, side)) == 5)
	checked := 0
	for _, task := range tasks(t, side) {
		if *task.Checked {
			checked++
		}
	}
	require.That(t, checked == 2, checked)
	_, err := m.Act(t.Context(), side.ID, tasks(t, side)[1].Action.ID)
	require.NoError(t, err)
	require.NoError(t, m.Reload([]string{"todo"}))
	require.That(t, card(t, m) == "☐ one\n☐ two\n☐ three\n✓ four\n☐ five")
	lastID := tasks(t, m.Cards()[0])[4].Action.ID
	run(t, m, "todo.todo_clear", " done ", Result{Notify: "Completed tasks cleared"})
	// All four tasks fit in the legacy sidebar now that there is no meter line.
	require.That(t, card(t, m) == "☐ one\n☐ two\n☐ three\n☐ five" && m.Sidebar()[0].Text == card(t, m))
	require.That(t, tasks(t, m.Cards()[0])[3].Action.ID == lastID)
}

func TestTodoDeleteOne(t *testing.T) {
	t.Parallel()
	m := loadExamples(t, "todo")
	for _, text := range []string{"same", "same", "last"} {
		run(t, m, "todo.todo", text, Result{Notify: "Task added", Editor: "/todo "})
	}
	old := m.Cards()[0]
	act := func(id string) error {
		t.Helper()
		r, err := m.Act(t.Context(), old.ID, id)
		require.That(t, r == (Result{}), r)
		return err
	}
	require.NoError(t, act(tasks(t, old)[1].Action.ID))
	require.That(t, errors.Is(act(tasks(t, old)[1].Actions[0].ID), errAction), "toggle retained stale delete")
	require.That(t, card(t, m) == "☐ same\n✓ same\n☐ last")
	// The second item has the same text as the first. Only its own IDs expire.
	dash, side := m.Cards()[0], m.Sidebar()[0]
	results := make(chan error, 2)
	for _, c := range []Card{dash, side} {
		id := tasks(t, c)[1].Actions[0].ID
		go func() {
			_, err := m.Act(t.Context(), c.ID, id)
			results <- err
		}()
	}
	a, b := <-results, <-results
	require.That(t, a == nil && errors.Is(b, errAction) || b == nil && errors.Is(a, errAction), a, b)
	require.That(t, card(t, m) == "☐ same\n☐ last" && m.Sidebar()[0].Text == card(t, m))
	require.That(t, errors.Is(act(tasks(t, side)[1].Action.ID), errAction))
	require.That(t, tasks(t, m.Cards()[0])[1].Actions[0].ID == tasks(t, old)[2].Actions[0].ID)
	require.NoError(t, act(tasks(t, old)[0].Actions[0].ID))
	run(t, m, "todo.todo", "same", Result{Notify: "Task added", Editor: "/todo "})
	require.That(t, errors.Is(act(tasks(t, old)[0].Actions[0].ID), errAction), "deleted a replacement task")
	require.NoError(t, m.Reload([]string{"todo"}))
	require.That(t, card(t, m) == "☐ last\n☐ same" && errors.Is(act(tasks(t, old)[2].Actions[0].ID), errAction))
	require.NoError(t, act(tasks(t, m.Sidebar()[0])[1].Actions[0].ID))
	require.NoError(t, act(tasks(t, m.Cards()[0])[0].Actions[0].ID))
	require.NoError(t, m.Reload([]string{"todo"}))
	require.That(t, len(m.Sidebar()) == 0 && len(tasks(t, m.Cards()[0])) == 0)
}

func TestPluginActionValidation(t *testing.T) {
	t.Parallel()
	m, dir := newTestManager(t)
	const src = `return {id="a", description="Test", onLoad=function(m)
		m.command("change",function(c) c:notify("done "..c.args) end)
        m.action("complete",function(c) c:notify("ok") end)
		m.dashboard.register("id",{title="T", render=function()
			local good={text="Item",on={click={label="Done",command="change",args="7"}}}
			return {{kind="list",rows=%s}}
		end})
	end}`
	for _, rows := range []string{
		`{{text="A",actions={{label="Delete",action="change"}}}}`,
		`{{text="A",actions={{label="Delete",action="other.complete"}}}}`,
		`{{text="A",actions={{icon="delete",action="complete"}}}}`,
		`{{text="A",actions={{label="Delete",action="complete",icon=false}}}}`,
		`{{text="A",checked=false,deleteAction="complete"}}`,
		`{{text="A",checked=true,canUncheck=true}}`,
		`{{text="A",checked=1}}`, `{{text="A",on={click={label="Go",command="change",action="complete"}}}}`,
		`{{text="A",on={click={label="Go",action="change"}}}}`, `{{text="A",on={click={label="Go",command="complete"}}}}`,
		"false", "{1}", "{[2]=good}", `{good,key=good}`, "{" + strings.Repeat("good,", 11) + "}",
		`{{text="A",on={click={label="Go",command="other.change"}}}}`, `{{text="A",on={click={label="Go",command="missing"}}}}`,
		`{{text="A",on={click={label=" ",command="change"}}}}`, `{{text="A",on={click={label="Go",command="change",args=false}}}}`,
		`{{text="A",on={click={label="\27",command="change"}}}}`, `{{text="A\nB",on={click={label="Go",command="change"}}}}`,
		`{{markdown="` + strings.Repeat("x", 257) + `",on={click={label="Go",command="change"}}}}`,
		`{{spans={{text="\n"}},on={click={label="Go",command="change"}}}}`,
		`{{text="A",on={click={label="Go",id="forged",command="change"}}}}`,
		`{{text="A",on={click={label="Go",command="change"},hover={}}}}`,
		`{{text="A",key="x"},{text="B",key="x"}}`,
	} {
		write(t, dir, "a.lua", fmt.Sprintf(src, rows))
		require.That(t, m.Reload([]string{"a"}) != nil, "invalid action accepted", rows)
	}
	write(t, dir, "a.lua", fmt.Sprintf(src, `{{text="A",checked=true}}`))
	require.NoError(t, m.Reload([]string{"a"}))
	locked := m.Cards()[0]
	require.That(t, tasks(t, locked)[0].Action == nil, "completed read-only row was active")
	write(t, dir, "a.lua", fmt.Sprintf(src, "{good}"))
	require.NoError(t, m.Reload([]string{"a"}))
	c := m.Cards()[0]
	actionID := tasks(t, c)[0].Action.ID
	for _, id := range []string{"a.other", "b.id", "../a.id", "a.id.x"} {
		_, err := m.Act(t.Context(), id, actionID)
		require.That(t, errors.Is(err, errAction))
	}
	r, err := m.Act(t.Context(), c.ID, actionID)
	require.That(t, err == nil && r.Notify == "done 7")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "plugins", "a.lua"), []byte("broken"), 0600))
	require.That(t, m.Reload([]string{"a"}) != nil)
	_, err = m.Act(t.Context(), c.ID, actionID)
	require.NoError(t, err)
	require.NoError(t, m.Reload(nil))
	_, err = m.Act(t.Context(), c.ID, actionID)
	require.That(t, errors.Is(err, errAction))
}
