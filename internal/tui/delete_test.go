package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/i18n"
)

func TestDeleteImmediate(t *testing.T) {
	m, d := modelFixture(t)
	x := focusLive(t, m, d, "a")
	x.snapshot.Meta.ProjectCwd = x.snapshot.Meta.Cwd
	m.recent = []proto.SessionSummary{{LogicalID: x.logicalID, File: x.file}, {LogicalID: "b", File: x.file}}
	m.askDelete(x.target())
	press(t, m, key(tea.KeyEsc))
	noQueuedRequest(t, d)

	m.askDelete(x.target())
	m.generation++
	press(t, m, key('y'))
	noQueuedRequest(t, d)
	require.That(t, m.top() == nil && len(sessionEntries(m)) == 2, "stale confirmation affected sidebar")

	m.askDelete(x.target())
	cmd := m.update(key('y'))
	if p := m.top(); p != nil {
		t.Fatalf("confirmation left a popup instead of deleting immediately: %s", p.title)
	}
	require.That(t, cmd != nil && cmd() == nil, "confirmation must send directly without another update")
	got := nextParams[proto.SessionsDeleteParams](t, d, proto.MethodSessionsDelete)
	require.That(t, got == (proto.SessionsDeleteParams{File: x.file}), got)
	noQueuedRequest(t, d)
}

func TestDeleteWorktree(t *testing.T) {
	m, d := modelFixture(t)
	x := focusLive(t, m, d, "a")
	const cwd = "/project/树 1\x1b[31m"
	x.snapshot.Meta.ProjectCwd, x.snapshot.Meta.Cwd = "/project", cwd
	m.askDelete(x.target())
	mustContain(t, m, "/project/树 1", "取消", "仅删除会话", "连同工作树删除", "未提交", "未跟踪", "保留分支")
	require.That(t, !strings.Contains(m.top().message, "\x1b"), "unsanitized confirmation")
	press(t, m, key(tea.KeyEnter))
	require.That(t, m.top() == nil, "default should cancel")
	noQueuedRequest(t, d)
	m.askDelete(x.target())
	press(t, m, key(tea.KeyDown), key(tea.KeyEnter))
	got := nextParams[proto.SessionsDeleteParams](t, d, proto.MethodSessionsDelete)
	require.That(t, got == (proto.SessionsDeleteParams{File: "/sessions/a.jsonl"}), got)

	d.on(proto.MethodSessionsDelete, fixedReply(proto.SessionsDeleteResult{WorktreeRemoved: true}, nil))
	m.askDelete(x.target())
	press(t, m, key(tea.KeyDown), key(tea.KeyDown))
	cmd := m.update(key(tea.KeyEnter))
	x.snapshot.Meta.Cwd = "/changed"
	drain(t, m, cmd)
	got = nextParams[proto.SessionsDeleteParams](t, d, proto.MethodSessionsDelete)
	want := proto.SessionsDeleteParams{LogicalID: "a", RemoveWorktree: cwd}
	require.That(t, got == want && m.toast.level == levelInfo, got, m.toast)
	noQueuedRequest(t, d)
}

func TestDeleteArchivedOpenTab(t *testing.T) {
	m, d := modelFixture(t)
	x := focusLive(t, m, d, "a")
	x.snapshot.Meta.ProjectCwd, x.snapshot.Meta.Cwd = "/project", "/tree"
	// Another client archived the session while this tab stayed open.
	m.openedLive = true
	drain(t, m, m.acceptLive([]proto.SessionInfo{{Session: x.session, LogicalID: x.logicalID, Hidden: true}}))
	m.askDelete(x.target())
	press(t, m, key(tea.KeyDown), key(tea.KeyDown), key(tea.KeyEnter))
	got := nextParams[proto.SessionsDeleteParams](t, d, proto.MethodSessionsDelete)
	require.That(t, got == (proto.SessionsDeleteParams{ArchivedID: "a", RemoveWorktree: "/tree"}), got)
}

func TestDeleteArchivedWorktree(t *testing.T) {
	m, d := modelFixture(t)
	m.setLanguage(i18n.English)
	row := proto.SessionSummary{LogicalID: "a", DeleteAll: "set", ProjectCwd: "/project", Cwd: "/project/other tree", Name: "archived"}
	d.on(proto.MethodSessionsList, archivedRow(row))
	drain(t, m, m.resumeScope(true, true))
	wantPages(t, d, proto.SessionsListParams{Hidden: true})
	p := m.top()
	press(t, m, key(tea.KeyDelete))
	mustContain(t, m, row.Cwd, "subthreads", "uncommitted", "branch", "Delete session only")
	press(t, m, key(tea.KeyDown), key(tea.KeyDown))
	press(t, m, key(tea.KeyEsc))
	require.That(t, m.top() == p, "cancel lost archived picker")
	noQueuedRequest(t, d)
	press(t, m, key(tea.KeyDelete), key(tea.KeyDown), key(tea.KeyDown), key(tea.KeyEnter))
	got := nextParams[proto.SessionsDeleteParams](t, d, proto.MethodSessionsDelete)
	want := proto.SessionsDeleteParams{ArchivedID: row.LogicalID, DeleteAll: row.DeleteAll, RemoveWorktree: row.Cwd}
	require.That(t, got == want && m.top() == p && m.toast.level == levelWarning, got, m.toast)
	mustContain(t, m, "Session deleted, worktree not removed")
}
