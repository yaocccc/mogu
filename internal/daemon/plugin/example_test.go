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

func TestMigratedExamples(t *testing.T) {
	m := loadExamples(t, "devFlow")
	if !slices.Equal(m.IDs(), []string{"devFlow"}) {
		t.Fatalf("ids %v", m.IDs())
	}
	list, err := m.List(m.IDs())
	require.NoError(t, err)
	names := map[string]string{"devFlow": "Dev Flow"}
	for _, info := range list {
		require.Thatf(t, info.Name == names[info.ID] && info.Description != "" && info.DescriptionZh != "", "example metadata %+v", info)
	}
	for _, old := range []string{"todo", "quota", "plan", "updatePlan", "planUsage", "planTodos", "plan_usage", "plan_todos", "devflow", "review"} {
		if _, err := os.Stat("../../../examples/plugins/" + old + ".lua"); !os.IsNotExist(err) {
			t.Fatalf("%s.lua still present: %v", old, err)
		}
	}
}

func TestExampleDevflowPlugin(t *testing.T) {
	m := loadExamples(t, "devFlow")
	require.That(t, slices.Equal(m.Commands(), []string{"devFlow.debug", "devFlow.handoff", "devFlow.review"}), m.Commands())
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
